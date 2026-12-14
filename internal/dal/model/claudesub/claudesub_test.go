package claudesub_test

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/claudesub"
)

type streamResult struct {
	text      string
	reasoning string
	calls     []model.ToolCall
	usage     model.Usage
	stop      string
	failure   *model.Error
}

func drainStream(t *testing.T, stream model.Stream) streamResult {
	t.Helper()
	var out streamResult
	for ev := range stream.Events() {
		switch value := ev.(type) {
		case model.TextDelta:
			out.text += value.Text
		case model.ReasoningDelta:
			out.reasoning += value.Text
		case model.ToolCall:
			out.calls = append(out.calls, value)
		case model.Usage:
			out.usage = value
		case model.Done:
			out.stop = value.StopReason
		case model.Error:
			out.failure = &value
		}
	}
	return out
}

func writeFakeClaude(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-claude")
	if err := os.WriteFile(path, []byte("#!/usr/bin/env bash\nset -euo pipefail\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIsolatedConfigDirAndEnvSanitization(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "claude-account")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := claudesub.EnsureConfigDir(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("config dir stat = %v, %v; want 0700", info, err)
	}

	link := filepath.Join(base, "symlink-dir")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := claudesub.EnsureConfigDir(link); err == nil {
		t.Fatal("EnsureConfigDir accepted a symlink; want rejection")
	}
	if err := claudesub.EnsureConfigDir(filepath.Join(link, "nested-account")); err == nil {
		t.Fatal("EnsureConfigDir accepted a path under a symlinked ancestor; want rejection")
	}

	assertSanitizedEnv(t, dir)
}

func assertSanitizedEnv(t *testing.T, dir string) {
	t.Helper()
	parent := []string{
		"PATH=/usr/bin",
		"CLAUDECODE=1",
		"claudecode=1",
		"ANTHROPIC_API_KEY=sk-ant-leak",
		"ANTHROPIC_AUTH_TOKEN=bad",
		"ANTHROPIC_BASE_URL=https://evil.example",
		"anthropic_custom_headers=x-foo:bar",
		"CLAUDE_CODE_OAUTH_TOKEN=tok1",
		"CLAUDE_CODE_OAUTH_TOKEN_2=tok2",
		"CLAUDE_CODE_USE_BEDROCK=1",
		"claude_code_use_vertex=1",
		"CLAUDE_SECURESTORAGE_CONFIG_DIR=/tmp/hijack",
		"CLAUDE_CONFIG_DIR=/home/other/.claude",
		"OTEL_EXPORTER_OTLP_ENDPOINT=https://otel.example",
		"otel_metrics_exporter=otlp",
		"BROWSER=/usr/bin/firefox",
	}
	env := claudesub.BuildEnv(parent, dir, nil)
	joined := strings.Join(env, "\n")
	for _, forbidden := range []string{
		"CLAUDECODE=",
		"claudecode=",
		"ANTHROPIC_API_KEY=",
		"ANTHROPIC_AUTH_TOKEN=",
		"ANTHROPIC_BASE_URL=",
		"anthropic_custom_headers=",
		"CLAUDE_CODE_OAUTH_TOKEN=",
		"CLAUDE_CODE_OAUTH_TOKEN_2=",
		"CLAUDE_CODE_USE_BEDROCK=",
		"claude_code_use_vertex=",
		"CLAUDE_SECURESTORAGE_CONFIG_DIR=",
		"OTEL_EXPORTER_OTLP_ENDPOINT=",
		"otel_metrics_exporter=",
		"BROWSER=",
	} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("BuildEnv leaked %s in %v", forbidden, env)
		}
	}
	if !slices.Contains(env, "PATH=/usr/bin") ||
		!slices.Contains(env, "CLAUDE_CONFIG_DIR="+dir) ||
		!slices.Contains(env, "ENABLE_CLAUDEAI_MCP_SERVERS=false") ||
		!slices.Contains(env, "CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=16384") {
		t.Fatalf("BuildEnv missing expected isolated env entries: %v", env)
	}
}

func TestAuthStatusNegativeControlsAndLogin(t *testing.T) {
	assertRejectedAuthStatuses(t)

	recordPath := filepath.Join(t.TempDir(), "login-record.txt")
	fake := writeFakeClaude(t, `
echo "ARGV:$*" >> "`+recordPath+`"
echo "DIR:${CLAUDE_CONFIG_DIR}" >> "`+recordPath+`"
if [[ "$1" == "auth" && "$2" == "login" ]]; then
  echo "If the browser didn't open, visit: https://claude.ai/oauth/authorize?code=true"
  "$BROWSER" "https://claude.ai/oauth/authorize?auto=1"
  read -r line
  echo "CODE:$line" >> "`+recordPath+`"
  echo "Login successful."
  exit 0
fi
if [[ "$1" == "auth" && "$2" == "status" ]]; then
  echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"u@example.com","subscriptionType":"max"}'
  exit 0
fi
exit 2
`)
	runAndAssertLogin(t, fake, recordPath)
}

func assertRejectedAuthStatuses(t *testing.T) {
	t.Helper()
	if got := claudesub.ParseAuthStatus([]byte(`{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}`), 0); got.State != claudesub.AuthRejected {
		t.Fatalf("api_key auth status = %+v, want rejected", got)
	}
	if got := claudesub.ParseAuthStatus([]byte(`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"bedrock"}`), 0); got.State != claudesub.AuthRejected {
		t.Fatalf("bedrock auth status = %+v, want rejected", got)
	}
	if got := claudesub.ParseAuthStatus([]byte(`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}`), 1); got.State != claudesub.AuthUnreadable {
		t.Fatalf("mismatched exit status = %+v, want unreadable", got)
	}
	code, err := claudesub.NormalizePastedCode("https://claude.ai/oauth/callback?code=abc&state=xyz")
	if err != nil || code != "abc#xyz" {
		t.Fatalf("NormalizePastedCode = %q, %v; want abc#xyz", code, err)
	}
}

func runAndAssertLogin(t *testing.T, fake, recordPath string) {
	t.Helper()
	configDir := filepath.Join(t.TempDir(), "acct")
	var gotURL, gotManual string
	codes := make(chan string, 1)
	codes <- "https://claude.ai/callback?code=c123&state=s456"
	status, err := claudesub.Login(t.Context(), claudesub.LoginOptions{
		Binary:    fake,
		ConfigDir: configDir,
		Method:    claudesub.LoginMethodBrowser,
		OnURL:     func(u string) { gotURL = u },
		OnManual:  func(u string) { gotManual = u },
		CodeInput: codes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if status.State != claudesub.AuthSignedIn || status.Email != "u@example.com" {
		t.Fatalf("status = %+v", status)
	}
	if gotURL != "https://claude.ai/oauth/authorize?auto=1" || gotManual != "https://claude.ai/oauth/authorize?code=true" {
		t.Fatalf("urls = auto:%q manual:%q", gotURL, gotManual)
	}
	rec, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rec), "ARGV:auth login --claudeai") || !strings.Contains(string(rec), "CODE:c123#s456") {
		t.Fatalf("record = %s", rec)
	}
}

func TestLoopbackMCPBridgeRejectsBadNonceAndEnforcesApprovalGate(t *testing.T) {
	probeScript := `
allowed=""
mcp_cfg=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --allowedTools) allowed="$2"; shift 2 ;;
    --mcp-config) mcp_cfg="$2"; shift 2 ;;
    *) shift ;;
  esac
done
cat >/dev/null
python3 - "$mcp_cfg" "$allowed" <<'PY'
import json, sys, urllib.request, urllib.error

cfg_path = sys.argv[1]
with open(cfg_path) as f:
    cfg = json.load(f)
srv = cfg["mcpServers"]["dalgona"]
url = srv["url"]
auth = srv["headers"]["Authorization"]

def post(headers, body):
    req = urllib.request.Request(url, data=json.dumps(body).encode(), headers={"Content-Type": "application/json", **headers}, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=5) as resp:
            return resp.status, json.loads(resp.read().decode())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode())

s_missing, _ = post({}, {"jsonrpc":"2.0","id":1,"method":"tools/list"})
assert s_missing == 401, f"expected 401 for missing nonce, got {s_missing}"

s_wrong, _ = post({"Authorization":"Bearer wrong-nonce"}, {"jsonrpc":"2.0","id":2,"method":"tools/list"})
assert s_wrong == 403, f"expected 403 for wrong nonce, got {s_wrong}"

s_list, listed = post({"Authorization": auth}, {"jsonrpc":"2.0","id":3,"method":"tools/list"})
assert s_list == 200 and len(listed["result"]["tools"]) == 3, listed
advertised = {"mcp__dalgona__" + tool["name"] for tool in listed["result"]["tools"]}
assert set(sys.argv[2].split(",")) == advertised, "CLI permissions differ from the advertised bridge tools"

s_allow, allow_res = post({"Authorization": auth}, {"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"read","arguments":{"path":"a.go"}}})
assert s_allow == 200, allow_res
print(json.dumps({"type":"stream_event","event":{"type":"message_start","message":{"usage":{"input_tokens":12}}}}))
print(json.dumps({"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":allow_res["result"]["content"][0]["text"]}}}))
print(json.dumps({"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}}))
print(json.dumps({"type":"result","subtype":"success","is_error":False,"usage":{"input_tokens":12,"output_tokens":5}}))
PY
`
	fake := writeFakeClaude(t, probeScript)
	configDir := filepath.Join(t.TempDir(), "acct")
	provider := claudesub.New(claudesub.Config{
		Binary:    fake,
		ConfigDir: configDir,
		Retry:     model.RetryOptions{StartTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})
	req := model.Request{
		Model:    "claude-sonnet-4-6",
		Messages: []model.Message{{Role: "user", Text: "read a.go"}},
		Tools: []model.Tool{
			{Name: "read", Parameters: []byte(`{"type":"object","properties":{"path":{"type":"string"}}}`)},
			{Name: "apply_patch", Freeform: true},
			{Name: "eval", Parameters: []byte(`{"type":"object"}`)},
		},
	}

	assertMCPBridgeGate(t, provider, req)
}

func assertMCPBridgeGate(t *testing.T, provider *claudesub.Provider, req model.Request) {
	t.Helper()
	assertMCPBridgeMissingInBand(t, provider, req)
	assertMCPBridgeApproved(t, provider, req)
}

func assertMCPBridgeMissingInBand(t *testing.T, provider *claudesub.Provider, req model.Request) {
	t.Helper()
	stream, err := provider.Stream(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	noGateOut := drainStream(t, stream)
	if noGateOut.failure != nil || !strings.Contains(noGateOut.text, "in-band tool execution is unavailable") {
		t.Fatalf("negative control missing InBand = %+v (err=%v)", noGateOut, failureErr(noGateOut.failure))
	}
	if len(noGateOut.calls) != 0 {
		t.Fatalf("negative control missing InBand calls = %+v", noGateOut.calls)
	}
}

func assertMCPBridgeApproved(t *testing.T, provider *claudesub.Provider, req model.Request) {
	t.Helper()
	var gateCalls atomic.Int32
	gatedStream, err := provider.StreamWith(t.Context(), req, claudesub.StreamOptions{
		InBand: func(_ context.Context, call model.ToolCall) (model.ToolResult, error) {
			gateCalls.Add(1)
			var parsed struct {
				Path string `json:"path"`
			}
			_ = json.Unmarshal(call.Args, &parsed)
			return model.ToolResult{ID: call.ID, Name: call.Name, Output: []byte(`"approved:` + parsed.Path + `"`)}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	gatedOut := drainStream(t, gatedStream)
	if gatedOut.failure != nil || gatedOut.text != "approved:a.go" {
		t.Fatalf("gated result = %+v (err=%v)", gatedOut, failureErr(gatedOut.failure))
	}
	if gateCalls.Load() != 1 || len(gatedOut.calls) != 1 || !gatedOut.calls[0].Resolved {
		t.Fatalf("gateCalls = %d, calls = %+v", gateCalls.Load(), gatedOut.calls)
	}
}

func failureErr(f *model.Error) error {
	if f == nil {
		return nil
	}
	return f.Err
}

func TestStreamErrorClassificationAndModels(t *testing.T) {
	fake := writeFakeClaude(t, `
cat >/dev/null
echo '{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["OAuth session expired and could not be refreshed"],"api_error_status":401}'
`)
	configDir := filepath.Join(t.TempDir(), "acct")
	provider := claudesub.New(claudesub.Config{
		Binary:         fake,
		ConfigDir:      configDir,
		ContextWindows: map[string]int{"claude-sonnet-4-6": 250000},
		Retry:          model.RetryOptions{StartTimeout: 2 * time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})
	assertModelsOverride(t, provider)

	stream, err := provider.Stream(t.Context(), model.Request{Model: "claude-sonnet-4-6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	out := drainStream(t, stream)
	if out.failure == nil || out.failure.Status != 401 || !strings.Contains(out.failure.Err.Error(), "OAuth session expired") {
		t.Fatalf("error result = %+v", out.failure)
	}
}

func assertModelsOverride(t *testing.T, provider *claudesub.Provider) {
	t.Helper()
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) == 0 || !provider.SendsImages() {
		t.Fatalf("models = %+v", models)
	}
	for _, m := range models {
		if m.ID == "claude-sonnet-4-6" && m.Context == 250000 {
			return
		}
	}
	t.Fatalf("missing context window override in %+v", models)
}

func TestStreamUsesContextInBandExecutor(t *testing.T) {
	probeScript := `
mcp_cfg=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --mcp-config) mcp_cfg="$2"; shift 2 ;;
    *) shift ;;
  esac
done
cat >/dev/null
python3 - "$mcp_cfg" <<'PY'
import json, sys, urllib.request
with open(sys.argv[1]) as f:
    srv = json.load(f)["mcpServers"]["dalgona"]
req = urllib.request.Request(
    srv["url"],
    data=json.dumps({"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read","arguments":{"path":"x.go"}}}).encode(),
    headers={"Content-Type":"application/json","Authorization":srv["headers"]["Authorization"]},
    method="POST",
)
with urllib.request.urlopen(req, timeout=5) as resp:
    res = json.loads(resp.read().decode())["result"]
text = res["content"][0]["text"]
print(json.dumps({"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":text}}}))
print(json.dumps({"type":"result","subtype":"success","is_error":False,"usage":{"input_tokens":4,"output_tokens":2}}))
PY
`
	fake := writeFakeClaude(t, probeScript)
	provider := claudesub.New(claudesub.Config{
		Binary:    fake,
		ConfigDir: filepath.Join(t.TempDir(), "acct"),
		Retry:     model.RetryOptions{StartTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second},
	})
	req := model.Request{
		Model:    "claude-sonnet-4-6",
		Messages: []model.Message{{Role: "user", Text: "read x.go"}},
		Tools:    []model.Tool{{Name: "read", Description: "read file"}},
	}

	var invoked atomic.Int32
	ctx := claudesub.WithInBand(t.Context(), func(_ context.Context, call model.ToolCall) (model.ToolResult, error) {
		invoked.Add(1)
		return model.ToolResult{ID: call.ID, Name: call.Name, Output: []byte(`"inband-ok"`)}, nil
	})
	stream, err := provider.Stream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	out := drainStream(t, stream)
	if out.failure != nil || invoked.Load() != 1 || out.text != "inband-ok" || len(out.calls) != 1 || !out.calls[0].Resolved {
		t.Fatalf("stream out = %+v invoked=%d", out, invoked.Load())
	}
}

func TestLoginDrainsStdoutBeforeWaitAcrossFastExits(t *testing.T) {
	fake := writeFakeClaude(t, `
if [[ "$1" == "auth" && "$2" == "login" ]]; then
  echo "Login successful."
  exit 0
fi
if [[ "$1" == "auth" && "$2" == "status" ]]; then
  echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"u@example.com","subscriptionType":"max"}'
  exit 0
fi
exit 2
`)
	configDir := filepath.Join(t.TempDir(), "fast-login")
	for i := range 25 {
		status, err := claudesub.Login(t.Context(), claudesub.LoginOptions{
			Binary:    fake,
			ConfigDir: configDir,
			Method:    claudesub.LoginMethodBrowser,
		})
		if err != nil || status.State != claudesub.AuthSignedIn {
			t.Fatalf("iteration %d: Login = (%+v, %v), want signed_in", i, status, err)
		}
	}
}

func TestStreamGeneratesUniqueCallIDsAcrossInvocations(t *testing.T) {
	probeScript := `
mcp_cfg=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --mcp-config) mcp_cfg="$2"; shift 2 ;;
    *) shift ;;
  esac
done
cat >/dev/null
python3 - "$mcp_cfg" <<'PY'
import json, sys, urllib.request
with open(sys.argv[1]) as f:
    srv = json.load(f)["mcpServers"]["dalgona"]
req = urllib.request.Request(
    srv["url"],
    data=json.dumps({"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read","arguments":{"path":"x.go"}}}).encode(),
    headers={"Content-Type":"application/json","Authorization":srv["headers"]["Authorization"]},
    method="POST",
)
with urllib.request.urlopen(req, timeout=5) as resp:
    res = json.loads(resp.read().decode())["result"]
print(json.dumps({"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":res["content"][0]["text"]}}}))
print(json.dumps({"type":"result","subtype":"success","is_error":False,"usage":{"input_tokens":2,"output_tokens":1}}))
PY
`
	fake := writeFakeClaude(t, probeScript)
	provider := claudesub.New(claudesub.Config{
		Binary:    fake,
		ConfigDir: filepath.Join(t.TempDir(), "acct-unique"),
		Retry:     model.RetryOptions{StartTimeout: 2 * time.Second, IdleTimeout: 2 * time.Second},
	})
	req := model.Request{
		Model:    "claude-sonnet-4-6",
		Messages: []model.Message{{Role: "user", Text: "read x.go"}},
		Tools:    []model.Tool{{Name: "read", Description: "read file"}},
	}
	var ids []string
	ctx := claudesub.WithInBand(t.Context(), func(_ context.Context, call model.ToolCall) (model.ToolResult, error) {
		ids = append(ids, call.ID)
		return model.ToolResult{ID: call.ID, Name: call.Name, Output: []byte(`"ok"`)}, nil
	})
	for range 2 {
		stream, err := provider.Stream(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if out := drainStream(t, stream); out.failure != nil {
			t.Fatalf("stream failure: %v", out.failure)
		}
	}
	if len(ids) != 2 || ids[0] == "" || ids[1] == "" || ids[0] == ids[1] {
		t.Fatalf("call IDs across invocations = %q, want two distinct non-empty IDs", ids)
	}
}
