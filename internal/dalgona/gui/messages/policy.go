package messages

import "strings"

func Approval(value string) string {
	switch value {
	case "untrusted", "ask":
		return "Ask"
	case "on-request", "on-failure", "auto":
		return "Auto"
	case "never", "yolo":
		return "No prompts"
	default:
		return "Unknown"
	}
}

func Sandbox(value string) string {
	switch value {
	case "read-only", "readOnly":
		return "Read-only"
	case "workspace", "workspace-write", "workspaceWrite":
		return "Workspace write"
	case "danger-full-access", "dangerFullAccess", "off", "accept", "dangerously_accept", "dangerouslyAccept":
		return "Off"
	default:
		return "Unknown"
	}
}

type SandboxModes struct {
	Requested string
	Effective string
}

func (m SandboxModes) Labels() (requested, effective string) {
	return strings.Replace("Requested sandbox: {mode}", "{mode}", Sandbox(m.Requested), 1),
		strings.Replace("Effective sandbox: {mode}", "{mode}", Sandbox(m.Effective), 1)
}
