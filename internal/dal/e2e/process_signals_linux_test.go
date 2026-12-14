package e2e

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/llmstub"
)

func TestDalSignalPreservesExport(t *testing.T) {
	bin := buildPTYBinaries(t)
	stub := httptest.NewServer(llmstub.NewHandler(loadFixture(t), llmstub.Options{Key: ptyStubKey}))
	t.Cleanup(stub.Close)
	t.Run("interrupt/before-first-turn", func(t *testing.T) {
		s := startSignalTerminal(t, bin, stub.URL)
		requireTerminalExit(t, s, syscall.SIGINT)
	})
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String()+"/idle", func(t *testing.T) {
			checkTerminalSignal(t, bin, stub.URL, sig, "hello")
		})
		if sig == syscall.SIGHUP {
			continue
		}
		t.Run(sig.String()+"/stream", func(t *testing.T) {
			checkTerminalSignal(t, bin, stub.URL, sig, "take your time")
		})
		t.Run(sig.String()+"/exec", func(t *testing.T) {
			checkCommandSignal(t, bin.dal, sig)
		})
	}
}

func startSignalTerminal(t *testing.T, bin ptyBinaries, url string) *ptySession {
	t.Helper()
	ws := newPTYWorkspace(t)
	s := startPTYSession(t, ptyLaunchOpts{
		bin: bin, baseURL: url + "/v1", wsDir: ws, term: "xterm-256color", cols: 120, rows: 36,
	})
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	return s
}

func checkTerminalSignal(t *testing.T, bin ptyBinaries, url string, sig syscall.Signal, prompt string) {
	t.Helper()
	s := startSignalTerminal(t, bin, url)
	s.sendInput(t, prompt+"\r")
	status := "completed"
	if prompt == "take your time" {
		status = "interrupted"
	}
	s.waitUntil(t, "provider reply", ptyWaitTimeout, func(_, screen, _ string) bool {
		if status == "interrupted" {
			return strings.Contains(screen, "Starting.")
		}
		return strings.Contains(screen, "Hello.") && !strings.Contains(screen, "Working")
	})
	if status == "completed" {
		s.sendInput(t, "\x1b")
		s.waitUntil(t, "idle composer", ptyWaitTimeout, func(_, screen, _ string) bool {
			return strings.Contains(screen, "Esc again to rewind")
		})
	}
	requireTerminalExit(t, s, sig)
	turn := requireSignalExport(t, exportMarkerThread(t, s), prompt, status)
	_, reply, _ := turn.exchange()
	if status == "completed" && reply != "Hello." {
		t.Fatalf("lost completed response after %s: %q", sig, reply)
	}
}

func requireTerminalExit(t *testing.T, s *ptySession, sig syscall.Signal) {
	t.Helper()
	if err := s.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	if code := s.waitExit(t); sig != syscall.SIGHUP && code != 0 {
		_, screen, _ := s.snapshot()
		t.Fatalf("%s: interactive exit %d, want 0:\n%s", sig, code, screen)
	}
}

func requireSignalExport(t *testing.T, raw []byte, prompt, status string) durabilityTurn {
	t.Helper()
	var thread struct {
		Turns []durabilityTurn `json:"turns"`
	}
	if err := json.Unmarshal(raw, &thread); err != nil || len(thread.Turns) != 1 {
		t.Fatalf("want one exported turn: %v: %s", err, raw)
	}
	turn := thread.Turns[0]
	if got, _, _ := turn.exchange(); got != prompt || turn.Status != status {
		t.Fatalf("want %q %s, got %s", prompt, status, raw)
	}
	return turn
}

func checkCommandSignal(t *testing.T, bin string, sig syscall.Signal) {
	t.Helper()
	const script = `{"models":[{"id":"qwen-test","context_length":32000}],"turns":[
		{"id":"writer","when":{"user_exact":"start writer"},"steps":[{"tool_call":{"id":"write","name":"exec","arguments":{"command":"echo $$ > marker; read -r line < release; echo leaked >> marker"}}},{"finish":"tool_calls"}]}]}`
	fixture, err := llmstub.Parse("writer.json", []byte(script))
	if err != nil {
		t.Fatal(err)
	}
	stub := newStub(t, fixture, new(bytes.Buffer))
	home := filepath.Join(t.TempDir(), "달 home")
	writePTYConfig(t, home, stub.URL+"/v1")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--approval", "yolo", "--sandbox", "off", "-p", "start writer", "--json")
	cmd.Dir = newPTYWorkspace(t)
	cmd.Env = cleanProcessEnv([]string{"HOME=" + t.TempDir(), "DAL_HOME=" + home, "LOCAL_LLM_KEY=" + stubKey})
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, os.Stderr
	gate := writerGate(t, cmd.Dir)
	defer gate.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if t.Failed() {
			t.Logf("writer output: %s", &output)
		}
	}()
	marker := filepath.Join(cmd.Dir, "marker")
	pid := waitForWriter(t, ctx, marker)
	requireSessionRefusal(t, ctx, cmd, home)
	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("%s: want interrupted exit 1: %v: %s", sig, err, &output)
	}
	checkWriterStopped(t, pid, marker)
	if _, err := gate.WriteString("resume\n"); err != nil {
		t.Fatal(err)
	}
	requireSignalExport(t, exportMarkerThread(t, &ptySession{cmd: cmd}), "start writer", "interrupted")
	checkWriterStopped(t, pid, marker)
}

func writerGate(t *testing.T, dir string) *os.File {
	t.Helper()
	release := filepath.Join(dir, "release")
	if err := syscall.Mkfifo(release, 0o600); err != nil {
		t.Fatal(err)
	}
	gate, err := os.OpenFile(release, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	return gate
}

func requireSessionRefusal(t *testing.T, ctx context.Context, owner *exec.Cmd, home string) {
	t.Helper()
	journals, err := filepath.Glob(filepath.Join(home, "sessions", "*", "journal.jsonl"))
	if err != nil || len(journals) != 1 {
		t.Fatalf("expected one active journal: %v: %v", journals, err)
	}
	id := filepath.Base(filepath.Dir(journals[0]))
	other := exec.CommandContext(ctx, owner.Path, "--resume", id, "-p", "overwrite writer")
	other.Dir, other.Env = owner.Dir, owner.Env
	out, err := other.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("another dal process owns session "+id)) {
		t.Fatalf("want named session refusal: %v: %s", err, out)
	}
}

func waitForWriter(t *testing.T, ctx context.Context, marker string) int {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		data, err := os.ReadFile(marker)
		if err == nil && bytes.HasSuffix(data, []byte("\n")) {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr != nil || pid <= 1 || syscall.Kill(pid, 0) != nil {
				t.Fatalf("expected live writer, marker %q", data)
			}
			return pid
		}
		select {
		case <-ctx.Done():
			t.Fatalf("writer did not start: %v", err)
		case <-tick.C:
		}
	}
}

func checkWriterStopped(t *testing.T, pid int, marker string) {
	t.Helper()
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("writer %d not reaped: %v", pid, err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != strconv.Itoa(pid)+"\n" {
		t.Fatalf("writer continued: %q: %v", data, err)
	}
}

func TestDaemonRefusesSecondOwnerUntilCleanSignalExit(t *testing.T) {
	run := newDurabilityRun(t)
	var id string
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		daemon, client := run.start(t, make(durabilityEvents, 1))
		if id == "" {
			id = run.prompt(t, "-p", "remember cedar", "--json")
		}
		requireRefusedOwner(t, run)
		turns := durabilityExport(t, client, id)
		if len(turns) != 1 || turns[0].Status != "completed" {
			t.Fatalf("owner lost thread: %+v", turns)
		}
		if prompt, reply, command := turns[0].exchange(); prompt != "remember cedar" || reply != "Cedar recorded." || command != "" {
			t.Fatalf("thread changed: %+v", turns)
		}
		requireDaemonShutdown(t, daemon, run.home, sig)
	}
}

func requireDaemonShutdown(t *testing.T, daemon *exec.Cmd, home string, sig syscall.Signal) {
	t.Helper()
	if err := daemon.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(5*time.Second, func() { _ = daemon.Process.Kill() })
	err := daemon.Wait()
	stop.Stop()
	if err != nil {
		t.Fatalf("daemon shutdown on %s: %v", sig, err)
	}
	if _, err := os.Lstat(filepath.Join(home, "dalgona.sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket not removed on %s: %v", sig, err)
	}
}

func requireRefusedOwner(t *testing.T, run durabilityRun) {
	t.Helper()
	socket := filepath.Join(run.home, "dalgona.sock")
	before, err := os.Stat(socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	other := exec.CommandContext(ctx, run.bin, "daemon")
	other.Dir, other.Env = run.workspace, run.env
	out, err := other.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("another dalgona process owns "+run.home)) {
		t.Fatalf("expected named ownership refusal: %v: %s", err, out)
	}
	if after, err := os.Stat(socket); err != nil || !os.SameFile(before, after) {
		t.Fatalf("contender changed owner socket: %v", err)
	}
}
