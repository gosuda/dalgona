package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

const sandboxCause = "Landlock is not available on this kernel"

const sandboxWarning = "Sandbox unavailable: Landlock is not available on this kernel. Choose how commands in this thread run."

func unavailableSandboxCapabilities() runner.Capabilities {
	return runner.Capabilities{
		Backend:            "landlock",
		Available:          false,
		UnavailableCause:   sandboxCause,
		Modes:              nil,
		NetworkEnforcement: "none",
	}
}

func newSandboxRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, config.ApprovalAuto)
	r.cfg.SandboxCapabilities = unavailableSandboxCapabilities
	r.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite}
	r.openHost()
	return r
}

func startSandboxTurn(t *testing.T, r *rig, c *wireClient) (string, message) {
	t.Helper()
	r.llm.push(llmReply{body: sseCall("call-x", "exec", `{"command":"echo one"}`)}, llmReply{body: sseText("done")})
	threadID := startThread(t, r, c, nil)
	startTurn(t, c, threadID, "run it")
	return threadID, awaitInputRequest(t, c)
}

func awaitRequestNamed(t *testing.T, c *wireClient, method string) message {
	t.Helper()
	select {
	case m := <-c.requests:
		if m.Method != method {
			t.Fatalf("server request %s, want %s", m.Method, method)
		}
		return m
	case <-time.After(waitLimit):
		t.Fatalf("no %s request", method)
	}
	return message{}
}

func TestWarningNotification(t *testing.T) {
	r := newSandboxRig(t)
	c := r.connect()
	threadID, question := startSandboxTurn(t, r, c)
	warning := c.await("warning", nil)
	if got := fieldOf(t, warning.Params, "threadId"); got != threadID {
		t.Fatalf("warning threadId = %q, want %q", got, threadID)
	}
	if got := fieldOf(t, warning.Params, "message"); got != sandboxWarning {
		t.Fatalf("warning message = %q, want %q", got, sandboxWarning)
	}
	warned := arrivalIndex(c, func(m message) bool { return m.Method == "warning" })
	requested := arrivalIndex(c, func(m message) bool { return m.Method == methodRequestUserInput })
	if warned < 0 || requested < 0 || warned > requested {
		t.Fatalf("warning arrived at %d and question at %d, want the warning first", warned, requested)
	}
	c.respond(question.ID, `{"answers":{}}`)
	c.await("turn/completed", nil)
}

func TestSandboxQuestionHasNoOtherRow(t *testing.T) {
	r := newSandboxRig(t)
	c := r.connect()
	_, question := startSandboxTurn(t, r, c)
	var params rpc.ToolRequestUserInputParams
	if err := json.Unmarshal(question.Params, &params); err != nil {
		t.Fatalf("decode question params: %v", err)
	}
	if len(params.Questions) != 1 {
		t.Fatalf("questions = %+v, want one sandbox question", params.Questions)
	}
	q := params.Questions[0]
	expect(t, q.Kind == "sandbox_choice" && q.Header == "Sandbox" && !q.IsOther, "sandbox question kind/header/isOther", q)
	expect(t, len(q.Options) == 2, "sandbox options length", q.Options)
	wantOpts := [2][2]string{{"accept", "Accept"}, {"dangerously_accept", "Dangerously accept"}}
	for i, want := range wantOpts {
		if q.Options[i].ID != want[0] || q.Options[i].Label != want[1] {
			t.Fatalf("sandbox option %d = %+v, want %v", i, q.Options[i], want)
		}
	}
	c.respond(question.ID, `{"answers":{}}`)
	c.await("turn/completed", nil)
}

func TestSandboxChoiceOverTheWire(t *testing.T) {
	r := newSandboxRig(t)
	c := r.connect()
	threadID, question := startSandboxTurn(t, r, c)
	c.await("warning", nil)
	c.respond(question.ID, `{"answers":{"q1":{"answers":["accept"]}}}`)
	approval := awaitRequestNamed(t, c, "item/commandExecution/requestApproval")
	c.respond(approval.ID, `{"decision":"decline"}`)
	chosen := c.await("dalgona/sandbox/chosen", nil)
	if got := fieldOf(t, chosen.Params, "threadId"); got != threadID {
		t.Fatalf("chosen threadId = %q, want %q", got, threadID)
	}
	if got := fieldOf(t, chosen.Params, "choice"); got != "accept" {
		t.Fatalf("chosen choice = %q, want accept", got)
	}
	if got := fieldOf(t, chosen.Params, "cause"); got != sandboxCause {
		t.Fatalf("chosen cause = %q, want %q", got, sandboxCause)
	}
	requested := arrivalIndex(c, func(m message) bool { return m.Method == "item/commandExecution/requestApproval" })
	notified := arrivalIndex(c, func(m message) bool { return m.Method == "dalgona/sandbox/chosen" })
	if requested < 0 || notified <= requested {
		t.Fatalf("arrival order: approval request %d, sandbox choice %d, want the choice after the request", requested, notified)
	}
	c.await("turn/completed", nil)
	requireSandboxResume(t, r, threadID)
}

func requireSandboxResume(t *testing.T, r *rig, threadID string) {
	t.Helper()
	resume := r.connect()
	var resumed rpc.ThreadResumeResponse
	resume.ok("thread/resume", map[string]any{"threadId": threadID}, &resumed)
	if resumed.SandboxFallback == nil || resumed.SandboxFallback.Cause != sandboxCause {
		t.Fatalf("resume sandboxFallback = %+v, want cause %q", resumed.SandboxFallback, sandboxCause)
	}
	if resumed.SandboxFallback.Choice == nil || *resumed.SandboxFallback.Choice != "accept" {
		t.Fatalf("resume sandboxFallback choice = %+v, want accept", resumed.SandboxFallback.Choice)
	}
}

func TestCommandExecNeverAsksForSandbox(t *testing.T) {
	r := newSandboxRig(t)
	c := r.connect()
	var response rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{"command": []string{os.Args[0]}, "env": map[string]any{"RPC_TEST_PRINT": "hello"}}, &response)
	expect(t, response.ExitCode == 3, "command/exec under an unavailable sandbox", response)
	c.mu.Lock()
	methods := slices.Clone(c.order)
	c.mu.Unlock()
	expect(t, !slices.Contains(methods, methodRequestUserInput), "command/exec asked the user", methods)
	expect(t, !slices.Contains(methods, "dalgona/sandbox/chosen"), "command/exec journaled a sandbox choice", methods)
}

func TestCommandExecDecodesAndHonorsSandboxPolicy(t *testing.T) {
	cases := []struct {
		policy string
		want   config.SandboxMode
	}{
		{"dangerFullAccess", config.SandboxOff},
		{"readOnly", config.SandboxReadOnly},
		{"workspaceWrite", config.SandboxWorkspaceWrite},
	}
	for _, host := range []config.SandboxMode{config.SandboxWorkspaceWrite, config.SandboxReadOnly, config.SandboxOff} {
		for _, tc := range cases {
			p, err := decodeExec(jsontext.Value(`{"command":["true"],"sandboxPolicy":{"type":"` + tc.policy + `","networkAccess":true}}`))
			if err != nil {
				t.Fatalf("sandboxPolicy %s refused: %v", tc.policy, err)
			}
			if got := p.spec(host, config.Config{Sandbox: config.SandboxConfig{Mode: host}}).Sandbox; got != tc.want {
				t.Errorf("sandboxPolicy %s on a %s host runs under %q, want %q", tc.policy, host, got, tc.want)
			}
		}
	}
	if _, err := decodeExec(jsontext.Value(`{"command":["true"],"sandboxPolicy":{"type":"unknown"}}`)); err == nil {
		t.Fatal("unknown sandboxPolicy accepted, want error")
	}
}

func TestCommandExecDefaultsToActiveThreadSandbox(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.SandboxCapabilities = runner.HostCapabilities
	r.cfg.Config.Sandbox = config.SandboxConfig{Mode: config.SandboxWorkspaceWrite}
	r.openHost()
	c := r.connect()

	if !runner.HostCapabilities().Available {
		var response rpc.CommandExecResponse
		c.ok("command/exec", map[string]any{
			"command": []string{os.Args[0]}, "env": map[string]any{"RPC_TEST_PRINT": "hello"},
			"sandboxPolicy": map[string]any{"type": "dangerFullAccess"},
		}, &response)
		expect(t, response.ExitCode == 3 && response.Stdout == "hello", "command/exec with a client sandboxPolicy", response)
		return
	}

	threadID := startThread(t, r, c, map[string]any{"sandbox": "workspace-write"})
	r.llm.push(llmReply{body: sseText("switched")})
	overrideTurn(t, c, map[string]any{
		"threadId":      threadID,
		"input":         []rpc.InputItem{{Type: "text", Text: "lock down"}},
		"sandboxPolicy": map[string]any{"type": "readOnly"},
	})

	var roResp rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{
		"command": []string{"/bin/sh", "-c", "touch " + r.cwd + "/exec-ro.txt"},
	}, &roResp)
	expect(t, roResp.ExitCode != 0, "default active thread read-only blocks write", roResp)

	var rwResp rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{
		"command":       []string{"/bin/sh", "-c", "touch " + r.cwd + "/exec-rw.txt"},
		"sandboxPolicy": map[string]any{"type": "workspaceWrite"},
	}, &rwResp)
	expect(t, rwResp.ExitCode == 0, "explicit workspaceWrite allows write", rwResp)
}
