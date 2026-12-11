package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/keywords"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"golang.org/x/sync/singleflight"
)

type Host struct {
	cfg      HostConfig
	journal  *journal.Store
	log      *slog.Logger
	clock    func() time.Time
	keywords []keywords.Keyword

	hostStateMu sync.Mutex
	closed      bool
	closing     chan struct{}
	closedDone  chan struct{}
	closeOnce   sync.Once
	closeErr    error
	openOps     sync.WaitGroup
	threads     map[string]*Thread
	sessions    map[string]ThreadInfo
	logged      map[string]bool
	models      map[string]modelCache
	modelsGroup singleflight.Group
	execStateMu sync.Mutex
	exec        *runner.Local

	settingsStateMu sync.Mutex
	live            config.Config

	reviewTimeout time.Duration
	reviewSlots   chan struct{}
	reviewMask    func(string) (string, error)
	refreshes     refreshLedger
	memoryTimeout time.Duration

	slots    childSlots
	failures *failureLog
	spend    *SpendCache
}

func sandboxCapabilitiesOf(cfg HostConfig) func() runner.Capabilities {
	if cfg.SandboxCapabilities != nil {
		return cfg.SandboxCapabilities
	}
	if cfg.SandboxCause != nil {
		causeFn := cfg.SandboxCause
		return func() runner.Capabilities {
			cause := causeFn()
			return runner.Capabilities{
				Available:        cause == "",
				UnavailableCause: cause,
			}
		}
	}
	return runner.HostCapabilities
}

func (h *Host) SandboxCapabilities() runner.Capabilities {
	return h.cfg.SandboxCapabilities()
}

func NewHost(cfg HostConfig) (*Host, error) {
	if cfg.Journal == nil || cfg.Providers == nil || cfg.Tools == nil || cfg.Runner == nil {
		return nil, errors.New("agent: host needs a journal, providers, a tool set, and a runner factory")
	}
	cfg.Product = cmp.Or(cfg.Product, cfg.Config.Product, config.ProductDalgona)
	cfg.SandboxCapabilities = sandboxCapabilitiesOf(cfg)
	h := &Host{
		cfg: cfg, live: cfg.Config, journal: cfg.Journal, log: cmp.Or(cfg.Logger, slog.Default()), clock: cfg.Clock,
		closing: make(chan struct{}), closedDone: make(chan struct{}),
		threads: make(map[string]*Thread), sessions: make(map[string]ThreadInfo),
		logged: make(map[string]bool), models: make(map[string]modelCache),
		reviewTimeout: reviewTimeout, reviewSlots: make(chan struct{}, reviewHostRequests),
		slots: childSlots{groups: make(map[string]*slotGroup)},
		spend: NewSpendCache(),
	}
	if h.clock == nil {
		h.clock = time.Now
	}
	h.failures = newFailureLog(cfg, h.log)
	table, err := customKeywords(cfg.Config)
	if err != nil {
		return nil, err
	}
	if err := checkReviewFeedback(cfg.EditFeedback); err != nil {
		return nil, err
	}
	h.keywords = keywords.Merge(keywords.Builtins(string(cfg.Product)), table)
	if err := h.scanSessions(); err != nil {
		return nil, err
	}
	return h, nil
}

func customKeywords(cfg config.Config) ([]keywords.Keyword, error) {
	table := make([]keywords.Keyword, 0, len(cfg.Keywords))
	for word, spec := range cfg.Keywords {
		notice := spec.Text
		if spec.Notice != "" {
			data, err := os.ReadFile(filepath.Join(cfg.Home, spec.Notice))
			if err != nil {
				return nil, fmt.Errorf("agent: keyword %q notice: %w", word, err)
			}
			notice = string(data)
		}
		table = append(table, keywords.Keyword{
			Word: word, Hue: spec.Hue, Requires: spec.Requires, Effort: spec.Effort, Notice: notice, Enabled: spec.Enabled,
		})
	}
	slices.SortFunc(table, func(a, b keywords.Keyword) int { return cmp.Compare(a.Word, b.Word) })
	return table, nil
}

func (h *Host) scanSessions() error {
	heads, err := h.journal.Sessions()
	if err != nil {
		return fmt.Errorf("agent: list sessions: %w", err)
	}
	for _, head := range heads {
		info, err := h.sessionInfo(head)
		if err != nil {
			h.log.Warn("agent: skip session", "session", head.ID, "error", err)
			continue
		}
		h.sessions[head.ID] = info
	}
	return nil
}

func (h *Host) sessionInfo(head journal.SessionHead) (ThreadInfo, error) {
	info := ThreadInfo{ID: head.ID, Head: head.HeadSeq, Damaged: head.Status == journal.SessionDamaged}
	var state event.State
	err := h.journal.Replay(head.ID, func(seq uint64, raw []byte) error {
		decoded, err := event.Decode(raw)
		if err != nil {
			return &journal.DamageError{Session: head.ID, Seq: seq}
		}
		status := state.Status
		if err := state.Apply(seq, decoded); err != nil {
			state.Status = status
			return errFoldDamaged
		}
		return nil
	})
	if err != nil {
		if _, damaged := errors.AsType[*journal.DamageError](err); !damaged && !errors.Is(err, errFoldDamaged) {
			return ThreadInfo{}, err
		}
		info.Damaged = true
	}
	if state.Cwd == "" && !info.Damaged {
		return ThreadInfo{}, fmt.Errorf("agent: session %s has no session.created", head.ID)
	}
	h.projectInfo(&info, state)
	if stat, err := os.Stat(filepath.Join(h.Config().Home, "sessions", head.ID, "journal.jsonl")); err == nil {
		info.Updated = stat.ModTime().UTC()
	}
	return info, nil
}

var errFoldDamaged = errors.New("agent: stop replay at fold damage")

func (h *Host) projectInfo(info *ThreadInfo, state event.State) {
	info.Parent, info.ForkOf, info.Advisor = state.Parent, state.ForkOf, state.Advisor
	info.Cwd, info.Model = state.Cwd, state.Model
	info.Name, info.Archived, info.Created = state.Name, state.Archived, state.CreatedAt
	info.Preview = h.resolvePreview(info.ID, state)
}

func (h *Host) resolvePreview(id string, state event.State) string {
	if state.PreviewBlob != nil {
		if text, err := h.loadText("", state.PreviewBlob); err != nil {
			h.log.Warn("agent: thread preview", "thread", id, "error", err)
		} else if text != "" {
			return previewRunes(text, 80)
		}
	}
	return state.Preview
}

func (h *Host) Threads() []ThreadInfo {
	return slices.DeleteFunc(h.AllThreads(), func(info ThreadInfo) bool { return info.Archived })
}

func (h *Host) AllThreads() []ThreadInfo {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	out := make([]ThreadInfo, 0, len(h.sessions))
	for _, info := range h.sessions {
		if info.Advisor == "" {
			out = append(out, info)
		}
	}
	slices.SortFunc(out, func(a, b ThreadInfo) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func (h *Host) SessionRoot(id string) string {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	root := id
	seen := map[string]bool{id: true}
	for {
		info, ok := h.sessions[root]
		if !ok || info.Parent == "" || seen[info.Parent] {
			return root
		}
		root = info.Parent
		seen[root] = true
	}
}

func (h *Host) AdvisorChild(parent, name string) (string, bool) {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	for _, info := range h.sessions {
		if info.Parent == parent && info.Advisor == name {
			return info.ID, true
		}
	}
	return "", false
}

func (h *Host) recoverable() []string {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	ids := make([]string, 0, len(h.sessions))
	for id, info := range h.sessions {
		if info.Advisor == "" && !info.Damaged {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (h *Host) Recover(ctx context.Context) error {
	if h.isClosed() {
		return hostClosedError()
	}
	var errs []error
	for _, id := range h.recoverable() {
		if h.isClosed() {
			errs = append(errs, hostClosedError())
			break
		}
		open, err := h.turnOpen(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !open {
			continue
		}
		if _, err := h.Resume(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("agent: recover %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (h *Host) turnOpen(id string) (bool, error) {
	loaded, err := h.load(id)
	if err != nil {
		return false, err
	}
	return loaded.state.TurnID != "", nil
}

func (h *Host) Start(ctx context.Context, spec ThreadSpec) (*Thread, error) {
	return h.startSession(ctx, spec, h.newThreadID())
}

func (h *Host) startSession(ctx context.Context, spec ThreadSpec, id string) (*Thread, error) {
	return h.startSessionWith(ctx, spec, id)
}

func (h *Host) startSessionWith(ctx context.Context, spec ThreadSpec, id string, extra ...event.Event) (*Thread, error) {
	if !h.beginOpen() {
		return nil, hostClosedError()
	}
	defer h.endOpen()
	openCtx, stop := h.withClosing(ctx)
	defer stop()
	if err := profileError(spec.Profile); err != nil {
		return nil, err
	}
	created, err := h.sessionCreated(spec, id)
	if err != nil {
		return nil, err
	}
	created.Operation = operationOf(ctx)
	thread, err := h.openThreadLocked(openCtx, loadedSession{created: created}, spec.Overrides)
	if err != nil {
		return nil, err
	}
	if cmd := cmp.Or(spec.GateCommand, h.cfg.GateCommand); cmd != "" {
		thread.SetGateCommand(cmd)
	}
	batch := make([]event.Event, 0, 1+len(extra))
	batch = append(batch, created)
	batch = append(batch, extra...)
	if _, err = thread.appendEvents(openCtx, batch...); err != nil {
		return nil, errors.Join(cancellationCause(openCtx, err), thread.Close())
	}
	return thread, nil
}

func profileError(profile string) error {
	if profile != "" && !config.ValidEditStyle(profile) {
		return fmt.Errorf("agent: unknown profile %q", profile)
	}
	return nil
}

func (h *Host) sessionCreated(spec ThreadSpec, id string) (event.SessionCreated, error) {
	cfg := h.Config()
	created := event.SessionCreated{
		ID: id, Parent: spec.Parent, Advisor: spec.Advisor, CreatedAt: h.clock().UTC(),
		Cwd:                 cmp.Or(spec.Cwd, cfg.Cwd),
		Model:               cmp.Or(spec.Model, cfg.Model),
		Approval:            string(cmp.Or(spec.Approval, cfg.Approval, config.ApprovalAuto)),
		Sandbox:             string(cmp.Or(spec.Sandbox, cfg.Sandbox.Mode, config.SandboxWorkspaceWrite)),
		Effort:              string(spec.Effort),
		Runner:              cmp.Or(spec.Runner, cfg.Runner, "local"),
		ReadOnly:            spec.ReadOnly,
		UntrustedWorkspace:  spec.UntrustedWorkspace,
		DisableThreadSearch: spec.DisableThreadSearch,
		Profile:             spec.Profile,
	}
	if created.Model == "" {
		return created, errors.New("agent: no model is configured; pick one with /model")
	}
	if created.Cwd == "" {
		return created, errors.New("agent: thread needs a working directory")
	}
	if spec.Advisor != "" && spec.Tools == nil {
		return created, ErrNeedsOverrides
	}
	if spec.System != "" {
		return created, nil
	}
	if err := h.attachSessionInstructions(spec, cfg, &created); err != nil {
		return created, err
	}
	return created, nil
}

func (h *Host) attachSessionInstructions(spec ThreadSpec, cfg config.Config, created *event.SessionCreated) error {
	instCWD := created.Cwd
	if spec.UntrustedWorkspace {
		instCWD = ""
	}
	instructions := prompt.Instructions(cfg.Home, instCWD)
	if instructions == "" {
		return nil
	}
	masked, err := h.mask(instructions)
	if err != nil {
		return fmt.Errorf("agent: mask instructions: %w", err)
	}
	sha, err := h.journal.PutBlob([]byte(masked))
	if err != nil {
		return fmt.Errorf("agent: store instructions: %w", err)
	}
	created.InstructionsBlob = &event.BlobRef{Blob: sha, Bytes: int64(len(masked))}
	return nil
}

func (h *Host) Resume(ctx context.Context, id string) (*Thread, error) {
	return h.ResumeWith(ctx, id, Overrides{})
}

func (h *Host) ResumeWith(ctx context.Context, id string, overrides Overrides) (*Thread, error) {
	thread, err := h.activeThread(ctx, id)
	if err != nil || thread != nil {
		return thread, err
	}
	if !h.beginOpen() {
		return nil, hostClosedError()
	}
	defer h.endOpen()
	openCtx, stop := h.withClosing(ctx)
	defer stop()
	return h.openResumeWith(openCtx, id, overrides)
}

func (h *Host) openResumeWith(ctx context.Context, id string, overrides Overrides) (*Thread, error) {
	thread, err := h.activeThread(ctx, id)
	if err != nil || thread != nil {
		return thread, err
	}
	release, err := sessionRelease(h, id)
	if err != nil {
		return nil, err
	}
	loaded, err := h.load(id)
	if err != nil {
		return nil, errors.Join(err, release())
	}
	if loaded.created.Advisor != "" && overrides.Tools == nil {
		return nil, errors.Join(ErrNeedsOverrides, release())
	}
	return h.openRecovering(ctx, loaded, overrides, release)
}

func (h *Host) activeThread(ctx context.Context, id string) (*Thread, error) {
	for {
		thread, closed, found := h.lookupThread(id)
		if closed {
			return nil, hostClosedError()
		}
		if !found {
			return nil, nil
		}
		if !thread.isClosing() {
			return thread, nil
		}
		if err := h.waitThreadClosed(ctx, thread); err != nil {
			return nil, err
		}
	}
}

func (h *Host) lookupThread(id string) (thread *Thread, closed, found bool) {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	if h.closed {
		return nil, true, false
	}
	thread, found = h.threads[id]
	return thread, false, found
}

func (h *Host) waitThreadClosed(ctx context.Context, thread *Thread) error {
	select {
	case <-thread.closed:
		return nil
	case <-h.closing:
		return hostClosedError()
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (h *Host) isClosed() bool {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	return h.closed
}

func (h *Host) beginOpen() bool {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	if h.closed {
		return false
	}
	h.openOps.Add(1)
	return true
}

func (h *Host) endOpen() {
	h.openOps.Done()
}

func (h *Host) withClosing(ctx context.Context) (context.Context, func()) {
	openCtx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	var watcher sync.WaitGroup
	watcher.Go(func() {
		select {
		case <-h.closing:
			cancel(hostClosedError())
		case <-done:
		}
	})
	return openCtx, func() {
		close(done)
		watcher.Wait()
		cancel(nil)
	}
}

func (h *Host) beginDispose() bool {
	first := false
	h.closeOnce.Do(func() {
		first = true
		h.hostStateMu.Lock()
		h.closed = true
		close(h.closing)
		h.hostStateMu.Unlock()
	})
	if !first {
		return false
	}
	for _, thread := range h.snapshotThreads() {
		thread.beginClose()
	}
	h.openOps.Wait()
	return true
}

func (h *Host) snapshotThreads() []*Thread {
	h.hostStateMu.Lock()
	threads := make([]*Thread, 0, len(h.threads))
	for _, thread := range h.threads {
		threads = append(threads, thread)
	}
	h.hostStateMu.Unlock()
	slices.SortFunc(threads, func(a, b *Thread) int { return cmp.Compare(a.id, b.id) })
	return threads
}

func (h *Host) Close() error {
	if !h.beginDispose() {
		<-h.closedDone
		return h.closeErr
	}
	defer close(h.closedDone)
	threads := h.snapshotThreads()
	for _, thread := range threads {
		thread.beginClose()
	}
	var errs []error
	for _, thread := range threads {
		errs = append(errs, thread.Close())
	}
	h.slots.join()
	h.closeErr = errors.Join(errs...)
	return h.closeErr
}

func (h *Host) logOnce(key, message string, args ...any) {
	h.hostStateMu.Lock()
	seen := h.logged[key]
	h.logged[key] = true
	h.hostStateMu.Unlock()
	if !seen {
		h.log.Info(message, args...)
	}
}

func (h *Host) forget(id string) {
	h.hostStateMu.Lock()
	delete(h.threads, id)
	h.hostStateMu.Unlock()
}

func (h *Host) loadedThread(id string) (*Thread, bool) {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	thread, ok := h.threads[id]
	return thread, ok && id != "" && !h.closed && !thread.isClosing()
}

func (h *Host) loadedChildren(parent string) []*Thread {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	var children []*Thread
	for _, thread := range h.threads {
		if thread.created.Parent == parent && thread.created.Advisor == "" {
			children = append(children, thread)
		}
	}
	return children
}

func (h *Host) noteAppend(id string, head uint64, state event.State) {
	preview := h.resolvePreview(id, state)
	h.hostStateMu.Lock()
	info, ok := h.sessions[id]
	h.hostStateMu.Unlock()
	if !ok {
		info = ThreadInfo{ID: id}
	}
	info.Head, info.Updated = head, h.clock().UTC()
	info.Parent, info.ForkOf, info.Advisor = state.Parent, state.ForkOf, state.Advisor
	info.Cwd, info.Model = state.Cwd, state.Model
	info.Name, info.Archived, info.Created = state.Name, state.Archived, state.CreatedAt
	if info.Preview == "" {
		info.Preview = preview
	}
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	h.sessions[id] = info
}
