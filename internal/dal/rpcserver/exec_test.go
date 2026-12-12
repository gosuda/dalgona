package rpcserver

import (
	"encoding/base64"
	json "encoding/json/v2"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
)

func drainNotes(c *wireClient) []message {
	var out []message
	for {
		select {
		case m := <-c.notes:
			out = append(out, m)
		default:
			return out
		}
	}
}

func TestCommandExecBuffered(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	var response rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{"command": []string{os.Args[0]}, "env": map[string]any{"RPC_TEST_PRINT": "hello"}}, &response)
	expect(t, response.ExitCode == 3 && response.Stdout == "hello" && response.Stderr == "", "command/exec", response)
}

func TestCommandExecStreams(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	m := c.call("command/exec", map[string]any{
		"command": []string{os.Args[0]}, "processId": "p1", "streamStdoutStderr": true,
		"env": map[string]any{"RPC_TEST_PRINT": "hello"},
	})
	expect(t, m.Error == nil, "command/exec error", m.Error)
	var response rpc.CommandExecResponse
	expect(t, json.Unmarshal(m.Result, &response) == nil, "decode command/exec", string(m.Result))
	expect(t, response.ExitCode == 3 && response.Stdout == "" && response.Stderr == "", "streamed command/exec", response)
	var streamed []byte
	for _, note := range drainNotes(c) {
		if note.Method != "command/exec/outputDelta" {
			continue
		}
		expect(t, fieldOf(t, note.Params, "processId") == "p1" && fieldOf(t, note.Params, "stream") == "stdout", "delta identity", string(note.Params))
		chunk, err := base64.StdEncoding.DecodeString(fieldOf(t, note.Params, "deltaBase64"))
		expect(t, err == nil, "delta base64", err)
		streamed = append(streamed, chunk...)
	}
	expect(t, string(streamed) == "hello", "streamed output", string(streamed))
}

func TestCommandExecTimeout(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	var response rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{
		"command": []string{os.Args[0]}, "timeoutMs": 200, "env": map[string]any{"RPC_TEST_SLEEP": "1"},
	}, &response)
	expect(t, response.ExitCode == 124, "timed out command/exec", response)
}

func TestCommandExecRejectsTTY(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	c.fails("command/exec", map[string]any{"command": []string{os.Args[0]}, "tty": true}, -32602, "tty is not supported")
}

func TestCommandExecRejectsBadParams(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	argv := []string{os.Args[0]}
	cases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{"empty command", map[string]any{"command": []string{}}, "command must not be empty"},
		{"relative cwd", map[string]any{"command": argv, "cwd": "relative"}, "cwd must be absolute"},
		{"stream without process id", map[string]any{"command": argv, "streamStdoutStderr": true}, "streamStdoutStderr needs a processId"},
		{"size without tty", map[string]any{"command": argv, "size": map[string]any{"cols": 80, "rows": 24}}, "size needs tty"},
		{"stdin stream", map[string]any{"command": argv, "streamStdin": true}, "streamStdin is not supported"},
		{"timeout and no timeout", map[string]any{"command": argv, "timeoutMs": 1000, "disableTimeout": true}, "timeoutMs and disableTimeout exclude each other"},
		{"cap and no cap", map[string]any{"command": argv, "outputBytesCap": 10, "disableOutputCap": true}, "outputBytesCap and disableOutputCap exclude each other"},
		{"external sandbox", map[string]any{"command": argv, "sandboxPolicy": map[string]any{"type": "externalSandbox"}}, "unsupported sandboxPolicy externalSandbox"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c.fails("command/exec", tc.params, -32602, tc.want)
		})
	}
	c.fails("command/exec/terminate", map[string]any{"processId": "nope"}, -32602, "unknown process nope")
}

func TestCommandExecLimitCountsEveryCommand(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	argv := []string{os.Args[0]}
	const commands = execMaxProcesses + 1
	answers := make(chan message, commands)
	for range commands {
		go func() {
			answers <- c.call("command/exec", map[string]any{
				"command": argv, "timeoutMs": 8000, "env": map[string]any{"RPC_TEST_SLEEP": "1"},
			})
		}()
	}
	refused := 0
	timer := time.NewTimer(waitLimit)
	defer timer.Stop()
	for range commands {
		timer.Reset(waitLimit)
		select {
		case m := <-answers:
			if m.Error != nil {
				expect(t, m.Error.Message == "too many running commands", "refused command/exec", m.Error.Message)
				refused++
			}
		case <-timer.C:
			t.Fatal("command/exec did not answer")
		}
	}
	expect(t, refused == 1, "commands refused by the sixteen-command limit", refused)
}

func TestCommandExecRefusesOutOfRangeLimits(t *testing.T) {
	const (
		negativeTimeout = "timeoutMs must not be negative"
		outputCapRange  = "outputBytesCap must be from 1 to 67108864"
	)
	cases := []struct {
		name   string
		limits map[string]any
		want   string
	}{
		{"timeoutMs -1 is negative", map[string]any{"timeoutMs": -1}, negativeTimeout},
		{"timeoutMs -600000 is negative", map[string]any{"timeoutMs": -600000}, negativeTimeout},
		{"timeoutMs exceeds max", map[string]any{"timeoutMs": int64(execMaxTimeoutMS) + 1}, "timeoutMs must not exceed 9223372036854"},
		{"timeoutMs 0 is not negative", map[string]any{"timeoutMs": 0}, ""},
		{"outputBytesCap -1 is outside 1 to 67108864", map[string]any{"outputBytesCap": -1}, outputCapRange},
		{"outputBytesCap 0 is outside 1 to 67108864", map[string]any{"outputBytesCap": 0}, outputCapRange},
		{"outputBytesCap 1 is inside 1 to 67108864", map[string]any{"outputBytesCap": 1}, ""},
		{"outputBytesCap 67108864 is inside 1 to 67108864", map[string]any{"outputBytesCap": 67108864}, ""},
		{"outputBytesCap 67108865 is outside 1 to 67108864", map[string]any{"outputBytesCap": 67108865}, outputCapRange},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newRig(t, config.ApprovalAuto).connect()
			params := map[string]any{"command": []string{os.Args[0]}, "env": map[string]any{"RPC_TEST_PRINT": "hello"}}
			maps.Copy(params, tc.limits)
			if tc.want != "" {
				c.fails("command/exec", params, -32602, tc.want)
				return
			}
			var response rpc.CommandExecResponse
			c.ok("command/exec", params, &response)
			expect(t, response.ExitCode == 3, "command that passed the limits", response)
		})
	}
}

func assertExecFails(t *testing.T, c *wireClient, method string, params any, want string) {
	t.Helper()
	m := c.call(method, params)
	if m.Error == nil || m.Error.Code != -32602 || m.Error.Message != want {
		t.Fatalf("%s: got error %+v result %s, want -32602 %q", method, m.Error, m.Result, want)
	}
}

func TestCommandExecRejectsHardenedInputs(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	argv := []string{os.Args[0]}
	execCases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{"null arg in command", map[string]any{"command": []any{os.Args[0], nil}}, "command: expected a string"},
		{"empty executable", map[string]any{"command": []string{""}}, "command[0] must not be empty"},
		{"nul in command arg", map[string]any{"command": []string{os.Args[0], "bad\x00arg"}}, "command must not contain NUL"},
		{"nul in cwd", map[string]any{"command": argv, "cwd": "/tmp/bad\x00dir"}, "cwd must not contain NUL"},
		{"nul in processId", map[string]any{"command": argv, "processId": "bad\x00id"}, "processId must not contain NUL"},
		{"overlong processId", map[string]any{"command": argv, "processId": strings.Repeat("x", rpc.IDLimit+1)}, "processId must not exceed 128 bytes"},
		{"empty env name", map[string]any{"command": argv, "env": map[string]any{"": "v"}}, "env name must not be empty"},
		{"equals in env name", map[string]any{"command": argv, "env": map[string]any{"A=B": "v"}}, "env name must not contain = or NUL"},
		{"nul in env name", map[string]any{"command": argv, "env": map[string]any{"A\x00B": "v"}}, "env name must not contain = or NUL"},
		{"nul in env value", map[string]any{"command": argv, "env": map[string]any{"KEY": "v\x00w"}}, "env value must not contain NUL"},
		{"sandboxPolicy missing type", map[string]any{"command": argv, "sandboxPolicy": map[string]any{}}, "sandboxPolicy needs type"},
		{"sandboxPolicy null type", map[string]any{"command": argv, "sandboxPolicy": map[string]any{"type": nil}}, "sandboxPolicy: type: expected a string"},
	}
	for _, tc := range execCases {
		t.Run(tc.name, func(t *testing.T) {
			assertExecFails(t, c, "command/exec", tc.params, tc.want)
		})
	}
	terminateCases := []struct {
		name   string
		params map[string]any
		want   string
	}{
		{"missing processId", map[string]any{}, "processId is required"},
		{"empty processId", map[string]any{"processId": ""}, "processId is required"},
		{"null processId", map[string]any{"processId": nil}, "processId: expected a string"},
		{"nul in processId", map[string]any{"processId": "bad\x00id"}, "processId must not contain NUL"},
	}
	for _, tc := range terminateCases {
		t.Run("terminate/"+tc.name, func(t *testing.T) {
			assertExecFails(t, c, "command/exec/terminate", tc.params, tc.want)
		})
	}
}

func TestCommandExecPreservesRequestedModeWhenSandboxUnavailable(t *testing.T) {
	cases := []struct {
		name     string
		approval config.Approval
		sandbox  config.SandboxConfig
		wantErr  string
	}{
		{
			name:     "on_unavailable fail rejects watched workspace-write thread",
			approval: config.ApprovalAuto,
			sandbox:  config.SandboxConfig{Mode: config.SandboxWorkspaceWrite, OnUnavailable: config.SandboxUnavailableFail},
			wantErr:  "sandbox is unavailable",
		},
		{
			name:     "network deny rejects watched workspace-write thread",
			approval: config.ApprovalAuto,
			sandbox:  config.SandboxConfig{Mode: config.SandboxWorkspaceWrite, Network: config.SandboxNetworkDeny, OnUnavailable: config.SandboxUnavailableAdaptive},
			wantErr:  "network deny unsupported",
		},
		{
			name:     "yolo thread remains explicitly unsandboxed",
			approval: config.ApprovalYolo,
			sandbox:  config.SandboxConfig{Mode: config.SandboxWorkspaceWrite, OnUnavailable: config.SandboxUnavailableFail},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, tc.approval)
			r.cfg.Config.Sandbox = tc.sandbox
			r.cfg.SandboxCapabilities = func() runner.Capabilities {
				return runner.Capabilities{Backend: "landlock", Available: false, UnavailableCause: "no landlock", OuterSandbox: true}
			}
			r.openHost()
			c := r.connect()
			var started rpc.ThreadStartResponse
			c.ok("thread/start", map[string]any{}, &started)
			m := c.call("command/exec", map[string]any{
				"command": []string{os.Args[0]},
				"env":     map[string]any{"RPC_TEST_PRINT": "hello"},
			})
			if tc.wantErr != "" {
				expect(t, m.Error != nil && strings.Contains(m.Error.Message, tc.wantErr), "command/exec error", m.Error)
				return
			}
			expect(t, m.Error == nil, "yolo command/exec error", m.Error)
		})
	}
}
