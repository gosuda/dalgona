package runner

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func childEnvironment(t *testing.T, env []string) []string {
	t.Helper()
	cmd := exec.Command("env")
	cmd.Env = env
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(output)), "\n")
}

func TestRunnerEnvironment_stripsHomeWhenSandboxed(t *testing.T) {
	base := []string{"PATH=/usr/bin", "DALGONA_HOME=/secret/home", "DAL_HOME=/secret/dal", "HOME=/root"}
	env, err := runnerEnvironment(base, "/tmp/work", Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{"/tmp/work"}})
	if err != nil {
		t.Fatal(err)
	}
	child := childEnvironment(t, env)
	for _, item := range child {
		if strings.HasPrefix(item, "DALGONA_HOME=") || strings.HasPrefix(item, "DAL_HOME=") {
			t.Fatalf("home leaked into sandboxed child: %q", item)
		}
	}
	if !slices.Contains(child, "HOME=/root") {
		t.Fatalf("HOME must stay in sandboxed child environment: %q", child)
	}
}

func TestRunnerEnvironment_keepsHomeWhenUnsandboxed(t *testing.T) {
	base := []string{"PATH=/usr/bin", "DALGONA_HOME=/secret/home", "DAL_HOME=/secret/dal"}
	env, err := runnerEnvironment(base, "/tmp/work", Sandbox{Mode: SandboxOff})
	if err != nil {
		t.Fatal(err)
	}
	child := childEnvironment(t, env)
	for _, want := range []string{"DALGONA_HOME=/secret/home", "DAL_HOME=/secret/dal"} {
		if !slices.Contains(child, want) {
			t.Fatalf("off-mode child lost %q: %q", want, child)
		}
	}
}

func TestCommandEnvironment_hidesSocketFromCommand(t *testing.T) {
	base := []string{"PATH=/usr/bin", "DALGONA_HOME=/secret/home", "HOME=/root"}
	env, err := runnerEnvironment(base, "/tmp/work", Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{"/tmp/work"}, DeniedSockets: []string{"/secret/home/dalgona.sock"}})
	if err != nil {
		t.Fatal(err)
	}
	child := childEnvironment(t, commandEnvironment(env))
	for _, want := range []string{"PATH=/usr/bin", "HOME=/root"} {
		if !slices.Contains(child, want) {
			t.Fatalf("child lost %q: %q", want, child)
		}
	}
	for _, item := range child {
		if strings.HasPrefix(item, "DALGONA_SANDBOX_DENIED=") || strings.Contains(item, "dalgona.sock") {
			t.Fatalf("denied socket leaked into child: %q", item)
		}
	}
}

func TestTerminalCommand_stripsShimVarsInNonShimShell(t *testing.T) {
	dir := t.TempDir()
	base := []string{
		"PATH=/usr/bin",
		"SHELL=/bin/sh",
		"DALGONA_SANDBOX_DENIED=[\"/secret/dalgona.sock\"]",
		"DALGONA_SANDBOX_MODE=workspace-write",
		"DALGONA_SANDBOX_ROOTS=[\"/tmp\"]",
		"DALGONA_SHIM_EXEC=1",
		"DALGONA_RUN_CWD=/tmp",
	}
	spec := TerminalSpec{
		Dir:     dir,
		Sandbox: Sandbox{Mode: SandboxOff, DeniedSockets: []string{"/secret/dalgona.sock"}},
	}
	prep, err := terminalCommand(spec, base, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runCleanup(prep.cleanup)
	for _, item := range prep.cmd.Env {
		if strings.HasPrefix(item, "DALGONA_SANDBOX_") || strings.HasPrefix(item, "DALGONA_SHIM_") || strings.HasPrefix(item, "DALGONA_RUN_CWD=") {
			t.Fatalf("non-shim terminal shell leaked runner variable: %q", item)
		}
	}
}
