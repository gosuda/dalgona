package rpc

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"path/filepath"
	"testing"
)

func TestToolRequestUserInputOmitsEmptyKindAndID(t *testing.T) {
	params := ToolRequestUserInputParams{
		ThreadID: "t1", TurnID: "turn-1", ItemID: "call-1", IsBlocking: true,
		Questions: []ToolRequestUserInputQuestion{{
			ID: "q1", Header: "Header", Question: "Choose?",
			Options: []ToolRequestUserInputOption{{Label: "One", Description: "First"}},
		}},
	}
	raw, err := Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"kind"`)) || bytes.Contains(raw, []byte(`"id":"accept"`)) {
		t.Fatalf("unexpected kind/id in %s", raw)
	}
	if err := json.Unmarshal(raw, &ToolRequestUserInputParams{}); err != nil {
		t.Fatal(err)
	}
	validateCodexSchema(t, filepath.Join("testdata", "codex-schema", "ToolRequestUserInputParams.json"), jsontext.Value(raw))
}

func TestToolRequestUserInputEncodesKindAndID(t *testing.T) {
	params := ToolRequestUserInputParams{
		ThreadID: "t1", TurnID: "turn-1", ItemID: "call-1", IsBlocking: true,
		Questions: []ToolRequestUserInputQuestion{{
			ID: "q1", Kind: "sandbox_choice", Header: "Sandbox", Question: "How?",
			Options: []ToolRequestUserInputOption{
				{ID: "accept", Label: "Accept", Description: "Ask every time"},
				{ID: "dangerously_accept", Label: "Dangerously accept", Description: "Skip"},
			},
		}},
	}
	raw, err := Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"kind":"sandbox_choice"`)) || !bytes.Contains(raw, []byte(`"id":"accept"`)) {
		t.Fatalf("missing kind/id in %s", raw)
	}
	validateCodexSchema(t, filepath.Join("testdata", "codex-schema", "ToolRequestUserInputParams.json"), jsontext.Value(raw))
}

func TestCapabilitiesSandboxSchemaValidation(t *testing.T) {
	caps := Capabilities{
		Version: 1, DaemonInstanceID: "d1", BackendBuild: "test",
		Platform: Platform{OS: "linux", Arch: "amd64", PathStyle: "posix"},
		Features: map[string]int{"orderedEvents": 1}, ReceiptMethods: []string{"turn/start"},
		Limits: CapabilityLimits{FrameBytes: 1, ResultBytes: 1, Subscriptions: 1, SnapshotHandles: 1, WorkspaceHandles: 1, TerminalSessions: 1},
		Sandbox: &SandboxCapabilities{
			Backend: "landlock", Available: true, Modes: []string{"workspace-write", "read-only", "off"},
			NetworkEnforcement: "tcp-only", NetworkDetail: "TCP only", SocketIsolation: "peer-pid-registry",
			OuterSandbox: true, OuterSandboxReason: "/.dockerenv", Detail: "Landlock ABI v5",
		},
	}
	raw, err := json.Marshal(caps)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateDalgona(t, "dalgona.capabilities.read.result.json", raw); err != nil {
		t.Fatalf("capabilities valid rejected: %v", err)
	}
	bad := bytes.ReplaceAll(raw, []byte(`"tcp-only"`), []byte(`"bogus"`))
	if err := validateDalgona(t, "dalgona.capabilities.read.result.json", bad); err == nil {
		t.Fatal("capabilities accepted invalid networkEnforcement")
	}
}

func TestSandboxPolicyAndInspectionSchemas(t *testing.T) {
	netFalse := false
	netTrue := true
	policies := []SandboxPolicy{
		{Type: "readOnly", NetworkAccess: &netFalse},
		{Type: "workspaceWrite", WritableRoots: []string{"/work"}, NetworkAccess: &netTrue},
		{Type: "dangerFullAccess"},
		{Type: "externalSandbox"},
	}
	for _, p := range policies {
		validateCodexSchema(t, filepath.Join("testdata", "codex-schema", "v2", "TurnStartParams.json"), TurnStartParams{
			ThreadID: "t1", Input: []InputItem{{Type: "text", Text: "hi"}}, SandboxPolicy: &p,
		})
	}
	startedRaw, err := Marshal(ThreadStartResponse{
		ApprovalPolicy: "on-request", ApprovalsReviewer: "user", Cwd: "/work", Model: "openai/gpt-test", ModelProvider: "openai",
		Sandbox: SandboxPolicy{Type: "workspaceWrite", WritableRoots: []string{"/work"}, NetworkAccess: &netFalse},
		EffectiveSandbox: &EffectiveSandbox{
			Mode: "workspace-write", Network: "deny", NetworkDetail: "tcp-only",
			WritableRoots: []string{"/work"}, SkippedRoots: []SkippedRoot{{Path: "/missing", Reason: "not found"}}, OuterSandbox: true,
		},
		Thread: Thread{ID: "t1", SessionID: "t1", Preview: "", ModelProvider: "openai", Cwd: "/work", CLIVersion: "1", Source: "appServer", Status: ThreadStatus{Type: "idle"}, Turns: []Turn{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	validateCodexSchema(t, filepath.Join("testdata", "codex-schema", "v2", "ThreadStartResponse.json"), jsontext.Value(startedRaw))
	cfgRaw, err := Marshal(ConfigReadResponse{
		Config: ConfigValues{
			Model: "openai/gpt-test", SandboxMode: "read-only", SandboxNetwork: "deny",
			SandboxOnUnavailable: "adaptive", SandboxWritableRoots: []string{"/work"},
			SandboxSkippedRoots: []SkippedRoot{{Path: "/missing", Reason: "missing"}}, SandboxOuter: true,
		},
		Origins: map[string]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	validateCodexSchema(t, filepath.Join("testdata", "codex-schema", "v2", "ConfigReadResponse.json"), jsontext.Value(cfgRaw))
}
