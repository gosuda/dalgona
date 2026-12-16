package claudesub

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

const cliStreamChild = "DALGONA_TEST_CLI_STREAM"

func runStreamChild(t *testing.T, mode string) {
	t.Helper()
	switch mode {
	case "flood":
		if _, err := io.WriteString(os.Stderr, strings.Repeat("x", 2<<20)); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(os.Stdout, `{"type":"result","is_error":true,"api_error_status":502,"result":"after flood"}`+"\n"); err != nil {
			t.Fatal(err)
		}
		return
	case "hold":
		if _, err := io.WriteString(os.Stdout, `{"type":"assistant","error":"early error","api_error_status":503}`+"\n"); err != nil {
			t.Fatal(err)
		}
		<-time.After(15 * time.Second)
		return
	case "exit":
		os.Exit(17)
	default:
		t.Fatalf("unknown test child mode %q", mode)
	}
}

func TestCLIProcessLifecycle(t *testing.T) {
	if mode := os.Getenv(cliStreamChild); mode != "" {
		runStreamChild(t, mode)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode, marker string
		status       int
	}{
		{"flood", "after flood", 502},
		{"hold", "early error", 503},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			gateCtx, gate := model.NewStartGate(ctx, 0)
			defer gate.Close()
			cmd := exec.CommandContext(gateCtx, exe, "-test.run=^TestCLIProcessLifecycle$")
			cmd.Dir = t.TempDir()
			cmd.Env = []string{cliStreamChild + "=" + tc.mode, "GORACE=atexit_sleep_ms=0"}
			stream := model.NewEventStream(gateCtx, 4)
			defer stream.Finish(nil)
			result := New(Config{}).runCLICommand(gateCtx, cliExecParams{gate: gate, cmd: cmd, state: &streamDecoder{stream: stream}})
			if ctx.Err() != nil || cmd.ProcessState == nil || cmd.ProcessState.Success() != (tc.mode == "flood") {
				t.Errorf("child not reaped as expected before deadline: context=%v state=%v", ctx.Err(), cmd.ProcessState)
			}
			requireStreamFailure(t, result, tc.marker, tc.status)
		})
	}
}

func requireStreamFailure(t *testing.T, result model.AttemptResult, marker string, status int) {
	t.Helper()
	if result.Err == nil || !strings.Contains(result.Err.Error(), marker) {
		t.Errorf("missing provider failure %q", marker)
	}
	if result.Status != status || !bytes.Contains(result.Body, []byte(marker)) {
		t.Errorf("lost %q: status=%d body bytes=%d", marker, result.Status, len(result.Body))
	}
}

func TestCLIResultDistinguishesPipeDrainFromProcessFailure(t *testing.T) {
	t.Parallel()
	parent, interrupt := context.WithCancelCause(t.Context())
	defer interrupt(nil)
	ctx, gate := model.NewStartGate(parent, 0)
	defer gate.Close()
	drain := cliOutcome{waitErr: exec.ErrWaitDelay}
	if got := finishCLIResult(ctx, gate, &streamDecoder{done: true}, drain); got.Err != nil {
		t.Errorf("successful command lost its result while closing diagnostics: %v", got.Err)
	}
	if got := finishCLIResult(ctx, gate, &streamDecoder{}, drain); !errors.Is(got.Err, exec.ErrWaitDelay) {
		t.Errorf("missing result hid the diagnostic drain failure: %v", got.Err)
	}
	interrupt(model.ErrStreamStartTimeout)
	exit := errors.New("nonzero exit")
	got := finishCLIResult(ctx, gate, &streamDecoder{}, cliOutcome{waitErr: exit, stderr: "process detail"})
	if !errors.Is(got.Err, exit) || !strings.Contains(got.Err.Error(), "process detail") {
		t.Errorf("late interruption hid the process error: %v", got.Err)
	}
}

func TestCLIStopSentAfterExitPreservesFailure(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(parent, exe, "-test.run=^TestCLIProcessLifecycle$")
	cmd.Env = []string{cliStreamChild + "=exit", "GORACE=atexit_sleep_ms=0"}
	cmd.Dir = t.TempDir()
	exitErr := cmd.Run()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 17 {
		t.Fatalf("expected a genuine exit 17, got %v", exitErr)
	}
	ctx, gate := model.NewStartGate(t.Context(), 0)
	gate.Close()
	out := cliOutcome{waitErr: exitErr, stopSent: true, stderr: "child detail"}
	got := finishCLIResult(ctx, gate, &streamDecoder{}, out)
	if !errors.Is(got.Err, exitErr) || !strings.Contains(got.Err.Error(), "child detail") {
		t.Errorf("late stop obscured exit status: %v", got.Err)
	}
}

func TestStreamFirstEventGateCountsOnlyValidEvents(t *testing.T) {
	for _, tc := range []struct {
		input string
		cause error
	}{
		{" \t\n", model.ErrStreamStartTimeout},
		{"not-json", model.ErrStreamStartTimeout},
		{`{"type":"keepalive"}`, model.ErrStreamStartTimeout},
		{`{"type":"stream_event","event":null}`, model.ErrStreamStartTimeout},
		{`{"type":"system","subtype":"init"}`, nil},
		{"ignored\n" + `{"type":"assistant","message":{"content":[{"type":"text","text":"ready"}]}}`, nil},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, gate := model.NewStartGate(t.Context(), time.Second)
			defer gate.Close()
			stream := model.NewEventStream(ctx, 4)
			defer stream.Finish(nil)
			if err := consumeStreamLines(ctx, gate, strings.NewReader(tc.input), &streamDecoder{stream: stream}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Second)
			synctest.Wait()
			if got := context.Cause(ctx); !errors.Is(got, tc.cause) {
				t.Errorf("first-event deadline after %q: got %v, want %v", tc.input, got, tc.cause)
			}
		})
	}
}
