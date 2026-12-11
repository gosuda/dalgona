//go:build !linux && !darwin && !windows

package runner

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
)

func detectHostCapabilities() Capabilities {
	outer, outerReason := DetectOuterSandbox()
	cause := runtime.GOOS + " has no harness sandbox"
	return Capabilities{
		Backend:            "none",
		Available:          false,
		UnavailableCause:   cause,
		NetworkEnforcement: "none",
		OuterSandbox:       outer,
		OuterSandboxReason: outerReason,
		Detail:             cause,
	}
}

func configureSandbox(_ *exec.Cmd, _ string, sandbox Sandbox) error {
	switch sandbox.Mode {
	case SandboxOff:
		return nil
	case SandboxReadOnly, SandboxWorkspaceWrite:
		network, err := normalizeNetworkMode(sandbox.Network)
		if err != nil {
			return err
		}
		if network == NetworkDeny {
			return errors.New(runtime.GOOS + " has no network sandbox")
		}
		return nil
	}
	return fmt.Errorf("unsupported sandbox mode %q", sandbox.Mode)
}

func execSandboxed(_ string, _ []string) error {
	return fmt.Errorf("runner: nested sandbox exec is unsupported")
}

func syncFilesystem(string) error { return nil }
