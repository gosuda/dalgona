package agent

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestRestartDoesNotRepeatOrJudgeYieldReminder(t *testing.T) {
	t.Parallel()
	for _, shape := range []string{"unmarked", "verbatim"} {
		for _, stop := range []string{"before-effort", "after-completion"} {
			t.Run(shape+"/"+stop, func(t *testing.T) {
				checkReminderRestart(t, shape, stop)
			})
		}
	}
}

func checkReminderRestart(t *testing.T, shape, stop string) {
	t.Helper()
	judge := &effortJudge{answers: []string{"low"}}
	h := newHarness(t, judge.configure, withCatalog(t))
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test", CacheSafeEffort: true, Efforts: []string{"low", "high"}}}, time.Time{})
	parent := h.start()
	seedSpawnCalls(t, h, parent, "work", 1)
	spawn := event.ChildSpawned{CallID: "work-0", ChildID: "child", Runner: "local", Tools: []string{"yield"}}
	if err := parent.Append(t.Context(), spawn); err != nil {
		t.Fatal(err)
	}
	seedReminderJournal(t, h, parent.ID(), shape, stop)
	h.model.push(text("last reply"), text("duplicate"))
	child, err := h.host.Resume(t.Context(), spawn.ChildID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := parent.supervise(t.Context(), child, "inspect")
	if err != nil || string(result.Output) != "subagent ended without yield; last message: last reply" {
		t.Errorf("recovered result = %s, %v", result.Output, err)
	}
	if len(judge.states) != 0 {
		t.Errorf("rejudged generated reminder: %v", judge.states)
	}
	records := h.events(spawn.ChildID)
	if got := countType(records, event.TypeUserMessage); got != 2 {
		t.Fatalf("replayed %d prompts, want one task and one reminder", got)
	}
	requireTurnEfforts(t, records, "high", "high")
}

func seedReminderJournal(t *testing.T, h *harness, parent, shape, stop string) {
	t.Helper()
	const modelID = "openai/gpt-test"
	events := []event.Event{
		event.SessionCreated{ID: "child", Parent: parent, Cwd: h.cwd, Model: modelID, Effort: "auto", Approval: string(h.cfg.Config.Approval), Sandbox: "off", Runner: "local"},
		event.TurnStarted{TurnID: "task"},
		event.UserMessage{ItemID: "u1", TurnID: "task", Kind: "prompt", Text: "inspect"},
		event.TurnEffort{TurnID: "task", Model: modelID, Effort: "high", Auto: true},
		event.AssistantMessage{ItemID: "a1", TurnID: "task", Text: "first reply", StopReason: "stop"},
		event.TurnCompleted{TurnID: "task", Status: "completed"},
		event.TurnStarted{TurnID: "reminder"},
		event.UserMessage{ItemID: "u2", TurnID: "reminder", Kind: "prompt", Text: "Call yield now: data on success, error on failure.", Verbatim: shape == "verbatim"},
	}
	if stop == "after-completion" {
		events = append(events, event.TurnEffort{TurnID: "reminder", Model: modelID, Effort: "high", Auto: true},
			event.AssistantMessage{ItemID: "a2", TurnID: "reminder", Text: "last reply", StopReason: "stop"},
			event.TurnCompleted{TurnID: "reminder", Status: "completed"})
	}
	raws := make([][]byte, len(events))
	for i, ev := range events {
		raw, err := event.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		raws[i] = raw
	}
	if _, err := h.journal.Append(t.Context(), "child", raws...); err != nil {
		t.Fatal(err)
	}
}
