package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"log/slog"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func inspectedWorkspaceWindow(t *testing.T, r *rig) (*server, *workspaceWindow) {
	t.Helper()
	serverEnd, clientEnd := net.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	s := &server{
		host: r.host, log: slog.New(slog.DiscardHandler), watches: map[string]*watch{}, pending: map[string]context.CancelFunc{}, threads: map[string]string{},
		refused: map[string]struct{}{}, logins: map[string]context.CancelFunc{}, fsWatches: map[string]*fsWatcher{},
		ctx: ctx, connection: newHandle(),
	}
	s.conn = rpc.NewServerConn(ctx, serverEnd, s.handle)
	s.conn.Start()
	w := &workspaceWindow{t: t, decisions: make(chan string, 64), asked: make(chan jsontext.Value, 64), changes: make(chan workspaceChanged, 256)}
	w.conn = rpc.Dial(t.Context(), clientEnd, w)
	t.Cleanup(func() {
		_ = w.conn.Close()
		cancel()
		s.shutdown()
		_ = s.conn.Close()
	})
	return s, w
}

func leaveWorkspaceIdle(t *testing.T, s *server, workspaceID string, idle time.Duration) {
	t.Helper()
	s.workspace.mu.Lock()
	defer s.workspace.mu.Unlock()
	h := s.workspace.handles[workspaceID]
	if h == nil {
		t.Fatalf("workspace %s is not in the table", workspaceID)
	}
	h.used = time.Now().Add(-idle)
}

func workspaceHeld(s *server, workspaceID string) (bool, int) {
	s.workspace.mu.Lock()
	defer s.workspace.mu.Unlock()
	return s.workspace.handles[workspaceID] != nil, len(s.workspace.watches)
}

func statRoot(w *workspaceWindow, workspaceID string) error {
	return w.call("dalgona/workspace/stat", map[string]any{"workspaceId": workspaceID, "path": ""}, nil)
}

func TestWorkspaceHandleExpiresAfterFifteenIdleMinutes(t *testing.T) {
	r := newRig(t, "")
	s, w := inspectedWorkspaceWindow(t, r)
	opened := w.open(startWorkspaceThread(t, r, r.cwd), "read")
	granted, err := time.Parse(time.RFC3339Nano, opened.ExpiresAt)
	if lease := time.Until(granted); err != nil || lease > 15*time.Minute || lease < 14*time.Minute {
		t.Fatalf("open reports expiry %q (%v), want fifteen minutes from now", opened.ExpiresAt, err)
	}
	leaveWorkspaceIdle(t, s, opened.WorkspaceID, 14*time.Minute)
	if err := statRoot(w, opened.WorkspaceID); err != nil {
		t.Fatalf("stat after 14 idle minutes: %v", err)
	}
	leaveWorkspaceIdle(t, s, opened.WorkspaceID, 14*time.Minute)
	if err := statRoot(w, opened.WorkspaceID); err != nil {
		t.Fatalf("stat 14 minutes after a successful operation: %v", err)
	}
	leaveWorkspaceIdle(t, s, opened.WorkspaceID, 15*time.Minute)
	refusedWith(t, statRoot(w, opened.WorkspaceID), rpc.ErrorExpired)
	closeWorkspace(t, w, opened.WorkspaceID, "notFound")
}

func TestWorkspaceWatchStopsWhenItsHandleExpires(t *testing.T) {
	r := newRig(t, "")
	s, w := inspectedWorkspaceWindow(t, r)
	opened := w.open(startWorkspaceThread(t, r, r.cwd), "read")
	var watching workspaceWatching
	w.must("dalgona/workspace/watch", map[string]any{"workspaceId": opened.WorkspaceID, "path": "", "recursive": false}, &watching)
	writeTree(t, r.cwd, map[string]string{"first.txt": "1"})
	awaitWorkspaceChange(t, w, watching.WatchID, "first.txt")

	leaveWorkspaceIdle(t, s, opened.WorkspaceID, 15*time.Minute)
	writeTree(t, r.cwd, map[string]string{"second.txt": "2"})
	select {
	case note := <-w.changes:
		t.Fatalf("change %+v arrived for a handle idle past fifteen minutes", note)
	case <-time.After(time.Second):
	}
	if held, watches := workspaceHeld(s, opened.WorkspaceID); held || watches != 0 {
		t.Fatalf("an expired handle stays held (%v) with %d watches, want it released without a client call", held, watches)
	}
	refusedWith(t, statRoot(w, opened.WorkspaceID), rpc.ErrorExpired)
}

func TestWorkspaceHandleRevokedWhenRunnerBindingChanges(t *testing.T) {
	r := newRig(t, "")
	threadID := startWorkspaceThread(t, r, r.cwd)
	w := openWorkspaceWindow(t, r)
	opened := w.open(threadID, "read", "write")
	if err := statRoot(w, opened.WorkspaceID); err != nil {
		t.Fatalf("stat before the binding changes: %v", err)
	}
	bound := event.RunnerBound{Runner: "box", Service: "fake", BoxID: "box-1", Baseline: "base-1"}
	if err := r.host.RecordRunnerBound(t.Context(), threadID, bound); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, statRoot(w, opened.WorkspaceID), rpc.ErrorExpired)
	refusedWith(t, w.call("dalgona/workspace/mkdir", map[string]any{"workspaceId": opened.WorkspaceID, "path": "d", "recursive": false, "operationId": rpc.NewOperationID()}, nil), rpc.ErrorExpired)
	requireWorkspaceAbsent(t, r.cwd, "d")
	closeWorkspace(t, w, opened.WorkspaceID, "notFound")

	rebound := w.open(threadID, "read")
	if rebound.BindingRevision == opened.BindingRevision || len(rebound.BindingRevision) != 64 {
		t.Fatalf("binding revision %q after runner.bound, want a new SHA-256 digest that differs from %q", rebound.BindingRevision, opened.BindingRevision)
	}
	if err := statRoot(w, rebound.WorkspaceID); err != nil {
		t.Fatalf("stat on the handle opened after the binding changed: %v", err)
	}
}

type processOnlyRunner struct{ runner.Runner }

func TestWorkspaceOpenRefusesRunnerWithoutConfinedOperations(t *testing.T) {
	r := newRig(t, "")
	r.cfg.Runner = func(_ context.Context, id, _ string) (runner.Runner, error) {
		local, err := runner.NewLocal(filepath.Join(r.home, "sessions", id, "runs"))
		return processOnlyRunner{local}, err
	}
	r.openHost()
	threadID := startWorkspaceThread(t, r, r.cwd)
	w := openWorkspaceWindow(t, r)
	err := w.call("dalgona/workspace/open", map[string]any{"threadId": threadID, "root": "cwd", "rights": []string{"read"}, "operationId": rpc.NewOperationID()}, nil)
	if data := refusedWith(t, err, rpc.ErrorIncompatible); data.Stage != "runner" {
		t.Fatalf("incompatible open reports stage %q, want runner", data.Stage)
	}
	if len(w.asked) != 0 {
		t.Fatal("an incompatible runner still asked for a workspace decision")
	}
}

func TestWorkspaceOpenRefusesUnknownThread(t *testing.T) {
	r := newRig(t, "")
	startWorkspaceThread(t, r, r.cwd)
	w := openWorkspaceWindow(t, r)
	err := w.call("dalgona/workspace/open", map[string]any{"threadId": "thread-that-does-not-exist", "root": "cwd", "rights": []string{"read"}, "operationId": rpc.NewOperationID()}, nil)
	refusedWith(t, err, rpc.ErrorNotFound)
	if len(w.asked) != 0 {
		t.Fatal("an unknown thread still asked for a workspace decision")
	}
}
