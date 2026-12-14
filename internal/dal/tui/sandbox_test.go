package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type sandboxCapsCaller struct {
	fakeCaller
	caps *rpc.SandboxCapabilities
}

func (c *sandboxCapsCaller) Call(ctx context.Context, method string, params, result any) error {
	if method == "dalgona/capabilities/read" {
		c.calls = append(c.calls, callRecord{method: method, params: params})
		if out, ok := result.(*rpc.Capabilities); ok {
			out.Sandbox = c.caps
		}
		return nil
	}
	return c.fakeCaller.Call(ctx, method, params, result)
}

func runSlash(t *testing.T, m model, line string) model {
	t.Helper()
	m.input.composer.SetValue(line)
	return runCommand(t, m, m.submitPrompt(), line+" sent no command")
}

func TestSandboxSlashModeSwitchesThreadWithoutWritingSettings(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := humaneModel(t, caller, t.TempDir())
	m.conn.threadOpen = true
	m.thread.sandbox = "workspace-write"

	for _, tc := range []struct {
		arg      string
		wantMode string
		wantType string
	}{
		{"read-only", "read-only", "readOnly"},
		{"off", "off", "dangerFullAccess"},
		{"workspace-write", "workspace-write", "workspaceWrite"},
	} {
		m.input.composer.SetValue("/sandbox " + tc.arg)
		var cmd tea.Cmd
		m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
		if cmd != nil {
			m = runCommand(t, m, cmd, "/sandbox "+tc.arg)
		}
		if m.thread.sandbox != tc.wantMode {
			t.Fatalf("sandbox after /sandbox %s = %q, want %q", tc.arg, m.thread.sandbox, tc.wantMode)
		}
		m = submitPromptText(t, m, "turn for "+tc.arg)
		last := caller.calls[len(caller.calls)-1]
		requireTurnOverrides(t, last, "", "", tc.wantType)
		m.thread.state = stateIdle
		m.thread.turnID = ""
	}

	for _, call := range caller.calls {
		if call.method == "config/value/write" || call.method == "config/batchWrite" {
			t.Fatalf("/sandbox mutated settings via %s: %#v", call.method, call.params)
		}
	}
}

func TestSandboxSlashInvalidModePreservesCurrentMode(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := humaneModel(t, caller, t.TempDir())
	m.thread.sandbox = "read-only"

	m.input.composer.SetValue("/sandbox bogus")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.thread.sandbox != "read-only" {
		t.Fatalf("sandbox = %q, want read-only preserved", m.thread.sandbox)
	}
	for _, want := range []string{"unknown sandbox mode", "read-only", "workspace-write", "off"} {
		if !strings.Contains(m.notice, want) {
			t.Fatalf("notice = %q, want %q", m.notice, want)
		}
	}
}

func TestSandboxSlashInspectShowsEffectiveStateAndCapabilities(t *testing.T) {
	t.Parallel()
	caller := &sandboxCapsCaller{
		caps: &rpc.SandboxCapabilities{
			Backend:            "landlock",
			Available:          true,
			NetworkEnforcement: "none",
			OuterSandbox:       true,
			OuterSandboxReason: "/.dockerenv",
		},
	}
	m := humaneModel(t, caller, t.TempDir())
	m.thread.sandbox = "read-only"
	m.thread.effectiveSandbox = &rpc.EffectiveSandbox{
		Mode:          "read-only",
		Network:       "deny",
		NetworkDetail: "no netns",
		WritableRoots: []string{"/work", "/tmp"},
		SkippedRoots:  []rpc.SkippedRoot{{Path: "/missing", Reason: "not found"}},
		OuterSandbox:  true,
	}

	m = runSlash(t, m, "/sandbox")
	if len(caller.calls) != 1 || caller.calls[0].method != "dalgona/capabilities/read" {
		t.Fatalf("calls = %#v, want dalgona/capabilities/read", caller.calls)
	}
	if len(m.out.entries) == 0 {
		t.Fatal("expected sandbox inspect entry in m.out.entries")
	}
	view := m.out.entries[len(m.out.entries)-1].text
	for _, want := range []string{
		"sandbox mode: read-only",
		"backend: landlock (available)",
		"network: deny (no netns)",
		"writable roots: /work, /tmp",
		"skipped roots: /missing (not found)",
		"outer sandbox: yes (/.dockerenv)",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("inspect output missing %q:\n%s", want, view)
		}
	}
}

func TestBandShowsNeutralOuterSandboxIndicator(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.thread.sandbox = "workspace-write"
	if got := bandItem(m, "sandbox"); got != "\u22a1" {
		t.Fatalf("sandbox item without outer sandbox = %q, want %q", got, "\u22a1")
	}
	m.conn.sandboxCaps = &rpc.SandboxCapabilities{Backend: "landlock", Available: true, OuterSandbox: true}
	if got := bandItem(m, "sandbox"); got != "\u22a1 outer" {
		t.Fatalf("sandbox item with outer sandbox = %q, want %q", got, "\u22a1 outer")
	}
	m.thread.sandbox = "read-only"
	if got := bandItem(m, "sandbox"); got != "\u22a0 outer" {
		t.Fatalf("read-only sandbox item with outer sandbox = %q, want %q", got, "\u22a0 outer")
	}
	m.screen.iconsSetting = "nerd"
	if got := bandItem(m, "sandbox"); got != "\U000f0341 outer" {
		t.Fatalf("nerd read-only sandbox item = %q, want %q", got, "\U000f0341 outer")
	}
}

func TestApprovalDetailsShowsEscalatedNotice(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	lines := m.approvalDetails(approval{command: "rm -rf /tmp/x", cwd: "/work", escalated: true}, false)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "Escalated: this command runs outside the harness sandbox.") {
		t.Fatalf("approval details missing escalated notice:\n%s", joined)
	}
	plain := strings.Join(m.approvalDetails(approval{command: "ls", cwd: "/work"}, false), "\n")
	if strings.Contains(plain, "Escalated:") {
		t.Fatalf("non-escalated approval should not contain escalated notice:\n%s", plain)
	}
}

func TestSandboxFallbackSurfacedInStatusDetails(t *testing.T) {
	t.Parallel()
	choice := "accept"
	m := bandModel("/work/ws")
	m.thread.sandbox = "off"
	m.thread.sandboxFallback = &rpc.SandboxFallback{Cause: "landlock unavailable", Choice: &choice}
	inspect := strings.Join(m.sandboxInspectLines(), "\n")
	if !strings.Contains(inspect, "sandbox fallback: landlock unavailable (accept)") {
		t.Fatalf("inspect missing sandbox fallback:\n%s", inspect)
	}
	_, val := m.legendIconValue(segment{id: "sandbox", text: "\u2298"})
	if !strings.Contains(val, "fallback: landlock unavailable (accept)") {
		t.Fatalf("legend value = %q, want fallback detail", val)
	}
}
