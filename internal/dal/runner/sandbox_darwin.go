//go:build darwin

package runner

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const sandboxExec = "/usr/bin/sandbox-exec"

func detectHostCapabilities() Capabilities {
	outer, outerReason := DetectOuterSandbox()
	info, err := os.Stat(sandboxExec)
	if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return Capabilities{
			Backend:            "seatbelt",
			Available:          false,
			UnavailableCause:   "/usr/bin/sandbox-exec is missing",
			NetworkEnforcement: "none",
			OuterSandbox:       outer,
			OuterSandboxReason: outerReason,
			Detail:             "/usr/bin/sandbox-exec is missing",
		}
	}
	return Capabilities{
		Backend:            "seatbelt",
		Available:          true,
		Modes:              []SandboxMode{SandboxWorkspaceWrite, SandboxReadOnly, SandboxOff},
		NetworkEnforcement: "full",
		NetworkDetail:      "Seatbelt (deny network*)",
		SocketIsolation:    "seatbelt-unix-socket",
		OuterSandbox:       outer,
		OuterSandboxReason: outerReason,
		Detail:             sandboxExec,
	}
}

func configureSandbox(cmd *exec.Cmd, _ string, sandbox Sandbox) error {
	switch sandbox.Mode {
	case SandboxOff:
		return nil
	case SandboxReadOnly, SandboxWorkspaceWrite:
		return wrapSeatbelt(cmd, sandbox)
	}
	return fmt.Errorf("unsupported macOS sandbox mode %q", sandbox.Mode)
}

func wrapSeatbelt(cmd *exec.Cmd, sandbox Sandbox) error {
	network, err := normalizeNetworkMode(sandbox.Network)
	if err != nil {
		return err
	}
	if !HostCapabilities().Available {
		if network == NetworkDeny {
			return errors.New("network deny requires Seatbelt")
		}
		return nil
	}
	denied, err := deniedSocketSpellings(sandbox.DeniedSockets, filepath.EvalSymlinks)
	if err != nil {
		return err
	}
	profile, err := buildSeatbeltProfile(sandbox, denied)
	if err != nil {
		return err
	}
	args := []string{sandboxExec, "-p", profile, "--"}
	args = append(args, cmd.Args...)
	cmd.Path = sandboxExec
	cmd.Args = args
	return nil
}

func execSandboxed(_ string, _ []string) error {
	return fmt.Errorf("runner: unexpected nested shim on macOS")
}

func syncFilesystem(string) error { return nil }
