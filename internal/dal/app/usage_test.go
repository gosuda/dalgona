package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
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

func TestAggregateSpendAndUsageServiceRead(t *testing.T) {
	home := t.TempDir()
	jStore := seedUsageTestJournal(t, home)
	svc := buildUsageTestService(t, home, jStore)
	res, err := svc.Read(t.Context(), rpc.UsageReadParams{ThreadID: "th-1"})
	if err != nil {
		t.Fatalf("UsageService.Read: %v", err)
	}
	assertUsageSpendRows(t, res)
	assertUsageQuotaRows(t, res)
}

func seedUsageTestJournal(t *testing.T, home string) *journal.Store {
	t.Helper()
	jStore, err := journal.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = jStore.Close() })
	appendJournalEvent(t, jStore, "th-1", event.SessionCreated{
		ID: "th-1", Cwd: home, Model: "openai/gpt-6.1-sol", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	})
	appendJournalEvent(t, jStore, "th-1", event.AssistantMessage{
		ItemID: "a-1", TurnID: "u-1", Text: "ok", StopReason: "stop",
		Usage: event.Usage{Input: 1_000_000, Output: 500_000, CacheRead: 200_000, CacheWrite: 100_000},
	})
	appendJournalEvent(t, jStore, "th-1", event.UserMessage{
		ItemID: "u-msg-2", TurnID: "u-2", Kind: "prompt", Text: "switch", Model: "anthropic/claude-opus-5-5",
	})
	appendJournalEvent(t, jStore, "th-1", event.AssistantMessage{
		ItemID: "a-2", TurnID: "u-2", Text: "switched", StopReason: "stop",
		Usage: event.Usage{Input: 500_000, Output: 100_000},
	})
	appendJournalEvent(t, jStore, "th-2", event.SessionCreated{
		ID: "th-2", Cwd: home, Model: "custom/my-model", Approval: "auto", Sandbox: "workspace-write", Runner: "local",
	})
	appendJournalEvent(t, jStore, "th-2", event.AssistantMessage{
		ItemID: "a-3", TurnID: "u-3", Text: "custom", StopReason: "stop",
		Usage: event.Usage{Input: 1_000_000, Output: 1_000_000},
	})
	return jStore
}

func buildUsageTestService(t *testing.T, home string, jStore *journal.Store) *UsageService {
	t.Helper()
	customPrice := model.Price{InputMicros: 1_000_000, OutputMicros: 2_000_000, CacheReadMicros: 100_000, CacheWriteMicros: 100_000}
	cfg := config.Config{
		Home:            home,
		UsageReservePct: 15,
		Models:          map[string]config.ModelSpec{"custom/my-model": {Price: &customPrice}},
	}
	quotaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openrouter" {
			_, _ = w.Write([]byte(`{"data":{"usage":2.5,"limit":10.0}}`))
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(quotaSrv.Close)

	authStore, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	clearProviderKeys(t)
	_ = authStore.AddSlot("openrouter", auth.Credential{Type: "api_key", Key: "sk-or-1"})
	_ = authStore.AddSlot("deepseek", auth.Credential{Type: "api_key", Key: "sk-ds-1"})
	clock := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	quotas := auth.NewQuotaFetcher(auth.QuotaOptions{
		Store: authStore,
		Now:   func() time.Time { return clock },
		Endpoints: map[string]string{
			"openrouter": quotaSrv.URL + "/openrouter",
			"deepseek":   quotaSrv.URL + "/deepseek",
		},
	})
	return NewUsageService(jStore, cfg, quotas)
}

func assertUsageSpendRows(t *testing.T, res rpc.UsageReadResult) {
	t.Helper()
	if res.ReservePct != 15 || res.ThreadCostUSD != "11.2700" || res.TotalCostUSD != "14.2700" {
		t.Fatalf("reserve=%d thread=%s total=%s, want 15 / 11.2700 / 14.2700", res.ReservePct, res.ThreadCostUSD, res.TotalCostUSD)
	}
	want := []struct {
		provider string
		cached   int64
		cost     string
	}{
		{"anthropic", 0, "4.0000"},
		{"custom", 0, "3.0000"},
		{"openai", 300_000, "7.2700"},
	}
	if len(res.Models) != len(want) {
		t.Fatalf("models = %+v, want %d rows", res.Models, len(want))
	}
	for i, w := range want {
		got := res.Models[i]
		if got.Provider != w.provider || got.CachedTokens != w.cached || got.CostUSD != w.cost {
			t.Fatalf("model[%d] = %+v, want %+v", i, got, w)
		}
	}
}

func assertUsageQuotaRows(t *testing.T, res rpc.UsageReadResult) {
	t.Helper()
	if len(res.Quotas) != 2 {
		t.Fatalf("quotas = %+v, want 2 rows", res.Quotas)
	}
	if res.Quotas[0].Provider != "deepseek" || res.Quotas[0].Status != auth.QuotaStatusUnavailable {
		t.Fatalf("deepseek quota = %+v, want unavailable", res.Quotas[0])
	}
	if res.Quotas[1].Provider != "openrouter" || res.Quotas[1].Status != auth.QuotaStatusOK || res.Quotas[1].UsedPct != 25 {
		t.Fatalf("openrouter quota = %+v, want ok 25%%", res.Quotas[1])
	}
}

func TestPresetListProjectsBuiltinsAndCustom(t *testing.T) {
	home := t.TempDir()
	clearProviderKeys(t)
	store, err := auth.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	_ = store.AddSlot("openai", auth.Credential{Type: "api_key", Key: "sk-oai"})
	cfg := config.Config{
		Preset: "Deep",
		Presets: map[string]config.PresetSpec{
			"Team": {Name: "Team", Default: "openai/gpt-6.1-sol", Slow: "openai/gpt-6-astra", Smol: "openai/gpt-6-luna"},
		},
	}
	list := PresetList(cfg, store)
	assertPresetListItems(t, list)
	if _, marshalErr := rpc.Marshal(list); marshalErr != nil {
		t.Fatalf("rpc.Marshal(PresetList): %v", marshalErr)
	}
}

func assertPresetListItems(t *testing.T, list rpc.PresetListResult) {
	t.Helper()
	if list.Active != "Deep" || len(list.Presets) != 4 {
		t.Fatalf("PresetList = %+v", list)
	}
	if !list.Presets[1].Active || list.Presets[1].Name != "Deep" || !list.Presets[1].Builtin {
		t.Fatalf("Deep preset item = %+v", list.Presets[1])
	}
	if list.Presets[3].Name != "Team" || list.Presets[3].Builtin {
		t.Fatalf("custom preset item = %+v", list.Presets[3])
	}
}
