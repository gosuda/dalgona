package claudesub_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

var fakeClaudeBinary string

func TestMain(m *testing.M) {
	os.Exit(runWithFakeClaude(m))
}

func runWithFakeClaude(m *testing.M) int {
	dir, err := os.MkdirTemp("", "claudesub-fake-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	name := "fake-claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fakeClaudeBinary = filepath.Join(dir, name)
	build := exec.Command("go", "build", "-o", fakeClaudeBinary, "./testdata/fakeclaude")
	build.Env = append(os.Environ(), "GOFLAGS=-buildvcs=false")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build fake claude: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

func writeFakeClaude(t *testing.T, mode, record string) string {
	t.Helper()
	dir := t.TempDir()
	binary, err := os.ReadFile(fakeClaudeBinary)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filepath.Base(fakeClaudeBinary))
	if err = os.WriteFile(path, binary, 0o700); err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]string{"mode": mode, "record": record})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fake-claude.json"), config, 0o600); err != nil {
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
	if err := claudesub.EnsureConfigDir(filepath.Join(link, "slots", "nested-account")); err == nil {
		t.Fatal("EnsureConfigDir accepted a slot under a symlinked config root; want rejection")
	}

	assertSanitizedEnv(t, dir)
}

func TestConfigDirFollowsSymlinkedAncestorsAboveRoot(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(alias, "home", "claudesub")
	stage, err := claudesub.PrepareSlotStageDir(root)
	if err != nil {
		t.Fatalf("PrepareSlotStageDir under a symlinked ancestor = %v; want success", err)
	}
	if err := claudesub.PromoteSlotDir(stage, claudesub.SlotConfigDir(root, "identity")); err != nil {
		t.Fatalf("PromoteSlotDir under a symlinked ancestor = %v; want success", err)
	}
	slots := filepath.Join(root, "slots")
	if err := os.RemoveAll(slots); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, slots); err != nil {
		t.Fatal(err)
	}
	if err := claudesub.EnsureConfigDir(claudesub.SlotConfigDir(root, "identity")); err == nil {
		t.Fatal("EnsureConfigDir accepted a symlink planted below the config root; want rejection")
	}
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
	fake := writeFakeClaude(t, "login", recordPath)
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
	fake := writeFakeClaude(t, "bridge-gate", "")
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
	fake := writeFakeClaude(t, "error", "")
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
	fake := writeFakeClaude(t, "inband-read", "")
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
	fake := writeFakeClaude(t, "fast-login", "")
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
	fake := writeFakeClaude(t, "inband-read", "")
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
