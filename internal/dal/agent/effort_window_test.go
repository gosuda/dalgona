package agent

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"slices"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
)

func TestDelegatedAutoEffortChangesOnlyOnCacheSafeModels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		id     string
		second string
	}{
		{"gpt-6-pro", "low"},
		{"gpt-6.1-sol", "high"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			judge := &effortJudge{answers: []string{"low", "high"}}
			h := newHarness(t, judge.configure, func(h *harness) {
				h.cfg.Config.Model = "openai/" + tc.id
			})
			h.host.cacheModels("openai", []model.Model{
				{ID: "gpt-6-pro", Efforts: []string{"low", "high"}},
				{ID: "gpt-6.1-sol", Efforts: []string{"low", "high"}, CacheSafeEffort: true},
			}, time.Time{})
			parent := h.start()
			seedSpawnCalls(t, h, parent, "delegate", 1)
			child, err := parent.childFor(t.Context(), "delegate-0", "child", TaskRequest{Prompt: "summarize", Effort: "auto"})
			if err != nil {
				t.Fatal(err)
			}
			for _, task := range []string{"summarize", "investigate"} {
				h.submit(child, task)
				h.waitIdle(child)
			}
			requireTurnEfforts(t, h.events(child.ID()), "low", tc.second)
			changes := wireEffortChanges(t, h.model.raw(1))
			var want []string
			if tc.second == "high" {
				want = []string{"high"}
			}
			if !slices.Equal(changes, want) {
				t.Fatalf("delegated wire changes %v, want %v", changes, want)
			}
		})
	}
}

func wireEffortChanges(t *testing.T, raw string) []string {
	t.Helper()
	input := effortInput(t, raw)
	var changes []string
	for _, item := range input {
		var update struct {
			Type      string `json:"type"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if err := json.Unmarshal(item, &update); err != nil {
			t.Fatal(err)
		}
		if update.Type == "configuration_update" {
			changes = append(changes, update.Reasoning.Effort)
		}
	}
	return changes
}

func TestReturnToDefaultPreservesEarlierEffortChanges(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withPresetModel)
	thread := h.start()
	for _, level := range []string{"low", "high", "", ""} {
		submitEffort(t, thread, "task", level)
		h.waitIdle(thread)
	}
	second := effortInput(t, h.model.raw(1))
	for _, index := range []int{2, 3} {
		input := effortInput(t, h.model.raw(index))
		if len(input) < 7 || !slices.EqualFunc(second, input[:4], slices.Equal[jsontext.Value]) || string(input[5]) != `{"type":"configuration_update","reasoning":{"effort":"medium"}}` {
			t.Fatalf("default lost effort transitions: %s", input)
		}
	}
}

func TestAutoEffortResumedWireReplaysEachChangeAtOriginalPrompt(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"low", "high", "medium"}}
	h := newHarness(t, judge.configure, withPresetModel)
	thread := h.start()
	for _, task := range []string{"first", "second"} {
		submitEffort(t, thread, task, "auto")
		h.waitIdle(thread)
	}
	id := thread.ID()
	closeThread(t, thread)
	resumed := resumeOrFail(t, h.newHost(), id)
	submitEffort(t, resumed, "third", "auto")
	h.waitIdle(resumed)
	if len(judge.states) != 3 {
		t.Fatalf("judge calls after reopening: %v", judge.states)
	}
	second := effortInput(t, h.model.raw(1))
	third := effortInput(t, h.model.raw(2))
	if len(second) != 4 || len(third) != 7 || !slices.EqualFunc(second, third[:4], slices.Equal[jsontext.Value]) {
		t.Fatalf("replayed prefix changed: %s, %s", second, third)
	}
	if string(third[2]) != `{"type":"configuration_update","reasoning":{"effort":"high"}}` || string(third[5]) != `{"type":"configuration_update","reasoning":{"effort":"medium"}}` {
		t.Fatalf("replayed effort changes at wrong positions: %s", third)
	}
}

func effortInput(t *testing.T, raw string) []jsontext.Value {
	t.Helper()
	var request struct {
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Input []jsontext.Value `json:"input"`
	}
	if err := json.Unmarshal([]byte(raw), &request); err != nil {
		t.Fatal(err)
	}
	if request.Reasoning.Effort != "low" {
		t.Fatalf("resumed request moved the first effort: %s", request.Reasoning.Effort)
	}
	return request.Input
}

func TestAutoEffortOverflowRetryPinsNewWindowWithoutRepicking(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"low", "high", "medium"}}
	h := newHarness(t, judge.configure, withPresetModel, func(h *harness) { h.cfg.Config.CompactionKeepTokens = 1 })
	h.model.push(text("first"), failing(400, overflowBody), text("summary"), text("recovered"), text("next"))
	thread := h.start()
	for _, prompt := range []string{"one", "two", "three"} {
		submitEffort(t, thread, prompt, "auto")
		h.waitIdle(thread)
	}
	requireTurnEfforts(t, h.events(thread.ID()), "low", "high", "medium")
	if len(judge.states) != 3 {
		t.Fatalf("judge calls after overflow retry: %v", judge.states)
	}
	if got := h.model.count(); got != 5 {
		t.Fatalf("requests = %d, want 5 including summary and retry", got)
	}
	if got := reasoningEffort(h.model.request(3)); got != "high" {
		t.Fatalf("overflow retry effort = %q, want \"high\"", got)
	}
	if got := reasoningEffort(h.model.request(4)); got != "high" {
		t.Fatalf("next turn effort = %q, want \"high\"", got)
	}
}

func TestAutoEffortCompactionStartsFreshWindow(t *testing.T) {
	t.Parallel()
	judge := &effortJudge{answers: []string{"low", "high"}}
	h := newHarness(t, judge.configure, func(h *harness) { h.cfg.Config.CompactionKeepTokens = 1 })
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test", Context: 128000, Efforts: []string{"low", "high"}}}, time.Time{})
	h.model.push(textWithInput(distinctProse("alpha-", 720), 10000), textWithInput(distinctProse("beta-", 600), 10000), text("summary"), text("after"))
	thread := h.start()
	for _, prompt := range []string{"first", "second"} {
		submitEffort(t, thread, prompt, "auto")
		h.waitIdle(thread)
	}
	if err := thread.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	submitEffort(t, thread, "new context", "auto")
	h.waitIdle(thread)
	requireTurnEfforts(t, h.events(thread.ID()), "low", "low", "high")
	if len(judge.states) != 2 || reasoningEffort(h.model.request(3)) != "high" {
		t.Fatalf("compaction did not reset effort: %v", judge.states)
	}
}
