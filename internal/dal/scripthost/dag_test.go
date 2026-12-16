package scripthost_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func nodeJSON(id string, extra ...string) string {
	parts := []string{fmt.Sprintf(`"id":%q,"prompt":"do work"`, id)}
	parts = append(parts, extra...)
	return "{" + strings.Join(parts, ",") + "}"
}

func graphJSON(nodes ...string) string {
	return `{"nodes":[` + strings.Join(nodes, ",") + `]}`
}

func TestParseAndValidateDAGContracts(t *testing.T) {
	t.Parallel()
	validCases := []struct {
		name string
		raw  string
	}{
		{"single explorer", graphJSON(nodeJSON("a"))},
		{"role and editStyle", graphJSON(nodeJSON("a", `"role":"builder","editStyle":"hashline-enhanced","writes":["pkg/*.go"]`))},
		{"ordered overlapping writes", graphJSON(nodeJSON("a", `"writes":["src"]`), nodeJSON("b", `"needs":["a"],"writes":["src/sub/file.go"]`))},
		{"disjoint globs", graphJSON(nodeJSON("a", `"writes":["pkg/*.go"]`), nodeJSON("b", `"writes":["pkg/*.md"]`))},
		{"disjoint trees", graphJSON(nodeJSON("a", `"writes":["internal/a/**"]`), nodeJSON("b", `"writes":["internal/b/**"]`))},
		{"schema output", graphJSON(nodeJSON("a", `"schema":{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`))},
	}
	for _, tc := range validCases {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := scripthost.Parse(jsontext.Value(tc.raw)); err != nil {
				t.Fatalf("Parse(%s) = %v, want nil", tc.name, err)
			}
		})
	}

	rejectCases := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{"legacy profile rejected", graphJSON(nodeJSON("a", `"profile":"builder"`)), `graph: unknown member "profile"`},
		{"invalid role", graphJSON(nodeJSON("a", `"role":"Bad Role"`)), `graph: invalid role "Bad Role"`},
		{"invalid editStyle", graphJSON(nodeJSON("a", `"role":"builder","editStyle":"bogus"`)), `graph: invalid editStyle "bogus"`},
		{"self need", graphJSON(nodeJSON("a", `"needs":["a"]`)), `graph: node "a" needs itself`},
		{"unknown need", graphJSON(nodeJSON("a", `"needs":["missing"]`)), `graph: node "a" has unknown need "missing"`},
		{"two node cycle", graphJSON(nodeJSON("a", `"needs":["b"]`), nodeJSON("b", `"needs":["a"]`)), `graph: dependency cycle`},
		{"three node cycle", graphJSON(nodeJSON("a", `"needs":["b"]`), nodeJSON("b", `"needs":["c"]`), nodeJSON("c", `"needs":["a"]`)), `graph: dependency cycle`},
		{"doublestar overlap", graphJSON(nodeJSON("a", `"writes":["internal/auth/**"]`), nodeJSON("b", `"writes":["internal/auth/login.go"]`)), `graph: unordered writes overlap between "a" and "b" at "internal/auth/**"`},
		{"glob overlap", graphJSON(nodeJSON("a", `"writes":["pkg/a*.go"]`), nodeJSON("b", `"writes":["pkg/*b.go"]`)), `graph: unordered writes overlap between "a" and "b" at "pkg/*b.go"`},
		{"whole repo overlap", graphJSON(nodeJSON("a", `"writes":["." ]`), nodeJSON("b", `"writes":["docs/**"]`)), `graph: unordered writes overlap between "a" and "b" at "."`},
		{"git path rejected", graphJSON(nodeJSON("a", `"writes":["repo/.GIT/config"]`)), `graph: node "a" has invalid write path "repo/.GIT/config"`},
		{"traversal rejected", graphJSON(nodeJSON("a", `"writes":["a/../b"]`)), `graph: node "a" has invalid write path "a/../b"`},
	}

	for _, tc := range rejectCases {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := scripthost.Parse(jsontext.Value(tc.raw))
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("Parse() = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestOutputMatches(t *testing.T) {
	t.Parallel()
	schema := jsontext.Value(`{"type":"object","properties":{"verdict":{"type":"string","enum":["ok","bad"]},"count":{"type":"integer"}},"required":["verdict"],"additionalProperties":false}`)
	if !scripthost.OutputMatches(schema, `{"verdict":"ok","count":2.0}`) {
		t.Fatal("OutputMatches rejected valid integer/enum object")
	}
	if scripthost.OutputMatches(schema, `{"verdict":"ok","count":2.5}`) {
		t.Fatal("OutputMatches accepted fractional integer")
	}
	if scripthost.OutputMatches(schema, `{"verdict":"ok","extra":1}`) {
		t.Fatal("OutputMatches accepted additional property")
	}
}

func TestLeaseTableLifecycleAndStagnation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	leases := scripthost.NewLeaseTable(scripthost.LeasePolicy{
		MaxLeaseIdle:          time.Minute,
		HeartbeatInterval:     10 * time.Second,
		MaxStagnationFailures: 2,
	})
	if err := leases.Claim("t1", "w1", now); err != nil {
		t.Fatalf("Claim = %v", err)
	}
	if err := leases.Claim("t1", "w2", now.Add(30*time.Second)); !errors.Is(err, scripthost.ErrLeaseHeld) {
		t.Fatalf("competing Claim = %v, want ErrLeaseHeld", err)
	}
	if err := leases.Heartbeat("t1", "w1", now.Add(45*time.Second)); err != nil {
		t.Fatalf("Heartbeat = %v", err)
	}
	if err := leases.Claim("t1", "w2", now.Add(110*time.Second)); err != nil {
		t.Fatalf("takeover Claim = %v", err)
	}
	if err := leases.RecordFailure("t1", "sig"); err != nil {
		t.Fatalf("first failure = %v", err)
	}
	if err := leases.RecordFailure("t1", "sig"); !errors.Is(err, scripthost.ErrStagnation) {
		t.Fatalf("second failure = %v, want ErrStagnation", err)
	}
}

func TestCompileDeclarativeRecipesAndTopology(t *testing.T) {
	t.Parallel()
	if got, want := scripthost.BuiltinRecipes(), []string{"boost", "teamwork", "swarm"}; !slices.Equal(got, want) {
		t.Fatalf("BuiltinRecipes = %v, want %v", got, want)
	}
	for _, name := range scripthost.BuiltinRecipes() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertCompiledDeclarativeRecipe(t, name)
		})
	}
	assertSwarmLeasePolicy(t)
	assertRejectInvalidSliceEditStyle(t)
}

func assertCompiledDeclarativeRecipe(t *testing.T, name string) {
	t.Helper()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: name,
		Goal:   "Ship humane DAG",
		Slices: []scripthost.SliceSpec{
			{ID: "slice_a", Role: "builder", EditStyle: "hashline-enhanced", Prompt: "Build A", Writes: []string{"pkg/a/**"}},
			{ID: "slice_b", Role: "writer", EditStyle: "anchor", Prompt: "Build B", Writes: []string{"docs/**"}},
		},
	})
	if err != nil {
		t.Fatalf("Compile(%s) = %v", name, err)
	}
	if plan.Recipe != name || len(plan.Graph.Nodes) < 4 {
		t.Fatalf("Compile(%s) = %+v", name, plan)
	}
	if got := plan.Graph.Nodes[len(plan.Graph.Nodes)-2].EditStyle; got != "anchor" {
		t.Fatalf("slice_b EditStyle = %q, want anchor", got)
	}
	snap := plan.TopologySnapshot()
	if snap.Recipe != name || len(snap.Nodes) != len(plan.Graph.Nodes) || !strings.Contains(snap.D2Source, " -> ") {
		t.Fatalf("TopologySnapshot(%s) = %+v", name, snap)
	}
}

func assertSwarmLeasePolicy(t *testing.T) {
	t.Helper()
	swarmPlan, err := scripthost.Compile(scripthost.CompileInput{Recipe: "swarm", Goal: "Leased work"})
	if err != nil {
		t.Fatal(err)
	}
	if swarmPlan.Lease.MaxLeaseIdle != 300*time.Second || swarmPlan.Lease.MaxStagnationFailures != 3 {
		t.Fatalf("swarm lease = %+v", swarmPlan.Lease)
	}
}

func assertRejectInvalidSliceEditStyle(t *testing.T) {
	t.Helper()
	_, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "boost",
		Goal:   "Reject bad style",
		Slices: []scripthost.SliceSpec{
			{ID: "bad_slice", Role: "builder", EditStyle: "unknown-style", Writes: []string{"pkg/**"}},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "invalid editStyle") {
		t.Fatalf("Compile(bad editStyle) = %v, want invalid editStyle error", err)
	}
}

type parallelSerialProbe struct {
	readMu        sync.Mutex
	readArrived   int
	readGate      chan struct{}
	activeWriters atomic.Int32
	maxWriters    atomic.Int32
}

func (p *parallelSerialProbe) run(ctx context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
	if len(in.Node.Writes) == 0 {
		return p.runRead(ctx, in.Node.ID)
	}
	return p.runWrite(in.Node.ID)
}

func (p *parallelSerialProbe) runRead(ctx context.Context, id string) (scripthost.WorkerOutput, error) {
	p.readMu.Lock()
	p.readArrived++
	if p.readArrived == 3 {
		close(p.readGate)
	}
	p.readMu.Unlock()
	select {
	case <-p.readGate:
		return scripthost.WorkerOutput{Text: id + "-ok"}, nil
	case <-time.After(3 * time.Second):
		return scripthost.WorkerOutput{}, errors.New("empty-writes nodes did not run in parallel")
	case <-ctx.Done():
		return scripthost.WorkerOutput{}, ctx.Err()
	}
}

func (p *parallelSerialProbe) runWrite(id string) (scripthost.WorkerOutput, error) {
	cur := p.activeWriters.Add(1)
	defer p.activeWriters.Add(-1)
	for {
		prev := p.maxWriters.Load()
		if cur <= prev || p.maxWriters.CompareAndSwap(prev, cur) {
			break
		}
	}
	time.Sleep(25 * time.Millisecond)
	return scripthost.WorkerOutput{Text: id + "-written"}, nil
}

func TestStandaloneExecutionParallelReadsAndSerialWrites(t *testing.T) {
	t.Parallel()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "read_a", Role: "advisor", Prompt: "read a"},
			{ID: "read_b", Role: "taste", Prompt: "read b"},
			{ID: "read_c", Role: "verifier", Prompt: "read c"},
			{ID: "write_a", Role: "builder", Needs: []string{"read_a"}, Prompt: "write a", Writes: []string{"pkg/a/**"}},
			{ID: "write_b", Role: "writer", Needs: []string{"read_b"}, Prompt: "write b", Writes: []string{"docs/**"}},
			{ID: "write_c", Role: "builder", Needs: []string{"read_c"}, Prompt: "write c", Writes: []string{"cmd/**"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	probe := &parallelSerialProbe{readGate: make(chan struct{})}
	res, err := scripthost.Run(t.Context(), nil, scripthost.Config{}, plan, scripthost.RunSpec{
		MaxParallel: 4,
		Worker:      probe.run,
	})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if probe.maxWriters.Load() != 1 {
		t.Fatalf("max concurrent writers = %d, want 1 (serialized)", probe.maxWriters.Load())
	}
	if len(res.Outputs) != 6 || res.Snapshot.DoneCount != 6 {
		t.Fatalf("result = %+v", res)
	}
}

func TestStandaloneDalThreadExecutionUnderScriptStartedAndYield(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
	})
	initTestGitRepo(t, h.cwd)
	h.model.routes["Plan step"] = []reply{yield("yp", `"plan-ok"`)}
	h.model.routes["Build step\n\nResult of plan:\nplan-ok"] = []reply{yield("yb", `{"verdict":"ok"}`)}

	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "custom",
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "plan", Role: "lead", Prompt: "Plan step"},
			{
				ID:        "build",
				Role:      "builder",
				EditStyle: "anchor",
				Needs:     []string{"plan"},
				Prompt:    "Build step",
				Writes:    []string{"pkg/**"},
				Schema:    jsontext.Value(`{"type":"object","properties":{"verdict":{"type":"string","enum":["ok"]}},"required":["verdict"],"additionalProperties":false}`),
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertDalThreadRunSuccess(t, h, thread, plan)
	assertDalThreadYieldFailure(t, h, thread)
}

func assertDalThreadRunSuccess(t *testing.T, h *harness, thread *agent.Thread, plan scripthost.CompiledPlan) {
	t.Helper()
	res, err := scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	if res.Outputs["plan"] != "plan-ok" || res.Outputs["build"] != `{"verdict":"ok"}` || res.Final != `{"verdict":"ok"}` {
		t.Fatalf("outputs = %+v, final = %q", res.Outputs, res.Final)
	}
	events := h.events(thread.ID())
	if count(events, event.TypeScriptStarted) != 1 || count(events, event.TypeScriptCompleted) != 1 || count(events, event.TypeChildSpawned) != 2 {
		t.Fatalf("events: script.started=%d script.completed=%d child.spawned=%d",
			count(events, event.TypeScriptStarted), count(events, event.TypeScriptCompleted), count(events, event.TypeChildSpawned))
	}
}

func assertDalThreadYieldFailure(t *testing.T, h *harness, thread *agent.Thread) {
	t.Helper()
	failPlan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "fail_node", Role: "verifier", Prompt: "Fail via yield"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.model.routes["Fail via yield"] = []reply{toolCall("yf", "yield", `{"error":"verification failed"}`)}
	_, err = scripthost.Run(t.Context(), thread, h.scripts, failPlan, scripthost.RunSpec{})
	if err == nil || !strings.Contains(err.Error(), "verification failed") {
		t.Fatalf("failPlan Run = %v, want verification failed", err)
	}
}

func TestRunWaveSkipsSerialNodesOnParallelFailure(t *testing.T) {
	t.Parallel()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "read_fail", Role: "advisor", Prompt: "fail"},
			{ID: "write_later", Role: "builder", Prompt: "write", Writes: []string{"pkg/**"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var serialRan atomic.Bool
	_, err = scripthost.Run(t.Context(), nil, scripthost.Config{}, plan, scripthost.RunSpec{
		Worker: func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
			if in.Node.ID == "read_fail" {
				return scripthost.WorkerOutput{}, errors.New("parallel boom")
			}
			serialRan.Store(true)
			return scripthost.WorkerOutput{Text: "wrote"}, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "parallel boom") {
		t.Fatalf("Run = %v, want parallel boom", err)
	}
	if serialRan.Load() {
		t.Fatal("serial node ran after parallel batch failure in same wave")
	}
}

func TestRunCancellationNeverStartsQueuedWork(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		nodes      []scripthost.Node
		wantStarts int32
	}{
		{"already interrupted", []scripthost.Node{
			{ID: "write_a", Prompt: "write a", Writes: []string{"pkg/a/**"}},
			{ID: "write_b", Prompt: "write b", Writes: []string{"pkg/b/**"}},
		}, 0},
		{"interrupted reader", []scripthost.Node{
			{ID: "read_a", Prompt: "read a"},
			{ID: "read_b", Prompt: "read b"},
			{ID: "after", Prompt: "after", Needs: []string{"read_a", "read_b"}},
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.wantStarts == 0 {
				cancel()
			}
			plan := scripthost.CompiledPlan{Graph: scripthost.Graph{Nodes: tc.nodes}}
			var starts atomic.Int32
			res, err := scripthost.Run(ctx, nil, scripthost.Config{}, plan, scripthost.RunSpec{
				MaxParallel: 1,
				Leases:      scripthost.NewLeaseTable(scripthost.LeasePolicy{MaxStagnationFailures: 1}),
				Worker: func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
					starts.Add(1)
					cancel()
					return scripthost.WorkerOutput{Text: in.Node.ID}, nil
				},
			})
			if !errors.Is(err, context.Canceled) || errors.Is(err, scripthost.ErrStagnation) {
				t.Errorf("interruption returned %v", err)
			}
			if starts.Load() != tc.wantStarts || len(res.Outputs) != 0 || res.Final != "" {
				t.Errorf("started %d, want %d and no results; outputs=%v final=%q", starts.Load(), tc.wantStarts, res.Outputs, res.Final)
			}
		})
	}
}

func TestRunFailedWaveKeepsCommittedBase(t *testing.T) {
	t.Parallel()
	plan := scripthost.CompiledPlan{Graph: scripthost.Graph{Nodes: []scripthost.Node{
		{ID: "base", Prompt: "base"},
		{ID: "good", Prompt: "good", Needs: []string{"base"}},
		{ID: "bad", Prompt: "bad", Needs: []string{"base"}},
		{ID: "writer", Prompt: "writer", Needs: []string{"base"}, Writes: []string{"pkg/**"}},
		{ID: "child", Prompt: "child", Needs: []string{"good", "writer"}},
	}}}
	cause := errors.New("failed reader")
	var last agent.TopologySnapshot
	var starts atomic.Int32
	res, err := scripthost.Run(t.Context(), nil, scripthost.Config{}, plan, scripthost.RunSpec{
		Worker: func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
			starts.Add(1)
			switch in.Node.ID {
			case "bad":
				return scripthost.WorkerOutput{}, cause
			case "writer", "child":
				t.Errorf("started %s after failure", in.Node.ID)
			}
			return scripthost.WorkerOutput{Text: in.Node.ID + "-out"}, nil
		},
		OnSnapshot: func(snap agent.TopologySnapshot) { last = snap },
	})
	if !errors.Is(err, cause) || starts.Load() != 3 {
		t.Fatalf("Run err=%v starts=%d", err, starts.Load())
	}
	if !maps.Equal(res.Outputs, map[string]string{"base": "base-out"}) || res.Final != "base-out" {
		t.Errorf("expected only the committed base, got outputs=%v final=%q", res.Outputs, res.Final)
	}
	checkStoppedWave(t, res.Snapshot)
	checkStoppedWave(t, last)
}

func checkStoppedWave(t *testing.T, snap agent.TopologySnapshot) {
	t.Helper()
	states := map[string]string{}
	for _, node := range snap.Nodes {
		states[node.ID] = node.State
	}
	want := map[string]string{"base": "done", "bad": "failed", "good": "stopped", "writer": "stopped", "child": "stopped"}
	if !maps.Equal(states, want) || snap.ActiveCount != 0 || snap.DoneCount != 1 || snap.FailedCount != 1 {
		t.Errorf("incorrect terminal topology: %+v", snap)
	}
}

func TestRunDependencyPromptBoundsUTF8Prefix(t *testing.T) {
	t.Parallel()
	plan := scripthost.CompiledPlan{Graph: scripthost.Graph{Nodes: []scripthost.Node{
		{ID: "src", Prompt: "upstream"},
		{ID: "dst", Prompt: "downstream", Needs: []string{"src"}},
	}}}
	for _, prefix := range []string{strings.Repeat("a", 16382), strings.Repeat("b", 16380) + "\U0001D11E"} {
		dep := prefix + "\U0001D11E" + "tail"
		var dst scripthost.WorkerInput
		res, err := scripthost.Run(t.Context(), nil, scripthost.Config{}, plan, scripthost.RunSpec{
			Worker: func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
				if in.Node.ID == "dst" {
					dst = in
					return scripthost.WorkerOutput{Text: "complete"}, nil
				}
				return scripthost.WorkerOutput{Text: dep}, nil
			},
		})
		if err != nil || dst.DependsOn["src"] != dep || res.Outputs["src"] != dep || res.Final != "complete" {
			t.Fatalf("lost full dependency: run error=%v final=%q", err, res.Final)
		}
		_, text, _ := strings.Cut(dst.Prompt, "\n\nResult of src:\n")
		if !utf8.ValidString(dst.Prompt) || text != prefix {
			t.Errorf("prompt kept %d bytes, want %d on a character boundary", len(text), len(prefix))
		}
	}
}

func TestObjectSchemaRejectsYieldEnvelopeAroundNumber(t *testing.T) {
	t.Parallel()
	_, err := scripthost.UnwrapYield(`{"data":7}`, jsontext.Value(`{"type":"object"}`), "check")
	if err == nil {
		t.Fatal("object schema accepted a number inside a yield envelope")
	}
}

func TestSuperviseYieldDirect(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
	})
	h.model.routes["Direct ok"] = []reply{yield("y1", `"direct-data"`)}
	h.model.routes["Direct err"] = []reply{toolCall("y2", "yield", `{"error":"direct-fail"}`)}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	err = thread.RunExternalTurn(t.Context(), "run direct", func(turnCtx context.Context) error {
		fx := scripthost.NewEffects(thread, h.scripts)
		if _, _, startErr := fx.Started(script.RunStart{ID: "direct", Source: []byte("1"), Entry: "direct", Args: jsontext.Value("null")}); startErr != nil {
			return startErr
		}
		got, okErr := scripthost.SuperviseYield(turnCtx, thread, "direct/1", agent.TaskRequest{Prompt: "Direct ok"}, scripthost.Node{})
		if okErr != nil || got != "direct-data" {
			t.Fatalf("SuperviseYield(ok) = (%q, %v), want (direct-data, nil)", got, okErr)
		}
		if _, failErr := scripthost.SuperviseYield(turnCtx, thread, "direct/2", agent.TaskRequest{Prompt: "Direct err"}, scripthost.Node{}); failErr == nil || !strings.Contains(failErr.Error(), "direct-fail") {
			t.Fatalf("SuperviseYield(err) = %v, want direct-fail", failErr)
		}
		return fx.Completed("direct", script.Outcome{Status: script.StatusCompleted, Value: jsontext.Value(`"ok"`)})
	})
	if err != nil {
		t.Fatalf("RunExternalTurn = %v", err)
	}
}

func TestNodeProfilesInheritParentUnlessPresetSelectsModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ profile, want string }{
		{"explorer", "openai/parent"},
		{"smol", "openai/gpt-test"},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			t.Parallel()
			assertNodeProfileModel(t, tc.profile, tc.want)
		})
	}
}

func assertNodeProfileModel(t *testing.T, profile, want string) {
	t.Helper()
	var got string
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Roles.Smol = "openai/gpt-test"
		h.cfg.Config.Advisor.Enabled = true
		h.cfg.Config.Advisor.Subagents = true
		h.cfg.OnChildStarted = func(child *agent.Thread, _ agent.TaskRequest) {
			settings, err := child.Settings()
			if err != nil {
				t.Error(err)
			}
			got = settings.Model
		}
	})
	h.model.routes["Inspect"] = []reply{yield("inspect", `"ok"`)}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd, Model: "openai/parent"})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "custom",
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "inspect", Role: profile, Prompt: "Inspect"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{}); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("child model = %q, want %q", got, want)
	}
}

func TestStandaloneDalThreadPropagatesEditStyle(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		reqs []agent.TaskRequest
	)
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
		h.cfg.Config.Advisor.Enabled = true
		h.cfg.Config.Advisor.Subagents = true
		h.cfg.OnChildStarted = func(_ *agent.Thread, req agent.TaskRequest) {
			mu.Lock()
			reqs = append(reqs, req)
			mu.Unlock()
		}
	})
	h.model.routes["Plan edit style"] = []reply{yield("yp", `"plan-ok"`)}
	h.model.routes["Build edit style\n\nResult of plan:\nplan-ok"] = []reply{yield("yb", `"build-ok"`)}
	initTestGitRepo(t, h.cwd)

	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "custom",
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "plan", Role: "lead", Prompt: "Plan edit style"},
			{ID: "build", Role: "builder", EditStyle: "hashline-enhanced", Needs: []string{"plan"}, Prompt: "Build edit style", Writes: []string{"pkg/**"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{}); err != nil {
		t.Fatalf("Run = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("OnChildStarted count = %d, want 2", len(reqs))
	}
	assertChildTaskRequest(t, "plan", reqs[0], "", "")
	assertChildTaskRequest(t, "build", reqs[1], "", "hashline-enhanced")
}

func assertChildTaskRequest(t *testing.T, nodeID string, got agent.TaskRequest, wantModel, wantEditStyle string) {
	t.Helper()
	if got.Model != wantModel || got.EditStyle != wantEditStyle {
		t.Fatalf("%s TaskRequest = %+v, want Model=%q EditStyle=%q", nodeID, got, wantModel, wantEditStyle)
	}
}

func TestScripthostHasZeroDalgonaDeps(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "github.com/gosuda/dalgona/internal/dal/scripthost")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v\n%s", err, out)
	}
	sawDal := false
	for dep := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if strings.Contains(dep, "internal/dalgona") {
			t.Fatalf("internal/dal/scripthost unexpectedly depends on %q", dep)
		}
		if strings.HasPrefix(dep, "github.com/gosuda/dalgona/internal/dal/") {
			sawDal = true
		}
	}
	if !sawDal {
		t.Fatalf("go list -deps returned no internal/dal packages:\n%s", out)
	}
}
