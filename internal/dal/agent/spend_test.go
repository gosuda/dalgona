package agent_test

import (
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestSpendAttributesFallbackServedModelWithoutMutatingThreadModel(t *testing.T) {
	t.Parallel()
	records := []event.Seqd{
		{Seq: 1, Event: event.SessionCreated{ID: "th-1", Cwd: "/w", Model: "primary/m1", Approval: "auto", Sandbox: "workspace-write", Runner: "local"}},
		{Seq: 2, Event: event.TurnStarted{TurnID: "t-1"}},
		{Seq: 3, Event: event.UserMessage{ItemID: "u-1", TurnID: "t-1", Text: "first", Kind: "prompt"}},
		{Seq: 4, Event: event.AssistantMessage{
			ItemID: "a-1", TurnID: "t-1", Model: "fallback/m2", Text: "fb", StopReason: "stop",
			Usage: event.Usage{Input: 1000, Output: 10},
		}},
		{Seq: 5, Event: event.TurnCompleted{TurnID: "t-1", Status: "completed"}},
		{Seq: 6, Event: event.TurnStarted{TurnID: "t-2"}},
		{Seq: 7, Event: event.UserMessage{ItemID: "u-2", TurnID: "t-2", Text: "second", Kind: "prompt"}},
		{Seq: 8, Event: event.AssistantMessage{
			ItemID: "a-2", TurnID: "t-2", Text: "prim", StopReason: "stop",
			Usage: event.Usage{Input: 500, Output: 20},
		}},
		{Seq: 9, Event: event.TurnCompleted{TurnID: "t-2", Status: "completed"}},
	}
	cfg := config.Config{
		Models: map[string]config.ModelSpec{
			"primary/m1":  {Price: &model.Price{InputMicros: 100_000_000, OutputMicros: 100_000_000}},
			"fallback/m2": {Price: &model.Price{InputMicros: 2_000_000, OutputMicros: 10_000_000}},
		},
	}
	sess := agent.SummarizeSessionEvents(records, 9)
	ledger := agent.ReduceSpend(map[string]*agent.CachedSessionSpend{"th-1": sess}, cfg, "th-1")
	if len(ledger.Models) != 2 {
		t.Fatalf("ledger.Models = %+v, want 2 models", ledger.Models)
	}
	byKey := map[string]agent.ModelSpend{}
	for _, row := range ledger.Models {
		byKey[row.Provider+"/"+row.Model] = row
	}
	assertModelSpend(t, byKey["fallback/m2"], 1000, 10, 2100)
	assertModelSpend(t, byKey["primary/m1"], 500, 20, 52000)
	if ledger.TotalMicros != 54100 {
		t.Fatalf("TotalMicros = %d, want 54100", ledger.TotalMicros)
	}
}

func assertModelSpend(t *testing.T, got agent.ModelSpend, in, out, micros int64) {
	t.Helper()
	if got.InputTokens != in || got.OutputTokens != out || got.CostMicros != micros {
		t.Fatalf("spend = %+v, want %d/%d and %d micros", got, in, out, micros)
	}
}
