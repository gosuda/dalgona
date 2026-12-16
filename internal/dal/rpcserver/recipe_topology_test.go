package rpcserver

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func setupConfinedWorkspaceRig(t *testing.T) (*rig, string) {
	t.Helper()
	r := newRig(t, config.ApprovalYolo)
	outside := t.TempDir()
	writeTestFile(t, outside, "outside.star", "plan = {\"nodes\": [{\"id\": \"o1\", \"prompt\": \"hi\"}]}\n")
	if err := os.MkdirAll(filepath.Join(r.cwd, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, r.cwd, filepath.Join("sub", "local.star"), "plan = {\"nodes\": [{\"id\": \"l1\", \"prompt\": \"hi\"}]}\n")
	writeTestFile(t, r.cwd, "not-star.txt", "plain text\n")
	if err := os.Symlink(outside, filepath.Join(r.cwd, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "missing.star"), filepath.Join(r.cwd, "dangling.star")); err != nil {
		t.Fatal(err)
	}
	return r, outside
}

func TestRecipeRunAndScriptRunConfineWorkspacePaths(t *testing.T) {
	r, outside := setupConfinedWorkspaceRig(t)
	var recipeHooks atomic.Int32
	var scriptHooks atomic.Int32
	c := r.connectWith(ServeOptions{
		RecipeRunHook: func(_ context.Context, p rpc.RecipeRunParams) (rpc.RecipeRunResult, error) {
			recipeHooks.Add(1)
			return rpc.RecipeRunResult{RunID: "run-1", ThreadID: p.ThreadID, Target: p.Target, Status: rpc.RecipeRunStatusStarted}, nil
		},
		Extensions: map[string]Extension{
			rpc.MethodScriptRun: func(context.Context, jsontext.Value) (jsontext.Value, error) {
				scriptHooks.Add(1)
				return rpc.Marshal(rpc.CommandResult{ExitCode: 0, Output: "ok"})
			},
		},
	})
	threadID := startThread(t, r, c, nil)

	assertRejectedRecipeTargets(t, c, threadID, r.cwd, outside)
	if recipeHooks.Load() != 0 {
		t.Fatalf("RecipeRunHook called %d times on invalid targets, want 0", recipeHooks.Load())
	}
	assertRejectedScriptEntries(t, c, r.cwd, outside)
	if scriptHooks.Load() != 0 {
		t.Fatalf("script extension called %d times on escaping paths, want 0", scriptHooks.Load())
	}

	var scriptOK rpc.CommandResult
	c.ok(rpc.MethodScriptRun, map[string]any{"entry": filepath.Join("sub", "local.star"), "source": "print(1)", "cwd": r.cwd}, &scriptOK)
	if scriptHooks.Load() != 1 || scriptOK.Output != "ok" {
		t.Fatalf("valid script/run calls=%d res=%+v, want 1 ok", scriptHooks.Load(), scriptOK)
	}

	var absInside rpc.RecipeRunResult
	c.ok(rpc.MethodRecipeRun, map[string]any{
		"threadId": threadID,
		"target":   filepath.Join(r.cwd, "sub", "local.star"),
	}, &absInside)
	if recipeHooks.Load() != 1 || absInside.Status != rpc.RecipeRunStatusStarted {
		t.Fatalf("abs inside cwd recipe/run calls=%d res=%+v", recipeHooks.Load(), absInside)
	}
}

func assertRejectedRecipeTargets(t *testing.T, c *wireClient, threadID, cwd, outside string) {
	t.Helper()
	badCases := []map[string]any{
		{"threadId": threadID, "target": ""},
		{"threadId": threadID, "target": "   "},
		{"threadId": threadID, "target": "unknown-builtin"},
		{"threadId": threadID, "target": "not-star.txt"},
		{"threadId": threadID, "target": "../outside.star"},
		{"threadId": threadID, "target": "sub/../../outside.star"},
		{"threadId": threadID, "target": "sub/../sub/local.star"},
		{"threadId": threadID, "target": filepath.Join(outside, "outside.star")},
		{"threadId": threadID, "target": "escape/outside.star"},
		{"threadId": threadID, "target": "dangling.star"},
		{"threadId": threadID, "target": "sub/local.star", "cwd": outside},
		{"threadId": threadID, "target": "sub/local.star", "cwd": filepath.Join(cwd, "escape")},
		{"threadId": threadID, "target": "boost", "args": "not-an-object"},
		{"threadId": "missing-thread", "target": "boost"},
	}
	for _, params := range badCases {
		res := c.call(rpc.MethodRecipeRun, params)
		if res.Error == nil || res.Error.Code != rpc.CodeInvalidParams {
			t.Fatalf("recipe/run(%v) = %+v, want -32602", params, res)
		}
	}
}

func assertRejectedScriptEntries(t *testing.T, c *wireClient, cwd, outside string) {
	t.Helper()
	badCases := []map[string]any{
		{"entry": "", "source": "print(1)", "cwd": cwd},
		{"entry": "../outside.star", "source": "print(1)", "cwd": cwd},
		{"entry": "sub/../../outside.star", "source": "print(1)", "cwd": cwd},
		{"entry": filepath.Join(outside, "outside.star"), "source": "print(1)", "cwd": cwd},
		{"entry": "escape/outside.star", "source": "print(1)", "cwd": cwd},
		{"entry": "dangling.star", "source": "print(1)", "cwd": cwd},
		{"entry": "local.star", "source": "print(1)", "cwd": outside},
	}
	for _, params := range badCases {
		res := c.call(rpc.MethodScriptRun, params)
		if res.Error == nil || res.Error.Code != rpc.CodeInvalidParams {
			t.Fatalf("script/run(%v) = %+v, want -32602", params, res)
		}
	}
}

func TestRecipeRunDelegatesToHook(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	var captured rpc.RecipeRunParams
	c := r.connectWith(ServeOptions{
		RecipeRunHook: func(_ context.Context, p rpc.RecipeRunParams) (rpc.RecipeRunResult, error) {
			captured = p
			return rpc.RecipeRunResult{
				RunID:    "recipe-hook-1",
				ThreadID: p.ThreadID,
				Target:   p.Target,
				Status:   rpc.RecipeRunStatusStarted,
			}, nil
		},
	})
	threadID := startThread(t, r, c, nil)

	var res rpc.RecipeRunResult
	c.ok(rpc.MethodRecipeRun, map[string]any{
		"threadId":    threadID,
		"target":      "boost",
		"prompt":      "audit rpc",
		"args":        map[string]any{"workers": 2},
		"operationId": "op-recipe-1",
	}, &res)
	if res.RunID != "recipe-hook-1" || res.ThreadID != threadID || res.Target != "boost" || res.Status != rpc.RecipeRunStatusStarted {
		t.Fatalf("hooked recipe/run = %+v", res)
	}
	if captured.Cwd != r.cwd || captured.Prompt != "audit rpc" || captured.OperationID != "op-recipe-1" {
		t.Fatalf("captured hook params = %+v, want cwd=%q", captured, r.cwd)
	}
}

func TestRecipeRunStandaloneScripthostFallback(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	writeTestFile(t, r.cwd, "local.star", "plan = {\"recipe\": \"local\", \"nodes\": [{\"id\": \"step1\", \"role\": \"default\", \"prompt\": \"check\"}]}\n")
	release := pushGatedReply(t, r, "step1 done")
	c := r.connect()
	threadID := startThread(t, r, c, nil)

	assertMissingRecipeRejected(t, c, threadID)

	var res rpc.RecipeRunResult
	c.ok(rpc.MethodRecipeRun, map[string]any{
		"threadId":    threadID,
		"target":      "local.star",
		"prompt":      "verify",
		"operationId": "op-standalone-1",
	}, &res)
	if res.RunID == "" || res.ThreadID != threadID || res.Target != "local.star" || res.Status != rpc.RecipeRunStatusStarted {
		t.Fatalf("standalone recipe/run = %+v", res)
	}

	awaitTopologyCondition(t, c, threadID, func(note rpc.TopologyUpdatedNotification) bool {
		return note.ActiveCount == 1
	})
	release()

	final := awaitTopologyCondition(t, c, threadID, func(note rpc.TopologyUpdatedNotification) bool {
		return note.DoneCount == 1
	})
	if final.Recipe != "local" || len(final.Nodes) != 1 || final.Nodes[0].State != "done" {
		t.Fatalf("final topology update = %+v, want local done=1", final)
	}
}

func pushGatedReply(t *testing.T, r *rig, text string) func() {
	t.Helper()
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	r.llm.push(llmReply{gate: gate, body: sseText(text)})
	return release
}

func assertMissingRecipeRejected(t *testing.T, c *wireClient, threadID string) {
	t.Helper()
	missing := c.call(rpc.MethodRecipeRun, map[string]any{"threadId": threadID, "target": "missing.star"})
	if missing.Error == nil || missing.Error.Code != rpc.CodeInvalidParams || !strings.Contains(missing.Error.Message, "missing.star") {
		t.Fatalf("missing.star = %+v, want -32602 naming missing.star", missing)
	}
}

func awaitTopologyCondition(t *testing.T, c *wireClient, threadID string, match func(rpc.TopologyUpdatedNotification) bool) rpc.TopologyUpdatedNotification {
	t.Helper()
	var matched rpc.TopologyUpdatedNotification
	c.await(rpc.MethodTopologyUpdated, func(m message) bool {
		var note rpc.TopologyUpdatedNotification
		if err := json.Unmarshal(m.Params, &note); err != nil {
			return false
		}
		if note.ThreadID != threadID || !match(note) {
			return false
		}
		matched = note
		return true
	})
	return matched
}

func TestRecipeRunEnforcesDeadline(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	s := &server{host: r.host, ctx: t.Context(), log: slog.New(slog.DiscardHandler)}
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := methods[rpc.MethodRecipeRun](s, cancelledCtx, jsontext.Value(`{"threadId":"missing","target":"boost"}`))
	data, native := rpc.ErrorDataOf(err)
	if !native || data.Kind != rpc.ErrorCancelled {
		t.Fatalf("cancelled recipe/run error = %#v native=%v data=%+v, want native cancelled", err, native, data)
	}
}

type topologyBusFixture struct {
	mu      sync.Mutex
	subs    map[string]func(rpc.TopologyUpdatedNotification)
	started chan string
	unsubs  atomic.Int32
}

func newTopologyBusFixture() *topologyBusFixture {
	return &topologyBusFixture{
		subs:    map[string]func(rpc.TopologyUpdatedNotification){},
		started: make(chan string, 4),
	}
}

func (b *topologyBusFixture) subscribe(threadID string, fn func(rpc.TopologyUpdatedNotification)) func() {
	b.mu.Lock()
	b.subs[threadID] = fn
	b.mu.Unlock()
	b.started <- threadID
	var once sync.Once
	return func() {
		once.Do(func() {
			b.unsubs.Add(1)
			b.mu.Lock()
			delete(b.subs, threadID)
			b.mu.Unlock()
		})
	}
}

func (b *topologyBusFixture) publish(threadID string, note rpc.TopologyUpdatedNotification) {
	b.mu.Lock()
	fn := b.subs[threadID]
	b.mu.Unlock()
	if fn != nil {
		fn(note)
	}
}

func TestTopologySubscribeBroadcastsFlatUpdatesAndUnsubscribes(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	bus := newTopologyBusFixture()
	c := r.connectWith(ServeOptions{TopologySubscribe: bus.subscribe})
	threadID := startThread(t, r, c, nil)
	awaitSubscribedThread(t, bus.started, threadID)

	payload := rpc.TopologyPayload{
		Recipe:      "teamwork",
		ActiveCount: 1,
		D2Source:    "direction: right\n",
		Nodes: []rpc.TopologyNode{
			{ID: "w1", Label: "w1", Role: "builder", State: "running", Needs: []string{threadID}},
		},
		Edges: []rpc.TopologyEdge{
			{From: threadID, To: "w1", Kind: "needs"},
		},
	}
	bus.publish(threadID, rpc.TopologyUpdatedNotification{TopologyPayload: payload})

	msg := c.await(rpc.MethodTopologyUpdated, nil)
	assertFlatTopologyNotification(t, msg, threadID)

	c.ok("thread/unsubscribe", map[string]any{"threadId": threadID}, nil)
	awaitAtomicCount(t, &bus.unsubs, 1)
}

func awaitSubscribedThread(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("subscribed thread = %q, want %q", got, want)
		}
	case <-time.After(waitLimit):
		t.Fatal("TopologySubscribe was not called")
	}
}

func assertFlatTopologyNotification(t *testing.T, msg message, threadID string) {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal(msg.Params, &raw); err != nil {
		t.Fatal(err)
	}
	if _, hasNested := raw["topology"]; hasNested {
		t.Fatalf("notification contains non-flat topology wrapper: %s", msg.Params)
	}
	var got rpc.TopologyUpdatedNotification
	if err := json.Unmarshal(msg.Params, &got); err != nil {
		t.Fatal(err)
	}
	if got.ThreadID != threadID || got.Recipe != "teamwork" || got.ActiveCount != 1 || len(got.Nodes) != 1 || len(got.Edges) != 1 {
		t.Fatalf("decoded topology/updated = %+v", got)
	}
}

func awaitAtomicCount(t *testing.T, counter *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for counter.Load() != want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if counter.Load() != want {
		t.Fatalf("counter = %d, want %d", counter.Load(), want)
	}
}

func TestTextParamsRejectsControlBytesForRoleSetAndRecipeRun(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	var recipeRuns atomic.Int32
	c := r.connectWith(ServeOptions{
		RecipeRunHook: func(_ context.Context, p rpc.RecipeRunParams) (rpc.RecipeRunResult, error) {
			recipeRuns.Add(1)
			return rpc.RecipeRunResult{RunID: "run-1", ThreadID: cmp.Or(p.ThreadID, "thr-hook"), Target: p.Target, Status: rpc.RecipeRunStatusStarted}, nil
		},
	})
	validRecipe := map[string]any{"target": "boost", "prompt": "audit", "cwd": r.cwd, "args": map[string]any{"k": "v"}}
	withRecipe := func(field string, value any) map[string]any {
		copyMap := maps.Clone(validRecipe)
		copyMap[field] = value
		return copyMap
	}
	cases := []struct {
		method string
		params map[string]any
		msg    string
	}{
		{rpc.MethodRecipeRun, withRecipe("target", "boost\x00"), "invalid text: target: disallowed_control"},
		{rpc.MethodRecipeRun, withRecipe("prompt", "audit\x00"), "invalid text: prompt: disallowed_control"},
		{rpc.MethodRecipeRun, withRecipe("cwd", r.cwd+"\x00"), "invalid text: cwd: disallowed_control"},
		{rpc.MethodRecipeRun, withRecipe("args", map[string]any{"k": []any{"ok", "v\x00"}}), "invalid text: args: disallowed_control"},
		{rpc.MethodRoleSet, map[string]any{"role": "default", "model": "openai/gpt\x00"}, "invalid text: model: disallowed_control"},
	}
	for _, tc := range cases {
		res := c.call(tc.method, tc.params)
		if res.Error == nil || res.Error.Code != rpc.CodeInvalidParams || res.Error.Message != tc.msg {
			t.Fatalf("%s(%v) = %+v, want -32602 %q", tc.method, tc.params, res, tc.msg)
		}
	}
	if recipeRuns.Load() != 0 {
		t.Fatalf("RecipeRunHook called %d times on disallowed text, want 0", recipeRuns.Load())
	}

	var accepted rpc.RecipeRunResult
	c.ok(rpc.MethodRecipeRun, validRecipe, &accepted)
	if recipeRuns.Load() != 1 || accepted.Status != rpc.RecipeRunStatusStarted {
		t.Fatalf("valid recipe/run calls=%d res=%+v", recipeRuns.Load(), accepted)
	}
	if !strings.HasPrefix(accepted.RunID, "run-") {
		t.Fatalf("accepted runId = %q", accepted.RunID)
	}
}

func TestRoleSetGlobalUpdatesLiveConfigAndResolvesWithoutRestart(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	c := r.connect()
	var setRes rpc.RoleSetResult
	c.ok(rpc.MethodRoleSet, map[string]any{
		"scope": rpc.PresetScopeGlobal,
		"role":  rpc.PresetRoleAdvisor,
		"model": "anthropic/claude-opus-4-6",
	}, &setRes)
	if got := r.host.Config().Roles.Advisor; got != "anthropic/claude-opus-4-6" {
		t.Fatalf("host.Config().Roles.Advisor = %q, want %q", got, "anthropic/claude-opus-4-6")
	}
	resolved, err := r.host.ResolveRoleForThread(t.Context(), "", rpc.PresetRoleAdvisor, "")
	if err != nil || resolved != "anthropic/claude-opus-4-6" {
		t.Fatalf("ResolveRoleForThread(advisor) = %q, %v; want %q", resolved, err, "anthropic/claude-opus-4-6")
	}
	var resetRes rpc.RoleSetResult
	c.ok(rpc.MethodRoleSet, map[string]any{
		"scope": rpc.PresetScopeGlobal,
		"role":  rpc.PresetRoleAdvisor,
		"reset": true,
	}, &resetRes)
	if got := r.host.Config().Roles.Advisor; got != "" {
		t.Fatalf("host.Config().Roles.Advisor after reset = %q, want empty", got)
	}
}

func TestScriptRunPermitsBuiltinEntriesDespiteOutsideSymlink(t *testing.T) {
	r, outside := setupConfinedWorkspaceRig(t)
	builtins := []string{"boost", "teamwork", "swarm"}
	for _, name := range builtins {
		if err := os.Symlink(outside, filepath.Join(r.cwd, name)); err != nil {
			t.Fatal(err)
		}
	}
	var scriptHooks atomic.Int32
	c := r.connectWith(ServeOptions{
		Extensions: map[string]Extension{
			rpc.MethodScriptRun: func(context.Context, jsontext.Value) (jsontext.Value, error) {
				scriptHooks.Add(1)
				return rpc.Marshal(rpc.CommandResult{ExitCode: 0, Output: "ok"})
			},
		},
	})
	for i, name := range builtins {
		var out rpc.CommandResult
		c.ok(rpc.MethodScriptRun, map[string]any{
			"entry":  name,
			"source": "print(1)",
			"cwd":    r.cwd,
		}, &out)
		if out.Output != "ok" || int(scriptHooks.Load()) != i+1 {
			t.Fatalf("script/run(%s) calls=%d out=%+v, want ok", name, scriptHooks.Load(), out)
		}
	}
	bad := c.call(rpc.MethodScriptRun, map[string]any{
		"entry":  "boost",
		"source": "print(1)",
		"cwd":    outside,
	})
	if bad.Error == nil || bad.Error.Code != rpc.CodeInvalidParams {
		t.Fatalf("script/run(boost, outside cwd) = %+v, want -32602", bad)
	}
}
