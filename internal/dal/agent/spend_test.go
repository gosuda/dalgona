package agent_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	model "github.com/gosuda/dalgona/llm"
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

func usageWindowRecords() []event.Seqd {
	return []event.Seqd{
		{Seq: 1, Event: event.SessionCreated{ID: "test", Model: "probe/x"}},
		{Seq: 2, Event: event.AssistantMessage{ItemID: "early", TurnID: "first", Usage: event.Usage{Input: 13}}},
		{Seq: 3, Event: event.AssistantMessage{ItemID: "late", TurnID: "second", Usage: event.Usage{Input: 51}}},
		{Seq: 4, Event: event.Branch{ParentSeq: 1}},
	}
}

func usageWindowTotal(sess *agent.CachedSessionSpend) int64 {
	price := model.Price{InputMicros: 1_000_000}
	cfg := config.Config{Models: map[string]config.ModelSpec{"probe/x": {Price: &price}}}
	return agent.ReduceSpend(map[string]*agent.CachedSessionSpend{"test": sess}, cfg, "test").TotalMicros
}

func TestSpendRespectsClaimedHead(t *testing.T) {
	t.Parallel()
	records := usageWindowRecords()
	for _, cache := range []*agent.SpendCache{nil, agent.NewSpendCache()} {
		for _, tc := range []struct {
			head uint64
			size int
			want int64
		}{
			{0, 3, 64},
			{0, 2, 13},
			{2, 4, 13},
			{3, 4, 64},
			{4, 4, 0},
		} {
			entry, err := cache.GetOrLoad("test", tc.head, func() ([]event.Seqd, error) {
				return records[:tc.size], nil
			})
			if err != nil || usageWindowTotal(entry) != tc.want {
				t.Errorf("head %d, %d records: got %d, %v, want %d", tc.head, tc.size, usageWindowTotal(entry), err, tc.want)
			}
		}
	}
}

func TestSpendCacheIncompleteLoadDoesNotPoisonLaterLoad(t *testing.T) {
	t.Parallel()
	records := usageWindowRecords()
	cache := agent.NewSpendCache()
	for _, tc := range []struct {
		rows []event.Seqd
		want int64
	}{
		{records[:2], 13},
		{[]event.Seqd{records[0], records[1], records[3]}, 13},
		{records, 0},
	} {
		entry, err := cache.GetOrLoad("test", 4, func() ([]event.Seqd, error) { return tc.rows, nil })
		if err != nil || usageWindowTotal(entry) != tc.want {
			t.Fatalf("%d records: got %d, %v, want %d", len(tc.rows), usageWindowTotal(entry), err, tc.want)
		}
	}
}

func TestSpendCacheOlderCompletionDoesNotDisplaceNewerHead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		records := usageWindowRecords()
		cache := agent.NewSpendCache()
		hold := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := cache.GetOrLoad("test", 2, func() ([]event.Seqd, error) {
				<-hold
				return records[:2], nil
			})
			done <- err
		}()
		synctest.Wait()
		newer, err := cache.GetOrLoad("test", 3, func() ([]event.Seqd, error) { return records[:3], nil })
		close(hold)
		if olderErr := <-done; err != nil || olderErr != nil || usageWindowTotal(newer) != 64 {
			t.Fatalf("concurrent loads: spend=%d, errors %v / %v", usageWindowTotal(newer), err, olderErr)
		}
		current, err := cache.GetOrLoad("test", 3, func() ([]event.Seqd, error) {
			return nil, errors.New("older completion displaced the newer head")
		})
		if err != nil || usageWindowTotal(current) != 64 {
			t.Fatalf("current head: spend=%d, %v", usageWindowTotal(current), err)
		}
	})
}

func recordedSpendPrefix(t *testing.T, home string) (*journal.Store, uint64) {
	t.Helper()
	store, err := journal.Open(home)
	if err != nil {
		t.Fatalf("open journal store: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close journal store: %v", err)
		}
	})
	events := []event.Event{
		event.SessionCreated{ID: "sample", Model: "test/m", Cwd: home, Runner: "local", Sandbox: "workspace-write", Approval: "auto"},
		event.TurnStarted{TurnID: "turn"},
		event.UserMessage{TurnID: "turn", ItemID: "input", Kind: "prompt", Text: "synthetic"},
		event.AssistantMessage{TurnID: "turn", ItemID: "reply", Text: "answer", StopReason: "stop", Usage: event.Usage{Input: 37}},
	}
	var head uint64
	for _, ev := range events {
		raw, err := event.Encode(ev)
		if err != nil {
			t.Fatalf("encode event %T: %v", ev, err)
		}
		seq, err := store.Append(t.Context(), "sample", raw)
		if err != nil {
			t.Fatalf("append event: %v", err)
		}
		head = seq
	}
	return store, head
}

func damageAfterSpendPrefix(t *testing.T, home string, store *journal.Store, head uint64) {
	t.Helper()
	path := filepath.Join(home, "sessions", "sample", "journal.jsonl")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open journal file for damage: %v", err)
	}
	_, writeErr := file.WriteString("broken\n")
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	var last uint64
	replay := store.Replay("sample", func(seq uint64, _ []byte) error {
		last = seq
		return nil
	})
	damage, ok := errors.AsType[*journal.DamageError](replay)
	if !ok || damage.Seq != head+1 || last != head {
		t.Fatalf("replay after damage: last=%d replay=%v head=%d, want damage at seq %d after %d verified events", last, replay, head, head+1, head)
	}
}

func TestAggregateJournalSpendKeepsVerifiedPrefixAfterDamage(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	store, head := recordedSpendPrefix(t, home)
	cfg := config.Config{
		Home: home,
		Models: map[string]config.ModelSpec{
			"test/m": {Price: &model.Price{InputMicros: 1_000_000}},
		},
	}
	read := func(cache *agent.SpendCache) int64 {
		t.Helper()
		ledger, err := agent.AggregateJournalSpend(store, cache, cfg, "sample")
		if err != nil {
			t.Fatalf("aggregate journal spend: %v", err)
		}
		return ledger.TotalMicros
	}
	if got := read(nil); got != 37 {
		t.Fatalf("spend before damage = %d, want 37", got)
	}
	damageAfterSpendPrefix(t, home, store, head)
	cache := agent.NewSpendCache()
	for i, reader := range []*agent.SpendCache{nil, cache, cache} {
		if got := read(reader); got != 37 {
			t.Errorf("spend after damage read %d = %d, want 37", i, got)
		}
	}
}
