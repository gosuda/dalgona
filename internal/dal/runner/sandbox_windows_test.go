//go:build windows

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWindowsCapabilitiesHonestReport(t *testing.T) {
	caps := HostCapabilities()
	if caps.Backend != "wxc-exec" {
		t.Fatalf("Backend = %q, want wxc-exec", caps.Backend)
	}
	if caps.Available && caps.UnavailableCause != "" {
		t.Fatalf("available capabilities reported cause %q", caps.UnavailableCause)
	}
	if !caps.Available && caps.UnavailableCause == "" {
		t.Fatal("unavailable capabilities reported empty cause")
	}
}

func TestWindowsConfigureSandboxOffAndUnknownMode(t *testing.T) {
	cmd := exec.Command("cmd", "/C", "exit", "0")
	if err := configureSandbox(cmd, "", Sandbox{Mode: SandboxOff}); err != nil {
		t.Fatalf("off mode error = %v", err)
	}
	if err := configureSandbox(cmd, "", Sandbox{Mode: SandboxMode("invalid")}); err == nil {
		t.Fatal("configureSandbox accepted unknown mode")
	}
}

func TestWindowsNetworkDenyFailsClosedWithoutWXC(t *testing.T) {
	if HostCapabilities().Available {
		t.Skip("wxc-exec ProcessContainer is installed on this host")
	}
	cmd := exec.Command("cmd", "/C", "exit", "0")
	err := configureSandbox(cmd, t.TempDir(), Sandbox{
		Mode:    SandboxWorkspaceWrite,
		Network: NetworkDeny,
	})
	if err == nil {
		t.Fatal("network deny succeeded without wxc-exec")
	}
}

func TestWindowsTerminalCommandNeverWritesPolicyToWorkspaceDir(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	runsDir := filepath.Join(base, "runs")
	for _, dir := range []string{workDir, runsDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	spec := TerminalSpec{
		Dir:     workDir,
		Env:     os.Environ(),
		Sandbox: Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{workDir}},
		Columns: 80,
		Rows:    24,
	}
	prep, err := terminalCommand(spec, spec.Env, runsDir)
	if err != nil {
		t.Fatal(err)
	}
	if entries, readErr := os.ReadDir(workDir); readErr != nil || len(entries) != 0 {
		t.Fatalf("workspace polluted with policy files: %v (%v)", entries, readErr)
	}
	runCleanup(prep.cleanup)
	if entries, readErr := os.ReadDir(runsDir); readErr != nil || len(entries) != 0 {
		t.Fatalf("runsDir leaked terminal sandbox dir: %v (%v)", entries, readErr)
	}
}

func TestWindowsWriteWXCPolicyFileUsesTargetDir(t *testing.T) {
	policyDir := t.TempDir()
	path, err := writeWXCPolicyFile(policyDir, []byte(`{"version":2}`))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(policyDir, "wxc-policy.json")
	if path != want {
		t.Fatalf("policy path = %q, want %q", path, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("stat policy file: %v", err)
	}
}
