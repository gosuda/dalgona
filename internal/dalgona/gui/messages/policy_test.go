package messages_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
)

func TestApprovalLabels(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"ask", "Ask"},
		{"untrusted", "Ask"},
		{"auto", "Auto"},
		{"on-request", "Auto"},
		{"on-failure", "Auto"},
		{"never", "No prompts"},
		{"yolo", "No prompts"},
		{"", "Unknown"},
		{"Ask", "Unknown"},
		{"never ", "Unknown"},
		{"onRequest", "Unknown"},
		{"off", "Unknown"},
		{"server detail", "Unknown"},
	} {
		if got := messages.Approval(tc.value); got != tc.want {
			t.Errorf("Approval(%q) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestSandboxLabels(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"read-only", "Read-only"},
		{"readOnly", "Read-only"},
		{"workspace-write", "Workspace write"},
		{"workspaceWrite", "Workspace write"},
		{"workspace", "Workspace write"},
		{"off", "Off"},
		{"danger-full-access", "Off"},
		{"dangerFullAccess", "Off"},
		{"accept", "Off"},
		{"dangerously_accept", "Off"},
		{"dangerouslyAccept", "Off"},
		{"", "Unknown"},
		{"OFF", "Unknown"},
		{" read-only", "Unknown"},
		{"workspace_write", "Unknown"},
		{"dangerously-accept", "Unknown"},
		{"never", "Unknown"},
		{"server detail", "Unknown"},
	} {
		if got := messages.Sandbox(tc.value); got != tc.want {
			t.Errorf("Sandbox(%q) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestSandboxModesKeepRequestedAndEffectiveIndependent(t *testing.T) {
	for _, tc := range []struct {
		modes     messages.SandboxModes
		requested string
		effective string
	}{
		{messages.SandboxModes{Requested: "dangerFullAccess", Effective: "readOnly"}, "Requested sandbox: Off", "Effective sandbox: Read-only"},
		{messages.SandboxModes{Requested: "workspaceWrite"}, "Requested sandbox: Workspace write", "Effective sandbox: Unknown"},
		{messages.SandboxModes{Effective: "accept"}, "Requested sandbox: Unknown", "Effective sandbox: Off"},
		{messages.SandboxModes{Requested: "read_only", Effective: "workspace"}, "Requested sandbox: Unknown", "Effective sandbox: Workspace write"},
		{messages.SandboxModes{Requested: "read-only", Effective: "Off"}, "Requested sandbox: Read-only", "Effective sandbox: Unknown"},
		{messages.SandboxModes{}, "Requested sandbox: Unknown", "Effective sandbox: Unknown"},
	} {
		requested, effective := tc.modes.Labels()
		if requested != tc.requested || effective != tc.effective {
			t.Errorf("%+v.Labels() = (%q, %q), want (%q, %q)", tc.modes, requested, effective, tc.requested, tc.effective)
		}
	}
}
