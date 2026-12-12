//go:build windows

package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	jobObjectTerminate = 0x0008
	stillActive        = 259
)

func startDetached(ctx context.Context, self string, args []string, spec ProcessSpec) (*exec.Cmd, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("runner: detached start: %w", err)
	}
	cmd := exec.Command(self, args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("runner: start shim: %w", err)
	}
	return cmd, nil
}

func configureProcessGroup(cmd *exec.Cmd) {}

func configureShimCommand(cmd *exec.Cmd, argv []string) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW
	command, ok := splitWindowsShellCommand(argv)
	if !ok {
		return
	}
	shape := WindowsShellArgv("")
	cmd.SysProcAttr.CmdLine = shape[0] + " /S " + shape[1] + ` "` + command + `"`
}

func splitWindowsShellCommand(argv []string) (string, bool) {
	shape := WindowsShellArgv("")
	if len(argv) != len(shape) {
		return "", false
	}
	base := strings.ToLower(filepath.Base(argv[0]))
	shell := strings.ToLower(shape[0])
	if base != shell && base != shell+".exe" {
		return "", false
	}
	if !strings.EqualFold(argv[1], shape[1]) {
		return "", false
	}
	return argv[2], true
}

func enableSubreaper() {}

func signalRun(identity processIdentity, pgid int, _ string, signal Signal) error {
	return signalProcess(identity.pid, pgid, signal)
}

func signalProcess(shimPID int, pgid int, signal Signal) error {
	job, err := openJobObject(jobName(shimPID))
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(job) }()
	if err := windows.TerminateJobObject(job, jobExitCode(signal)); err != nil {
		return fmt.Errorf("runner: terminate job: %w", err)
	}
	return nil
}

func stopSpawnGroup(runDir string, shimPID int) bool {
	pgid, readErr := readProcessGroup(runDir)
	if readErr != nil {
		return false
	}
	return killSpawnGroup(shimPID, pgid)
}

func killSpawnRun(shimPID int, pgid int, _ string) bool {
	return killSpawnGroup(shimPID, pgid)
}

func killSpawnGroup(shimPID int, pgid int) bool {
	root, openErr := openSpawnProcess(pgid)
	if openErr != nil {
		return !processIsAlive(pgid)
	}
	defer func() { _ = windows.CloseHandle(root) }()
	if termErr := terminateSpawnJob(shimPID); termErr != nil {
		return false
	}
	event, waitErr := windows.WaitForSingleObject(root, 5000)
	if waitErr != nil {
		return false
	}
	return event == windows.WAIT_OBJECT_0
}

func openSpawnProcess(pgid int) (windows.Handle, error) {
	wpid, ok := windowsPID(pgid)
	if !ok {
		return 0, ErrProcessNotFound
	}
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, wpid)
	if err != nil {
		return 0, err
	}
	return process, nil
}

func terminateSpawnJob(shimPID int) error {
	job, err := openJobObject(jobName(shimPID))
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(job) }()
	return windows.TerminateJobObject(job, jobExitCode(SignalKill))
}

func terminateSpawnPID(pid int) error {
	wpid, ok := windowsPID(pid)
	if !ok {
		return errors.New("runner: invalid spawn pid")
	}
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, wpid)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(process) }()
	return windows.TerminateProcess(process, 137)
}

func killRunOnExit(_ string, pgid int, _ string) {
	killProcessGroupOnExit(pgid)
}

func killProcessGroupOnExit(pgid int) {}

func watchCancelWhileWaiting(dir string, pgid int, runID string, done <-chan struct{}) {
	if pgid <= 0 {
		return
	}
	shimPID := os.Getpid()
	identity := processIdentity{pid: shimPID, start: processStartTime(shimPID)}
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
			_ = signalRun(identity, pgid, runID, sig)
		}
	}
}

func jobExitCode(signal Signal) uint32 {
	if signal == SignalKill {
		return 137
	}
	return 1
}

func canceledExit(signal Signal) (int, string) {
	return int(jobExitCode(signal)), ""
}

func windowsPID(pid int) (uint32, bool) {
	if pid < 0 || uint64(pid) > math.MaxUint32 {
		return 0, false
	}
	return uint32(pid), true
}

func assignJob(cmd *exec.Cmd) (func(), error) {
	name, err := windows.UTF16PtrFromString(jobName(os.Getpid()))
	if err != nil {
		return nil, fmt.Errorf("runner: encode job name: %w", err)
	}
	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		return nil, fmt.Errorf("runner: create job: %w", err)
	}
	if err := configureJobLimits(job); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	pid, ok := windowsPID(cmd.Process.Pid)
	if !ok {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("runner: invalid command pid %d", cmd.Process.Pid)
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("runner: open command process: %w", err)
	}
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		_ = windows.CloseHandle(process)
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("runner: assign command job: %w", err)
	}
	cleanup := func() {
		_ = windows.CloseHandle(process)
		_ = windows.CloseHandle(job)
	}
	return cleanup, nil
}

func configureJobLimits(job windows.Handle) error {
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, setErr := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); setErr != nil { //nolint:gosec // SetInformationJobObject takes the limits struct as a raw pointer
		return fmt.Errorf("runner: set job kill-on-close: %w", setErr)
	}
	uiLimits := windows.JOBOBJECT_BASIC_UI_RESTRICTIONS{
		UIRestrictionsClass: windows.JOB_OBJECT_UILIMIT_DESKTOP |
			windows.JOB_OBJECT_UILIMIT_DISPLAYSETTINGS |
			windows.JOB_OBJECT_UILIMIT_EXITWINDOWS |
			windows.JOB_OBJECT_UILIMIT_GLOBALATOMS |
			windows.JOB_OBJECT_UILIMIT_HANDLES |
			windows.JOB_OBJECT_UILIMIT_READCLIPBOARD |
			windows.JOB_OBJECT_UILIMIT_SYSTEMPARAMETERS |
			windows.JOB_OBJECT_UILIMIT_WRITECLIPBOARD,
	}
	if _, setErr := windows.SetInformationJobObject(job, windows.JobObjectBasicUIRestrictions, uintptr(unsafe.Pointer(&uiLimits)), uint32(unsafe.Sizeof(uiLimits))); setErr != nil { //nolint:gosec // SetInformationJobObject takes the UI restrictions struct as a raw pointer
		return fmt.Errorf("runner: set job UI restrictions: %w", setErr)
	}
	return nil
}

func resumeCommand(cmd *exec.Cmd) error {
	pid, ok := windowsPID(cmd.Process.Pid)
	if !ok {
		return fmt.Errorf("runner: invalid command pid %d", cmd.Process.Pid)
	}
	return resumeCommandProcess(pid)
}

func resumeCommandProcess(pid uint32) error {
	var lastErr error
	for range 20 {
		resumed, err := resumeCommandThreadsOnce(pid)
		if resumed {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = errors.New("runner: no command threads to resume")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return fmt.Errorf("runner: resume command: %w", lastErr)
}

func resumeCommandThreadsOnce(pid uint32) (bool, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return false, fmt.Errorf("runner: snapshot command threads: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Thread32First(snapshot, &entry); err != nil {
		return false, fmt.Errorf("runner: list command threads: %w", err)
	}
	resumed := false
	for {
		if entry.OwnerProcessID == pid {
			thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				return resumed, fmt.Errorf("runner: open command thread: %w", err)
			}
			resumeErr := resumeThread(thread)
			_ = windows.CloseHandle(thread)
			if resumeErr != nil {
				return resumed, fmt.Errorf("runner: resume command thread: %w", resumeErr)
			}
			resumed = true
		}
		if err := windows.Thread32Next(snapshot, &entry); err != nil {
			break
		}
	}
	return resumed, nil
}

func resumeThread(thread windows.Handle) error {
	for {
		previous, err := windows.ResumeThread(thread)
		if err != nil {
			return err
		}
		if previous <= 1 {
			return nil
		}
	}
}

func openJobObject(name string) (windows.Handle, error) {
	encoded, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, fmt.Errorf("runner: encode job name: %w", err)
	}
	procedure := windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenJobObjectW")
	handle, _, callErr := procedure.Call(jobObjectTerminate, 0, uintptr(unsafe.Pointer(encoded))) //nolint:gosec // OpenJobObjectW expects the job name passed as uintptr
	if handle == 0 {
		return 0, fmt.Errorf("runner: open job: %w", callErr)
	}
	return windows.Handle(handle), nil
}

func jobName(pid int) string {
	return `Local\dalgona-shim-` + strconv.Itoa(pid)
}

func processIsAlive(pid int) bool {
	wpid, ok := windowsPID(pid)
	if !ok {
		return false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, wpid)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(process) }()
	var code uint32
	if err := windows.GetExitCodeProcess(process, &code); err != nil {
		return false
	}
	return code == stillActive
}

func processStartTime(pid int) string {
	wpid, ok := windowsPID(pid)
	if !ok {
		return ""
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, wpid)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(process) }()
	var creation windows.Filetime
	var exit windows.Filetime
	var kernel windows.Filetime
	var user windows.Filetime
	if err := windows.GetProcessTimes(process, &creation, &exit, &kernel, &user); err != nil {
		return ""
	}
	value := uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime)
	return strconv.FormatUint(value, 10)
}

func exitDetails(cmd *exec.Cmd, waitErr error) (int, string) {
	if cmd.ProcessState != nil {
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

func syncDir(path string) error { return nil }
