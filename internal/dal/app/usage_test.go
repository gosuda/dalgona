package app

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	model "github.com/gosuda/dalgona/llm"
)

func appendJournalEvent(t *testing.T, store *journal.Store, sessionID string, ev event.Event) {
	t.Helper()
	raw, err := event.Encode(ev)
	if err != nil {
		t.Fatalf("encode %s: %v", ev.Type(), err)
	}
	if _, err := store.Append(t.Context(), sessionID, raw); err != nil {
		t.Fatalf("append %s: %v", ev.Type(), err)
	}
}

func seedRevertedAndForkedSpendJournal(t *testing.T, home string) *journal.Store {
	t.Helper()
	jStore, err := journal.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jStore.Close() })

	appendJournalEvent(t, jStore, "parent", event.SessionCreated{
		ID: "parent", Cwd: home, Model: "openai/gpt-6.1-sol", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	})
	appendJournalTurnUsage(t, jStore, "parent", turnUsageSeed{turnID: "u-1", itemID: "a-1", input: 1_000_000})
	seqBeforeRevert, err := jStore.Append(t.Context(), "parent")
	if err != nil {
		t.Fatal(err)
	}
	appendJournalTurnUsage(t, jStore, "parent", turnUsageSeed{turnID: "u-2", itemID: "a-2", input: 2_000_000})
	appendJournalEvent(t, jStore, "parent", event.Branch{ParentSeq: seqBeforeRevert})

	appendJournalEvent(t, jStore, "child", event.SessionCreated{
		ID: "child", ForkOf: "parent", Cwd: home, Model: "openai/gpt-6.1-sol", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	})
	appendJournalTurnUsage(t, jStore, "child", turnUsageSeed{turnID: "u-1", itemID: "a-1", input: 1_000_000})
	appendJournalTurnUsage(t, jStore, "child", turnUsageSeed{turnID: "u-3", itemID: "a-3", input: 1_000_000})
	return jStore
}

type turnUsageSeed struct {
	turnID string
	itemID string
	input  int
}

func appendJournalTurnUsage(t *testing.T, store *journal.Store, sessionID string, seed turnUsageSeed) {
	t.Helper()
	appendJournalEvent(t, store, sessionID, event.TurnStarted{TurnID: seed.turnID})
	appendJournalEvent(t, store, sessionID, event.UserMessage{ItemID: "um-" + seed.itemID, TurnID: seed.turnID, Kind: "prompt", Text: seed.itemID})
	appendJournalEvent(t, store, sessionID, event.AssistantMessage{
		ItemID: seed.itemID, TurnID: seed.turnID, Text: "ok", StopReason: "stop",
		Usage: event.Usage{Input: seed.input},
	})
}

func TestAggregateSpendExcludesRevertedAndInheritedForkSpend(t *testing.T) {
	home := t.TempDir()
	jStore := seedRevertedAndForkedSpendJournal(t, home)

	price := model.Price{InputMicros: 1_000_000}
	cfg := config.Config{
		Home:   home,
		Models: map[string]config.ModelSpec{"openai/gpt-6.1-sol": {Price: &price}},
	}
	cache := agent.NewSpendCache()
	for _, want := range []struct {
		thread string
		micros int64
		hits   int64
	}{
		{"parent", 1_000_000, 0},
		{"child", 2_000_000, 2},
	} {
		ledger, err := agent.AggregateJournalSpend(jStore, cache, cfg, want.thread)
		if err != nil {
			t.Fatalf("AggregateJournalSpend %s: %v", want.thread, err)
		}
		if ledger.ThreadMicros != want.micros || ledger.TotalMicros != 2_000_000 {
			t.Fatalf("%s ledger = thread:%d total:%d, want %d / 2000000", want.thread, ledger.ThreadMicros, ledger.TotalMicros, want.micros)
		}
		if total := agent.FormatCostUSD(ledger.TotalMicros); total != "2.0000" {
			t.Fatalf("%s total = %s, want 2.0000", want.thread, total)
		}
		if hits, misses := cache.Stats(); hits != want.hits || misses != 2 {
			t.Fatalf("%s cache = hits:%d misses:%d, want %d / 2", want.thread, hits, misses, want.hits)
		}
	}
}
