package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func shortHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("", "dg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(home); err != nil {
			t.Error(err)
		}
	})
	return home
}

func appHost(ctx context.Context) (*agent.Host, func() error, error) {
	return app.NewHost(ctx, app.Options{Product: config.ProductDalgona})
}

func greet(_ context.Context, conn io.ReadWriteCloser, host *agent.Host) error {
	if host == nil {
		return errors.New("serve got no host")
	}
	_, err := conn.Write([]byte("ok"))
	return err
}

func observeListen(t *testing.T) <-chan struct{} {
	t.Helper()
	listening := make(chan struct{})
	once := sync.OnceFunc(func() { close(listening) })
	inner := listenFunc
	listenFunc = func(home string) (net.Listener, error) {
		listener, err := inner(home)
		if err == nil {
			once()
		}
		return listener, err
	}
	t.Cleanup(func() { listenFunc = inner })
	return listening
}

func startRun(t *testing.T, home string) (context.CancelFunc, <-chan error) {
	t.Helper()
	return startGreeter(t, home, appHost)
}

func startGreeter(t *testing.T, home string, newHost HostFactory, after ...RecoveredFunc) (context.CancelFunc, <-chan error) {
	t.Helper()
	listening := observeListen(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, home, newHost, greet, after...) }()
	select {
	case err := <-done:
		t.Fatalf("Run returned before it listened: %v", err)
	case <-listening:
	}
	if got := greeting(t, home); got != "ok" {
		t.Fatalf("daemon greeting = %q, want ok", got)
	}
	return cancel, done
}

func greeting(t *testing.T, home string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(t.Context(), "unix", client.SocketPath(home))
	if err != nil {
		t.Fatalf("dial daemon greeting: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatalf("set daemon greeting deadline: %v", err)
	}
	var data [2]byte
	if _, err := io.ReadFull(conn, data[:]); err != nil {
		t.Fatalf("read daemon greeting: %v", err)
	}
	return string(data[:])
}

func stopRun(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}

func TestRunSecondInstanceFailsOnLock(t *testing.T) {
	home := shortHome(t)
	t.Setenv("DALGONA_HOME", home)
	cancel, done := startRun(t, home)
	err := Run(t.Context(), home, appHost, greet)
	if err == nil || !strings.Contains(err.Error(), "another dalgona process owns "+home) {
		t.Fatalf("second Run error = %v", err)
	}
	if got := greeting(t, home); got != "ok" {
		t.Fatalf("first daemon lost its socket after the second Run: %q", got)
	}
	stopRun(t, cancel, done)
	if _, statErr := os.Lstat(client.SocketPath(home)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("socket remains after Run stopped: %v", statErr)
	}
}

func TestRunReplacesStaleSocket(t *testing.T) {
	home := shortHome(t)
	t.Setenv("DALGONA_HOME", home)
	stale, err := net.Listen("unix", client.SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if unixListener, ok := stale.(*net.UnixListener); ok {
		unixListener.SetUnlinkOnClose(false)
	}
	if err := stale.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(client.SocketPath(home)); err != nil {
		t.Fatalf("stale socket missing before Run: %v", err)
	}
	cancel, done := startRun(t, home)
	stopRun(t, cancel, done)
}

func TestRunCallsAfterRecoveryCallbacksInOrderBesideAcceptAndWaitsForThem(t *testing.T) {
	home := shortHome(t)
	t.Setenv("DALGONA_HOME", home)
	var built *agent.Host
	var returned, closedEarly atomic.Bool
	newHost := func(ctx context.Context) (*agent.Host, func() error, error) {
		host, closeHost, err := appHost(ctx)
		built = host
		return host, func() error {
			closedEarly.Store(!returned.Load())
			return closeHost()
		}, err
	}
	calls, release := make(chan string, 2), make(chan struct{})
	first := func(_ context.Context, host *agent.Host, err error) {
		calls <- fmt.Sprintf("first, built host %t, recovery %v", host == built, err)
		<-release
	}
	second := func(ctx context.Context, host *agent.Host, err error) {
		calls <- fmt.Sprintf("second, built host %t, recovery %v", host == built, err)
		<-ctx.Done()
		time.Sleep(200 * time.Millisecond)
		returned.Store(true)
	}
	cancel, done := startGreeter(t, home, newHost, first, second)
	if got := awaitCall(t, calls); got != "first, built host true, recovery <nil>" {
		t.Fatalf("first callback = %q", got)
	}
	if got := greeting(t, home); got != "ok" {
		t.Fatalf("greeting while a callback blocks = %q, want ok", got)
	}
	select {
	case got := <-calls:
		t.Fatalf("%q ran before the first callback returned", got)
	default:
	}
	close(release)
	if got := awaitCall(t, calls); got != "second, built host true, recovery <nil>" {
		t.Fatalf("second callback = %q", got)
	}
	stopRun(t, cancel, done)
	if closedEarly.Load() || !returned.Load() {
		t.Fatalf("Run closed the host before the callbacks returned: closed early %t, callbacks returned %t", closedEarly.Load(), returned.Load())
	}
}

func awaitCall(t *testing.T, calls <-chan string) string {
	t.Helper()
	select {
	case got := <-calls:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("no after-recovery callback ran")
		return ""
	}
}

type brokenListener struct {
	net.Listener
	err error
}

func (l brokenListener) Accept() (net.Conn, error) { return nil, l.err }

func TestRunStopsWithAnErrorWhenAcceptFails(t *testing.T) {
	home := shortHome(t)
	t.Setenv("DALGONA_HOME", home)
	broken := errors.New("too many open files")
	inner := listenFunc
	listenFunc = func(home string) (net.Listener, error) {
		listener, err := inner(home)
		if err != nil {
			return nil, err
		}
		return brokenListener{Listener: listener, err: broken}, nil
	}
	t.Cleanup(func() { listenFunc = inner })
	err := Run(t.Context(), home, appHost, greet)
	if err == nil || err.Error() != "daemon accept: too many open files" || !errors.Is(err, broken) {
		t.Fatalf("Run with a failing accept = %v, want daemon accept: too many open files", err)
	}
	if _, statErr := os.Lstat(client.SocketPath(home)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("socket remains after Run stopped: %v", statErr)
	}
}

func TestRunRemovesTheSocketOnlyAfterTheHostIsClosed(t *testing.T) {
	home := shortHome(t)
	t.Setenv("DALGONA_HOME", home)
	var seen []string
	observe := func(moment string) {
		_, err := os.Lstat(client.SocketPath(home))
		seen = append(seen, fmt.Sprintf("%s: socket present %t", moment, err == nil))
	}
	newHost := func(ctx context.Context) (*agent.Host, func() error, error) {
		host, closeHost, err := appHost(ctx)
		return host, func() error {
			observe("before close")
			defer observe("after close")
			return closeHost()
		}, err
	}
	cancel, done := startGreeter(t, home, newHost)
	stopRun(t, cancel, done)
	observe("after Run")
	want := []string{"before close: socket present true", "after close: socket present true", "after Run: socket present false"}
	if !slices.Equal(seen, want) {
		t.Fatalf("socket lifetime = %q, want %q", seen, want)
	}
}

func TestRunRejectsALongSocketPathBeforeItTouchesTheHome(t *testing.T) {
	limit := 108
	if slices.Contains([]string{"darwin", "freebsd", "netbsd", "openbsd", "dragonfly"}, runtime.GOOS) {
		limit = 104
	}
	home := filepath.Join(t.TempDir(), strings.Repeat("h", limit))
	socket := home + string(filepath.Separator) + "dalgona.sock"
	built := false
	newHost := func(context.Context) (*agent.Host, func() error, error) {
		built = true
		return nil, nil, errors.New("host built")
	}
	err := Run(t.Context(), home, newHost, greet)
	want := fmt.Sprintf("daemon socket path %s is %d bytes; the limit is %d; use a shorter home directory", socket, len(socket), limit)
	if err == nil || err.Error() != want {
		t.Fatalf("Run with a long home = %v, want %q", err, want)
	}
	if _, statErr := os.Lstat(home); built || !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Run built the host (%t) or created the home (%v) before it checked the socket path", built, statErr)
	}
}

func TestAcceptRefusesConfinedShimPIDWhenDaemonMarked(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("confined shim PID registry is linux-only")
	}
	sock := filepath.Join(shortHome(t), "confined.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var tasks sync.WaitGroup
	var handled atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- accept(ctx, listener, &tasks, true, func(conn net.Conn) {
			handled.Add(1)
			_, _ = conn.Write([]byte("ok"))
			_ = conn.Close()
		})
	}()

	pid := os.Getpid()
	runner.RegisterConfinedShimPID(pid)
	t.Cleanup(func() { runner.UnregisterConfinedShimPID(pid) })

	if got, readErr := dialGreeter(t, sock); readErr == nil {
		t.Fatalf("confined PID was accepted when daemonMarked=true (got %q)", got)
	}
	if handled.Load() != 0 {
		t.Fatalf("handled = %d, want 0 for refused confined peer", handled.Load())
	}

	runner.UnregisterConfinedShimPID(pid)
	got, readErr := dialGreeter(t, sock)
	if readErr != nil || got != "ok" {
		t.Fatalf("unregistered PID dial = (%q, %v), want (\"ok\", nil)", got, readErr)
	}
	if handled.Load() != 1 {
		t.Fatalf("handled = %d, want 1 after unregister", handled.Load())
	}

	cancel()
	_ = listener.Close()
	if err := <-done; err != nil {
		t.Fatalf("accept: %v", err)
	}
	tasks.Wait()
}

func dialGreeter(t *testing.T, sock string) (string, error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(t.Context(), "unix", sock)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetReadDeadline(deadline); err != nil {
		return "", err
	}
	var buf [2]byte
	if _, err := io.ReadFull(conn, buf[:]); err != nil {
		return "", err
	}
	return string(buf[:]), nil
}
