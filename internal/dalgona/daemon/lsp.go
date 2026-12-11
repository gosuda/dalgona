package daemon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	defaultLSPTimeout     = 5 * time.Second
	defaultLSPDiagTimeout = 1500 * time.Millisecond
	defaultLSPWaitDelay   = 2 * time.Second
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

func lspQueryHook(host *agent.Host) func(context.Context, rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
	return func(ctx context.Context, p rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
		return queryLSP(ctx, host.Config().LSP, p)
	}
}

func queryLSP(ctx context.Context, cfg config.LSPConfig, p rpc.LSPQueryParams) (rpc.LSPQueryResult, error) {
	if !cfg.Enabled {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	root, absPath, err := resolveLSPPaths(p.Cwd, p.Path)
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
	return runLSPQuery(ctx, lspRunSpec{
		exe: exe, spec: spec, root: root, absPath: absPath, language: lang, source: source, params: p,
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

func runLSPQuery(ctx context.Context, run lspRunSpec) (rpc.LSPQueryResult, error) {
	qctx, cancel := context.WithTimeout(ctx, defaultLSPTimeout)
	defer cancel()
	sess, err := startLSPSession(qctx, run.exe, run.spec, run.root)
	if err != nil {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	defer sess.close()
	uri := pathToFileURI(run.absPath)
	if err = sess.handshake(qctx, pathToFileURI(run.root), uri, run.language, run.source); err != nil {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	res, err := sess.dispatch(qctx, run.root, uri, run.params)
	if err != nil {
		return rpc.LSPQueryResult{Available: false}, nil
	}
	return res, nil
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

type lspSession struct {
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      io.Closer
	reader      *bufio.Reader
	diagWait    time.Duration
	mu          sync.Mutex
	nextID      int64
	diagnostics map[string][]string
	diagSignals map[string]chan struct{}
	pending     map[int64]chan lspMessage
	readErr     error
	readerDone  chan struct{}
}

func newLSPSession(cmd *exec.Cmd, stdin io.WriteCloser, stdout io.ReadCloser) *lspSession {
	sess := &lspSession{
		cmd:         cmd,
		stdin:       stdin,
		stdout:      stdout,
		reader:      bufio.NewReaderSize(stdout, 64<<10),
		diagWait:    defaultLSPDiagTimeout,
		diagnostics: map[string][]string{},
		diagSignals: map[string]chan struct{}{},
		pending:     map[int64]chan lspMessage{},
		readerDone:  make(chan struct{}),
	}
	go sess.readLoop()
	return sess
}

func startLSPSession(ctx context.Context, exe string, spec config.LSPServerSpec, root string) (*lspSession, error) {
	cmd := exec.CommandContext(ctx, exe, spec.Args...)
	cmd.WaitDelay = defaultLSPWaitDelay
	cmd.Dir = root
	cmd.Env = mergeLSPEnv(spec.Env)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	_ = stdoutW.Close()
	return newLSPSession(cmd, stdin, stdoutR), nil
}

func mergeLSPEnv(extra map[string]string) []string {
	env := os.Environ()
	for _, key := range slices.Sorted(maps.Keys(extra)) {
		env = append(env, key+"="+extra[key])
	}
	return env
}

func (s *lspSession) close() {
	if s.stdin != nil {
		_ = s.stdin.Close()
	}
	hasProc := s.cmd != nil && s.cmd.Process != nil
	if hasProc {
		_ = s.cmd.Process.Kill()
	}
	if s.stdout != nil {
		_ = s.stdout.Close()
	}
	if s.readerDone != nil {
		<-s.readerDone
	}
	if hasProc {
		_ = s.cmd.Wait()
	}
}

func (s *lspSession) handshake(ctx context.Context, rootURI, docURI, language, text string) error {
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
	if err := s.notify("initialized", map[string]any{}); err != nil {
		return err
	}
	return s.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{
			"uri":        docURI,
			"languageId": language,
			"version":    1,
			"text":       text,
		},
	})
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

type lspRPCError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

func (e *lspRPCError) Error() string {
	return fmt.Sprintf("lsp error %d: %s", e.Code, e.Message)
}

func isLSPMethodNotFound(err error) bool {
	rpcErr, ok := errors.AsType[*lspRPCError](err)
	return ok && rpcErr.Code == lspMethodNotFoundErr
}

type lspMessage struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id,omitzero"`
	Method  string         `json:"method,omitzero"`
	Params  jsontext.Value `json:"params,omitzero"`
	Result  jsontext.Value `json:"result,omitzero"`
	Error   *lspRPCError   `json:"error,omitzero"`
}

func (s *lspSession) notify(method string, params any) error {
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return err
	}
	return s.writeFrame(raw)
}

func (s *lspSession) call(ctx context.Context, method string, params any) (jsontext.Value, error) {
	ch := make(chan lspMessage, 1)
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err = s.writeFrame(raw); err != nil {
		return nil, err
	}
	select {
	case msg := <-ch:
		return unwrapLSPResponse(msg)
	case <-s.readerDone:
		select {
		case msg := <-ch:
			return unwrapLSPResponse(msg)
		default:
			s.mu.Lock()
			readErr := s.readErr
			s.mu.Unlock()
			return nil, cmp.Or(readErr, io.EOF)
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func unwrapLSPResponse(msg lspMessage) (jsontext.Value, error) {
	if msg.Error != nil {
		return nil, msg.Error
	}
	return msg.Result, nil
}

func (s *lspSession) writeFrame(payload []byte) error {
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	if _, err := io.WriteString(s.stdin, header); err != nil {
		return err
	}
	_, err := s.stdin.Write(payload)
	return err
}

func (s *lspSession) readLoop() {
	defer close(s.readerDone)
	for {
		frame, err := readLSPFrame(s.reader)
		if err != nil {
			s.mu.Lock()
			s.readErr = err
			s.mu.Unlock()
			return
		}
		var msg lspMessage
		if err = json.Unmarshal(frame, &msg); err != nil {
			continue
		}
		if msg.Method == "textDocument/publishDiagnostics" {
			s.recordPublishedDiagnostics(msg.Params)
			continue
		}
		if msg.Method == "" {
			s.deliverResponse(msg)
		}
	}
}

func (s *lspSession) deliverResponse(msg lspMessage) {
	id, ok := parseLSPID(msg.ID)
	if !ok {
		return
	}
	s.mu.Lock()
	ch := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if ch != nil {
		ch <- msg
	}
}

func readLSPFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}
		if value, ok := strings.CutPrefix(strings.ToLower(trimmed), "content-length:"); ok {
			parsed, parseErr := strconv.Atoi(strings.TrimSpace(value))
			if parseErr == nil {
				length = parsed
			}
		}
	}
	if length < 0 || length > maxLSPFrameBytes {
		return nil, fmt.Errorf("invalid lsp content-length %d", length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func parseLSPID(raw jsontext.Value) (int64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err == nil {
		return id, true
	}
	return 0, false
}

type lspRange struct {
	Start struct {
		Line      int `json:"line"`
		Character int `json:"character"`
	} `json:"start"`
}

type lspDiagnosticItem struct {
	Range   lspRange `json:"range"`
	Message string   `json:"message"`
}

func (s *lspSession) recordPublishedDiagnostics(params jsontext.Value) {
	var payload struct {
		URI         string              `json:"uri"`
		Diagnostics []lspDiagnosticItem `json:"diagnostics"`
	}
	if err := json.Unmarshal(params, &payload); err != nil || payload.URI == "" {
		return
	}
	diags := formatLSPDiagnostics(payload.Diagnostics)
	s.mu.Lock()
	s.diagnostics[payload.URI] = diags
	if ch, ok := s.diagSignals[payload.URI]; ok {
		delete(s.diagSignals, payload.URI)
		close(ch)
	}
	s.mu.Unlock()
}

func parsePullDiagnostics(raw jsontext.Value) []string {
	var payload struct {
		Items []lspDiagnosticItem `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil
	}
	return formatLSPDiagnostics(payload.Items)
}

func formatLSPDiagnostics(items []lspDiagnosticItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		msg := strings.TrimSpace(item.Message)
		if msg == "" {
			continue
		}
		out = append(out, fmt.Sprintf("%d:%d %s", item.Range.Start.Line+1, item.Range.Start.Character+1, msg))
	}
	return out
}

func extractHoverText(raw jsontext.Value) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var hover struct {
		Contents jsontext.Value `json:"contents"`
	}
	if err := json.Unmarshal(trimmed, &hover); err != nil {
		return ""
	}
	return hoverContentsText(hover.Contents)
}

func hoverContentsText(raw jsontext.Value) string {
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil {
		return strings.TrimSpace(plain)
	}
	var markup struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &markup); err == nil && markup.Value != "" {
		return strings.TrimSpace(markup.Value)
	}
	var items []jsontext.Value
	if err := json.Unmarshal(raw, &items); err != nil {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		if text := hoverContentsText(item); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

type lspWireLocation struct {
	URI         string   `json:"uri"`
	TargetURI   string   `json:"targetUri"`
	Range       lspRange `json:"range"`
	TargetRange lspRange `json:"targetSelectionRange"`
}

func parseLSPLocations(root string, raw jsontext.Value) []rpc.LSPLocation {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var many []lspWireLocation
	if err := json.Unmarshal(trimmed, &many); err == nil {
		return convertLSPLocations(root, many)
	}
	var single lspWireLocation
	if err := json.Unmarshal(trimmed, &single); err == nil {
		return convertLSPLocations(root, []lspWireLocation{single})
	}
	return nil
}

func convertLSPLocations(root string, items []lspWireLocation) []rpc.LSPLocation {
	out := make([]rpc.LSPLocation, 0, len(items))
	for _, item := range items {
		uri := cmp.Or(item.URI, item.TargetURI)
		if uri == "" {
			continue
		}
		line, col := item.Range.Start.Line+1, item.Range.Start.Character+1
		if item.TargetURI != "" && item.URI == "" {
			line, col = item.TargetRange.Start.Line+1, item.TargetRange.Start.Character+1
		}
		out = append(out, rpc.LSPLocation{
			Path: fileURIToPath(root, uri),
			Line: line,
			Col:  col,
		})
	}
	return out
}

func lspPosition(line, col int) map[string]int {
	return map[string]int{
		"line":      max(line-1, 0),
		"character": max(col-1, 0),
	}
}

func pathToFileURI(absPath string) string {
	slashed := filepath.ToSlash(absPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

func fileURIToPath(root, rawURI string) string {
	parsed, err := url.Parse(rawURI)
	if err != nil || parsed.Scheme != "file" {
		return rawURI
	}
	path := filepath.FromSlash(parsed.Path)
	if rel, relErr := filepath.Rel(root, path); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return path
}
