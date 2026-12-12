package tui

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type policyCaller struct {
	fakeCaller
	policy    string
	sandbox   string
	effective string
	readMode  string
}

func (f *policyCaller) Call(ctx context.Context, method string, params, result any) error {
	if out, ok := result.(*rpc.ThreadReadResponse); ok {
		f.calls = append(f.calls, callRecord{method: method, params: params})
		out.Thread.ID = params.(rpc.ThreadReadParams).ThreadID
		out.EffectiveSandbox = &rpc.EffectiveSandbox{Mode: f.readMode}
		return nil
	}
	if out, ok := result.(*rpc.ThreadResumeResponse); ok {
		f.calls = append(f.calls, callRecord{method: method, params: params})
		out.ApprovalPolicy = f.policy
		out.Sandbox.Type = f.sandbox
		if f.effective != "" {
			out.EffectiveSandbox = &rpc.EffectiveSandbox{Mode: f.effective}
		}
		out.Thread = rpc.Thread{ID: "t1", Name: "resumed"}
		return nil
	}
	return f.fakeCaller.Call(ctx, method, params, result)
}

func bandItem(m model, id string) string {
	left, right := m.bandSegments()
	for _, segment := range append(left, right...) {
		if segment.id == id {
			return segment.text
		}
	}
	return ""
}

func TestNewThreadLeavesApprovalToConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ mode, policy string }{
		{"", ""},
		{"ask", "untrusted"},
		{"auto", "on-request"},
		{"yolo", "never"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m := newTestModel(caller, Options{Approval: tc.mode})
			m.startThread()()
			params, ok := caller.calls[0].params.(rpc.ThreadStartParams)
			if !ok || params.ApprovalPolicy != tc.policy {
				t.Fatalf("thread/start approvalPolicy = %q, want %q for mode %q", params.ApprovalPolicy, tc.policy, tc.mode)
			}
		})
	}
}

func TestNewThreadShowsServerApproval(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{ApprovalPolicy: "untrusted", Thread: rpc.Thread{ID: "t1"}}})
	if got := bandItem(m, "approval"); got != "?" {
		t.Fatalf("approval item = %q, want ? for the configured ask mode", got)
	}
}

func TestResumedThreadShowsServerApproval(t *testing.T) {
	t.Parallel()
	m := newTestModel(&policyCaller{policy: "never"}, Options{})
	m, _ = drive(t, m, m.resumeThread("t1")())
	if got := bandItem(m, "approval"); got != "!" {
		t.Fatalf("approval item = %q, want ! for the configured yolo mode", got)
	}
}

func TestResumedThreadShowsServerSandbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ option, server, want string }{
		{"workspace-write", "dangerFullAccess", "\u2298"},
		{"off", "workspaceWrite", "\u22a1"},
		{"off", "", "\u2298"},
	} {
		m := newTestModel(&policyCaller{sandbox: tc.server}, Options{Sandbox: tc.option})
		m, _ = drive(t, m, m.resumeThread("t1")())
		if got := bandItem(m, "sandbox"); got != tc.want {
			t.Fatalf("sandbox item = %q after a resume that reports %q over option %q, want %q", got, tc.server, tc.option, tc.want)
		}
	}
}

func TestYoloStartKeepsRequestedSandboxForLaterTurns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ mode, start, turn, glyph string }{
		{"workspace-write", "workspace-write", "workspaceWrite", "\u22a1"},
		{"read-only", "read-only", "readOnly", "\u22a0"},
		{"off", "danger-full-access", "dangerFullAccess", "\u2298"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			caller := &policyCaller{policy: "never", sandbox: "dangerFullAccess", effective: "off"}
			m := newTestModel(caller, Options{Approval: "yolo", Sandbox: tc.mode})
			m = runCommand(t, m, m.startThread(), "missing thread/start")
			if got := caller.calls[0].params.(rpc.ThreadStartParams).Sandbox; got != tc.start {
				t.Fatalf("thread/start sandbox = %q, want %q", got, tc.start)
			}
			if got := bandItem(m, "sandbox"); got != "\u2298" || m.legendSandboxValue() != "off" {
				t.Fatalf("yolo sandbox = %q (%s), want off", got, m.legendSandboxValue())
			}
			m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
			m = runCommand(t, m, cmd, "missing approval change")
			if got := bandItem(m, "sandbox"); got != tc.glyph {
				t.Fatalf("ask sandbox = %q, want %q", got, tc.glyph)
			}
			_ = submitPromptText(t, m, "after yolo")
			requireTurnOverrides(t, caller.calls[len(caller.calls)-1], "", "untrusted", tc.turn)
		})
	}
}

func TestYoloResumeInheritsMaskedSandboxUntilExplicitSelection(t *testing.T) {
	t.Parallel()
	caller := &policyCaller{policy: "never", sandbox: "dangerFullAccess", effective: "off"}
	m := newTestModel(caller, Options{ThreadID: "t1", Sandbox: "workspace-write"})
	m = runCommand(t, m, m.startThread(), "missing thread/resume")
	if got := bandItem(m, "sandbox"); got != "\u2298" {
		t.Fatalf("resumed yolo sandbox = %q, want off", got)
	}
	for _, policy := range []string{"untrusted", "on-request"} {
		next, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
		m = runCommand(t, next, cmd, "missing approval change")
		params := m.promptStart(textInput("inherit"))
		if params.ApprovalPolicy != policy || params.SandboxPolicy != nil {
			t.Fatalf("turn after yolo = %+v, want %s with inherited sandbox", params, policy)
		}
	}
	m.input.composer.SetValue("/sandbox off")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	_ = submitPromptText(t, m, "explicitly off")
	requireTurnOverrides(t, caller.calls[len(caller.calls)-1], "", "on-request", "dangerFullAccess")
}

func TestYoloResumeRefreshesInheritedSandboxStatus(t *testing.T) {
	t.Parallel()
	caller := &policyCaller{policy: "never", sandbox: "dangerFullAccess", effective: "off", readMode: "read-only"}
	m := newTestModel(caller, Options{ThreadID: "t1"})
	m = runCommand(t, m, m.startThread(), "missing thread/resume")
	m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	m = runCommand(t, m, cmd, "missing approval change")
	m.input.composer.SetValue("inherit read-only")
	m, cmd = drive(t, m, m.submitPrompt()())
	requireTurnOverrides(t, caller.calls[len(caller.calls)-1], "", "untrusted", "")
	m = runCommand(t, m, cmd, "missing sandbox status refresh")
	if got := bandItem(m, "sandbox"); got != "\u22a0" || m.legendSandboxValue() != "read-only" {
		t.Fatalf("inherited sandbox = %q (%s), want read-only", got, m.legendSandboxValue())
	}
	if params := m.promptStart(textInput("next")); params.SandboxPolicy != nil {
		t.Fatalf("status refresh became an override: %+v", params.SandboxPolicy)
	}
}

func TestNewThreadShowsReportedOffSandboxWhileKeepingRequest(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{Approval: "auto", Sandbox: "read-only"})
	m, _ = drive(t, m, resultMsg{op: "capabilities", err: errors.New("capabilities read failed")})
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{
		ApprovalPolicy:   "on-request",
		Sandbox:          rpc.SandboxPolicy{Type: "dangerFullAccess"},
		EffectiveSandbox: &rpc.EffectiveSandbox{Mode: "off", OuterSandbox: true},
		Thread:           rpc.Thread{ID: "t1"},
	}})
	if got := bandItem(m, "sandbox"); got != "\u2298 outer" || m.legendSandboxValue() != "off" {
		t.Fatalf("sandbox = %q (%s) after an unmasked off report, want off", got, m.legendSandboxValue())
	}
	_ = submitPromptText(t, m, "keep read-only")
	requireTurnOverrides(t, caller.calls[len(caller.calls)-1], "", "on-request", "readOnly")
}

func TestSandboxRefreshFollowsApprovalSubmittedWithTurn(t *testing.T) {
	t.Parallel()
	for name, submit := range map[string]func(*model) tea.Cmd{
		"send": func(m *model) tea.Cmd {
			m.input.composer.SetValue("yolo turn")
			return m.submitPrompt()
		},
		"followup": func(m *model) tea.Cmd {
			m.queue = []followup{{text: "yolo turn"}}
			return m.startQueuedFollowup()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			caller := &policyCaller{policy: "never", sandbox: "dangerFullAccess", effective: "off", readMode: "off"}
			m := newTestModel(caller, Options{ThreadID: "t1"})
			m = runCommand(t, m, m.startThread(), "missing thread/resume")
			yolo := submit(&m)
			if yolo == nil {
				t.Fatal("yolo turn sent no command")
			}
			m, cycle := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
			m = runCommand(t, m, cycle, "missing approval change")
			m, refresh := drive(t, m, yolo())
			if refresh != nil {
				m, _ = drive(t, m, refresh())
			}
			m, _ = drive(t, m, turnCompleted("completed"))
			caller.readMode = "read-only"
			m.input.composer.SetValue("first ask turn")
			ask := m.submitPrompt()
			if ask == nil {
				t.Fatal("ask turn sent no command")
			}
			m, refresh = drive(t, m, ask())
			requireTurnOverrides(t, caller.calls[len(caller.calls)-1], "", "untrusted", "")
			m = runCommand(t, m, refresh, "first ask acceptance skipped the sandbox status refresh")
			if got := bandItem(m, "sandbox"); got != "\u22a0" || m.legendSandboxValue() != "read-only" {
				t.Fatalf("sandbox = %q (%s) after the first ask turn, want read-only", got, m.legendSandboxValue())
			}
		})
	}
}
