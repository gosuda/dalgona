package rpcserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func checkThreadReserve(t *testing.T, open settingsHost) {
	quota := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"limits":[{"type":"TOKENS_LIMIT","percentage":80}]}}`)
	}))
	t.Cleanup(quota.Close)
	t.Setenv("ZAI_BASE_URL", quota.URL)
	t.Setenv("ZAI_API_KEY", "local-quota")
	backup := newFakeLLM(t)
	r := appWorker(t, func(t *testing.T, cfg config.Config) *agent.Host {
		cfg.Providers["zai"] = config.ProviderSpec{Wire: config.WireOpenAIResponses, BaseURL: cfg.Providers["local"].BaseURL}
		cfg.Providers["local"] = config.ProviderSpec{Wire: config.WireOpenAIResponses, BaseURL: backup.server.URL, APIKeyEnv: "SETTINGS_PROVIDER_KEY"}
		cfg.Model = "zai/gpt-test"
		cfg.Preset = "reserve"
		cfg.Presets = map[string]config.PresetSpec{"reserve": {Name: "reserve", Default: cfg.Model, Fallbacks: []string{"local/gpt-test"}}}
		return open(t, cfg)
	})
	if snap := r.host.Quotas().FetchProvider(t.Context(), "zai", true); !snap.HasUsedPct || snap.UsedPct != 80 {
		t.Fatalf("quota did not establish 20 percent remaining: %+v", snap)
	}
	c := r.connect()
	id := startThread(t, r, c, nil)
	c.ok("config/value/write", batchEdit("usage_reserve_pct", 37), nil)
	r.llm.push(llmReply{body: sseCall("delegate", "task", `{"prompt":"report ok"}`)}, llmReply{body: sseText("parent done")})
	backup.push(llmReply{body: sseCall("finish", "yield", `{"data":"ok"}`)})
	overrideTurn(t, c, prompt(id, "delegate"))
	if primary, fallback := r.llm.requests(), backup.requests(); primary != 2 || fallback != 1 {
		t.Fatalf("requests with 20 percent left and 37 reserved: primary %d, backup %d, want two parent calls and one redirected child", primary, fallback)
	}
}
