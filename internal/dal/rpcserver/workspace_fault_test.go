package rpcserver

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

type droppingConn struct {
	net.Conn
	trigger []byte
	once    sync.Once
	dropped chan struct{}
}

func (c *droppingConn) Write(p []byte) (int, error) {
	if bytes.Contains(p, c.trigger) {
		c.once.Do(func() {
			_ = c.Close()
			close(c.dropped)
		})
	}
	return c.Conn.Write(p)
}

func droppingRemoteRunner(r *rig, trigger string) *droppingConn {
	conn := &droppingConn{trigger: []byte(trigger), dropped: make(chan struct{})}
	r.cfg.Runner = func(ctx context.Context, id, _ string) (runner.Runner, error) {
		local, err := runner.NewLocal(filepath.Join(r.home, "sessions", id, "runs"))
		if err != nil {
			return nil, err
		}
		serverEnd, clientEnd := net.Pipe()
		go func() { _ = runner.Serve(r.t.Context(), serverEnd, local) }()
		conn.Conn = clientEnd
		return runner.NewRemote(ctx, "box-"+id, conn)
	}
	r.openHost()
	return conn
}

func requireDropped(t *testing.T, conn *droppingConn) {
	t.Helper()
	select {
	case <-conn.dropped:
	default:
		t.Fatalf("the runner connection never carried %s", conn.trigger)
	}
}

func TestWorkspaceReadFailsClosedWhenRunnerDisconnects(t *testing.T) {
	r := newRig(t, "")
	writeTree(t, r.cwd, map[string]string{"a.txt": "local bytes"})
	conn := droppingRemoteRunner(r, `"op":"read"`)
	w := openWorkspaceWindow(t, r)
	opened := w.open(startWorkspaceThread(t, r, r.cwd), "read")
	read := func() error {
		return w.call("dalgona/workspace/read", map[string]any{"workspaceId": opened.WorkspaceID, "path": "a.txt"}, nil)
	}
	refusedWith(t, read(), rpc.ErrorUnavailable)
	requireDropped(t, conn)
	refusedWith(t, read(), rpc.ErrorUnavailable)
	refusedWith(t, w.call("dalgona/workspace/stat", map[string]any{"workspaceId": opened.WorkspaceID, "path": "a.txt"}, nil), rpc.ErrorUnavailable)
}

func TestWorkspaceCommitReportsUnknownOutcomeWhenRunnerDisconnects(t *testing.T) {
	r := newRig(t, "")
	conn := droppingRemoteRunner(r, `"op":"publish"`)
	w := openWorkspaceWindow(t, r)
	opened := w.open(startWorkspaceThread(t, r, r.cwd), "read", "write")
	_, err := w.write(opened.WorkspaceID, "a.txt", runner.WorkspaceAbsent, []byte("lost"))
	refusedWith(t, err, rpc.ErrorUnknownOutcome)
	requireDropped(t, conn)
	requireWorkspaceAbsent(t, r.cwd, "a.txt")
}

func TestWorkspaceRemovedRootRefusesOperations(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		writeTree(t, r.cwd, map[string]string{"a.txt": "old"})
		w := openWorkspaceWindow(t, r)
		opened := w.open(startWorkspaceThread(t, r, r.cwd), "read", "write")
		before := w.stat(opened.WorkspaceID, "a.txt")
		want := rpc.ErrorNotFound
		if err := os.RemoveAll(r.cwd); err != nil {
			var pathErr *os.PathError
			if runtime.GOOS != "windows" || !errors.As(err, &pathErr) || pathErr.Path != r.cwd || !errors.Is(err, syscall.Errno(32)) {
				t.Fatal(err)
			}
			closeWorkspace(t, w, opened.WorkspaceID, "closed")
			if err := os.Remove(r.cwd); err != nil {
				t.Fatal(err)
			}
			want = rpc.ErrorExpired
		}
		refusedWith(t, w.call("dalgona/workspace/stat", map[string]any{"workspaceId": opened.WorkspaceID, "path": "a.txt"}, nil), want)
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": opened.WorkspaceID, "path": ""}, nil), want)
		_, err := w.write(opened.WorkspaceID, "b.txt", runner.WorkspaceAbsent, []byte("b"))
		refusedWith(t, err, want)
		refusedWith(t, w.call("dalgona/workspace/mkdir", map[string]any{"workspaceId": opened.WorkspaceID, "path": "d", "recursive": false, "operationId": rpc.NewOperationID()}, nil), want)
		requireWorkspaceAbsent(t, filepath.Dir(r.cwd), filepath.Base(r.cwd))

		writeTree(t, r.cwd, map[string]string{"a.txt": "old"})
		_, err = w.write(opened.WorkspaceID, "a.txt", before.Revision, []byte("new"))
		refusedWith(t, err, want)
		_, err = w.write(opened.WorkspaceID, "b.txt", runner.WorkspaceAbsent, []byte("b"))
		refusedWith(t, err, want)
		requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "old"})
		requireWorkspaceAbsent(t, r.cwd, "b.txt")
	})
}

type racedWrite struct {
	content  string
	metadata workspaceMetadata
	err      error
}

func raceWrites(base string, writers []*workspaceWindow, ids []string) []racedWrite {
	results := []racedWrite{{content: "first"}, {content: "second"}}
	var wg sync.WaitGroup
	for index := range results {
		wg.Go(func() {
			result := &results[index]
			result.metadata, result.err = writers[index].write(ids[index], "a.txt", base, []byte(result.content))
		})
	}
	wg.Wait()
	return results
}

func TestWorkspaceConcurrentWritersAtOneRevision(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		writeTree(t, r.cwd, map[string]string{"a.txt": "base"})
		threadID := startWorkspaceThread(t, r, r.cwd)
		writers := []*workspaceWindow{openWorkspaceWindow(t, r), openWorkspaceWindow(t, r)}
		ids := []string{writers[0].open(threadID, "read", "write").WorkspaceID, writers[1].open(threadID, "read", "write").WorkspaceID}
		base := writers[0].stat(ids[0], "a.txt").Revision
		results := raceWrites(base, writers, ids)
		winner, loser := results[0], results[1]
		if winner.err != nil {
			winner, loser = loser, winner
		}
		if winner.err != nil || loser.err == nil {
			t.Fatalf("writes at revision %s returned %v and %v, want exactly one success", base, results[0].err, results[1].err)
		}
		if data := refusedWith(t, loser.err, rpc.ErrorStaleRevision); data.CurrentRevision != winner.metadata.Revision {
			t.Fatalf("loser sees currentRevision %q, want the winner's %q", data.CurrentRevision, winner.metadata.Revision)
		}
		requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": winner.content})
	})
}
