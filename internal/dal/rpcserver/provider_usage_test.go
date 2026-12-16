package rpcserver

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	model "github.com/gosuda/dalgona/llm"
)

func clearUsageProviderKeys(t *testing.T, providers []string) {
	t.Helper()
	for _, id := range providers {
		for _, key := range auth.ProviderEnvNames(id) {
			t.Setenv(key, "")
		}
	}
}

func TestAggregateSpendAndUsageRead(t *testing.T) {
	clearUsageProviderKeys(t, auth.QuotaProviders())
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.UsageReservePct = 15
	r.cfg.Config.Models = map[string]config.ModelSpec{
		"custom/my-model": {Price: &model.Price{InputMicros: 1_000_000, OutputMicros: 2_000_000, CacheReadMicros: 100_000, CacheWriteMicros: 100_000}},
	}
	reopen(t, r)
	threadID := seedUsageThread(t, r, "openai/gpt-6.1-sol",
		event.TurnStarted{TurnID: "u-1"},
		event.AssistantMessage{
			ItemID: "a-1", TurnID: "u-1", Text: "ok", StopReason: "stop",
			Usage: event.Usage{Input: 1_000_000, Output: 500_000, CacheRead: 200_000, CacheWrite: 100_000},
		},
		event.TurnCompleted{TurnID: "u-1", Status: "completed"},
		event.TurnStarted{TurnID: "u-2"},
		event.UserMessage{ItemID: "u-msg-2", TurnID: "u-2", Kind: "prompt", Text: "switch", Model: "anthropic/claude-opus-5-5"},
		event.AssistantMessage{
			ItemID: "a-2", TurnID: "u-2", Text: "switched", StopReason: "stop",
			Usage: event.Usage{Input: 500_000, Output: 100_000},
		},
		event.TurnCompleted{TurnID: "u-2", Status: "completed"},
	)
	seedUsageThread(t, r, "custom/my-model",
		event.TurnStarted{TurnID: "u-3"},
		event.AssistantMessage{
			ItemID: "a-3", TurnID: "u-3", Text: "custom", StopReason: "stop",
			Usage: event.Usage{Input: 1_000_000, Output: 1_000_000},
		},
		event.TurnCompleted{TurnID: "u-3", Status: "completed"},
	)
	c := r.connectWith(ServeOptions{Quotas: usageTestQuotas(t, r.host.Auth())})
	var res rpc.UsageReadResult
	c.ok(rpc.MethodUsageRead, map[string]any{"threadId": threadID}, &res)
	if res.ReservePct != 15 || res.ThreadCostUSD != "11.2700" || res.TotalCostUSD != "14.2700" {
		t.Fatalf("reserve=%d thread=%s total=%s, want 15 / 11.2700 / 14.2700", res.ReservePct, res.ThreadCostUSD, res.TotalCostUSD)
	}
	want := []rpc.ModelSpendRow{
		{Provider: "anthropic", Model: "claude-opus-5-5", InputTokens: 500_000, OutputTokens: 100_000, CostUSD: "4.0000"},
		{Provider: "custom", Model: "my-model", InputTokens: 1_000_000, OutputTokens: 1_000_000, CostUSD: "3.0000"},
		{Provider: "openai", Model: "gpt-6.1-sol", InputTokens: 1_000_000, OutputTokens: 500_000, CachedTokens: 300_000, CostUSD: "7.2700"},
	}
	if !slices.Equal(res.Models, want) {
		t.Fatalf("models = %+v, want %+v", res.Models, want)
	}
	assertUsageQuotaRows(t, res)
}

func seedUsageThread(t *testing.T, r *rig, modelID string, events ...event.Event) string {
	t.Helper()
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{Model: modelID, Sandbox: config.SandboxWorkspaceWrite})
	if err != nil {
		t.Fatal(err)
	}
	if err := thread.Append(t.Context(), events...); err != nil {
		t.Fatal(err)
	}
	return thread.ID()
}

func usageTestQuotas(t *testing.T, store *auth.Store) *auth.QuotaFetcher {
	t.Helper()
	quotaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openrouter" {
			_, _ = w.Write([]byte(`{"data":{"usage":2.5,"limit":10.0}}`))
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(quotaSrv.Close)
	if err := store.AddSlot("openrouter", auth.Credential{Type: "api_key", Key: "sk-or-1"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddSlot("deepseek", auth.Credential{Type: "api_key", Key: "sk-ds-1"}); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 10, 17, 0, 0, 0, time.UTC)
	return auth.NewQuotaFetcher(auth.QuotaOptions{
		Store:  store,
		Client: quotaSrv.Client(),
		Now:    func() time.Time { return clock },
		Endpoints: map[string]string{
			"openrouter": quotaSrv.URL + "/openrouter",
			"deepseek":   quotaSrv.URL + "/deepseek",
		},
	})
}

func assertUsageQuotaRows(t *testing.T, res rpc.UsageReadResult) {
	t.Helper()
	if len(res.Quotas) != 2 {
		t.Fatalf("quotas = %+v, want 2 rows", res.Quotas)
	}
	if res.Quotas[0].Provider != "deepseek" || res.Quotas[0].Status != auth.QuotaStatusUnavailable {
		t.Fatalf("deepseek quota = %+v, want unavailable", res.Quotas[0])
	}
	snap := res.Quotas[1]
	if snap.Provider != "openrouter" || snap.Status != auth.QuotaStatusOK || snap.UsedPct != 25 || snap.CachedAt != "2026-12-10T17:00:00Z" {
		t.Fatalf("openrouter quota = %+v, want ok 25%% at 2026-12-10T17:00:00Z", snap)
	}
}
