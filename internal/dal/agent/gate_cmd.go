package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

const (
	maxGateAttempts  = 3
	gateTimeout      = 60 * time.Second
	gateOutputLimit  = 4096
	gatePollInterval = 25 * time.Millisecond
)

var errGateTimeout = errors.New("gate command timed out")

func (t *Thread) SetGateCommand(cmd string) {
	if t.created.ReadOnly {
		return
	}
	t.gateStateMu.Lock()
	t.gateCommand = strings.TrimSpace(cmd)
	t.gateStateMu.Unlock()
}

func (t *Thread) GateCommand() string {
	if t.created.ReadOnly {
		return ""
	}
	t.gateStateMu.Lock()
	defer t.gateStateMu.Unlock()
	return t.gateCommand
}

func (w *worker) verifyGate(ctx context.Context) (bool, error) {
	if !w.t.TopLevel() || w.t.created.ReadOnly || w.gatePassed {
		return false, nil
	}
	cmd := w.t.GateCommand()
	if cmd == "" {
		return false, nil
	}
	exitCode, output, err := w.runGateCommand(ctx, cmd)
	if err != nil {
		return false, err
	}
	if exitCode == 0 {
		w.gatePassed = true
		return false, nil
	}
	w.gateAttempts++
	return w.handleGateFailure(ctx, cmd, exitCode, output)
}

func (w *worker) handleGateFailure(ctx context.Context, cmd string, exitCode int, output string) (bool, error) {
	maskedCmd, err := w.t.host.mask(cmd)
	if err != nil {
		return false, err
	}
	maskedOutput, err := w.t.host.mask(truncate(strings.TrimSpace(output), gateOutputLimit))
	if err != nil {
		return false, err
	}
	if w.gateAttempts >= maxGateAttempts {
		msg, maskErr := w.t.host.mask(fmt.Sprintf("gate command %q failed after %d attempts (exit %d): %s", maskedCmd, w.gateAttempts, exitCode, singleLinePreview(maskedOutput, stubFirstLineLimit)))
		if maskErr != nil {
			return false, maskErr
		}
		return false, errors.New(msg)
	}
	feedback, err := w.t.host.mask(gateFailureFeedback(maskedCmd, exitCode, w.gateAttempts, maskedOutput))
	if err != nil {
		return false, err
	}
	msg := event.UserMessage{ItemID: newID("gate-"), TurnID: w.turnID, Text: feedback, Kind: string(InputSteer)}
	if _, err := w.t.appendEvents(ctx, msg); err != nil {
		return false, err
	}
	return true, nil
}

func (w *worker) runGateCommand(ctx context.Context, cmd string) (int, string, error) {
	gateCtx, cancel := context.WithTimeoutCause(ctx, gateTimeout, errGateTimeout)
	defer cancel()
	id := newID("gate-")
	mode := runner.SandboxWorkspaceWrite
	if w.settings.Sandbox == config.SandboxOff || w.sandboxChoice() == event.SandboxChoiceDangerous || w.t.host.cfg.SandboxCause() != "" {
		mode = runner.SandboxOff
	}
	roots := append([]string{w.t.created.Cwd}, w.t.host.roots...)
	spec := runner.ProcessSpec{
		ID:      id,
		Argv:    gateShellArgv(cmd),
		Dir:     w.t.created.Cwd,
		Sandbox: deniedSocketSandbox(mode, roots, w.t.host.Config().Home),
	}
	if err := w.t.runner.Start(gateCtx, spec); err != nil {
		return 0, "", fmt.Errorf("gate command start: %w", err)
	}
	return w.collectGateOutput(gateCtx, id)
}

func (w *worker) collectGateOutput(ctx context.Context, id string) (int, string, error) {
	var buf bytes.Buffer
	var offset int64
	ticker := time.NewTicker(gatePollInterval)
	defer ticker.Stop()
	for {
		out, err := w.t.runner.Read(ctx, id, offset)
		if err != nil {
			_ = w.t.runner.Signal(context.Background(), id, runner.SignalKill)
			return 0, "", fmt.Errorf("gate command read: %w", err)
		}
		if len(out.Data) > 0 && buf.Len() < gateOutputLimit {
			buf.Write(out.Data[:min(len(out.Data), gateOutputLimit-buf.Len())])
		}
		offset = max(out.Next, offset+int64(len(out.Data)))
		if out.Exit != nil {
			return out.Exit.Code, buf.String(), nil
		}
		select {
		case <-ctx.Done():
			_ = w.t.runner.Signal(context.Background(), id, runner.SignalKill)
			return 1, buf.String(), context.Cause(ctx)
		case <-ticker.C:
		}
	}
}

func gateShellArgv(cmd string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/c", cmd}
	}
	return []string{"sh", "-c", cmd}
}

func gateFailureFeedback(cmd string, exitCode, attempt int, output string) string {
	return fmt.Sprintf(
		"<verification-gate attempt=\"%d\" max=\"%d\" exit=\"%d\" command=%q>\n%s\n</verification-gate>\nThe pre-completion verification gate failed. Fix the failure before completing the turn.",
		attempt, maxGateAttempts, exitCode, cmd, output,
	)
}
