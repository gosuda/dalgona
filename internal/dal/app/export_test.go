package app

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/testdir"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestExportContextNeedsDaemon(t *testing.T) {
	var stderr bytes.Buffer
	env := CLIEnv{
		Product: config.ProductDalgona,
		Home:    t.TempDir(),
		Stdout:  io.Discard,
		Stderr:  &stderr,
	}
	if code := RunCLI(t.Context(), env, []string{"export", "--format", "context", "th-exp"}); code != 2 || !strings.Contains(stderr.String(), "export: format context needs the daemon") {
		t.Fatalf("exit %d stderr %q", code, stderr.String())
	}
}

func TestCLIExportFromJournalMarkdownAndJSON(t *testing.T) {
	home := seedExportJournal(t)
	checkExportMarkdown(t, home)
	checkExportJSON(t, home)
	checkExportInvalidFormat(t, home)
}

func seedExportJournal(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	store, err := journal.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	blobSHA, err := store.PutBlob([]byte("blob-backed answer"))
	if err != nil {
		t.Fatal(err)
	}
	appendJournalEvent(t, store, "th-exp", event.SessionCreated{
		ID: "th-exp", Cwd: "/work", Model: "openai/gpt-6.1-sol", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	})
	appendJournalEvent(t, store, "th-exp", event.ThreadNamed{Name: "Export demo"})
	appendJournalEvent(t, store, "th-exp", event.TurnStarted{TurnID: "u-1"})
	appendJournalEvent(t, store, "th-exp", event.UserMessage{ItemID: "i-1", TurnID: "u-1", Kind: "prompt", Text: "hello world"})
	appendJournalEvent(t, store, "th-exp", event.AssistantMessage{
		ItemID: "i-2", TurnID: "u-1", TextBlob: &event.BlobRef{Blob: blobSHA, Bytes: 18}, StopReason: "stop",
	})
	appendJournalEvent(t, store, "th-exp", event.TurnCompleted{TurnID: "u-1", Status: "completed"})
	if closeErr := store.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	return home
}

func checkExportMarkdown(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"export", "th-exp"}); code != 0 || stderr.Len() != 0 {
		t.Fatalf("export markdown exit %d stderr %q", code, stderr.String())
	}
	md := stdout.String()
	for _, want := range []string{"# Thread th-exp", "- Name: Export demo", "- Model: openai/gpt-6.1-sol", "### User", "hello world", "### Assistant", "blob-backed answer"} {
		if !strings.Contains(md, want) {
			t.Fatalf("markdown export missing %q:\n%s", want, md)
		}
	}
}

func checkExportJSON(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"export", "--format", "json", "th-exp"}); code != 0 || stderr.Len() != 0 {
		t.Fatalf("export json exit %d stderr %q", code, stderr.String())
	}
	var decoded rpc.Thread
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("export json decode: %v\n%s", err, stdout.String())
	}
	if decoded.ID != "th-exp" || decoded.Name != "Export demo" || len(decoded.Turns) != 1 || len(decoded.Turns[0].Items) != 2 {
		t.Fatalf("decoded exported thread = %+v", decoded)
	}
}

func checkExportInvalidFormat(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"export", "--format", "xml", "th-exp"}); code != 2 {
		t.Fatalf("invalid format exit = %d, want 2", code)
	}
}

func TestCLIExportFromJournalIncludesToolCallsChangesAndSpills(t *testing.T) {
	home := seedRichExportJournal(t)
	checkRichExportJSON(t, home)
	checkRichExportMarkdown(t, home)
}

func seedRichExportJournal(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	store, err := journal.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	preBytes, postBytes := []byte("old line\n"), []byte("new line\n")
	preSHA, err := store.PutBlob(preBytes)
	if err != nil {
		t.Fatal(err)
	}
	postSHA, err := store.PutBlob(postBytes)
	if err != nil {
		t.Fatal(err)
	}
	exitZero := 0
	appendJournalEvent(t, store, "th-rich", event.SessionCreated{
		ID: "th-rich", Cwd: "/work", Model: "openai/gpt-6.1-sol", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	})
	appendJournalEvent(t, store, "th-rich", event.ThreadNamed{Name: "Rich export"})
	appendJournalEvent(t, store, "th-rich", event.TurnStarted{TurnID: "u-1"})
	appendJournalEvent(t, store, "th-rich", event.UserMessage{ItemID: "i-1", TurnID: "u-1", Kind: "prompt", Text: "run check and edit"})
	appendJournalEvent(t, store, "th-rich", event.ToolStarted{
		CallID: "c-exec", TurnID: "u-1", Tool: "exec", Class: "exec",
		Args: jsontext.Value(`{"command":"go test ./..."}`), Command: "go test ./...", Cwd: "/work",
	})
	appendJournalEvent(t, store, "th-rich", event.ToolCompleted{
		CallID: "c-exec", OK: true, Output: "PASS all tests", ExitCode: &exitZero, Recovered: "none",
		Spill: &event.Spill{Path: "/tmp/spill-exec.log", Bytes: 90000, SHA256: strings.Repeat("a", 64)},
	})
	appendJournalEvent(t, store, "th-rich", event.ToolStarted{
		CallID: "c-edit", TurnID: "u-1", Tool: "patch", Class: "edit",
		Args: jsontext.Value(`{"path":"main.go"}`),
		Files: []event.FileChange{{
			Path:     "main.go",
			PreSHA:   preSHA,
			PostSHA:  postSHA,
			PreBlob:  &event.BlobRef{Blob: preSHA, Bytes: int64(len(preBytes))},
			PostBlob: &event.BlobRef{Blob: postSHA, Bytes: int64(len(postBytes))},
		}},
	})
	appendJournalEvent(t, store, "th-rich", event.ToolCompleted{
		CallID: "c-edit", OK: true, Output: "patched main.go", Recovered: "none",
	})
	appendJournalEvent(t, store, "th-rich", event.ToolStarted{
		CallID: "c-mcp", TurnID: "u-1", Tool: "docs__lookup", Class: "remote",
		Args: jsontext.Value(`{"q":"export"}`),
	})
	appendJournalEvent(t, store, "th-rich", event.ToolCompleted{
		CallID: "c-mcp", OK: true, Output: "found 2 entries", Recovered: "none",
	})
	appendJournalEvent(t, store, "th-rich", event.AssistantMessage{
		ItemID: "i-2", TurnID: "u-1", Text: "all done", StopReason: "stop",
	})
	appendJournalEvent(t, store, "th-rich", event.TurnCompleted{TurnID: "u-1", Status: "completed"})
	if closeErr := store.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	return home
}

func checkRichExportJSON(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"export", "--format", "json", "th-rich"}); code != 0 || stderr.Len() != 0 {
		t.Fatalf("rich export json exit %d stderr %q", code, stderr.String())
	}
	var decoded rpc.Thread
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("rich export json decode: %v\n%s", err, stdout.String())
	}
	if len(decoded.Turns) != 1 || len(decoded.Turns[0].Items) != 5 {
		t.Fatalf("rich export json turns = %+v, want 1 turn with 5 items", decoded.Turns)
	}
	assertRichCommandItem(t, decoded.Turns[0].Items[1])
	assertRichFileChangeItem(t, decoded.Turns[0].Items[2])
	assertRichMCPItem(t, decoded.Turns[0].Items[3])
}

func assertRichCommandItem(t *testing.T, item rpc.Item) {
	t.Helper()
	if item.Type != rpc.KindCommand || item.Command != "go test ./..." || item.Output != "PASS all tests" {
		t.Fatalf("command item = %+v", item)
	}
	if item.ExitCode == nil || *item.ExitCode != 0 {
		t.Fatalf("command exit = %v", item.ExitCode)
	}
	if item.Spill == nil || item.Spill.Path != "/tmp/spill-exec.log" || item.Spill.Bytes != 90000 {
		t.Fatalf("command spill = %+v", item.Spill)
	}
}

func assertRichFileChangeItem(t *testing.T, item rpc.Item) {
	t.Helper()
	if item.Type != rpc.KindFileChange || len(item.Changes) != 1 {
		t.Fatalf("file change item = %+v", item)
	}
	ch := item.Changes[0]
	if ch.Path != "main.go" || ch.Additions != 1 || ch.Deletions != 1 || !strings.Contains(ch.Diff, "+new line") {
		t.Fatalf("file change = %+v", ch)
	}
}

func assertRichMCPItem(t *testing.T, item rpc.Item) {
	t.Helper()
	if item.Type != rpc.KindMCP || item.Server != "docs" || item.Tool != "lookup" || item.Output != "found 2 entries" {
		t.Fatalf("mcp item = %+v", item)
	}
}

func checkRichExportMarkdown(t *testing.T, home string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Home: home, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"export", "th-rich"}); code != 0 || stderr.Len() != 0 {
		t.Fatalf("rich export markdown exit %d stderr %q", code, stderr.String())
	}
	md := stdout.String()
	for _, want := range []string{
		"### Command: `go test ./...`",
		"PASS all tests",
		"exit 0",
		"/tmp/spill-exec.log",
		"### File Changes",
		"main.go (update +1 -1)",
		"+new line",
		"### Tool: `docs/lookup`",
		"found 2 entries",
		"all done",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("rich markdown export missing %q:\n%s", want, md)
		}
	}
}

func TestCLIExportFromRPC(t *testing.T) {
	threadJSON, err := rpc.Marshal(rpc.ThreadReadResponse{
		Thread: rpc.Thread{
			ID:     "th-rpc",
			Model:  "anthropic/claude-opus-5-5",
			Status: rpc.ThreadStatus{Type: "idle"},
			Turns: []rpc.Turn{{
				ID:     "u-1",
				Status: "completed",
				Items: []rpc.Item{
					{Type: rpc.KindUser, ID: "u1", Text: "prompt via rpc"},
					{Type: rpc.KindAgent, ID: "a1", Text: "reply via rpc"},
				},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	dial := func(ctx context.Context) (io.ReadWriteCloser, error) {
		return scriptedExportDial(t, ctx, threadJSON)
	}
	var stdout, stderr bytes.Buffer
	env := CLIEnv{Product: config.ProductDal, Dial: dial, Stdout: &stdout, Stderr: &stderr}
	if code := RunCLI(t.Context(), env, []string{"export", "th-rpc", "--format", "markdown"}); code != 0 || stderr.Len() != 0 {
		t.Fatalf("rpc export exit %d stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "reply via rpc") {
		t.Fatalf("rpc export markdown = %q", stdout.String())
	}
}

func scriptedExportDial(t *testing.T, ctx context.Context, reply jsontext.Value) (io.ReadWriteCloser, error) {
	t.Helper()
	client, server := net.Pipe()
	conn := rpc.NewConn(ctx, server, func(_ context.Context, method string, _ jsontext.Value) (jsontext.Value, error) {
		switch method {
		case "initialize":
			return jsontext.Value(`{}`), nil
		case "thread/read":
			return reply, nil
		default:
			return jsontext.Value(`{}`), nil
		}
	})
	t.Cleanup(func() { _ = conn.Close() })
	return client, nil
}

func TestCLIFlagsPresetGateAndWorktree(t *testing.T) {
	checkInteractiveFlagForwarding(t)
	checkHeadlessPresetAndGate(t)
	checkPrepareWorktree(t)
}

func checkInteractiveFlagForwarding(t *testing.T) {
	t.Helper()
	clearProviderKeys(t)
	repo := initTempGitRepo(t)
	t.Chdir(repo)
	var captured TUIOptions
	env := CLIEnv{
		Product: config.ProductDal,
		Stdout:  &bytes.Buffer{},
		Stderr:  &bytes.Buffer{},
		TUI: func(_ context.Context, opts TUIOptions) error {
			captured = opts
			return nil
		},
	}
	if code := RunCLI(t.Context(), env, []string{"--preset", "Deep", "--gate", "true", "--worktree"}); code != 0 {
		t.Fatalf("interactive flags exit = %d", code)
	}
	assertInteractiveWorktreeOpts(t, repo, captured)
	checkInteractiveNonGitWorktree(t, env)
}

func assertInteractiveWorktreeOpts(t *testing.T, repo string, captured TUIOptions) {
	t.Helper()
	if captured.Model == "" || captured.Preset != "Deep" || captured.Gate != "true" {
		t.Fatalf("captured preset/gate opts = %+v", captured)
	}
	if !captured.Worktree || !captured.ExplicitCwd || !strings.HasPrefix(captured.Cwd, filepath.Join(repo, ".outline", "worktree")) {
		t.Fatalf("captured worktree opts = %+v", captured)
	}
}

func checkInteractiveNonGitWorktree(t *testing.T, env CLIEnv) {
	t.Helper()
	t.Chdir(t.TempDir())
	var errOut bytes.Buffer
	env.Stderr = &errOut
	if code := RunCLI(t.Context(), env, []string{"--worktree"}); code == 0 || !strings.Contains(errOut.String(), "--worktree requires a git repository") {
		t.Fatalf("non-git --worktree exit = %d stderr = %q", code, errOut.String())
	}
}

func checkHeadlessPresetAndGate(t *testing.T) {
	t.Helper()
	daemonPass := newScriptedDaemon(t, itemNote("th-1", "u1", `{"type":"agentMessage","id":"a","text":"ok"}`), completedTurn())
	code, _, stderr := runHeadless(t, daemonPass, nil, "-p", "check", "--preset", "Light", "--gate", "true")
	if code != 0 || stderr != "" {
		t.Fatalf("headless --preset --gate true: exit %d stderr %q", code, stderr)
	}
	starts := daemonPass.startedParams()
	if len(starts) != 1 || starts[0].Gate != "true" {
		t.Fatalf("headless --gate thread/start params = %+v, want Gate=true", starts)
	}
	daemonFail := newScriptedDaemon(t,
		itemNote("th-1", "u1", `{"type":"agentMessage","id":"a","text":"ok"}`),
		scriptedNote{method: "turn/completed", params: `{"threadId":"th-1","turn":{"id":"u1","items":[],"status":"failed","error":{"message":"gate command failed: exit status 3"}}}`},
	)
	code, _, stderr = runHeadless(t, daemonFail, nil, "-p", "check", "--gate", "exit 3")
	if code != 1 || !strings.Contains(stderr, "gate command failed") {
		t.Fatalf("headless --gate fail: exit %d stderr %q", code, stderr)
	}
	starts = daemonFail.startedParams()
	if len(starts) != 1 || starts[0].Gate != "exit 3" {
		t.Fatalf("headless --gate fail thread/start params = %+v, want Gate=exit 3", starts)
	}
}

func checkPrepareWorktree(t *testing.T) {
	t.Helper()
	repo := initTempGitRepo(t)
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	wtDir, err := prepareWorktree(t.Context(), repo)
	if err != nil {
		t.Fatalf("prepareWorktree: %v", err)
	}
	if !strings.HasPrefix(wtDir, filepath.Join(repo, ".outline", "worktree")) {
		t.Fatalf("worktree path = %q, want under .outline/worktree", wtDir)
	}
	if _, statErr := os.Stat(filepath.Join(wtDir, "README.md")); statErr != nil {
		t.Fatalf("worktree missing tracked file: %v", statErr)
	}
}

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := testdir.Canonical(t)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "test"},
		{"config", "user.email", "test@example.com"},
		{"add", "README.md"},
		{"commit", "-qm", "seed"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	return dir
}

func TestResolveCLIPresetModelRespectsHomeAndAuth(t *testing.T) {
	clearProviderKeys(t)
	t.Setenv("DAL_HOME", t.TempDir())

	home := t.TempDir()
	cfgBody := "[presets.team]\ndefault = \"google/gemini-3.8-flash\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if addErr := store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-openai-only"}); addErr != nil {
		t.Fatal(addErr)
	}

	assertCLIPresetModel(t, home, "team", "google/gemini-3.8-flash")
	assertCLIPresetModel(t, home, "Balanced", "openai/gpt-6.2-sol")
	t.Setenv("OPENAI_API_KEY", "sk-env-openai")
	assertCLIPresetModel(t, "", "Balanced", "openai/gpt-6.2-sol")
}

func assertCLIPresetModel(t *testing.T, home, preset, want string) {
	t.Helper()
	got, err := ResolvePresetModel(config.ProductDal, home, t.TempDir(), preset)
	if err != nil || got != want {
		t.Fatalf("ResolvePresetModel(home=%q, preset=%q) = (%q, %v), want %q", home, preset, got, err, want)
	}
}
