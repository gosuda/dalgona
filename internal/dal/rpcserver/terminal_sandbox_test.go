//go:build unix

package rpcserver

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

const policyShell = "/bin/policy-shell"

type policyRunner struct {
	*runner.Local
	specs chan runner.TerminalSpec
}

func (p *policyRunner) OpenTerminal(_ context.Context, spec runner.TerminalSpec) (runner.Terminal, error) {
	p.specs <- spec
	proc := newScriptedTerminal()
	proc.launch = runner.TerminalLaunch{Shell: policyShell, Sandbox: spec.Sandbox.Mode}
	return proc, nil
}

func TestTerminalOpenRunsUnderTheThreadSandbox(t *testing.T) {
	cases := []struct {
		name     string
		approval config.Approval
		sandbox  config.SandboxMode
		cause    string
		want     runner.SandboxMode
	}{
		{"workspace write", config.ApprovalAuto, config.SandboxWorkspaceWrite, "", runner.SandboxWorkspaceWrite},
		{"off", config.ApprovalAuto, config.SandboxOff, "", runner.SandboxOff},
		{"yolo", config.ApprovalYolo, config.SandboxWorkspaceWrite, "", runner.SandboxOff},
		{"cannot sandbox", config.ApprovalAuto, config.SandboxWorkspaceWrite, sandboxCause, runner.SandboxOff},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr, specs := newPolicyTerminalRig(t, tc.approval, tc.sandbox, tc.cause)
			opened := tr.open(80, 24)
			requireThreadSandbox(t, <-specs, tc.want, tr.r.cwd)
			if opened.Launch.Shell != policyShell || opened.Launch.Sandbox != string(tc.want) {
				t.Fatalf("open reported launch %+v, want shell %q under %q", opened.Launch, policyShell, tc.want)
			}
			viewer := tr.attach(tr.c, tr.workspaceID, opened.Identity.TerminalID, "read")
			if viewer.Launch != opened.Launch {
				t.Fatalf("attach reported launch %+v, want %+v", viewer.Launch, opened.Launch)
			}
		})
	}
}

func requireThreadSandbox(t *testing.T, spec runner.TerminalSpec, want runner.SandboxMode, cwd string) {
	t.Helper()
	if spec.Sandbox.Mode != want {
		t.Fatalf("terminal started under %q, want the thread's exec sandbox %q", spec.Sandbox.Mode, want)
	}
	if want == runner.SandboxWorkspaceWrite && !slices.Contains(spec.Sandbox.WritableRoots, cwd) {
		t.Fatalf("writable roots %q omit the thread cwd %q", spec.Sandbox.WritableRoots, cwd)
	}
}

func newPolicyTerminalRig(t *testing.T, approval config.Approval, sandbox config.SandboxMode, cause string) (*terminalRig, chan runner.TerminalSpec) {
	t.Helper()
	r := newRig(t, approval)
	r.cfg.Config.Sandbox = config.SandboxConfig{Mode: sandbox}
	r.cfg.SandboxCapabilities = func() runner.Capabilities {
		return runner.Capabilities{Backend: "test", Available: cause == "", UnavailableCause: cause, NetworkEnforcement: "none"}
	}
	specs := make(chan runner.TerminalSpec, 1)
	r.cfg.Runner = func(_ context.Context, id, _ string) (runner.Runner, error) {
		local, err := runner.NewLocal(filepath.Join(r.home, "sessions", id, "runs"))
		if err != nil {
			return nil, err
		}
		return &policyRunner{Local: local, specs: specs}, nil
	}
	r.openHost()
	host := NewTerminalHost(transcriptEngine)
	c := r.connectNative(ServeOptions{Terminals: host})
	tr := &terminalRig{t: t, r: r, host: host, c: c, threadID: c.startThread(r)}
	tr.workspaceID = tr.openWorkspace(c)
	t.Cleanup(func() {
		for _, term := range host.all() {
			term.release()
		}
	})
	return tr, specs
}
