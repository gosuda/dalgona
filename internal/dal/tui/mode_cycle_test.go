package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func requireApprovalWrite(t *testing.T, call callRecord, policy string) {
	t.Helper()
	if call.method != "config/value/write" {
		t.Fatalf("method = %q, want config/value/write", call.method)
	}
	params, ok := call.params.(rpc.ConfigValueWriteParams)
	if !ok {
		t.Fatalf("params type = %T, want rpc.ConfigValueWriteParams", call.params)
	}
	want := rpc.ConfigValueWriteParams{KeyPath: "approval_policy", MergeStrategy: "replace", Value: policy}
	if params != want {
		t.Fatalf("params = %#v, want %#v", params, want)
	}
}

func requireTurnOverrides(t *testing.T, call callRecord, effort, policy, sandbox string) {
	t.Helper()
	if call.method != "turn/start" {
		t.Fatalf("method = %q, want turn/start", call.method)
	}
	params, ok := call.params.(rpc.TurnStartParams)
	if !ok {
		t.Fatalf("params type = %T, want rpc.TurnStartParams", call.params)
	}
	gotSandbox := ""
	if params.SandboxPolicy != nil {
		gotSandbox = params.SandboxPolicy.Type
	}
	if params.Effort != effort || params.ApprovalPolicy != policy || gotSandbox != sandbox {
		t.Fatalf("turn/start overrides = (effort=%q approval=%q sandbox=%q), want (%q %q %q)", params.Effort, params.ApprovalPolicy, gotSandbox, effort, policy, sandbox)
	}
}

func submitPromptText(t *testing.T, m model, text string) model {
	t.Helper()
	m.input.composer.SetValue(text)
	return runCommand(t, m, m.submitPrompt(), "submitPrompt sent no command")
}

func TestCycleApprovalModePersistsApprovalAndLeavesSandboxUntouched(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := humaneModel(t, caller, t.TempDir())
	m.conn.threadOpen = true
	m.thread.approvalMode = "ask"
	m.thread.sandbox = "workspace-write"
	m.setPref("approval", "ask")

	m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	m = runCommand(t, m, cmd, "shift+tab ask->auto sent no command")
	requireApprovalWrite(t, caller.calls[0], "on-request")
	if m.prefs["approval"] != "auto" {
		t.Fatalf("prefs[approval] = %q, want auto", m.prefs["approval"])
	}
	if m.thread.sandbox != "workspace-write" {
		t.Fatalf("sandbox = %q, want workspace-write unchanged", m.thread.sandbox)
	}

	m = submitPromptText(t, m, "first turn")
	requireTurnOverrides(t, caller.calls[1], "", "on-request", "workspaceWrite")

	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	m, cmd = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	m = runCommand(t, m, cmd, "shift+tab auto->yolo sent no command")
	requireApprovalWrite(t, caller.calls[2], "never")
	if m.prefs["approval"] != "yolo" {
		t.Fatalf("prefs[approval] = %q, want yolo", m.prefs["approval"])
	}
	if m.thread.sandbox != "workspace-write" {
		t.Fatalf("sandbox = %q after yolo cycle, want workspace-write unchanged", m.thread.sandbox)
	}

	m.queue = []followup{{text: "queued followup"}}
	m = runCommand(t, m, m.startQueuedFollowup(), "startQueuedFollowup sent no command")
	requireTurnOverrides(t, caller.calls[3], "", "never", "workspaceWrite")
}

func TestCycleApprovalFailureRollsBackAndPreservesPrefs(t *testing.T) {
	t.Parallel()
	caller := &rejectingCaller{reject: "config/value/write"}
	m := humaneModel(t, caller, t.TempDir())
	m.conn.threadOpen = true
	m.thread.approvalMode = "auto"
	m.thread.sandbox = "workspace-write"
	m.setPref("approval", "ask")

	m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	if m.thread.approvalMode != "yolo" || m.thread.sandbox != "workspace-write" {
		t.Fatalf("optimistic mode = %q/%q, want yolo/workspace-write", m.thread.approvalMode, m.thread.sandbox)
	}
	m = runCommand(t, m, cmd, "shift+tab mode cycle sent no command")
	if m.thread.approvalMode != "auto" || m.thread.sandbox != "workspace-write" {
		t.Fatalf("rolled back mode = %q/%q, want auto/workspace-write", m.thread.approvalMode, m.thread.sandbox)
	}
	if m.prefs["approval"] != "ask" {
		t.Fatalf("prefs[approval] = %q, want ask", m.prefs["approval"])
	}
	if !strings.Contains(m.notice, "Mode change failed: disk full") {
		t.Fatalf("notice = %q, want Mode change failed: disk full", m.notice)
	}
	_ = submitPromptText(t, m, "after failure")
	requireTurnOverrides(t, caller.calls[1], "", "on-request", "workspaceWrite")
}

func TestCycleEffortFailureRollsBack(t *testing.T) {
	t.Parallel()
	caller := &rejectingCaller{reject: "config/value/write"}
	m := humaneModel(t, caller, t.TempDir())
	m.conn.threadOpen = true
	m.thread.modelName = "gpt-test"
	m.thread.effort = "low"
	m.thread.levels = map[string][]string{"gpt-test": {"low", "medium", "high"}}

	m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	if m.thread.effort != "medium" {
		t.Fatalf("optimistic effort = %q, want medium", m.thread.effort)
	}
	m = runCommand(t, m, cmd, "shift+tab effort cycle sent no command")
	if m.thread.effort != "low" {
		t.Fatalf("rolled back effort = %q, want low", m.thread.effort)
	}
	if !strings.Contains(m.notice, "Mode change failed: disk full") {
		t.Fatalf("notice = %q, want Mode change failed: disk full", m.notice)
	}
	_ = submitPromptText(t, m, "after effort failure")
	requireTurnOverrides(t, caller.calls[1], "low", "", "workspaceWrite")
}

func TestCycleModeIgnoresStaleErrorAfterNewerCycleOrThreadSwitch(t *testing.T) {
	t.Parallel()
	caller := &rejectingCaller{reject: "config/value/write"}
	m := humaneModel(t, caller, t.TempDir())
	m.thread.approvalMode = "auto"
	m.thread.sandbox = "workspace-write"

	m, firstCmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	m, _ = drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	m, _ = drive(t, m, firstCmd())
	if m.thread.approvalMode != "ask" || m.thread.sandbox != "workspace-write" {
		t.Fatalf("stale error overwrote newer cycle: %q/%q", m.thread.approvalMode, m.thread.sandbox)
	}

	m, switchCmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	m.thread.id = "t2"
	m.thread.approvalMode = "yolo"
	m.thread.sandbox = "off"
	m, _ = drive(t, m, switchCmd())
	if m.thread.approvalMode != "yolo" || m.thread.sandbox != "off" {
		t.Fatalf("previous-thread error overwrote t2: %q/%q", m.thread.approvalMode, m.thread.sandbox)
	}
}

func TestTurnStartCarriesCycledEffortAndOmitsDefaultSentinel(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := humaneModel(t, caller, t.TempDir())
	m.conn.threadOpen = true
	m.thread.modelName = "gpt-test"
	m.thread.effort = "low"
	m.thread.levels = map[string][]string{"gpt-test": {"low", "high"}}

	m, cmd := drive(t, m, press(tea.KeyTab, tea.ModShift, ""))
	m = runCommand(t, m, cmd, "shift+tab effort cycle sent no command")
	m = submitPromptText(t, m, "cycled effort")
	requireTurnOverrides(t, caller.calls[1], "high", "", "workspaceWrite")

	m.thread.effort = "default"
	params := m.promptStart(textInput("plain"))
	if params.Effort != "" {
		t.Fatalf("default sentinel Effort = %q, want empty", params.Effort)
	}
}
