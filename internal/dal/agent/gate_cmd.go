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
	res, err := w.runGateCommand(ctx, cmd, nil)
	if err != nil {
		return false, err
	}
	if res.exitCode == 0 {
		w.gatePassed = true
		return false, nil
	}
	if diag := runner.ClassifyDenial(res.exitCode, []byte(res.output), res.sandbox); diag != nil {
		return w.handleGateSandboxDenial(ctx, cmd, res.exitCode, res.sandbox, diag)
	}
	w.gateAttempts++
	return w.handleGateFailure(ctx, cmd, res.exitCode, res.output)
}

func (w *worker) handleGateSandboxDenial(ctx context.Context, cmd string, exitCode int, sandbox runner.Sandbox, diag *runner.DenialDiagnosis) (bool, error) {
	if dir, granted := w.offerSandboxRootGrant(ctx, newID("gate-grant-"), diag, sandbox); granted {
		return w.retryGateWithRoot(ctx, cmd, dir)
	}
	return false, w.gateSandboxError(cmd, exitCode, diag.Hint)
}

func (w *worker) retryGateWithRoot(ctx context.Context, cmd, dir string) (bool, error) {
	res, err := w.runGateCommand(ctx, cmd, []string{dir})
	if err != nil {
		return false, err
	}
	if res.exitCode == 0 {
		w.gatePassed = true
		return false, nil
	}
	if diag := runner.ClassifyDenial(res.exitCode, []byte(res.output), res.sandbox); diag != nil {
		return false, w.gateSandboxError(cmd, res.exitCode, diag.Hint)
	}
	w.gateAttempts++
	return w.handleGateFailure(ctx, cmd, res.exitCode, res.output)
}

func (w *worker) gateSandboxError(cmd string, exitCode int, hint string) error {
	maskedCmd, err := w.t.host.mask(cmd)
	if err != nil {
		return err
	}
	maskedHint, err := w.t.host.mask(hint)
	if err != nil {
		return err
	}
	return fmt.Errorf("gate command %q blocked by sandbox (exit %d): %s", maskedCmd, exitCode, maskedHint)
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
		msg, maskErr := w.t.host.mask(fmt.Sprintf("gate command %q failed after %d attempts (exit %d): %s", maskedCmd, w.gateAttempts, exitCode, singleLinePreview(maskedOutput)))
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

type gateCommandResult struct {
	exitCode int
	output   string
	sandbox  runner.Sandbox
}

func (w *worker) runGateCommand(ctx context.Context, cmd string, extraRoots []string) (gateCommandResult, error) {
	gateCtx, cancel := context.WithTimeoutCause(ctx, gateTimeout, errGateTimeout)
	defer cancel()
	id := newID("gate-")
	if err := w.t.checkSandboxAvailability(w.settings); err != nil {
		return gateCommandResult{}, fmt.Errorf("gate command sandbox: %w", err)
	}
	compiled, err := w.compileWorkerSandbox(verdict{}, extraRoots)
	if err != nil {
		return gateCommandResult{}, fmt.Errorf("gate command sandbox: %w", err)
	}
	sandbox := compiled.Sandbox()
	spec := runner.ProcessSpec{
		ID:      id,
		Argv:    gateShellArgv(cmd),
		Dir:     w.t.created.Cwd,
		Sandbox: sandbox,
	}
	if err = w.t.runner.Start(gateCtx, spec); err != nil {
		return gateCommandResult{sandbox: sandbox}, fmt.Errorf("gate command start: %w", err)
	}
	code, output, err := w.collectGateOutput(gateCtx, id)
	return gateCommandResult{exitCode: code, output: output, sandbox: sandbox}, err
}

func (w *worker) collectGateOutput(ctx context.Context, id string) (int, string, error) {
	var buf bytes.Buffer
	var offset int64
	ticker := time.NewTicker(gatePollInterval)
	defer ticker.Stop()
	for {
		out, err := w.t.runner.Read(ctx, id, offset)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
				err = context.Cause(ctx)
			}
			return 0, "", w.stopGateCommand(ctx, id, fmt.Errorf("gate command read: %w", err))
		}
		if n := min(len(out.Data), gateOutputLimit-buf.Len()); n > 0 {
			buf.Write(out.Data[:n])
		}
		offset = max(out.Next, offset+int64(len(out.Data)))
		if out.Exit != nil {
			return out.Exit.Code, buf.String(), nil
		}
		select {
		case <-ctx.Done():
			return 1, buf.String(), w.stopGateCommand(ctx, id, context.Cause(ctx))
		case <-ticker.C:
		}
	}
}

func (w *worker) stopGateCommand(ctx context.Context, id string, cause error) error {
	grace := 500 * time.Millisecond
	if errors.Is(cause, errGateTimeout) {
		grace = 5 * time.Second
	}
	if err := runner.StopAndAwaitExit(ctx, w.t.runner, id, grace); err != nil {
		return errors.Join(cause, runner.ErrExitTimeout)
	}
	return cause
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
