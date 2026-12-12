//go:build gui

package manage

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/vtstate"
)

const (
	ptyColumns    = 80
	ptyRows       = 24
	checkpointCut = 512
	farFuture     = "2099-01-01T00:00:00.000Z"
)

type ptyServer struct {
	mu         sync.Mutex
	done       chan struct{}
	workspaces *workspaceServer
	out        []byte
	resizes    []rpc.TerminalResize
	status     rpc.TerminalStatus
	retained   int
	hold       bool
	lease      string
	attachment int
	inputSeq   uint64
	resizeSeq  uint64
	writes     []string
	writeErr   error
	bodies     map[string][]byte
	listing    []rpc.TerminalListing
	problems   []string
	launch     rpc.TerminalLaunch
}

func newPTY() *ptyServer {
	return &ptyServer{
		done: make(chan struct{}), workspaces: newWorkspaceServer(), lease: "lease-1",
		status: rpc.TerminalStatus{State: "running", InputState: "ready"}, bodies: map[string][]byte{},
		launch: rpc.TerminalLaunch{Shell: "/bin/zsh", Sandbox: sandboxWorkspaceWrite},
	}
}

func (p *ptyServer) install(d *fakeDaemon) {
	d.onAt(remoteEndpoint, rpc.MethodWorkspaceOpen, p.workspaces.open)
	d.onAt(remoteEndpoint, rpc.MethodWorkspaceClose, p.workspaces.close)
	d.onAt(remoteEndpoint, rpc.MethodTerminalList, func(call) (any, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		return rpc.TerminalListResult{Terminals: p.listing}, nil
	})
	d.onAt(remoteEndpoint, rpc.MethodTerminalOpen, func(call) (any, error) { return p.opened(true), nil })
	d.onAt(remoteEndpoint, rpc.MethodTerminalAttach, p.attach)
	d.onAt(remoteEndpoint, rpc.MethodCheckpointOpen, func(call) (any, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		return rpc.TerminalCheckpointOpenResult{Checkpoint: p.checkpointLocked(), Status: p.status}, nil
	})
	d.onAt(remoteEndpoint, rpc.MethodCheckpointRead, p.checkpointRead)
	d.onAt(remoteEndpoint, rpc.MethodTerminalRead, p.read)
	d.onAt(remoteEndpoint, rpc.MethodTerminalWrite, p.write)
	d.onAt(remoteEndpoint, rpc.MethodTerminalResize, p.resize)
	d.onAt(remoteEndpoint, rpc.MethodTerminalClose, func(call) (any, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		zero := 0
		p.status = rpc.TerminalStatus{State: "exited", InputState: "closed", ExitCode: &zero}
		return rpc.TerminalCloseResult{Status: p.status}, nil
	})
	d.onAt(remoteEndpoint, rpc.MethodTerminalDetach, func(call) (any, error) { return rpc.TerminalDetachResult{Status: "detached"}, nil })
}

func (p *ptyServer) problem(format string, args ...any) {
	p.problems = append(p.problems, fmt.Sprintf(format, args...))
}

func (p *ptyServer) identity() rpc.TerminalIdentity {
	return rpc.TerminalIdentity{TerminalID: "term-1", DaemonInstanceID: "daemon-1", ThreadID: "t1", RunnerID: "local", BindingRevision: "b1", Root: "/work/remote"}
}

func (p *ptyServer) opened(writer bool) rpc.TerminalOpenedResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attachment++
	att := rpc.TerminalAttachment{
		AttachmentID: fmt.Sprintf("att-%d", p.attachment), WorkspaceID: "w-1",
		AcceptedInputSeq: rpc.FormatDecimal(p.inputSeq), AcceptedResizeSeq: rpc.FormatDecimal(p.resizeSeq), LeaseExpiresAt: farFuture,
	}
	if writer {
		att.WriterLease = p.lease
	}
	return rpc.TerminalOpenedResult{Identity: p.identity(), Attachment: att, Checkpoint: p.checkpointLocked(), Status: p.status, Launch: p.launch}
}

func (p *ptyServer) attach(c call) (any, error) {
	var req rpc.TerminalAttachParams
	if err := decodeParams(c, &req); err != nil {
		return nil, err
	}
	return p.opened(req.Access == "write"), nil
}

func (p *ptyServer) checkpointLocked() rpc.TerminalCheckpoint {
	term := vtstate.New(ptyColumns, ptyRows)
	at := 0
	for _, r := range p.resizes {
		offset, _ := strconv.Atoi(r.Offset)
		term.Feed(p.out[at:offset])
		at = offset
		term.Resize(r.Columns, r.Rows)
	}
	term.Feed(p.out[at:])
	body, err := term.Checkpoint()
	if err != nil {
		p.problem("checkpoint: %v", err)
	}
	id := fmt.Sprintf("cp-%d", len(p.bodies)+1)
	p.bodies[id] = body
	sum := sha256.Sum256(body)
	columns, rows := term.Size()
	return rpc.TerminalCheckpoint{
		CheckpointID: id, Version: vtstate.Version, EngineVersion: vtstate.EngineVersion(),
		NextOffset: strconv.Itoa(len(p.out)), ResizeOrdinal: strconv.Itoa(len(p.resizes)), Columns: columns, Rows: rows,
		Total: strconv.Itoa(len(body)), Digest: hex.EncodeToString(sum[:]), ExpiresAt: farFuture,
	}
}

func (p *ptyServer) checkpointRead(c call) (any, error) {
	var req rpc.TerminalCheckpointReadParams
	if err := decodeParams(c, &req); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	body, ok := p.bodies[req.CheckpointID]
	offset, err := strconv.Atoi(cmp.Or(req.Offset, "0"))
	if !ok || err != nil || offset > len(body) {
		return nil, rpc.NativeKind(rpc.ErrorExpired)
	}
	end := min(offset+checkpointCut, len(body))
	sum := sha256.Sum256(body)
	return rpc.TerminalCheckpointChunk{Offset: strconv.Itoa(offset), Next: strconv.Itoa(end), Total: strconv.Itoa(len(body)), Digest: hex.EncodeToString(sum[:]), DataBase64: base64.StdEncoding.EncodeToString(body[offset:end])}, nil
}

func (p *ptyServer) read(c call) (any, error) {
	var req rpc.TerminalReadParams
	if err := decodeParams(c, &req); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(time.Second)
	for {
		page, ready, err := p.page(req)
		if err != nil || ready || time.Now().After(deadline) {
			return page, err
		}
		select {
		case <-p.done:
			return page, nil
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func (p *ptyServer) page(req rpc.TerminalReadParams) (rpc.TerminalReadResult, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	offset, err := strconv.Atoi(req.Offset)
	after, err2 := strconv.Atoi(req.AfterResizeOrdinal)
	if err != nil || err2 != nil || offset > len(p.out) || after > len(p.resizes) {
		p.problem("read with an impossible cursor pair %+v", req)
		return rpc.TerminalReadResult{}, false, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	if offset < p.retained {
		return rpc.TerminalReadResult{}, false, rpc.NativeKind(rpc.ErrorReplayGap)
	}
	page := rpc.TerminalReadResult{Offset: req.Offset, Next: req.Offset, ResizeOrdinal: req.AfterResizeOrdinal, Status: p.status, LeaseExpiresAt: farFuture}
	if p.hold || offset == len(p.out) && after == len(p.resizes) {
		return page, false, nil
	}
	page.Next, page.ResizeOrdinal = strconv.Itoa(len(p.out)), strconv.Itoa(len(p.resizes))
	page.DataBase64, page.Resizes = base64.StdEncoding.EncodeToString(p.out[offset:]), slices.Clone(p.resizes[after:])
	return page, true, nil
}

func (p *ptyServer) write(c call) (any, error) {
	var req rpc.TerminalWriteParams
	if err := decodeParams(c, &req); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.writeErr != nil {
		return nil, p.writeErr
	}
	seq, err := rpc.ParseDecimal(req.InputSeq)
	if req.WriterLease != p.lease || err != nil || seq != p.inputSeq+1 {
		p.problem("write %+v does not follow lease %s sequence %d", req, p.lease, p.inputSeq)
		return nil, rpc.NativeKind(rpc.ErrorOperationConflict)
	}
	data, err := base64.StdEncoding.DecodeString(req.DataBase64)
	if err != nil {
		return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	p.inputSeq = seq
	p.writes = append(p.writes, string(data))
	return rpc.TerminalAcceptedResult{AcceptedSeq: req.InputSeq}, nil
}

func (p *ptyServer) resize(c call) (any, error) {
	var req rpc.TerminalResizeParams
	if err := decodeParams(c, &req); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	seq, err := rpc.ParseDecimal(req.ResizeSeq)
	if req.WriterLease != p.lease || err != nil || seq != p.resizeSeq+1 {
		p.problem("resize %+v does not follow lease %s sequence %d", req, p.lease, p.resizeSeq)
		return nil, rpc.NativeKind(rpc.ErrorOperationConflict)
	}
	p.resizeSeq = seq
	p.resizes = append(p.resizes, rpc.TerminalResize{Ordinal: strconv.Itoa(len(p.resizes) + 1), Offset: strconv.Itoa(len(p.out)), Columns: req.Columns, Rows: req.Rows})
	return rpc.TerminalAcceptedResult{AcceptedSeq: req.ResizeSeq}, nil
}

func (p *ptyServer) emit(s string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.out = append(p.out, s...)
}

func (p *ptyServer) finalize(tail string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.out = append(p.out, tail...)
	p.status.FinalOffset, p.status.FinalResizeOrdinal, p.status.OutputExpiresAt = strconv.Itoa(len(p.out)), strconv.Itoa(len(p.resizes)), farFuture
}

func (p *ptyServer) written() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.writes)
}

func (p *ptyServer) check(t *testing.T) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.problems) > 0 {
		t.Fatalf("the terminal server saw protocol violations: %q", p.problems)
	}
}

func terminalRig(t *testing.T) (*rig, *Terminal, *ptyServer) {
	r := newRig(t)
	r.daemon.thread(remoteThread, "Remote name", "", "/work/remote")
	r.connect(localEndpoint, remoteEndpoint)
	r.open(remoteThread)
	r.thread = remoteThread
	pty := newPTY()
	pty.install(r.daemon)
	p := r.panels.Terminal
	t.Cleanup(func() {
		close(pty.done)
		if s := p.session; s != nil {
			s.stopReading()
			<-s.readerDone
		}
	})
	p.Opened(shell.Route{Panel: "terminal", Thread: remoteThread})
	r.frame(p)
	r.openWorkspace(p, &p.work, "Browse running terminals", func() bool { return p.phase == grantOpen })
	return r, p, pty
}

func (r *rig) startTerminal(p *Terminal) *termSession {
	r.t.Helper()
	r.click(p, "Start terminal")
	r.settle(p, &p.work)
	if p.session == nil {
		r.t.Fatalf("the terminal did not start: %v", p.startErr)
	}
	r.frame(p)
	return p.session
}

func (r *rig) awaitWrites(pty *ptyServer, want ...string) {
	r.t.Helper()
	eventually(r.t, fmt.Sprintf("the terminal receives %q", want), func() bool { return slices.Equal(pty.written(), want) })
}

func checkTerminalGrant(t *testing.T, r *rig) {
	t.Helper()
	opens := r.daemon.sent(rpc.MethodWorkspaceOpen)
	if len(opens) != 1 || opens[0].link.Endpoint != remoteEndpoint || !slices.Equal(params[rpc.WorkspaceOpenParams](t, opens[0]).Rights, terminalRights) {
		t.Fatalf("workspace/open calls %+v; want one terminal grant on builder", opens)
	}
}

func checkTerminalStart(t *testing.T, r *rig) {
	t.Helper()
	starts := r.daemon.sent(rpc.MethodTerminalOpen)
	if len(starts) != 1 || starts[0].link.Endpoint != remoteEndpoint {
		t.Fatalf("terminal/open calls %+v; want one on builder", starts)
	}
	got := params[rpc.TerminalOpenParams](t, starts[0])
	if got.WorkspaceID != "w-1" || got.OperationID == "" || got.Columns < 20 || got.Columns > 240 || got.Rows < 5 || got.Rows > 120 {
		t.Fatalf("terminal/open params %+v; want the granted workspace, an operation id, and a grid inside the protocol bounds", got)
	}
}

func wantCheckpointReads(t *testing.T, r *rig, pty *ptyServer) {
	t.Helper()
	reads := r.daemon.sent(rpc.MethodCheckpointRead)
	pty.mu.Lock()
	chunks := (len(pty.bodies["cp-1"]) + checkpointCut - 1) / checkpointCut
	pty.mu.Unlock()
	if len(reads) != chunks || chunks < 2 {
		t.Fatalf("checkpoint read %d times for %d chunks; the body must be downloaded whole before import", len(reads), chunks)
	}
	for i, c := range reads {
		checkCheckpointRead(t, i, c)
	}
}

func checkCheckpointRead(t *testing.T, i int, c call) {
	t.Helper()
	req := params[rpc.TerminalCheckpointReadParams](t, c)
	if req.CheckpointID != "cp-1" || req.AttachmentID != "att-1" || req.Offset != strconv.Itoa(i*checkpointCut) {
		t.Fatalf("checkpoint read %d sent %+v", i+1, req)
	}
}

func checkReplicaCursor(t *testing.T, s *termSession, want uint64) {
	t.Helper()
	s.mu.Lock()
	next, _ := s.replica.Cursors()
	s.mu.Unlock()
	if next != want {
		t.Fatalf("the replica starts at offset %d, want the checkpoint cursor", next)
	}
}

func checkReattach(t *testing.T, r *rig) {
	t.Helper()
	attaches := r.daemon.sent(rpc.MethodTerminalAttach)
	if len(attaches) != 1 || attaches[0].link.Generation != 2 {
		t.Fatalf("attach calls %+v; want one on the new connection", attaches)
	}
	got := params[rpc.TerminalAttachParams](t, attaches[0])
	if got.TerminalID != "term-1" || got.Access != "write" || got.ResumeLease != "lease-1" || got.WorkspaceID != "w-2" {
		t.Fatalf("attach %+v; want term-1 with resume lease lease-1 through a fresh workspace handle", got)
	}
}

func checkResequenced(t *testing.T, r *rig) {
	t.Helper()
	writes := r.daemon.sent(rpc.MethodTerminalWrite)
	if last := params[rpc.TerminalWriteParams](t, writes[len(writes)-1]); last.InputSeq != "2" {
		t.Fatalf("the first write after reattachment used sequence %s, want 2", last.InputSeq)
	}
}

func TestTerminalOpensOnTheThreadsEndpointAndRestoresTheChunkedCheckpoint(t *testing.T) {
	r, p, pty := terminalRig(t)
	pty.emit("motd\r\n$ ")
	r.mustShow("Shell: " + terminalTarget)
	r.mustShow("Endpoint: builder")
	checkTerminalGrant(t, r)
	s := r.startTerminal(p)
	checkTerminalStart(t, r)
	wantCheckpointReads(t, r, pty)
	checkReplicaCursor(t, s, uint64(len("motd\r\n$ ")))
	r.mustShow("Running · keys go to the terminal while it has focus")
	pty.check(t)
}

func (r *rig) openThreadWithSandbox(requested, reported string) {
	r.t.Helper()
	r.daemon.thread(remoteThread, "Remote name", "", "/work/remote")
	start := rpc.ThreadStartResponse{Thread: rpc.Thread{ID: remoteThread.Thread}, ApprovalPolicy: "ask"}
	if reported != "" {
		start.EffectiveSandbox = &rpc.EffectiveSandbox{Mode: reported}
	}
	r.daemon.on("thread/start", func(call) (any, error) { return start, nil })
	r.owner.Submit(state.SetThreadSandbox{Thread: state.ThreadKey{Endpoint: remoteEndpoint}, Mode: requested})
	r.owner.Submit(state.Call{ID: "start", Endpoint: remoteEndpoint, Method: "thread/start", Params: rpc.ThreadStartParams{}, Operation: true})
	r.open(remoteThread)
	r.await(func(v *state.View) bool {
		tv, ok := v.Thread(remoteThread)
		return ok && tv.Sandbox == requested && tv.EffectiveSandbox == reported
	})
}

func TestTerminalPrelaunchShowsOnlyTheEffectiveSandbox(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested string
		reported  string
		want      string
	}{
		{"unreported", "read-only", "", "unknown"},
		{"reported off", "read-only", sandboxOff, "off"},
		{"reported confinement", sandboxOff, sandboxWorkspaceWrite, "workspace-write"},
		{"missing thread", "", "", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.connect(remoteEndpoint)
			r.thread = remoteThread
			if tc.requested != "" {
				r.openThreadWithSandbox(tc.requested, tc.reported)
			}
			p := r.panels.Terminal
			p.Opened(shell.Route{Panel: "terminal", Thread: remoteThread})
			r.frame(p)
			if _, ok := r.find("Sandbox: " + tc.want); !ok {
				t.Fatalf("want prelaunch sandbox %q among %s", tc.want, r.labels())
			}
			if tc.requested != "" {
				r.mustHide("Sandbox: " + tc.requested)
			}
		})
	}
}

func TestTerminalCardShowsTheAppliedShellAndSandbox(t *testing.T) {
	for _, tc := range []struct {
		launch rpc.TerminalLaunch
		want   string
	}{
		{rpc.TerminalLaunch{Shell: "/bin/zsh", Sandbox: sandboxWorkspaceWrite}, "Sandbox: workspace-write."},
		{rpc.TerminalLaunch{Shell: "/usr/bin/fish", Sandbox: sandboxOff}, "Sandbox: off."},
	} {
		t.Run(tc.launch.Sandbox, func(t *testing.T) {
			r, p, pty := terminalRig(t)
			pty.mu.Lock()
			pty.launch = tc.launch
			pty.mu.Unlock()
			r.startTerminal(p)
			r.mustShow("Shell: " + tc.launch.Shell)
			r.mustShow(tc.want)
			pty.check(t)
		})
	}
}

func TestTerminalRefusesAnOpenWithoutTheAppliedSandbox(t *testing.T) {
	r, p, pty := terminalRig(t)
	pty.mu.Lock()
	pty.launch = rpc.TerminalLaunch{Shell: "/bin/zsh"}
	pty.mu.Unlock()
	r.click(p, "Start terminal")
	r.settle(p, &p.work)
	if p.session != nil || p.startErr == nil {
		t.Fatalf("a terminal without a reported sandbox started (session %v, error %v)", p.session, p.startErr)
	}
	r.frame(p)
	r.mustShow("did not report the applied shell and sandbox")
}

func TestTerminalWritesFocusedKeysInSequenceWithItsLeaseAndKeepsTab(t *testing.T) {
	r, p, pty := terminalRig(t)
	r.startTerminal(p)
	r.focus(p, &p.viewport)
	r.router.Queue(key.EditEvent{Text: "ls"})
	r.frame(p)
	r.key(p, key.NameReturn, 0)
	r.router.Queue(input.SystemEvent{Event: key.Event{Name: key.NameTab, State: key.Press}}, input.SystemEvent{Event: key.Event{Name: key.NameTab, State: key.Release}})
	r.frame(p)
	r.awaitWrites(pty, "ls", "\r", "\t")
	writes := r.daemon.sent(rpc.MethodTerminalWrite)
	for i, c := range writes {
		got := params[rpc.TerminalWriteParams](t, c)
		if c.link.Endpoint != remoteEndpoint || got.TerminalID != "term-1" || got.WriterLease != "lease-1" || got.InputSeq != strconv.Itoa(i+1) {
			t.Fatalf("write %d sent %+v to %s; want term-1 on builder with lease-1 and sequence %d", i+1, got, c.link.Endpoint, i+1)
		}
	}
	if !r.focused(&p.viewport) {
		t.Fatal("Tab inside the terminal moved focus away instead of reaching the program")
	}
	pty.check(t)
}

func TestTerminalCtrlTabLeavesTheViewportWithoutTypingIntoTheProgram(t *testing.T) {
	r, p, pty := terminalRig(t)
	r.startTerminal(p)
	r.focus(p, &p.viewport)
	r.key(p, key.NameTab, key.ModCtrl)
	r.frame(p)
	if r.focused(&p.viewport) || !r.focused(&p.pasteBtn) {
		t.Fatal("Ctrl+Tab must move focus from the terminal to the next panel control")
	}
	r.focus(p, &p.viewport)
	r.key(p, key.NameTab, key.ModCtrl|key.ModShift)
	r.frame(p)
	if r.focused(&p.viewport) || r.focused(&p.pasteBtn) {
		t.Fatal("Ctrl+Shift+Tab must move focus from the terminal to the previous panel control")
	}
	r.key(p, key.NameTab, 0)
	r.frame(p)
	time.Sleep(20 * time.Millisecond)
	if got := pty.written(); len(got) != 0 {
		t.Fatalf("leaving the terminal wrote %q to the program", got)
	}
}

func TestTerminalAppliesAResizeOnlyAtItsOrderedReadPosition(t *testing.T) {
	r, p, pty := terminalRig(t)
	pty.mu.Lock()
	pty.hold = true
	pty.mu.Unlock()
	s := r.startTerminal(p)
	resizes := waitSent(t, r.daemon, rpc.MethodTerminalResize, 1)
	got := params[rpc.TerminalResizeParams](t, resizes[0])
	if got.WriterLease != "lease-1" || got.ResizeSeq != "1" || got.Columns == ptyColumns || got.Rows != terminalRows {
		t.Fatalf("resize %+v; want lease-1, sequence 1, and the viewport grid", got)
	}
	eventually(t, "the resize is acknowledged", func() bool {
		pty.mu.Lock()
		defer pty.mu.Unlock()
		return len(pty.resizes) == 1
	})
	time.Sleep(20 * time.Millisecond)
	if columns, _ := s.replica.Size(); columns != ptyColumns {
		t.Fatalf("the acknowledgment alone resized the replica to %d columns", columns)
	}
	pty.mu.Lock()
	pty.hold = false
	pty.mu.Unlock()
	eventually(t, "the read delivers the resize record", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		columns, _ := s.replica.Size()
		_, ordinal := s.replica.Cursors()
		return columns == got.Columns && ordinal == 1
	})
	pty.check(t)
}

func TestTerminalReplayGapRefreshesTheSameAttachmentFromACheckpoint(t *testing.T) {
	r, p, pty := terminalRig(t)
	s := r.startTerminal(p)
	pty.mu.Lock()
	pty.hold = true
	pty.mu.Unlock()
	pty.emit("evicted output\r\n")
	pty.mu.Lock()
	pty.retained, pty.hold = len(pty.out), false
	pty.mu.Unlock()
	eventually(t, "the reader recovers from the gap", func() bool { return s.snapshot().gaps == 1 })
	opens := r.daemon.sent(rpc.MethodCheckpointOpen)
	if len(opens) != 1 || params[rpc.TerminalAttachmentParams](t, opens[0]) != (rpc.TerminalAttachmentParams{TerminalID: "term-1", AttachmentID: "att-1"}) {
		t.Fatalf("checkpoint/open calls %+v; want one refresh of att-1", opens)
	}
	if n := len(r.daemon.sent(rpc.MethodTerminalAttach)) + len(r.daemon.sent(rpc.MethodTerminalOpen)); n != 1 {
		t.Fatalf("recovery allocated another attachment (%d open or attach calls)", n)
	}
	s.mu.Lock()
	next, _ := s.replica.Cursors()
	s.mu.Unlock()
	if next != uint64(len("evicted output\r\n")) {
		t.Fatalf("after recovery the replica continues at %d, want the refreshed checkpoint offset", next)
	}
	r.frame(p)
	r.mustShow("Output gap: older output was no longer retained 1 time(s)")
	pty.check(t)
}

func TestTerminalStopKeepsReadingUntilBothFinalCursorsArrive(t *testing.T) {
	r, p, pty := terminalRig(t)
	s := r.startTerminal(p)
	r.click(p, "Stop terminal")
	r.settle(p, &p.work)
	closes := r.daemon.sent(rpc.MethodTerminalClose)
	if len(closes) != 1 || closes[0].link.Endpoint != remoteEndpoint || params[rpc.TerminalCloseParams](t, closes[0]).TerminalID != "term-1" || params[rpc.TerminalCloseParams](t, closes[0]).OperationID == "" {
		t.Fatalf("terminal/close calls %+v; want one for term-1 on builder with an operation id", closes)
	}
	before := len(r.daemon.sent(rpc.MethodTerminalRead))
	waitSent(t, r.daemon, rpc.MethodTerminalRead, before+1)
	if snap := s.snapshot(); !snap.reading || snap.end != endNone {
		t.Fatalf("an exited status without final cursors stopped reading (end %d)", snap.end)
	}
	pty.finalize("bye\r\n")
	eventually(t, "the final output is collected", func() bool { return s.snapshot().end == endCollected })
	r.frame(p)
	r.mustShow("Finished: exited with code 0. All output is collected.")
	if n := len(r.daemon.sent(rpc.MethodTerminalDetach)); n != 0 {
		t.Fatalf("Stop detached %d times; the reader stays until the user releases it", n)
	}
	pty.check(t)
}

func TestTerminalDetachReleasesTheAttachmentBeforeTheWorkspace(t *testing.T) {
	r, p, pty := terminalRig(t)
	r.startTerminal(p)
	gate := r.daemon.gate(rpc.MethodTerminalDetach)
	r.click(p, "Detach and close")
	waitSent(t, r.daemon, rpc.MethodTerminalDetach, 1)
	time.Sleep(50 * time.Millisecond)
	if n := len(r.daemon.sent(rpc.MethodWorkspaceClose)); n != 0 {
		t.Fatalf("the workspace closed %d times while the detach was still in flight", n)
	}
	close(gate)
	r.settle(p, &p.work)
	r.frame(p)
	if r.closed != 1 {
		t.Fatalf("Detach and close closed the panel %d times", r.closed)
	}
	waitSent(t, r.daemon, rpc.MethodWorkspaceClose, 1)
	r.daemon.mu.Lock()
	order := slices.Clone(r.daemon.calls)
	r.daemon.mu.Unlock()
	detach := slices.IndexFunc(order, func(c call) bool { return c.method == rpc.MethodTerminalDetach })
	release := slices.IndexFunc(order, func(c call) bool { return c.method == rpc.MethodWorkspaceClose })
	if detach < 0 || release < detach {
		t.Fatalf("detach at %d and workspace close at %d; the attachment must go first", detach, release)
	}
	if got := params[rpc.TerminalAttachmentParams](t, order[detach]); got != (rpc.TerminalAttachmentParams{TerminalID: "term-1", AttachmentID: "att-1"}) {
		t.Fatalf("detach %+v; want att-1 of term-1", got)
	}
	if n := len(r.daemon.sent(rpc.MethodTerminalClose)); n != 0 {
		t.Fatalf("detaching closed the process %d times", n)
	}
	pty.check(t)
}

func TestTerminalCloseDetachesTheAttachment(t *testing.T) {
	r, p, pty := terminalRig(t)
	r.startTerminal(p)
	r.click(p, "Close")
	eventually(t, "the attachment detaches", func() bool {
		r.frame(p)
		return len(r.daemon.sent(rpc.MethodTerminalDetach)) == 1
	})
	eventually(t, "the panel closes after detach", func() bool {
		r.settle(p, &p.work)
		return r.closed == 1
	})
	if p.session != nil {
		t.Fatal("Close kept the terminal session")
	}
	r.settle(p, &p.work)
	reads := len(r.daemon.sent(rpc.MethodTerminalRead))
	time.Sleep(20 * time.Millisecond)
	r.frame(p)
	if n := len(r.daemon.sent(rpc.MethodTerminalRead)); n != reads {
		t.Fatalf("lease reads continued after detach: %d then %d", reads, n)
	}
	if n := len(r.daemon.sent(rpc.MethodTerminalClose)); n != 0 {
		t.Fatalf("closing the panel stopped the process %d times", n)
	}
	pty.check(t)
}

func TestTerminalHideKeepsItsAttachmentAndLeaseReads(t *testing.T) {
	r, p, pty := terminalRig(t)
	s := r.startTerminal(p)
	r.click(p, "Hide")
	if r.closed != 1 {
		t.Fatal("Hide did not hide the panel")
	}
	before := len(r.daemon.sent(rpc.MethodTerminalRead))
	waitSent(t, r.daemon, rpc.MethodTerminalRead, before+1)
	for _, c := range r.daemon.sent(rpc.MethodTerminalRead) {
		if got := params[rpc.TerminalReadParams](t, c); got.AttachmentID != "att-1" || got.WaitMs < 1 || got.WaitMs > 1000 {
			t.Fatalf("lease read %+v; want att-1 with a wait inside 1..1000 ms", got)
		}
	}
	if snap := s.snapshot(); !snap.reading || len(r.daemon.sent(rpc.MethodTerminalDetach)) != 0 {
		t.Fatal("hiding the panel released the terminal")
	}
	pty.check(t)
}

func TestTerminalUncertainWriteStopsFurtherInput(t *testing.T) {
	r, p, pty := terminalRig(t)
	s := r.startTerminal(p)
	pty.mu.Lock()
	pty.writeErr = errTransportLost
	pty.mu.Unlock()
	r.focus(p, &p.viewport)
	r.router.Queue(key.EditEvent{Text: "rm"})
	r.frame(p)
	eventually(t, "the write becomes uncertain", func() bool { return s.snapshot().uncertain })
	r.router.Queue(key.EditEvent{Text: "x"})
	r.frame(p)
	r.frame(p)
	time.Sleep(20 * time.Millisecond)
	if n := len(r.daemon.sent(rpc.MethodTerminalWrite)); n != 1 {
		t.Fatalf("after an uncertain write the terminal sent %d writes; it must not send more input", n)
	}
	r.mustShow(errInputUncertain.Error())
	if !r.button("Paste").Desc.Disabled {
		t.Fatal("Paste must be disabled while input is uncertain")
	}
	r.button("Stop terminal")
	r.button("New terminal")
}

func TestTerminalReattachesWithItsResumeLeaseAfterReconnect(t *testing.T) {
	r, p, pty := terminalRig(t)
	s := r.startTerminal(p)
	r.focus(p, &p.viewport)
	r.router.Queue(key.EditEvent{Text: "a"})
	r.frame(p)
	r.awaitWrites(pty, "a")
	r.daemon.onAt(remoteEndpoint, rpc.MethodTerminalRead, func(c call) (any, error) {
		if c.link.Generation == 1 {
			return nil, errTransportLost
		}
		return pty.read(c)
	})
	if err := r.daemon.Disconnect(remoteEndpoint); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the reader reports the lost transport", func() bool { return s.snapshot().end == endLost })
	r.connect(remoteEndpoint)
	eventually(t, "the terminal reattaches", func() bool {
		r.frame(p)
		return p.session != nil && p.session != s
	})
	checkReattach(t, r)
	r.frame(p)
	r.focus(p, &p.viewport)
	r.router.Queue(key.EditEvent{Text: "b"})
	r.frame(p)
	r.awaitWrites(pty, "a", "b")
	checkResequenced(t, r)
	pty.check(t)
}

func TestTerminalReaderAttachmentNeverTypes(t *testing.T) {
	r, p, pty := terminalRig(t)
	pty.mu.Lock()
	pty.listing = []rpc.TerminalListing{{Identity: pty.identity(), Status: pty.status, WriterPresent: true, LeaseExpiresAt: farFuture}}
	pty.mu.Unlock()
	r.click(p, "Refresh running terminals")
	r.settle(p, &p.work)
	r.click(p, "Attach to terminal term-1")
	r.settle(p, &p.work)
	attaches := r.daemon.sent(rpc.MethodTerminalAttach)
	if len(attaches) != 1 || params[rpc.TerminalAttachParams](t, attaches[0]).Access != "read" {
		t.Fatalf("attach calls %+v; another writer must make this a read attachment", attaches)
	}
	r.frame(p)
	r.mustShow("Running · read only")
	r.focus(p, &p.viewport)
	r.router.Queue(key.EditEvent{Text: "x"})
	r.frame(p)
	time.Sleep(20 * time.Millisecond)
	if n := len(r.daemon.sent(rpc.MethodTerminalWrite)); n != 0 {
		t.Fatalf("a read attachment sent %d writes", n)
	}
	if n := len(r.daemon.sent(rpc.MethodTerminalResize)); n != 0 {
		t.Fatalf("a read attachment sent %d resizes", n)
	}
}

type clipboardText string

func (c clipboardText) ReadClipboard(context.Context, platform.PasteKind) (platform.ClipboardContent, error) {
	return platform.ClipboardContent{Text: string(c)}, nil
}

func TestTerminalPasteReadsTheNativeClipboardAndWritesItOnce(t *testing.T) {
	r, p, pty := terminalRig(t)
	r.clipboard = clipboardText("echo hi")
	r.startTerminal(p)
	r.click(p, "Paste")
	r.settle(p, &p.work)
	r.awaitWrites(pty, "echo hi")
	time.Sleep(20 * time.Millisecond)
	if got := pty.written(); len(got) != 1 {
		t.Fatalf("one paste wrote %q", got)
	}
	pty.check(t)
}

func TestTerminalEscapeReachesTheProgramAndKeepsThePanelOpen(t *testing.T) {
	r, p, pty := terminalRig(t)
	r.startTerminal(p)
	r.focus(p, &p.viewport)
	r.key(p, key.NameEscape, 0)
	r.frame(p)
	r.awaitWrites(pty, "\x1b")
	time.Sleep(20 * time.Millisecond)
	r.frame(p)
	if n := len(r.daemon.sent(rpc.MethodTerminalDetach)); n != 0 {
		t.Fatalf("Escape inside the terminal detached it %d times", n)
	}
	if r.closed != 0 || p.session == nil {
		t.Fatalf("Escape inside the terminal dismissed the panel: closed=%d session=%v", r.closed, p.session != nil)
	}
	if !r.focused(&p.viewport) {
		t.Fatal("Escape inside the terminal moved focus away from the viewport")
	}
	if got := pty.written(); !slices.Equal(got, []string{"\x1b"}) {
		t.Fatalf("the program received %q, want one ESC", got)
	}
	pty.check(t)
}

func relativeLuminance(c color.NRGBA) float64 {
	channel := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(c.R) + 0.7152*channel(c.G) + 0.0722*channel(c.B)
}

func TestTerminalANSIForegroundsReachTextContrastOnTheCanvas(t *testing.T) {
	for _, name := range []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay} {
		p := name.Palette()
		tp := terminalPalette(p)
		if tp.Background != p.Canvas || tp.ANSI[0] != p.Canvas {
			t.Fatalf("theme %v: the terminal ground and ANSI black must be the canvas", name)
		}
		ground := relativeLuminance(p.Canvas)
		for i, c := range append(tp.ANSI[1:], tp.Foreground) {
			hi, lo := max(relativeLuminance(c), ground), min(relativeLuminance(c), ground)
			if ratio := (hi + 0.05) / (lo + 0.05); c.A != 0xff || ratio < 4.5 {
				t.Errorf("theme %v: ANSI color %d %v has contrast %.2f on the canvas, want at least 4.5", name, i+1, c, ratio)
			}
		}
	}
}

func assertDockedTerminalFocusedEscapeForwardsToPTY(t *testing.T, r *rig, p *Terminal, pty *ptyServer) {
	t.Helper()
	r.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	renderDocked(r, p)
	if r.closed != 0 {
		t.Fatalf("focused docked Terminal Escape closed drawer (%d times), want 0", r.closed)
	}
	eventually(t, "focused docked Terminal forwards Escape to PTY", func() bool {
		pty.mu.Lock()
		defer pty.mu.Unlock()
		return slices.Contains(pty.writes, "\x1b")
	})
}

func assertDockedTerminalCollapseKeepsSession(t *testing.T, r *rig, p *Terminal, s *termSession) {
	t.Helper()
	r.focus(p, &p.detachBtn)
	renderDocked(r, p)
	r.router.Queue(key.Event{Name: key.NameEscape, State: key.Press})
	renderDocked(r, p)
	if r.closed != 1 {
		t.Fatalf("docked Terminal Escape closed %d times, want 1", r.closed)
	}
	if !p.ActiveSession() || p.session != s || len(r.daemon.sent(rpc.MethodTerminalDetach)) != 0 {
		t.Fatalf("docked Terminal collapse detached session: active=%v detaches=%d", p.ActiveSession(), len(r.daemon.sent(rpc.MethodTerminalDetach)))
	}
}

func assertTerminalResumesThenDetaches(t *testing.T, r *rig, p *Terminal, pty *ptyServer, s *termSession) {
	t.Helper()
	pty.emit("still-running\r\n")
	p.Opened(shell.Route{Panel: "terminal", Thread: remoteThread})
	eventually(t, "background output arrives while hidden and shows on resume", func() bool {
		renderDocked(r, p)
		s.mu.Lock()
		next, _ := s.replica.Cursors()
		s.mu.Unlock()
		return p.session == s && next >= uint64(len("still-running\r\n"))
	})
	r.click(p, "Detach and close")
	r.settle(p, &p.work)
	if p.ActiveSession() || len(r.daemon.sent(rpc.MethodTerminalDetach)) != 1 {
		t.Fatalf("explicit Detach and close left active=%v detaches=%d", p.ActiveSession(), len(r.daemon.sent(rpc.MethodTerminalDetach)))
	}
}

func TestTerminalDockedCollapseKeepsLiveSessionAndExplicitDetachStopsIt(t *testing.T) {
	r, p, pty := terminalRig(t)
	points := 0
	prevHook := pointShown
	pointShown = func(layout.Context, action) { points++ }
	defer func() { pointShown = prevHook }()

	if p.ActiveSession() {
		t.Fatal("ActiveSession reported true before launch")
	}
	renderDocked(r, p)
	if points != 0 {
		t.Fatalf("docked pre-launch Terminal painted %d pointed buttons, want 0 (V03)", points)
	}

	s := r.startTerminal(p)
	if !p.ActiveSession() {
		t.Fatal("ActiveSession reported false after launch")
	}
	r.focus(p, &p.viewport)
	if !p.TextInputFocused(renderDocked(r, p)) {
		t.Fatal("Terminal.TextInputFocused returned false while viewport held focus")
	}
	assertDockedTerminalFocusedEscapeForwardsToPTY(t, r, p, pty)
	assertDockedTerminalCollapseKeepsSession(t, r, p, s)
	assertTerminalResumesThenDetaches(t, r, p, pty, s)
	pty.check(t)
}

func TestTerminalStartsInOneClickWithoutPreOpeningWorkspace(t *testing.T) {
	r := newRig(t)
	r.daemon.thread(remoteThread, "Remote name", "", "/work/remote")
	r.connect(localEndpoint, remoteEndpoint)
	r.open(remoteThread)
	r.thread = remoteThread
	pty := newPTY()
	pty.install(r.daemon)
	p := r.panels.Terminal
	t.Cleanup(func() {
		close(pty.done)
		if s := p.session; s != nil {
			s.stopReading()
			<-s.readerDone
		}
	})
	p.Opened(shell.Route{Panel: "terminal", Thread: remoteThread})
	r.frame(p)
	if p.phase != grantClosed {
		t.Fatalf("initial phase = %v, want grantClosed", p.phase)
	}
	r.openWorkspace(p, &p.work, "Start terminal", func() bool { return p.session != nil })
	checkTerminalGrant(t, r)
	checkTerminalStart(t, r)
	pty.check(t)
}

func assertTerminalScroll(t *testing.T, p *Terminal, wantTop int64, wantFollow bool, label string) {
	t.Helper()
	if p.top != wantTop || p.follow != wantFollow {
		t.Fatalf("%s: top=%d follow=%v, want %d and %v", label, p.top, p.follow, wantTop, wantFollow)
	}
}

func TestTerminalScrollAccumulatesFractionalDeltasProportionally(t *testing.T) {
	p := &Terminal{top: 50, follow: true, cell: image.Pt(8, 16)}
	for range 3 {
		p.scroll(-4)
		assertTerminalScroll(t, p, 50, true, "sub-row delta")
	}
	p.scroll(-4)
	assertTerminalScroll(t, p, 49, false, "accumulated 1 row delta")
	p.scroll(-80)
	assertTerminalScroll(t, p, 44, false, "5-row wheel delta")
	p.scroll(-24)
	assertTerminalScroll(t, p, 43, false, "1.5-row delta")
	p.scroll(-8)
	assertTerminalScroll(t, p, 42, false, "remaining 0.5-row delta")
	p.scroll(-8)
	p.scroll(16)
	assertTerminalScroll(t, p, 43, true, "direction reversal after negative carry")
}
