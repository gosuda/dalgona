package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

func TestSignalInterruptsRunningTurnAndRestoresTerminal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String()+"/print", func(t *testing.T) { checkSignalShutdown(t, sig, "-p", "hold") })
		t.Run(sig.String()+"/interactive", func(t *testing.T) { checkSignalShutdown(t, sig) })
	}
}

func checkSignalShutdown(t *testing.T, sig syscall.Signal, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	e := newDalEnv(t)
	url, started := e.holdResponse(ctx)
	cmd, _, stderr := e.command(ctx, append(args, "-m", "openai/gpt-test", "-C", e.cwd)...)
	cmd.Env = append(cmd.Env, "OPENAI_BASE_URL="+url, "TERM=xterm-256color", "HERDR_ENV=0")
	want := 1
	var restore func()
	if len(args) == 0 {
		want = 0
		restore = signalTerminal(t, cmd)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
		if err := cmd.Process.Signal(sig); err != nil {
			t.Error(err)
		}
	case <-ctx.Done():
		t.Error("turn did not reach stub")
	}
	err := cmd.Wait()
	if cmd.ProcessState.ExitCode() != want {
		t.Fatalf("dal exit: %v, want status %d: %s", err, want, stderr)
	}
	if restore != nil {
		restore()
	}
	requireInterruptedJournal(t, e.home)
}

func (e *dalEnv) holdResponse(ctx context.Context) (string, <-chan struct{}) {
	started := make(chan struct{}, 1)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			e.api.server.Config.Handler.ServeHTTP(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
			return
		}
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	e.t.Cleanup(stub.Close)
	return stub.URL, started
}

func requireInterruptedJournal(t *testing.T, home string) {
	t.Helper()
	path := waitForJournal(t, home, "turn.started")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if bytes.Contains(line, []byte(`"turn.completed"`)) && bytes.Contains(line, []byte(`"status":"interrupted"`)) {
			return
		}
	}
	t.Fatalf("no interrupted turn in journal: %s", data)
}

func signalTerminal(t *testing.T, cmd *exec.Cmd) func() {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close(); _ = master.Close() })
	if err := pty.Setsize(master, &pty.Winsize{Rows: 36, Cols: 120}); err != nil {
		t.Fatal(err)
	}
	state := func() unix.Termios {
		term, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
		if err != nil {
			t.Fatal(err)
		}
		return *term
	}
	before := state()
	cmd.Stdin, cmd.Stdout = slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	go func() {
		var output bytes.Buffer
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			if err != nil {
				return
			}
			output.Write(buf[:n])
			if bytes.Contains(output.Bytes(), []byte("started ")) {
				break
			}
		}
		_, _ = io.WriteString(master, "hold\r")
		_, _ = io.Copy(io.Discard, master)
	}()
	return func() {
		if state() != before {
			t.Error("dal left terminal in raw mode")
		}
	}
}
