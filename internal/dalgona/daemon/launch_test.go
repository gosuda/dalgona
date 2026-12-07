//go:build unix

package daemon

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func realDaemonHome(t *testing.T, model *execModel) (home, exe string) {
	t.Helper()
	home = shortHome(t)
	server := httptest.NewServer(model.handler())
	t.Cleanup(server.Close)
	daemonEnv(t, home, server.URL)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killDaemon(t, home) })
	return home, exe
}

func servingPID(t *testing.T, conn net.Conn) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	info, probe, err := client.ProbeConn(ctx, conn)
	if err != nil || probe != client.ProbeReady {
		t.Fatalf("daemon identity = %v, %v", probe, err)
	}
	return info.PID
}

func launchTwice(t *testing.T, home, exe string) []net.Conn {
	t.Helper()
	start := make(chan struct{})
	conns, errs := make([]net.Conn, 2), make([]error, 2)
	var clients sync.WaitGroup
	for i := range conns {
		clients.Go(func() {
			<-start
			conns[i], errs[i] = client.Ensure(t.Context(), home, exe)
		})
	}
	close(start)
	clients.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("launch %d: %v", i, err)
		}
	}
	return conns
}

func ownerPID(t *testing.T, home string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "daemon.pid"))
	if err != nil {
		t.Fatal(err)
	}
	owner, err := strconv.Atoi(string(data))
	if err != nil {
		t.Fatal(err)
	}
	return owner
}

func TestSimultaneousLaunchesConvergeOnOneDaemon(t *testing.T) {
	home, exe := realDaemonHome(t, &execModel{})
	conns, owner := launchTwice(t, home, exe), ownerPID(t, home)
	for i, conn := range conns {
		if got := servingPID(t, conn); got != owner {
			t.Fatalf("launch %d reached daemon %d, and daemon %d owns the home", i, got, owner)
		}
	}
	out, err := exec.CommandContext(t.Context(), exe, "daemon").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "another dalgona process owns "+home) {
		t.Fatalf("a second daemon for the home = %v, %q; want it to exit because the home is owned", err, out)
	}
	later, err := client.Ensure(t.Context(), home, exe)
	if err != nil {
		t.Fatalf("launch after the second daemon exited: %v", err)
	}
	if got := servingPID(t, later); got != owner {
		t.Fatalf("launch after the second daemon exited reached daemon %d, and daemon %d owns the home", got, owner)
	}
}

func TestInitializeIsAnsweredWhileARecoveredTurnIsStillOpen(t *testing.T) {
	work := t.TempDir()
	gate := filepath.Join(work, "gate")
	home, exe := realDaemonHome(t, &execModel{command: "until [ -e '" + gate + "' ]; do sleep 0.05; done; echo ok"})
	threadID := startExecTurn(t, home, exe, work)
	waitForPath(t, filepath.Join(home, "sessions", threadID, "runs", "call_exec", "pid"))
	killDaemon(t, home)
	conn, err := client.Ensure(t.Context(), home, exe)
	if err != nil {
		t.Fatalf("client.Ensure after kill: %v", err)
	}
	initializeOn(t, conn)
	journal := filepath.Join(home, "sessions", threadID, "journal.jsonl")
	if data, readErr := os.ReadFile(journal); readErr != nil || strings.Contains(string(data), `"turn.completed"`) {
		t.Fatalf("the open turn ended before initialize was answered: %v", readErr)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitForJournal(t, journal, `"turn.completed"`)
}

func TestInitializeIsAnsweredWhileTheRecoveryTaskRuns(t *testing.T) {
	home := shortHome(t)
	hold := make(chan struct{})
	cancel, done := startServe(t, t.Context(), home, rpcServe, func(context.Context, *agent.Host, error) { <-hold })
	conn, err := client.DialHome(home)
	if err != nil {
		t.Fatal(err)
	}
	initializeOn(t, conn)
	close(hold)
	stopRun(t, cancel, done)
}

func rpcServe(ctx context.Context, conn io.ReadWriteCloser, host *agent.Host) error {
	return rpcserver.ServeWith(ctx, conn, host, rpcserver.ServeOptions{})
}

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureLog(t *testing.T) *logBuffer {
	t.Helper()
	out := &logBuffer{}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil))) })
	return out
}

func TestRunLogsARecoveryFailureKeepsServingAndTellsTheCallbacks(t *testing.T) {
	home, _ := realDaemonHome(t, &execModel{})
	cancel, done := startServe(t, t.Context(), home, rpcServe)
	conn, err := client.DialHome(home)
	if err != nil {
		t.Fatal(err)
	}
	peer := initializeOn(t, conn)
	threadID := startThread(t, peer, t.TempDir())
	_ = peer.Close()
	stopRun(t, cancel, done)
	logged := captureLog(t)
	newHost := func(ctx context.Context) (*agent.Host, func() error, error) {
		host, closeHost, hostErr := appHost(ctx)
		if hostErr == nil {
			hostErr = os.Remove(filepath.Join(home, "sessions", threadID, "journal.jsonl"))
		}
		return host, closeHost, hostErr
	}
	failed := make(chan error, 1)
	cancel, done = startGreeter(t, home, newHost, func(_ context.Context, _ *agent.Host, recoverErr error) { failed <- recoverErr })
	select {
	case recoverErr := <-failed:
		if recoverErr == nil {
			t.Fatal("the callback got a nil recovery result for a thread without its journal")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no after-recovery callback ran")
	}
	if got := greeting(t, home); got != "ok" {
		t.Fatalf("greeting after a recovery failure = %q, want ok", got)
	}
	stopRun(t, cancel, done)
	if got := logged.String(); !strings.Contains(got, `level=ERROR msg="daemon: recovery"`) || !strings.Contains(got, threadID) {
		t.Fatalf("log = %q, want one error for the recovery of %s", got, threadID)
	}
}
