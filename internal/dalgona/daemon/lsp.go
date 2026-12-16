package daemon

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	defaultLSPTimeout     = 5 * time.Second
	defaultLSPDiagTimeout = 1500 * time.Millisecond
	defaultLSPWaitDelay   = 2 * time.Second
	defaultLSPIdleTTL     = 5 * time.Minute
	defaultLSPShutdownTTL = 250 * time.Millisecond
	defaultMaxLSPSessions = 8
	maxLSPOpenDocs        = 256
	maxLSPFileBytes       = 1 << 20
	maxLSPFrameBytes      = 4 << 20
	lspMethodNotFoundErr  = -32601
)

var extToLanguage = map[string]string{
	".go":     "go",
	".ts":     "typescript",
	".tsx":    "typescriptreact",
	".js":     "javascript",
	".jsx":    "javascriptreact",
	".py":     "python",
	".rs":     "rust",
	".c":      "c",
	".h":      "c",
	".cc":     "cpp",
	".cpp":    "cpp",
	".hpp":    "cpp",
	".java":   "java",
	".kt":     "kotlin",
	".rb":     "ruby",
	".sh":     "shellscript",
	".svelte": "svelte",
}

type lspPoolKey struct {
	root    string
	command string
	args    string
	env     string
}

type lspPoolEntry struct {
	key      lspPoolKey
	sem      chan struct{}
	sess     *lspSession
	inUse    int
	lastUsed time.Time
	evicted  bool
}

type lspPool struct {
	idleTTL     time.Duration
	maxSessions int
	now         func() time.Time
	mu          sync.Mutex
	closed      bool
	entries     map[lspPoolKey]*lspPoolEntry
	reapTimer   *time.Timer
}

func newLSPPool(idleTTL time.Duration, maxSessions int) *lspPool {
	return &lspPool{
		idleTTL:     idleTTL,
		maxSessions: max(maxSessions, 1),
		now:         time.Now,
		entries:     map[lspPoolKey]*lspPoolEntry{},
	}
}

func (p *lspPool) queryHook(host *agent.Host) func(context.Context, rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
	return func(ctx context.Context, params rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
		return p.query(ctx, host.Config().LSP, params)
	}
}

func (p *lspPool) query(ctx context.Context, cfg config.LSPConfig, params rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
	if !cfg.Enabled {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	root, absPath, err := resolveLSPPaths(params.Cwd, params.Path)
	if err != nil {
		return rpc.LSPQueryResult{}, invalidNative(err.Error())
	}
	spec, lang, ok := matchLSPServer(cfg.Servers, absPath)
	if !ok {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	exe, err := exec.LookPath(spec.Command)
	if err != nil {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	source, err := readBoundedLSPFile(absPath)
	if err != nil {
		return rpc.LSPQueryResult{}, invalidNative(err.Error())
	}
	return p.runPooledQuery(ctx, lspRunSpec{
		exe: exe, spec: spec, root: root, absPath: absPath, language: lang, source: source, params: params,
	})
}

type lspRunSpec struct {
	exe      string
	spec     config.LSPServerSpec
	root     string
	absPath  string
	language string
	source   string
	params   rpc.LSPQueryParams
}

func poolKeyForSpec(run lspRunSpec) lspPoolKey {
	envParts := make([]string, 0, len(run.spec.Env))
	for _, key := range slices.Sorted(maps.Keys(run.spec.Env)) {
		envParts = append(envParts, key+"="+run.spec.Env[key])
	}
	return lspPoolKey{
		root:    run.root,
		command: run.exe,
		args:    strings.Join(run.spec.Args, "\x00"),
		env:     strings.Join(envParts, "\x00"),
	}
}

func (p *lspPool) runPooledQuery(ctx context.Context, run lspRunSpec) (rpc.LSPQueryResult, error) {
	qctx, cancel := context.WithTimeout(ctx, defaultLSPTimeout)
	defer cancel()
	entry, evicted, ok := p.acquire(poolKeyForSpec(run))
	closeLSPSessions(evicted)
	if !ok {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	broken := false
	semHeld := false
	defer func() {
		stale := p.release(entry, broken)
		if semHeld {
			<-entry.sem
		}
		if stale != nil {
			stale.close()
		}
	}()
	select {
	case entry.sem <- struct{}{}:
		semHeld = true
	case <-qctx.Done():
		return rpc.LSPQueryResult{Available: false}, nil
	}
	res, err := p.executeOnEntry(qctx, entry, run)
	if err != nil {
		broken = true
		return rpc.LSPQueryResult{Available: false}, nil
	}
	return res, nil
}

func (p *lspPool) executeOnEntry(ctx context.Context, entry *lspPoolEntry, run lspRunSpec) (rpc.LSPQueryResult, error) {
	sess, reused, err := p.ensureSession(ctx, entry, run)
	if err != nil {
		return rpc.LSPQueryResult{}, err
	}
	res, err := dispatchOnSession(ctx, sess, run)
	if err == nil || !reused || sess.alive() {
		return res, err
	}
	p.detachSession(entry, sess)
	sess, _, err = p.ensureSession(ctx, entry, run)
	if err != nil {
		return rpc.LSPQueryResult{}, err
	}
	return dispatchOnSession(ctx, sess, run)
}

func dispatchOnSession(ctx context.Context, sess *lspSession, run lspRunSpec) (rpc.LSPQueryResult, error) {
	uri := pathToFileURI(run.absPath)
	if err := sess.refreshOpenDocs(ctx, uri); err != nil {
		return rpc.LSPQueryResult{}, err
	}
	if err := sess.syncDocument(ctx, run.absPath, uri, run.language, run.source); err != nil {
		return rpc.LSPQueryResult{}, err
	}
	return sess.dispatch(ctx, run.root, uri, run.params)
}

func (p *lspPool) ensureSession(ctx context.Context, entry *lspPoolEntry, run lspRunSpec) (*lspSession, bool, error) {
	p.mu.Lock()
	existing := entry.sess
	if existing != nil && existing.alive() && !p.closed && !entry.evicted {
		p.mu.Unlock()
		return existing, true, nil
	}
	if existing != nil {
		entry.sess = nil
	}
	closed := p.closed || entry.evicted
	p.mu.Unlock()
	if existing != nil {
		existing.close()
	}
	if closed {
		return nil, false, io.ErrClosedPipe
	}
	return p.startAndAttach(ctx, entry, run)
}

func (p *lspPool) startAndAttach(ctx context.Context, entry *lspPoolEntry, run lspRunSpec) (*lspSession, bool, error) {
	sess, err := startLSPSession(run.exe, run.spec, run.root)
	if err != nil {
		return nil, false, err
	}
	if err = sess.initialize(ctx, pathToFileURI(run.root)); err != nil {
		sess.close()
		return nil, false, err
	}
	p.mu.Lock()
	if p.closed || entry.evicted {
		p.mu.Unlock()
		sess.close()
		return nil, false, io.ErrClosedPipe
	}
	entry.sess = sess
	p.mu.Unlock()
	return sess, false, nil
}

func (p *lspPool) detachSession(entry *lspPoolEntry, sess *lspSession) {
	p.mu.Lock()
	if entry.sess == sess {
		entry.sess = nil
	}
	p.mu.Unlock()
	sess.close()
}

func (p *lspPool) acquire(key lspPoolKey) (*lspPoolEntry, []*lspSession, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, nil, false
	}
	if entry, ok := p.entries[key]; ok {
		entry.inUse++
		return entry, nil, true
	}
	entry := &lspPoolEntry{
		key:      key,
		sem:      make(chan struct{}, 1),
		inUse:    1,
		lastUsed: p.now(),
	}
	p.entries[key] = entry
	return entry, p.evictOverflowLocked(key), true
}

func (p *lspPool) release(entry *lspPoolEntry, broken bool) *lspSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry.inUse--
	entry.lastUsed = p.now()
	if broken || entry.evicted || p.closed {
		entry.evicted = true
		if p.entries[entry.key] == entry {
			delete(p.entries, entry.key)
		}
		if entry.inUse == 0 {
			sess := entry.sess
			entry.sess = nil
			p.scheduleReapLocked()
			return sess
		}
		return nil
	}
	p.scheduleReapLocked()
	return nil
}

func (p *lspPool) evictOverflowLocked(keep lspPoolKey) []*lspSession {
	var evicted []*lspSession
	for len(p.entries) > p.maxSessions {
		victim := p.oldestIdleLocked(keep)
		if victim == nil {
			break
		}
		delete(p.entries, victim.key)
		victim.evicted = true
		if victim.sess != nil {
			evicted = append(evicted, victim.sess)
			victim.sess = nil
		}
	}
	return evicted
}

func (p *lspPool) oldestIdleLocked(skip lspPoolKey) *lspPoolEntry {
	var oldest *lspPoolEntry
	for key, entry := range p.entries {
		if key == skip || entry.inUse > 0 {
			continue
		}
		if oldest == nil || entry.lastUsed.Before(oldest.lastUsed) {
			oldest = entry
		}
	}
	return oldest
}

func (p *lspPool) scheduleReapLocked() {
	if p.closed || p.idleTTL <= 0 {
		return
	}
	oldest := p.oldestIdleLocked(lspPoolKey{})
	if oldest == nil {
		if p.reapTimer != nil {
			p.reapTimer.Stop()
			p.reapTimer = nil
		}
		return
	}
	delay := max(oldest.lastUsed.Add(p.idleTTL).Sub(p.now()), time.Millisecond)
	if p.reapTimer != nil {
		p.reapTimer.Stop()
	}
	p.reapTimer = time.AfterFunc(delay, p.reapIdle)
}

func (p *lspPool) reapIdle() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	cutoff := p.now().Add(-p.idleTTL)
	var expired []*lspSession
	for key, entry := range p.entries {
		if entry.inUse == 0 && !entry.lastUsed.After(cutoff) {
			delete(p.entries, key)
			entry.evicted = true
			if entry.sess != nil {
				expired = append(expired, entry.sess)
				entry.sess = nil
			}
		}
	}
	p.scheduleReapLocked()
	p.mu.Unlock()
	closeLSPSessions(expired)
}

func (p *lspPool) close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	if p.reapTimer != nil {
		p.reapTimer.Stop()
		p.reapTimer = nil
	}
	sessions := make([]*lspSession, 0, len(p.entries))
	for _, entry := range p.entries {
		entry.evicted = true
		if entry.sess != nil {
			sessions = append(sessions, entry.sess)
			entry.sess = nil
		}
	}
	clear(p.entries)
	p.mu.Unlock()
	closeLSPSessions(sessions)
	return nil
}

func closeLSPSessions(sessions []*lspSession) {
	for _, sess := range sessions {
		sess.close()
	}
}

func resolveLSPPaths(cwd, path string) (string, string, error) {
	if strings.TrimSpace(cwd) == "" {
		return "", "", errors.New("lsp query requires cwd")
	}
	root, err := evalAbsPath(cwd, "cwd")
	if err != nil {
		return "", "", err
	}
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	absPath, err := evalAbsPath(candidate, "path")
	if err != nil {
		return "", "", err
	}
	if !pathWithinRoot(root, absPath) {
		return "", "", fmt.Errorf("lsp path %q escapes workspace root", path)
	}
	return root, absPath, nil
}

func evalAbsPath(path, label string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("lsp %s: %w", label, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("lsp %s: %w", label, err)
	}
	return resolved, nil
}

func pathWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func readBoundedLSPFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read lsp file: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxLSPFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("read lsp file: %w", err)
	}
	if len(data) > maxLSPFileBytes {
		return "", errors.New("lsp file exceeds 1 MiB limit")
	}
	return string(data), nil
}

func matchLSPServer(servers map[string]config.LSPServerSpec, path string) (config.LSPServerSpec, string, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	lang := cmp.Or(extToLanguage[ext], strings.TrimPrefix(ext, "."))
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		spec := servers[name]
		if serverMatchesLanguage(spec.Languages, lang, ext) {
			return spec, cmp.Or(lang, "plaintext"), true
		}
	}
	return config.LSPServerSpec{}, "", false
}

func serverMatchesLanguage(languages []string, lang, ext string) bool {
	if len(languages) == 0 {
		return true
	}
	for _, item := range languages {
		lower := strings.ToLower(strings.TrimSpace(item))
		if lower == lang || lower == ext || "."+lower == ext {
			return true
		}
	}
	return false
}

type lspOpenDoc struct {
	absPath  string
	version  int
	hash     [32]byte
	lastUsed int64
}

type lspSession struct {
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	stdout         io.Closer
	reader         *bufio.Reader
	diagWait       time.Duration
	writeMu        sync.Mutex
	mu             sync.Mutex
	nextID         int64
	diagnostics    map[string][]string
	diagSignals    map[string]chan struct{}
	pending        map[int64]chan lspMessage
	openDocs       map[string]*lspOpenDoc
	docClock       int64
	readErr        error
	readerDone     chan struct{}
	replyCh        chan []byte
	replyStop      chan struct{}
	replyDone      chan struct{}
	replyCtx       context.Context
	replyCancel    context.CancelFunc
	writeAborted   atomic.Bool
	stdinCloseOnce sync.Once
	closeOnce      sync.Once
}

func newLSPSession(cmd *exec.Cmd, stdin io.WriteCloser, stdout io.ReadCloser) *lspSession {
	replyCtx, replyCancel := context.WithCancel(context.Background())
	sess := &lspSession{
		cmd:         cmd,
		stdin:       stdin,
		stdout:      stdout,
		reader:      bufio.NewReaderSize(stdout, 64<<10),
		diagWait:    defaultLSPDiagTimeout,
		diagnostics: map[string][]string{},
		diagSignals: map[string]chan struct{}{},
		pending:     map[int64]chan lspMessage{},
		openDocs:    map[string]*lspOpenDoc{},
		readerDone:  make(chan struct{}),
		replyCh:     make(chan []byte, 64),
		replyStop:   make(chan struct{}),
		replyDone:   make(chan struct{}),
		replyCtx:    replyCtx,
		replyCancel: replyCancel,
	}
	go sess.replyLoop()
	go sess.readLoop()
	return sess
}

func startLSPSession(exe string, spec config.LSPServerSpec, root string) (*lspSession, error) {
	cmd := exec.Command(exe, spec.Args...)
	cmd.WaitDelay = defaultLSPWaitDelay
	cmd.Dir = root
	cmd.Env = mergeLSPEnv(spec.Env)
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, err
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()
	return newLSPSession(cmd, stdinW, stdoutR), nil
}

func mergeLSPEnv(extra map[string]string) []string {
	env := os.Environ()
	for _, key := range slices.Sorted(maps.Keys(extra)) {
		env = append(env, key+"="+extra[key])
	}
	return env
}

func (s *lspSession) alive() bool {
	if s.readerDone == nil || s.writeAborted.Load() {
		return false
	}
	select {
	case <-s.readerDone:
		return false
	default:
		return true
	}
}

func (s *lspSession) closeStdin() {
	s.stdinCloseOnce.Do(func() {
		closeIfNonNil(s.stdin)
	})
}

func (s *lspSession) abortWrite() {
	s.writeAborted.Store(true)
	s.closeStdin()
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
}

func (s *lspSession) close() {
	s.closeOnce.Do(s.shutdownSession)
}

func (s *lspSession) shutdownSession() {
	hasProc := s.cmd != nil && s.cmd.Process != nil
	if hasProc && s.alive() {
		s.gracefulShutdown()
	}
	s.stopReplyWriter()
	if hasProc {
		s.stopProcess()
	}
	closeIfNonNil(s.stdout)
	waitDone(s.readerDone)
}

func (s *lspSession) stopReplyWriter() {
	if s.replyCancel != nil {
		s.replyCancel()
	}
	if s.replyStop != nil {
		close(s.replyStop)
	}
	s.closeStdin()
	waitDone(s.replyDone)
}

func closeIfNonNil(c io.Closer) {
	if c != nil {
		_ = c.Close()
	}
}

func waitDone(ch <-chan struct{}) {
	if ch != nil {
		<-ch
	}
}

func (s *lspSession) gracefulShutdown() {
	if s.writeAborted.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultLSPShutdownTTL)
	defer cancel()
	_, _ = s.call(ctx, "shutdown", nil)
	_ = s.notify(ctx, "exit", nil)
}

func (s *lspSession) stopProcess() {
	waited := make(chan struct{})
	go func() {
		_ = s.cmd.Wait()
		close(waited)
	}()
	timer := time.NewTimer(defaultLSPShutdownTTL)
	defer timer.Stop()
	select {
	case <-waited:
	case <-timer.C:
		_ = s.cmd.Process.Kill()
		<-waited
	}
}

func (s *lspSession) initialize(ctx context.Context, rootURI string) error {
	initParams := map[string]any{
		"processId": nil,
		"rootUri":   rootURI,
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"hover":      map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition": map[string]any{},
				"references": map[string]any{},
				"diagnostic": map[string]any{},
			},
		},
	}
	if _, err := s.call(ctx, "initialize", initParams); err != nil {
		return err
	}
	return s.notify(ctx, "initialized", map[string]any{})
}

func (s *lspSession) refreshOpenDocs(ctx context.Context, currentURI string) error {
	for _, uri := range slices.Sorted(maps.Keys(s.openDocs)) {
		if uri == currentURI {
			continue
		}
		if err := s.refreshOneDoc(ctx, uri, s.openDocs[uri]); err != nil {
			return err
		}
	}
	return nil
}

func (s *lspSession) refreshOneDoc(ctx context.Context, uri string, doc *lspOpenDoc) error {
	if doc.absPath == "" {
		return nil
	}
	text, err := readBoundedLSPFile(doc.absPath)
	if err != nil {
		delete(s.openDocs, uri)
		s.clearDiagnostics(uri)
		return s.notify(ctx, "textDocument/didClose", map[string]any{
			"textDocument": map[string]string{"uri": uri},
		})
	}
	hash := sha256.Sum256([]byte(text))
	if doc.hash == hash {
		return nil
	}
	doc.version++
	doc.hash = hash
	s.clearDiagnostics(uri)
	return s.notify(ctx, "textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": doc.version},
		"contentChanges": []map[string]string{{"text": text}},
	})
}

func (s *lspSession) syncDocument(ctx context.Context, absPath, uri, language, text string) error {
	hash := sha256.Sum256([]byte(text))
	s.docClock++
	if doc, opened := s.openDocs[uri]; opened {
		doc.absPath = absPath
		doc.lastUsed = s.docClock
		if doc.hash == hash {
			return nil
		}
		doc.version++
		doc.hash = hash
		s.clearDiagnostics(uri)
		return s.notify(ctx, "textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": doc.version},
			"contentChanges": []map[string]string{{"text": text}},
		})
	}
	if len(s.openDocs) >= maxLSPOpenDocs {
		s.evictOldestDoc(ctx)
	}
	s.openDocs[uri] = &lspOpenDoc{absPath: absPath, version: 1, hash: hash, lastUsed: s.docClock}
	return s.notify(ctx, "textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        uri,
			"languageId": language,
			"version":    1,
			"text":       text,
		},
	})
}

func (s *lspSession) evictOldestDoc(ctx context.Context) {
	var oldestURI string
	var oldestClock int64
	for uri, doc := range s.openDocs {
		if oldestURI == "" || doc.lastUsed < oldestClock {
			oldestURI = uri
			oldestClock = doc.lastUsed
		}
	}
	if oldestURI == "" {
		return
	}
	delete(s.openDocs, oldestURI)
	s.clearDiagnostics(oldestURI)
	_ = s.notify(ctx, "textDocument/didClose", map[string]any{
		"textDocument": map[string]string{"uri": oldestURI},
	})
}

func (s *lspSession) clearDiagnostics(uri string) {
	s.mu.Lock()
	delete(s.diagnostics, uri)
	s.mu.Unlock()
}

func (s *lspSession) dispatch(ctx context.Context, root, uri string, p rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
	pos := lspPosition(p.Line, p.Col)
	switch p.Op {
	case "hover":
		return s.queryHover(ctx, uri, pos)
	case "definition":
		return s.queryLocations(ctx, root, "textDocument/definition", map[string]any{"textDocument": map[string]string{"uri": uri}, "position": pos})
	case "references":
		return s.queryLocations(ctx, root, "textDocument/references", map[string]any{
			"textDocument": map[string]string{"uri": uri},
			"position":     pos,
			"context":      map[string]bool{"includeDeclaration": true},
		})
	case "diagnostics":
		return s.queryDiagnostics(ctx, uri)
	default:
		return rpc.LSPQueryResult{Available: false}, nil
	}
}

func (s *lspSession) queryHover(ctx context.Context, uri string, pos map[string]int) (rpc.LSPQueryResult, error) {
	raw, err := s.call(ctx, "textDocument/hover", map[string]any{"textDocument": map[string]string{"uri": uri}, "position": pos})
	if err != nil {
		return rpc.LSPQueryResult{}, err
	}
	return rpc.LSPQueryResult{Available: true, Hover: extractHoverText(raw)}, nil
}

func (s *lspSession) queryLocations(ctx context.Context, root, method string, params any) (rpc.LSPQueryResult, error) {
	raw, err := s.call(ctx, method, params)
	if err != nil {
		return rpc.LSPQueryResult{}, err
	}
	return rpc.LSPQueryResult{Available: true, Locations: parseLSPLocations(root, raw)}, nil
}

func (s *lspSession) queryDiagnostics(ctx context.Context, uri string) (rpc.LSPQueryResult, error) {
	raw, err := s.call(ctx, "textDocument/diagnostic", map[string]any{"textDocument": map[string]string{"uri": uri}})
	if err == nil {
		pushed, _ := s.publishedDiagnostics(uri)
		return mergeDiagnosticsResult(parsePullDiagnostics(raw), pushed), nil
	}
	if !isLSPMethodNotFound(err) {
		return rpc.LSPQueryResult{}, err
	}
	pushed, ok := s.waitPublishedDiagnostics(ctx, uri)
	if !ok {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	return mergeDiagnosticsResult(nil, pushed), nil
}

func mergeDiagnosticsResult(pull, pushed []string) rpc.LSPQueryResult {
	diags := append(slices.Clone(pull), pushed...)
	slices.Sort(diags)
	return rpc.LSPQueryResult{Available: true, Diagnostics: slices.Compact(diags)}
}

func (s *lspSession) waitPublishedDiagnostics(ctx context.Context, uri string) ([]string, bool) {
	ch, diags, ok := s.subscribeDiagnostics(uri)
	if ok {
		return diags, true
	}
	timeout := s.diagWait
	if timeout <= 0 {
		timeout = defaultLSPDiagTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return s.publishedDiagnostics(uri)
	case <-s.readerDone:
		return s.publishedDiagnostics(uri)
	case <-timer.C:
		return nil, false
	case <-ctx.Done():
		return nil, false
	}
}

func (s *lspSession) subscribeDiagnostics(uri string) (<-chan struct{}, []string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if diags, ok := s.diagnostics[uri]; ok {
		return nil, slices.Clone(diags), true
	}
	ch, ok := s.diagSignals[uri]
	if !ok {
		ch = make(chan struct{})
		s.diagSignals[uri] = ch
	}
	return ch, nil, false
}

func (s *lspSession) publishedDiagnostics(uri string) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	diags, ok := s.diagnostics[uri]
	if !ok {
		return nil, false
	}
	return slices.Clone(diags), true
}
