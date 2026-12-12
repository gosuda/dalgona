//go:build windows

package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
)

const wxcExecutableName = "wxc-exec.exe"

type wxcProbeState struct {
	available bool
	exePath   string
	version   string
	cause     string
}

var wxcProbeOnce = sync.OnceValue(probeWXCExec)

func probeWXCExec() wxcProbeState {
	exe, err := locateWXCExec()
	if err != nil {
		return wxcProbeState{cause: err.Error()}
	}
	cmd := exec.Command(exe, "--probe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.Output()
	if err != nil {
		return wxcProbeState{cause: fmt.Sprintf("wxc-exec --probe failed: %v", err)}
	}
	parsed, err := parseWXCProbe(out)
	if err != nil {
		return wxcProbeState{cause: err.Error()}
	}
	return wxcProbeState{available: true, exePath: exe, version: parsed.Version}
}

func locateWXCExec() (string, error) {
	if self, err := selfExe(); err == nil {
		sibling := filepath.Join(filepath.Dir(self), wxcExecutableName)
		if info, statErr := os.Stat(sibling); statErr == nil && !info.IsDir() {
			return sibling, nil
		}
	}
	path, err := exec.LookPath(wxcExecutableName)
	if err != nil {
		return "", errors.New("wxc-exec.exe is not installed (Windows ProcessContainer sandbox unavailable)")
	}
	return path, nil
}

func detectHostCapabilities() Capabilities {
	outer, outerReason := DetectOuterSandbox()
	state := wxcProbeOnce()
	if !state.available {
		return Capabilities{
			Backend:            "wxc-exec",
			Available:          false,
			UnavailableCause:   state.cause,
			NetworkEnforcement: "none",
			OuterSandbox:       outer,
			OuterSandboxReason: outerReason,
			Detail:             state.cause,
		}
	}
	detail := "wxc-exec ProcessContainer"
	if state.version != "" {
		detail += " " + state.version
	}
	return Capabilities{
		Backend:            "wxc-exec",
		Available:          true,
		Modes:              []SandboxMode{SandboxWorkspaceWrite, SandboxReadOnly, SandboxOff},
		NetworkEnforcement: "full",
		NetworkDetail:      "Windows ProcessContainer network policy",
		SocketIsolation:    "process-container",
		OuterSandbox:       outer,
		OuterSandboxReason: outerReason,
		Detail:             detail,
	}
}

func configureSandbox(cmd *exec.Cmd, dir string, sandbox Sandbox) error {
	switch sandbox.Mode {
	case SandboxOff:
		return nil
	case SandboxReadOnly, SandboxWorkspaceWrite:
		return wrapWXCCommand(cmd, dir, sandbox)
	}
	return fmt.Errorf("runner: unsupported Windows sandbox mode %q", sandbox.Mode)
}

func wrapWXCCommand(cmd *exec.Cmd, dir string, sandbox Sandbox) error {
	network, err := normalizeNetworkMode(sandbox.Network)
	if err != nil {
		return err
	}
	state := wxcProbeOnce()
	if !state.available {
		if network == NetworkDeny {
			return errors.New("runner: Windows network deny requires wxc-exec ProcessContainer")
		}
		return nil
	}
	var readonly []string
	if cmd.Dir != "" {
		readonly = []string{cmd.Dir}
	}
	policy, err := buildWXCPolicy(sandbox, readonly, true)
	if err != nil {
		return err
	}
	data, err := encodeWXCPolicy(policy)
	if err != nil {
		return err
	}
	policyPath, err := writeWXCPolicyFile(dir, data)
	if err != nil {
		return err
	}
	args := []string{state.exePath, "--policy", policyPath, "--"}
	args = append(args, cmd.Args...)
	cmd.Path = state.exePath
	cmd.Args = args
	if cmd.SysProcAttr != nil {
		cmd.SysProcAttr.CmdLine = ""
	}
	return nil
}

func writeWXCPolicyFile(dir string, data []byte) (string, error) {
	if dir != "" {
		path := filepath.Join(dir, "wxc-policy.json")
		if err := writeAtomic(path, data, 0o600); err != nil {
			return "", fmt.Errorf("runner: write wxc policy: %w", err)
		}
		return path, nil
	}
	tmp, err := os.CreateTemp("", "dalgona-wxc-policy-*.json")
	if err != nil {
		return "", fmt.Errorf("runner: create wxc policy: %w", err)
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("runner: write wxc policy: %w", err)
	}
	return name, nil
}

func execSandboxed(_ string, _ []string) error {
	return fmt.Errorf("runner: nested sandbox exec is unsupported")
}

func syncFilesystem(string) error { return nil }
