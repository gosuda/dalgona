package scripthost_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

const productDefaultDecisionsModel = "typesafe/jev-1.14"

type judgeServer struct {
	server   *httptest.Server
	requests atomic.Int32
}

func newJudgeServer(t *testing.T, hold <-chan struct{}) *judgeServer {
	t.Helper()
	s := &judgeServer{}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || len(body) == 0 {
			http.Error(w, "judge ask must be a POST with a payload", http.StatusBadRequest)
			return
		}
		s.requests.Add(1)
		if hold != nil && bytes.Contains(body, []byte("hold")) {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = io.WriteString(w, `{"answers":{"ok":{"type":"noul","noul":0.9}}}`)
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *judgeServer) client(_ context.Context, modelName, _ string) (decide.Client, error) {
	if modelName == "" {
		modelName = productDefaultDecisionsModel
	}
	return decide.NewDecisions(decide.DecisionsConfig{
		BaseURL: s.server.URL, Model: "openrouter/" + modelName, HTTPClient: s.server.Client(),
		Token: func(context.Context) (string, error) { return "token", nil },
	}), nil
}

func withJudge(judge *judgeServer) func(*harness) {
	return func(h *harness) { h.scripts.Judge = judge.client }
}

type crash struct {
	parent string
	home   string
	cwd    string
}

func crashDuringEval(t *testing.T, code string, ready func(h *harness, parent string)) crash {
	t.Helper()
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	crashed := newHarness(t, withJudge(newJudgeServer(t, hold)))
	crashed.model.push(evalCall(code))
	parent := crashed.run("run the cell")
	ready(crashed, parent.ID())
	home := t.TempDir()
	copyHome(t, crashed.home, home)
	return crash{parent: parent.ID(), home: home, cwd: crashed.cwd}
}

func (c crash) revive(t *testing.T, judge *judgeServer) []event.Seqd {
	t.Helper()
	revived := newHarness(t, withJudge(judge), func(h *harness) { h.cwd, h.cfg.Config.Cwd = c.cwd, c.cwd })
	revived.model.push(text("cell finished"))
	revived.open(c.home)
	if err := revived.host.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	parent, err := revived.host.Resume(t.Context(), c.parent)
	if err != nil {
		t.Fatal(err)
	}
	return revived.idle(parent)
}

func holdCommand() string {
	if runtime.GOOS == "windows" {
		return "ping -n 30 127.0.0.1 >nul"
	}
	return "sleep 30"
}

func nestedDone(callID string) func([]event.Seqd) bool {
	return func(events []event.Seqd) bool {
		_, ok := outputs(events)[callID]
		return ok
	}
}

func TestScriptReplaysRecordedEffectsAfterCrash(t *testing.T) {
	t.Parallel()
	code := "tools.exec(command = \"echo one >> log.txt\")\ntools.exec(command = \"echo two >> log.txt\")\na = ctx.judge(\"hold\", {\"ok\": {\"type\": \"noul\"}})\na.answers[\"ok\"].noul"
	c := crashDuringEval(t, code, func(h *harness, parent string) { h.await(parent, nestedDone("e/2")) })
	judge := newJudgeServer(t, nil)
	events := c.revive(t, judge)
	log, err := os.ReadFile(filepath.Join(c.cwd, "log.txt"))
	if err != nil || !slices.Equal(strings.Fields(string(log)), []string{"one", "two"}) {
		t.Fatalf("log = %q, %v", log, err)
	}
	if got := outputs(events)["e"].Output; !strings.Contains(got, `"status":"completed"`) || !strings.Contains(got, `"value":0.9`) {
		t.Fatalf("eval output = %s", got)
	}
	if judge.requests.Load() != 1 || count(events, event.TypeScriptCompleted) != 1 {
		t.Fatalf("judge requests = %d, script.completed = %d", judge.requests.Load(), count(events, event.TypeScriptCompleted))
	}
}

func TestRecoveredEvalReturnsRecordedOutcome(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	home := t.TempDir()
	store, err := journal.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	sourceBlob, err := store.PutBlob([]byte("7"))
	if err != nil {
		t.Fatal(err)
	}
	args := jsontext.Value(`{"code":"7"}`)
	records := []event.Event{
		event.SessionCreated{ID: "t1", Cwd: h.cwd, Model: h.cfg.Config.Model, Approval: string(h.cfg.Config.Approval), Sandbox: "off", Runner: "local"},
		event.TurnStarted{TurnID: "t"},
		event.UserMessage{ItemID: "m1", TurnID: "t", Kind: "prompt", Text: "run it"},
		event.AssistantMessage{ItemID: "a1", TurnID: "t", StopReason: "tool_calls", ToolCalls: []event.ToolCall{{ID: "e", Name: "eval", Args: args}}},
		event.ToolStarted{CallID: "e", TurnID: "t", Tool: "eval", Class: "script", Args: args},
		event.ScriptStarted{RunID: "e", SourceBlob: event.BlobRef{Blob: sourceBlob, Bytes: 1}, Entry: "eval", Args: args, Seed: 1},
		event.ScriptCompleted{RunID: "e", OK: true, Value: jsontext.Value("8")},
	}
	appendRecords(t, store, records)
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	h.model.push(text("done"))
	h.open(home)
	if err = h.host.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	thread, err := h.host.Resume(t.Context(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	events := h.idle(thread)
	want, err := (script.Outcome{Status: script.StatusCompleted, Value: jsontext.Value("8")}).Reply("e")
	if err != nil {
		t.Fatal(err)
	}
	if got := outputs(events)["e"].Output; got != string(want) {
		t.Fatalf("recovered eval output = %s, want %s", got, want)
	}
}

func appendRecords(t *testing.T, store *journal.Store, records []event.Event) {
	t.Helper()
	raws := make([][]byte, 0, len(records))
	for _, item := range records {
		raw, err := event.Encode(item)
		if err != nil {
			t.Fatal(err)
		}
		raws = append(raws, raw)
	}
	if _, err := store.Append(t.Context(), "t1", raws...); err != nil {
		t.Fatal(err)
	}
}

func TestEvalKilledMidExecRecoversIndeterminate(t *testing.T) {
	t.Parallel()
	c := crashDuringEval(t, "tools.exec(command = \""+holdCommand()+"\")\n1", func(h *harness, parent string) {
		h.await(parent, func(events []event.Seqd) bool { return count(events, event.TypeToolStarted) == 2 })
	})
	events := c.revive(t, newJudgeServer(t, nil))
	done := outputs(events)
	if !strings.Contains(done["e"].Output, `"status":"indeterminate"`) || done["e"].OK {
		t.Fatalf("eval output = %+v", done["e"])
	}
	if done["e/1"].OK || done["e/1"].Recovered != "interrupted" {
		t.Fatalf("nested exec = %+v", done["e/1"])
	}
	for _, item := range events {
		if completed, ok := item.Event.(event.ScriptCompleted); ok && completed.OK {
			t.Fatalf("script.completed = %+v", completed)
		}
	}
}

func TestJudgeBatchReplaysSettledItems(t *testing.T) {
	t.Parallel()
	code := "r = ctx.judge_batch([\"a\", \"b\", \"hold\"], {\"ok\": {\"type\": \"noul\"}}, concurrency = 3)\n[x.answers[\"ok\"].noul for x in r] + [x.model for x in r]"
	c := crashDuringEval(t, code, func(h *harness, parent string) {
		h.await(parent, func(events []event.Seqd) bool { return count(events, event.TypeScriptEffect) >= 2 })
	})
	judge := newJudgeServer(t, nil)
	events := c.revive(t, judge)
	if got := outputs(events)["e"].Output; !strings.Contains(got, `"value":[0.9,0.9,0.9,"`+productDefaultDecisionsModel+`","`+productDefaultDecisionsModel+`","`+productDefaultDecisionsModel+`"]`) {
		t.Fatalf("eval output = %s", got)
	}
	if judge.requests.Load() != 1 {
		t.Fatalf("judge requests after recovery = %d, want 1", judge.requests.Load())
	}
}

type roleProvider struct {
	mu      sync.Mutex
	models  []string
	replies map[string][]reply
}

func (p *roleProvider) respond(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model string `json:"model"`
	}
	if err := json.UnmarshalRead(r.Body, &request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	next, ok := p.next(request.Model)
	if !ok {
		http.Error(w, "no reply queued for model "+request.Model, http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, next.body)
}

func (p *roleProvider) next(modelName string) (reply, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.models = append(p.models, modelName)
	queued := p.replies[modelName]
	if len(queued) == 0 {
		return reply{}, false
	}
	p.replies[modelName] = queued[1:]
	return queued[0], true
}

func (p *roleProvider) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.models)
}

func TestJudgeRoleResolvesAgainstTheThreadModel(t *testing.T) {
	provider := &roleProvider{replies: map[string][]reply{
		"gpt-test":   {evalCall("a = ctx.judge(\"state\", {\"ok\": {\"type\": \"noul\"}}, model = \"smol\")\na.answers[\"ok\"].noul"), text("done")},
		"gpt-6-luna": {text(`{"ok":0.9}`)},
	}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"gpt-test"},{"id":"gpt-6-luna"}]}`)
	})
	mux.HandleFunc("POST /responses", provider.respond)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	t.Setenv("OPENAI_BASE_URL", server.URL)
	t.Setenv("OPENAI_API_KEY", "key")
	logger := slog.New(slog.DiscardHandler)
	cfg := config.Config{
		Home: t.TempDir(), Cwd: t.TempDir(), Approval: config.ApprovalYolo, Sandbox: config.SandboxConfig{Mode: config.SandboxOff},
		Product: config.ProductDalgona, Reasoning: config.ReasoningDefault, StreamStartTimeout: time.Minute, StreamIdleTimeout: time.Minute,
		Providers: map[string]config.ProviderSpec{"lab": {BaseURL: server.URL + "/lab"}},
	}
	batteries := func(_ context.Context, base app.Base) (app.Batteries, error) {
		return app.Batteries{Extension: scripthost.New(scripthost.Config{Judge: base.Judge, Mode: config.ToolModeEvalOnly, Logger: logger})}, nil
	}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{Product: config.ProductDalgona, Config: &cfg, Logger: logger, Batteries: batteries})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	thread, err := host.Start(t.Context(), agent.ThreadSpec{Model: "lab/m"})
	if err != nil {
		t.Fatal(err)
	}
	if err := thread.Submit(t.Context(), agent.Input{Kind: agent.InputPrompt, Text: "judge it", Model: "openai/gpt-test"}); err != nil {
		t.Fatal(err)
	}
	output := outputs(settled(t, thread))["e"].Output
	if !slices.Contains(provider.seen(), "gpt-6-luna") || !strings.Contains(output, `"value":0.9`) {
		t.Fatalf("provider models = %q, eval output = %s", provider.seen(), output)
	}
}

func settled(t *testing.T, thread *agent.Thread) []event.Seqd {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		status, err := thread.Status()
		if err != nil {
			t.Fatal(err)
		}
		if !status.Busy {
			records, _, err := thread.Records()
			if err != nil {
				t.Fatal(err)
			}
			return records
		}
	}
	t.Fatalf("thread %s stayed busy", thread.ID())
	return nil
}

func TestDirectCallToFoldedToolIsDeclined(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(toolCall("x", "exec", `{"command":"echo hi"}`), text("done"))
	done := outputs(h.idle(h.run("run it")))
	if want := "tool exec is not available in tool_mode eval-only; call it from eval"; done["x"].Output != want {
		t.Fatalf("direct call = %+v", done["x"])
	}
}

func TestCellSpawnsChildrenThroughTaskAndSpawn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.scripts.Mode = config.ToolModeNormal
		h.scripts.Eval = config.EvalConfig{Uses: []string{"task"}, Set: true}
	})
	h.model.routes["child a"] = []reply{yield("ya", `"A"`)}
	h.model.routes["child b"] = []reply{text("B done")}
	h.model.push(evalCall("r = tools.task(prompt = \"child a\")\nw = ctx.wait([ctx.spawn(\"child b\")])\n[r, w[0]]"), text("done"))
	events := h.idle(h.run("run the cell"))
	if got := outputs(events)["e"].Output; !strings.Contains(got, `"value":["{\"data\":\"A\"}","B done"]`) {
		t.Fatalf("eval output = %s", got)
	}
	if spawned := count(events, event.TypeChildSpawned); spawned != 2 || h.model.requests("child a") != 1 {
		t.Fatalf("child.spawned = %d, child a requests = %d", spawned, h.model.requests("child a"))
	}
}

func TestNestedExecAsksInAskMode(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.scripts.Mode = config.ToolModeNormal
		h.cfg.Config.Approval = config.ApprovalAsk
	})
	if err := os.WriteFile(filepath.Join(h.cwd, "notes.txt"), []byte("read class bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.model.push(evalCall("tools.exec(command = 'echo hi > exec-proof.txt')"), text("done"))
	events := h.idle(h.run("run it"))
	resolved := decisions(events)
	nested, ok := resolved["e/1"]
	if !ok || nested.Decision != "decline" || nested.By != "mode:ask" || nested.Reason != "declined: no client could approve this call" {
		t.Fatalf("nested decision e/1 = %+v, all decisions = %+v", nested, resolved)
	}
	if _, err := os.Stat(filepath.Join(h.cwd, "exec-proof.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("declined exec left a fixture file: %v", err)
	}
	requireAskModeAcceptsReadClass(t, h)
}

func TestTaskInCellAsksNothingInAskModeAndItsChildStillAsksForExec(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.scripts.Mode = config.ToolModeNormal
		h.scripts.Eval = config.EvalConfig{Uses: []string{"task"}, Set: true}
		h.cfg.Config.Approval = config.ApprovalAsk
	})
	h.model.routes["child a"] = []reply{toolCall("cx", "exec", `{"command":"echo hi > child-proof.txt"}`), yield("ya", `"A"`)}
	h.model.push(evalCall(`tools.task(prompt = "child a")`), text("done"))
	events := h.idle(h.run("run the cell"))
	spawn, ok := decisions(events)["e/1"]
	if !ok || spawn.Decision != "accept" || spawn.By != "mode:ask" {
		t.Fatalf("task decision e/1 = %+v, all decisions = %+v, want a mechanical mode:ask accept", spawn, decisions(events))
	}
	children := spawnedChildren(events)
	if len(children) != 1 {
		t.Fatalf("child.spawned = %v, want one child", children)
	}
	requireChildExecDeclined(t, h, children[0])
}

func requireChildExecDeclined(t *testing.T, h *harness, child string) {
	t.Helper()
	nested, ok := decisions(h.events(child))["cx"]
	if !ok || nested.Decision != "decline" || nested.By != "mode:ask" || nested.Reason != "declined: no client could approve this call" {
		t.Fatalf("child exec decision cx = %+v, want a mode:ask decline that no client could approve", nested)
	}
	if _, err := os.Stat(filepath.Join(h.cwd, "child-proof.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("declined child exec left a fixture file: %v", err)
	}
}

func requireAskModeAcceptsReadClass(t *testing.T, h *harness) {
	t.Helper()
	h.model.push(evalCall("tools.read(path = 'notes.txt')"), text("done"))
	readEvents := h.idle(h.run("read it"))
	for id, decision := range decisions(readEvents) {
		if decision.Decision != "accept" || decision.By != "mode:ask" {
			t.Fatalf("read-class decision %s = %+v, want a mechanical mode:ask accept", id, decision)
		}
	}
	if got := outputs(readEvents)["e"].Output; !strings.Contains(got, "1:read class bytes") {
		t.Fatalf("read cell output = %s", got)
	}
}

func TestJudgeEnvelopeKeepsReservedQuestionNames(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"answers":{"model":{"type":"noul","noul":0.5},"fallback":{"type":"noul","noul":0.5},"answers":{"type":"noul","noul":0.5}}}`)
	}))
	t.Cleanup(server.Close)
	h := newHarness(t, func(h *harness) {
		h.scripts.Judge = func(_ context.Context, _, _ string) (decide.Client, error) {
			return decide.NewDecisions(decide.DecisionsConfig{
				BaseURL: server.URL, Model: "openrouter/" + productDefaultDecisionsModel,
				Token: func(context.Context) (string, error) { return "token", nil },
			}), nil
		}
	})
	code := "a = ctx.judge(\"state\", {\"model\": {\"type\": \"noul\"}, \"fallback\": {\"type\": \"noul\"}, \"answers\": {\"type\": \"noul\"}})\n" +
		"[a.answers[k].noul for k in [\"model\", \"fallback\", \"answers\"]] + [a.model, a.fallback]"
	h.model.push(evalCall(code))
	h.model.push(text("done"))
	events := h.idle(h.run("judge it"))
	if got := outputs(events)["e"].Output; !strings.Contains(got, `"value":[0.5,0.5,0.5,"`+productDefaultDecisionsModel+`",""]`) {
		t.Fatalf("eval output = %s", got)
	}
}

func TestLiveToolModeSwitchUpdatesVisibleAndDirectWithoutRestart(t *testing.T) {
	t.Parallel()
	var mode atomic.Value
	mode.Store(config.ToolModeEvalOnly)
	h := newHarness(t, func(h *harness) {
		h.scripts.Mode = config.ToolModeEvalOnly
		h.scripts.ModeFn = func() config.ToolMode {
			got, _ := mode.Load().(config.ToolMode)
			return got
		}
	})
	if err := h.host.WriteSettings(config.SettingEdit{Key: "tool_mode", Value: string(config.ToolModeEvalOnly)}); err != nil {
		t.Fatal(err)
	}
	h.model.push(text("turn1"))
	thread := h.run("first")
	h.idle(thread)
	if hasRequestTool(t, h.model.request(0), "read") {
		t.Fatal("eval-only mode unexpectedly exposed read directly")
	}

	mode.Store(config.ToolModeNormal)
	if err := h.host.WriteSettings(config.SettingEdit{Key: "tool_mode", Value: string(config.ToolModeNormal)}); err != nil {
		t.Fatal(err)
	}
	h.model.push(text("turn2"))
	if err := thread.Submit(t.Context(), agent.Input{Text: "second"}); err != nil {
		t.Fatal(err)
	}
	h.idle(thread)
	if !hasRequestTool(t, h.model.request(1), "read") {
		t.Fatal("normal mode after live switch did not expose read directly")
	}
}

func hasRequestTool(t *testing.T, body []byte, name string) bool {
	t.Helper()
	var req struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode model request: %v", err)
	}
	for _, item := range req.Tools {
		if item.Name == name {
			return true
		}
	}
	return false
}

func seedCrashedDAGTurn(t *testing.T, h *harness) string {
	t.Helper()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "custom",
		Graph: &scripthost.Graph{
			Nodes: []scripthost.Node{
				{ID: "step-a", Prompt: "run step a"},
				{ID: "step-b", Needs: []string{"step-a"}, Prompt: "run step b"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	encodedPlan, err := json.Marshal(plan)
	if err != nil {
		t.Fatalf("marshal plan: %v", err)
	}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if appendErr := thread.Append(t.Context(),
		event.TurnStarted{TurnID: "turn-dag-1"},
		event.UserMessage{TurnID: "turn-dag-1", ItemID: "item-dag-1", Kind: string(agent.InputPrompt), Text: "run custom", Verbatim: true},
	); appendErr != nil {
		t.Fatalf("append turn: %v", appendErr)
	}
	fx := scripthost.NewEffects(thread, h.scripts)
	if _, _, startErr := fx.Started(script.RunStart{
		ID:     "run-recover-1",
		Source: encodedPlan,
		Entry:  "custom",
		Args:   jsontext.Value("null"),
		Seed:   1,
	}); startErr != nil {
		t.Fatalf("fx.Started: %v", startErr)
	}
	if closeErr := thread.Close(); closeErr != nil {
		t.Fatalf("Close: %v", closeErr)
	}
	return thread.ID()
}

func TestDAGExternalTurnRecoveryResumesPlanWithoutModelPrompt(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.scripts.Mode = config.ToolModeNormal
	})
	threadID := seedCrashedDAGTurn(t, h)
	h.model.push(yield("ya", `"A-out"`), yield("yb", `"B-out"`))

	resumed, err := h.host.Resume(t.Context(), threadID)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	t.Cleanup(func() { _ = resumed.Close() })
	records := h.idle(resumed)
	if h.model.requests("run custom") != 0 || count(records, event.TypeScriptCompleted) != 1 {
		t.Fatalf("run custom requests = %d, script.completed = %d", h.model.requests("run custom"), count(records, event.TypeScriptCompleted))
	}
	req0 := string(h.model.request(0))
	if !strings.Contains(req0, "run step a") || strings.Contains(req0, "run custom") {
		t.Fatalf("first child model request = %s, want step-a without 'run custom'", req0)
	}
	if req1 := string(h.model.request(1)); !strings.Contains(req1, "run step b") {
		t.Fatalf("second child model request did not run step-b: %s", req1)
	}
}
