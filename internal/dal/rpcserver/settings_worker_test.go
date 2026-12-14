package rpcserver

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/testdir"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

type settingsHost func(*testing.T, config.Config) *agent.Host

func CheckWorkerSettings(t *testing.T, open settingsHost) {
	for _, tc := range []struct {
		key   string
		check func(*testing.T)
	}{
		{"approval", checkApprovalDefault},
		{"sandbox.mode", checkSandboxDefault},
		{"sandbox.writable_roots", checkWritableRoots},
		{"sandbox.network", checkNetworkPolicy},
		{"sandbox.on_unavailable", checkUnavailablePolicy},
		{"model_reasoning_effort", checkLiveEffort},
		{"tool_mode", checkLiveTools},
		{"edit_style", func(t *testing.T) { checkLiveEditor(t, open) }},
		{"edit_style/model_override", func(t *testing.T) { checkModelEditor(t, open) }},
		{"shell_env", func(t *testing.T) { checkLiveShell(t, open) }},
		{"memory.enabled", checkProjectMemory},
		{"edit_review.enabled", checkEditReview},
		{"usage_reserve_pct", func(t *testing.T) { checkThreadReserve(t, open) }},
	} {
		t.Run(tc.key, tc.check)
	}
}

func workerThread(t *testing.T, r *rig, c *wireClient) *agent.Thread {
	t.Helper()
	id := startThread(t, r, c, nil)
	thread, err := r.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return thread
}

func threadDefaults(t *testing.T, thread *agent.Thread) agent.Settings {
	t.Helper()
	settings, err := thread.Settings()
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func checkApprovalDefault(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	first := workerThread(t, r, c)
	c.ok("config/value/write", batchEdit("approval", "ask"), nil)
	next := workerThread(t, r, c)
	if old, fresh := threadDefaults(t, first).Approval, threadDefaults(t, next).Approval; old != config.ApprovalAuto || fresh != config.ApprovalAsk {
		t.Fatalf("approval on existing and new threads = %s, %s, want auto, ask", old, fresh)
	}
}

func sandboxWorker(t *testing.T) (*rig, *wireClient) {
	t.Helper()
	r := newRig(t, config.ApprovalAuto)
	r.cfg.SandboxCapabilities = availableSandboxCapabilities
	setDefaultSettings(t, r)
	return r, r.connect()
}

func checkSandboxDefault(t *testing.T) {
	r, c := sandboxWorker(t)
	first := workerThread(t, r, c)
	c.ok("config/value/write", batchEdit("sandbox.mode", "read-only"), nil)
	next := workerThread(t, r, c)
	if old, fresh := threadDefaults(t, first).Sandbox, threadDefaults(t, next).Sandbox; old != config.SandboxWorkspaceWrite || fresh != config.SandboxReadOnly {
		t.Fatalf("sandbox on existing and new threads = %s, %s, want workspace-write, read-only", old, fresh)
	}
}

func checkWritableRoots(t *testing.T) {
	r, c := sandboxWorker(t)
	thread := workerThread(t, r, c)
	root := testdir.Canonical(t)
	c.ok("config/value/write", batchEdit("sandbox.writable_roots", []string{root}), nil)
	policy, err := thread.ExecSandbox()
	if err != nil || !slices.Contains(policy.WritableRoots, root) {
		t.Fatalf("exec roots = %v, %v, want %s included", policy.WritableRoots, err, root)
	}
}

func checkNetworkPolicy(t *testing.T) {
	r, c := sandboxWorker(t)
	thread := workerThread(t, r, c)
	c.ok("config/value/write", batchEdit("sandbox.network", "deny"), nil)
	policy, err := thread.ExecSandbox()
	if err != nil || policy.Network != runner.NetworkDeny {
		t.Fatalf("exec network = %s, %v, want deny", policy.Network, err)
	}
}

func checkUnavailablePolicy(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.SandboxCapabilities = unavailableSandboxCapabilities
	setDefaultSettings(t, r)
	c := r.connect()
	thread := workerThread(t, r, c)
	if _, err := thread.ExecSandbox(); err != nil {
		t.Fatal(err)
	}
	c.ok("config/value/write", batchEdit("sandbox.on_unavailable", "fail"), nil)
	if _, err := thread.ExecSandbox(); !errors.Is(err, agent.ErrSandboxUnavailable) {
		t.Fatalf("exec with unavailable sandbox = %v, want rejection", err)
	}
}

func checkLiveEffort(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	requests := recordRequestsListing(t, r, `{"data":[{"id":"gpt-6.1-sol"}]}`)
	r.cfg.Config.Model = "openai/gpt-6.1-sol"
	reopen(t, r)
	c := r.connect()
	id := startThread(t, r, c, nil)
	c.ok("config/value/write", batchEdit("model_reasoning_effort", "high"), nil)
	overrideTurn(t, c, prompt(id, "hello"))
	seen := requests.seen()
	if len(seen) == 0 || seen[len(seen)-1].effort != "high" {
		t.Fatalf("existing thread requests = %+v, want high effort", seen)
	}
}

func requestTools(t *testing.T, r *rig) map[string]string {
	t.Helper()
	r.llm.mu.Lock()
	defer r.llm.mu.Unlock()
	var request struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(r.llm.bodies[len(r.llm.bodies)-1]), &request); err != nil {
		t.Fatal(err)
	}
	tools := make(map[string]string, len(request.Tools))
	for _, spec := range request.Tools {
		tools[spec.Name] = spec.Description
	}
	return tools
}

func checkLiveTools(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.ToolMode = config.ToolModeNormal
	r.cfg.Extension = scripthost.New(scripthost.Config{ModeFn: func() config.ToolMode { return r.host.Config().ToolMode }})
	reopen(t, r)
	c := r.connect()
	id := startThread(t, r, c, nil)
	overrideTurn(t, c, prompt(id, "first"))
	if _, ok := requestTools(t, r)["read"]; !ok {
		t.Fatal("normal mode did not expose read")
	}
	c.ok("config/value/write", batchEdit("tool_mode", "eval-only"), nil)
	overrideTurn(t, c, prompt(id, "second"))
	tools := requestTools(t, r)
	if _, ok := tools["eval"]; !ok {
		t.Fatal("eval-only mode omitted eval")
	}
	for name := range tools {
		if name != "ask" && name != "yield" && name != "eval" {
			t.Fatalf("eval-only mode exposed %s", name)
		}
	}
}

func appWorker(t *testing.T, open settingsHost) *rig {
	t.Helper()
	r := &rig{t: t, home: t.TempDir(), cwd: t.TempDir(), llm: newFakeLLM(t)}
	t.Setenv("DALGONA_HOME", r.home)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SETTINGS_PROVIDER_KEY", "local-test")
	cfg, err := config.Load(config.ProductDalgona, r.cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Model = "local/gpt-test"
	cfg.Providers = map[string]config.ProviderSpec{"local": {Wire: config.WireOpenAIResponses, BaseURL: r.llm.server.URL, APIKeyEnv: "SETTINGS_PROVIDER_KEY"}}
	cfg.Sandbox.Mode = config.SandboxOff
	r.host = open(t, cfg)
	return r
}

func checkModelEditor(t *testing.T, open settingsHost) {
	r := appWorker(t, func(t *testing.T, cfg config.Config) *agent.Host {
		cfg.EditStyle.Rows = []config.EditStyleRow{{Glob: "local/*", Style: "apply_patch"}}
		return open(t, cfg)
	})
	c := r.connect()
	id := startThread(t, r, c, nil)
	c.ok("config/value/write", batchEdit("edit_style", "hashline"), nil)
	overrideTurn(t, c, prompt(id, "edit"))
	if _, ok := requestTools(t, r)["apply_patch"]; !ok {
		t.Fatal("global style replaced the matching model's apply_patch tool")
	}
}

func checkLiveEditor(t *testing.T, open settingsHost) {
	r := appWorker(t, open)
	c := r.connect()
	id := startThread(t, r, c, nil)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	prefix := sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"delta":"reading"}`)
	r.llm.push(llmReply{prefix: prefix, gate: gate, body: sseCall("read-first", "read", `{"path":"a.txt"}`)})
	writeWorkspaceFile(t, r, "a.txt", "one")
	startTurn(t, c, id, "first")
	c.await("item/agentMessage/delta", nil)
	if !strings.Contains(requestTools(t, r)["patch"], "*** Find") {
		t.Fatal("initial request omitted anchor patch instructions")
	}
	c.ok("config/value/write", batchEdit("edit_style", "hashline"), nil)
	release()
	log := readTurn(t, c.collect())
	if log.status != rpc.StatusCompleted || r.llm.requests() != 2 || !strings.Contains(requestTools(t, r)["patch"], "*** Find") {
		t.Fatalf("in-flight turn lost anchor tools: status %s, requests %d", log.status, r.llm.requests())
	}
	overrideTurn(t, c, prompt(id, "second"))
	if !strings.Contains(requestTools(t, r)["patch"], "[PATH#TAG]") {
		t.Fatal("next model request did not advertise hashline patch syntax")
	}
}

func checkProjectMemory(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Product = config.ProductDalgona
	r.cfg.Config.Product = config.ProductDalgona
	var reads atomic.Int32
	r.cfg.MemorySource = func(context.Context, string) (string, error) {
		reads.Add(1)
		return "project memory", nil
	}
	setDefaultSettings(t, r)
	c := r.connect()
	overrideTurn(t, c, prompt(startThread(t, r, c, nil), "first"))
	before := reads.Load()
	c.ok("config/value/write", batchEdit("memory.enabled", false), nil)
	overrideTurn(t, c, prompt(startThread(t, r, c, nil), "second"))
	if after := reads.Load(); before == 0 || after != before {
		t.Fatalf("memory reads before and after disabling = %d, %d, want only before", before, after)
	}
}

func checkEditReview(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	r.cfg.Product = config.ProductDalgona
	r.cfg.Config.Product = config.ProductDalgona
	var requested atomic.Bool
	r.cfg.EditJudge = func(context.Context, string) (decide.Client, string, error) {
		requested.Store(true)
		return nil, "", errors.New("review unavailable")
	}
	editStyleTools(t, r)
	writeWorkspaceFile(t, r, "a.txt", "one\n")
	c := r.connect()
	id := startThread(t, r, c, nil)
	c.ok("config/value/write", batchEdit("editReview", true), nil)
	r.llm.push(llmReply{body: sseCall("p", "patch", `{"changes":[{"path":"a.txt","old":"one","new":"two"}]}`)})
	overrideTurn(t, c, prompt(id, "change one to two"))
	if !requested.Load() {
		t.Fatal("next edit did not request a review judge")
	}
}
