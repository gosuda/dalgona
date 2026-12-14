package agent

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
)

type effortJudge struct {
	mu      sync.Mutex
	answers []string
	states  []string
	options [][]string
}

func (j *effortJudge) configure(h *harness) {
	h.cfg.EffortJudge = func(context.Context, string) (decide.Client, string, error) {
		return j, "judge", nil
	}
}

func (j *effortJudge) Ask(_ context.Context, state jsontext.Value, questions map[string]decide.Question) (decide.Result, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.states = append(j.states, string(state))
	q := questions["effort"]
	criteria, ok := q.Criteria.(map[string]string)
	if !ok || q.Type != decide.TypeChoice || len(questions) != 1 {
		return decide.Result{}, decide.ErrRequest
	}
	j.options = append(j.options, slices.Sorted(maps.Keys(criteria)))
	if len(j.answers) == 0 {
		return decide.Result{}, errors.New("judge unavailable")
	}
	answer := j.answers[0]
	j.answers = j.answers[1:]
	if answer == "slow" {
		time.Sleep(10 * time.Second)
	}
	return decide.Result{Answers: map[string]decide.Answer{"effort": {Choice: answer}}}, nil
}

func TestAutoEffortRejectsMaxAndUndeclaredChoices(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"max", "xhigh", "low"}}
	h := newHarness(t, judge.configure, withCatalog(t))
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test", CacheSafeEffort: true, Efforts: []string{"minimal", "low", "medium", "max"}}}, time.Time{})
	thread := h.start()
	for range 3 {
		submitEffort(t, thread, "sk-catalog-test-key-0001 "+strings.Repeat("x", 3000), "auto")
		h.waitIdle(thread)
	}
	requireTurnEfforts(t, h.events(thread.ID()), "medium", "medium", "low")
	if got := reasoningEffort(h.model.request(0)); got != "medium" {
		t.Fatalf("provider received %v instead of the model default", got)
	}
	if len(judge.options) != 3 || !slices.Equal(judge.options[0], []string{"low", "medium"}) {
		t.Fatalf("judge choices: %v", judge.options)
	}
	requireMaskedAutoTask(t, judge.states[0])
}

func requireMaskedAutoTask(t *testing.T, raw string) {
	t.Helper()
	var state map[string]string
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	if len(state) != 2 || state["model"] != "openai/gpt-test" || !strings.HasPrefix(state["task"], "{{secret:") || len(state["task"]) > 2000 {
		t.Fatalf("judge state must contain only model and bounded masked task: %v", state)
	}
}

func TestAutoEffortHoldsAcrossToolRoundsAndFailedJudge(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"low", "high"}}
	h := newHarness(t, judge.configure, withPresetModel)
	h.model.push(calls(call{id: "read", name: "read", args: `{"path":"missing"}`}), text("done"))
	thread := h.start()
	for _, task := range []string{"read", "reason", "judge unavailable"} {
		submitEffort(t, thread, task, "auto")
		h.waitIdle(thread)
	}
	requireTurnEfforts(t, h.events(thread.ID()), "low", "high", "high")
	if len(judge.states) != 3 || h.model.count() != 4 {
		t.Fatalf("judge calls %d, provider requests %d, want 3 and 4", len(judge.states), h.model.count())
	}
	for i := range 4 {
		requireAutoRequest(t, h, i)
	}
}

func requireAutoRequest(t *testing.T, h *harness, i int) {
	t.Helper()
	req := h.model.request(i)
	if reasoningEffort(req) != "low" || strings.Contains(h.model.raw(i), `"effort":"auto"`) {
		t.Fatalf("request %d lost its initial effort: %v", i, req["reasoning"])
	}
	want := 0
	if i >= 2 {
		want = 1
	}
	if count := strings.Count(h.model.raw(i), `"configuration_update"`); count != want {
		t.Fatalf("request %d sent %d changes, want %d", i, count, want)
	}
}

func TestAutoEffortWithoutCacheSupportRepicksOnlyAfterClear(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"high", "low"}}
	h := newHarness(t, judge.configure)
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test", Efforts: []string{"low", "high"}}}, time.Time{})
	thread := h.start()
	for i := range 3 {
		if i == 2 {
			if err := thread.ClearContext(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		submitEffort(t, thread, "pick", "auto")
		h.waitIdle(thread)
	}
	requireTurnEfforts(t, h.events(thread.ID()), "high", "high", "low")
	if len(judge.states) != 2 || reasoningEffort(h.model.request(1)) != "high" || reasoningEffort(h.model.request(2)) != "low" {
		t.Fatalf("expected one pick per context, got %v", judge.states)
	}
}

func TestAutoEffortRecoveryReusesPickWithoutJudge(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"low"}}
	h := newHarness(t, judge.configure)
	h.seed(append(seededEffortTurn("auto"), event.TurnEffort{TurnID: "t", Model: "openai/gpt-test", Effort: "high", Auto: true})...)
	if turn := recoverWithEfforts(t, h, []string{"low", "high"}); turn.Status != statusCompleted {
		t.Fatalf("recovery: %+v", turn)
	}
	if len(judge.states) != 0 || reasoningEffort(h.model.request(0)) != "high" {
		t.Fatalf("recovery reclassified task: %v", judge.states)
	}
	requireTurnEfforts(t, h.events(crashSession), "high")
}

func TestAutoEffortSlowJudgeStopsAtFourSeconds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		judge := &effortJudge{answers: []string{"slow"}}
		var h harness
		judge.configure(&h)
		w := worker{t: &Thread{id: "thread", host: &Host{cfg: h.cfg}, effortSlot: make(chan struct{}, 1)}, settings: Settings{Model: "openai/gpt-test"}}
		defer func() { w.t.effortSlot <- struct{}{} }()
		start := time.Now()
		picked := w.pickEffort(t.Context(), event.UserMessage{TurnID: "turn", Text: "task"}, []string{"low", "medium", "high"}, "high")
		if elapsed := time.Since(start); elapsed != 4*time.Second || picked != "high" {
			t.Fatalf("slow judge took %s and returned %q instead of previous high", elapsed, picked)
		}
	})
}

func TestBlockedEffortJudgeDoesNotHoldThreadClose(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := newHarness(t, func(h *harness) {
		h.cfg.EffortJudge = func(context.Context, string) (decide.Client, string, error) {
			started <- struct{}{}
			cancel()
			<-release
			return nil, "", errors.New("judge stopped")
		}
	})
	thread := h.start()
	defer close(release)
	w := worker{t: thread, settings: Settings{Model: "openai/gpt-test"}}
	levels := []string{"low", "high"}
	if got := w.pickEffort(ctx, event.UserMessage{TurnID: "first", Text: "task"}, levels, "high"); got != "high" {
		t.Fatalf("blocked judge fallback = %q", got)
	}
	select {
	case <-started:
	default:
		t.Fatal("first effort judge never started")
	}
	if got := w.pickEffort(t.Context(), event.UserMessage{TurnID: "second", Text: "task"}, levels, "high"); got != "high" {
		t.Fatalf("second fallback = %q", got)
	}
	closed := make(chan error, 1)
	go func() { closed <- thread.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked effort judge held thread shutdown")
	}
	if len(started) != 0 {
		t.Fatal("started a second blocked judge")
	}
}

func TestAutomaticYieldReminderDoesNotRejudgeChild(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"high", "low"}}
	store, err := auth.NewWithPatterns(t.TempDir(), []string{"Call yield now"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKey("openai", "sk-catalog-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, judge.configure, func(h *harness) { h.cfg.Auth = store })
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test"}, {ID: "gpt-6.1-sol", CacheSafeEffort: true, Efforts: []string{"low", "high"}}}, time.Time{})
	h.model.route = newChildScript(map[string][]response{"inspect child": {text("finished"), yieldData("done", "1")}}).route
	h.model.push(calls(call{id: "delegate", name: "task", args: `{"prompt":"inspect child","model":"openai/gpt-6.1-sol:auto"}`}), text("done"))
	h.idleThread("delegate this")
	if len(judge.states) != 1 || h.model.count() != 4 {
		t.Fatalf("expected only delegated task classified, got %v and %d requests", judge.states, h.model.count())
	}
	assertRequestModelAndEffort(t, h.model.request(2), "gpt-6.1-sol", "high")
}

func TestTaskMatchingReminderStillGetsJudgedAndNudged(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"high"}}
	h := newHarness(t, judge.configure, withCatalog(t))
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test"}, {ID: "gpt-6.1-sol", CacheSafeEffort: true, Efforts: []string{"low", "high"}}}, time.Time{})
	script := newChildScript(map[string][]response{yieldNudge: {text("finished"), yieldData("done", "1")}})
	h.model.route = script.route
	h.model.push(calls(call{id: "delegate", name: "task", args: `{"prompt":"` + yieldNudge + `","model":"openai/gpt-6.1-sol:auto"}`}), text("done"))
	h.idleThread("delegate this")
	if len(judge.states) != 1 || script.requests(yieldNudge) != 2 {
		t.Fatalf("judge calls %d, child requests %d, want 1 and 2", len(judge.states), script.requests(yieldNudge))
	}
}

func TestDelegatedTaskAutoSuffixReachesChildAsConcreteEffort(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"high"}}
	h := newHarness(t, judge.configure, withCatalog(t))
	effortCatalog(h)
	h.model.route = newChildScript(map[string][]response{"inspect child": {yieldData("done", "1")}}).route
	h.model.push(calls(call{id: "delegate", name: "task", args: `{"prompt":"inspect child","model":"openai/gpt-child:auto","effort":"low"}`}), text("done"))
	h.idleThread("delegate this")
	if len(judge.states) != 1 || !strings.Contains(judge.states[0], "inspect child") || h.model.count() != 3 {
		t.Fatalf("child task not classified: judge %v, requests %d", judge.states, h.model.count())
	}
	assertRequestModelAndEffort(t, h.model.request(1), "gpt-child", "high")
}

func TestAutoRoleChangeKeepsExistingThreadModel(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	for _, update := range []RoleOverride{{Role: "smol", Model: "openai/gpt-child"}, {Role: "smol", Effort: string(config.ReasoningAuto)}} {
		if err := thread.SetRole(t.Context(), update); err != nil {
			t.Fatal(err)
		}
	}
	got, err := h.host.ResolveRoleSpecForThread(t.Context(), thread.id, "smol", thread.created.Model)
	if err != nil || got.Model != "openai/gpt-child" || got.Effort != "auto" {
		t.Fatalf("effort-only update replaced the role model: %+v, %v", got, err)
	}
}
