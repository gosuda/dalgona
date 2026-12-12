//go:build !windows

package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func startDetached(ctx context.Context, self string, args []string, spec ProcessSpec) (*exec.Cmd, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("runner: detached start: %w", err)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), self, args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("runner: start shim: %w", err)
	}
	return cmd, nil
}

const groupExitSettle = 2 * time.Second

func signalProcess(shimPID int, pgid int, signal Signal) error {
	deadline := time.Now().Add(groupExitSettle)
	for {
		killErr := syscall.Kill(-pgid, unixSignal(signal))
		if killErr == nil || errors.Is(killErr, syscall.ESRCH) {
			return nil
		}
		if !errors.Is(killErr, syscall.EPERM) {
			return fmt.Errorf("runner: signal process group: %w", killErr)
		}
		if processGroupDrained(pgid) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("runner: signal process group: %w", killErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func processGroupGone(pgid int) bool {
	probeErr := syscall.Kill(-pgid, 0)
	if probeErr == nil {
		return false
	}
	if errors.Is(probeErr, syscall.ESRCH) {
		return true
	}
	return errors.Is(probeErr, syscall.EPERM) && processGroupDrained(pgid)
}

func processGroupStopped(pgid int) bool {
	return processGroupGone(pgid) || processGroupDrained(pgid)
}

func newRunTarget(shimPID int, shimStart string, pgid int, runID string) runTarget {
	minStart, _ := strconv.ParseUint(shimStart, 10, 64)
	return runTarget{shimPID: shimPID, pgid: pgid, runID: runID, minStart: minStart}
}

func signalDescendantPIDs(target runTarget, signal Signal) error {
	sig := unixSignal(signal)
	var firstErr error
	for _, pid := range runDescendantPIDs(target) {
		if pid <= 1 {
			continue
		}
		err := syscall.Kill(pid, sig)
		if err == nil || errors.Is(err, syscall.ESRCH) {
			continue
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("runner: signal descendant %d: %w", pid, err)
		}
	}
	return firstErr
}

func signalRun(identity processIdentity, pgid int, runID string, signal Signal) error {
	groupErr := signalProcess(identity.pid, pgid, signal)
	target := newRunTarget(identity.pid, identity.start, pgid, runID)
	descErr := signalDescendantPIDs(target, signal)
	if groupErr != nil {
		return groupErr
	}
	if descErr != nil && !runStopped(target) {
		return descErr
	}
	return nil
}

func runStopped(target runTarget) bool {
	return processGroupStopped(target.pgid) && runDescendantsStopped(target)
}

func ensureRunStopped(target runTarget, signal Signal) {
	if target.pgid <= 0 && target.runID == "" {
		return
	}
	identity := processIdentity{pid: target.shimPID, start: strconv.FormatUint(target.minStart, 10)}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if runStopped(target) || time.Now().After(deadline) {
			return
		}
		_ = signalRun(identity, target.pgid, target.runID, signal)
		time.Sleep(50 * time.Millisecond)
	}
}

func killRunOnExit(dir string, pgid int, runID string) {
	if pgid <= 0 {
		return
	}
	defer reapChildren()
	reapChildren()
	shimPID := os.Getpid()
	target := newRunTarget(shimPID, processStartTime(shimPID), pgid, runID)
	if runStopped(target) {
		return
	}
	if sig, ok := readCancel(dir); !ok || sig != SignalKill {
		settleRunTerm(dir, target)
	}
	if runStopped(target) {
		return
	}
	escalateRunKill(target)
}

func settleRunTerm(dir string, target runTarget) {
	identity := processIdentity{pid: target.shimPID, start: strconv.FormatUint(target.minStart, 10)}
	_ = signalRun(identity, target.pgid, target.runID, SignalTerm)
	reapChildren()
	deadline := time.Now().Add(groupExitSettle)
	for !runStopped(target) {
		if sig, ok := readCancel(dir); ok && sig == SignalKill {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
		reapChildren()
	}
}

func escalateRunKill(target runTarget) {
	identity := processIdentity{pid: target.shimPID, start: strconv.FormatUint(target.minStart, 10)}
	_ = signalRun(identity, target.pgid, target.runID, SignalKill)
	reapChildren()
	deadline := time.Now().Add(time.Second)
	for !runStopped(target) {
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
		_ = signalRun(identity, target.pgid, target.runID, SignalKill)
		reapChildren()
	}
}

func killProcessGroupOnExit(pgid int) {
	if pgid <= 0 || processGroupStopped(pgid) {
		return
	}
	_ = signalProcess(os.Getpid(), pgid, SignalTerm)
	termDeadline := time.Now().Add(groupExitSettle)
	for !processGroupStopped(pgid) {
		if time.Now().After(termDeadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if processGroupStopped(pgid) {
		return
	}
	_ = signalProcess(os.Getpid(), pgid, SignalKill)
	killDeadline := time.Now().Add(time.Second)
	for !processGroupStopped(pgid) {
		if time.Now().After(killDeadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func stopSpawnGroup(string, int) bool { return false }

func killSpawnRun(shimPID int, pgid int, runID string) bool {
	identity := processIdentity{pid: shimPID, start: processStartTime(shimPID)}
	target := newRunTarget(identity.pid, identity.start, pgid, runID)
	_ = signalRun(identity, pgid, runID, SignalKill)
	ensureRunStopped(target, SignalKill)
	return runStopped(target)
}

func watchCancelWhileWaiting(dir string, pgid int, runID string, done <-chan struct{}) {
	if pgid <= 0 {
		return
	}
	shimPID := os.Getpid()
	identity := processIdentity{pid: shimPID, start: processStartTime(shimPID)}
	target := newRunTarget(identity.pid, identity.start, pgid, runID)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	var leaseTermAt time.Time
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			sig, ok := shimControlSignal(dir, time.Now(), &leaseTermAt)
			if !ok {
				continue
			}
			if runStopped(target) {
				return
			}
			_ = signalRun(identity, pgid, runID, sig)
		}
	}
}

func unixSignal(signal Signal) syscall.Signal {
	if signal == SignalKill {
		return syscall.SIGKILL
	}
	return syscall.SIGTERM
}

func canceledExit(signal Signal) (int, string) {
	return -1, unixSignal(signal).String()
}

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func configureShimCommand(_ *exec.Cmd, _ []string) {}

func runWindowsShimHelper(_ string) int { return 2 }

func processIsAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func assignJob(cmd *exec.Cmd) (func(), error) {
	return func() {}, nil
}

func resumeCommand(_ *exec.Cmd) error { return nil }

func exitDetails(cmd *exec.Cmd, waitErr error) (int, string) {
	if cmd.ProcessState != nil {
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return cmd.ProcessState.ExitCode(), status.Signal().String()
		}
		return cmd.ProcessState.ExitCode(), ""
	}
	if waitErr == nil {
		return 0, ""
	}
	exitErr, ok := errors.AsType[*exec.ExitError](waitErr)
	if !ok {
		return 1, ""
	}
	return exitErr.ExitCode(), ""
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open directory: %w", err)
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	return errors.Join(syncErr, closeErr)
}
