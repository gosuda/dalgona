//go:build gui

package panel

import (
	"image/color"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestUsagePanelStripsRawTokensAndRendersUnavailableAndQuotaBars(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "usage", Thread: threadA})

	call := h.call(rpc.MethodUsageRead)
	h.answer(call, rpc.UsageReadResult{
		ReservePct:    18,
		ThreadCostUSD: "0.42",
		TotalCostUSD:  "1.25",
		Models: []rpc.ModelSpendRow{
			{
				Provider:     "anthropic",
				Model:        "claude-sonnet-4",
				InputTokens:  12345,
				OutputTokens: 678,
				CachedTokens: 90,
				CostUSD:      "0.42",
			},
		},
		Quotas: []rpc.ProviderQuotaSnapshot{
			{Provider: "anthropic", Account: "work", Status: "ok", UsedPct: 45, Remaining: "55% left", ResetsAt: "18:00"},
			{Provider: "openai", Status: "unavailable", UsedPct: 0},
			{Provider: "google", Status: "", UsedPct: 0},
			{Provider: "qwen", Status: "localOnly", UsedPct: 0},
			{Provider: "bedrock", Status: "warning", UsedPct: 80},
			{Provider: "azure", Status: "exhausted", UsedPct: 100},
		},
	})

	h.want(
		"anthropic/claude-sonnet-4 · $0.42",
		"anthropic (work) · OK · 45% used · 55% left remaining · resets 18:00",
		"openai · unavailable",
		"google · unavailable",
		"qwen · unavailable",
		"bedrock · Warning · 80% used",
		"azure · Exhausted · 100% used",
	)
	h.reject("12345", "678", "90", "in /", "out /", "cached", "· 0% used", "localOnly")
}

func TestQuotaBarUsesOnlyAllowedDesignFills(t *testing.T) {
	for _, name := range []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay} {
		p := name.Palette()
		for _, status := range []string{"ok", "warning", "exhausted"} {
			q := rpc.ProviderQuotaSnapshot{Provider: "anthropic", Status: status, UsedPct: 80}
			track, fill, border := quotaBarColors(p, q)
			if !allowedFillColor(p, track) {
				t.Fatalf("theme %v status %q track fill %v violates DESIGN.md:54", name, status, track)
			}
			if !allowedFillColor(p, fill) {
				t.Fatalf("theme %v status %q bar fill %v violates DESIGN.md:54", name, status, fill)
			}
			if border == (color.NRGBA{}) {
				t.Fatalf("theme %v status %q has empty border color", name, status)
			}
		}
	}
}

func allowedFillColor(p theme.Palette, c color.NRGBA) bool {
	return c == p.Canvas || c == p.Surface || c == p.Tone
}
