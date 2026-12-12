//go:build gui

package panel

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestUsagePanelFourKindSnapshotsStripRawTokensAndFormatRelativeResets(t *testing.T) {
	h := newHarness(t)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "usage", Thread: threadA})

	reset5h := h.now.Add(2*time.Hour + 30*time.Minute + 30*time.Second).UTC().Format(time.RFC3339)
	reset7d := h.now.Add(3*24*time.Hour + 4*time.Hour + 30*time.Second).UTC().Format(time.RFC3339)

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
			{
				Provider: "chatgpt",
				Account:  "ada@example.com",
				Kind:     rpc.QuotaKindWindows,
				Status:   "ok",
				Plan:     "Pro",
				UsedPct:  42,
				Windows: []rpc.QuotaWindow{
					{ID: "5h", Label: "5h", UsedPct: 42, HasUsedPct: true, ResetsAt: reset5h},
					{ID: "7d", Label: "7d", UsedPct: 0, HasUsedPct: true, ResetsAt: reset7d},
				},
			},
			{
				Provider: "openrouter",
				Kind:     rpc.QuotaKindBalance,
				Status:   "ok",
				Balance: &rpc.QuotaBalance{
					Amount:    16,
					Currency:  "USD",
					Formatted: "$16.00 remaining",
				},
			},
			{
				Provider: "qwen",
				Kind:     rpc.QuotaKindLocalOnly,
				Status:   "localOnly",
				Plan:     "Bailian",
			},
			{
				Provider: "openai",
				Kind:     rpc.QuotaKindUnavailable,
				Status:   "unavailable",
			},
			{
				Provider: "google",
				Status:   "",
			},
			{
				Provider: "bedrock",
				Status:   "warning",
				UsedPct:  80,
			},
			{
				Provider: "azure",
				Status:   "exhausted",
				UsedPct:  100,
			},
		},
	})

	h.want(
		"anthropic/claude-sonnet-4 · $0.42",
		"chatgpt (ada@example.com) · Pro · OK",
		"5h · 42% · resets in 2h 30m",
		"7d · 0% · resets in 3d 4h",
		"openrouter · OK · $16.00 remaining",
		"qwen · Bailian · local-only",
		"openai · unavailable",
		"google · unavailable",
		"bedrock · Warning · 80%",
		"azure · Exhausted · 100%",
	)
	h.reject("12345", "678", "90", "in /", "out /", "cached", "0% used", "localOnly")
}

func TestUsagePanelPairedWindowsReflowAtNarrowWidthWithZeroIdleFrames(t *testing.T) {
	h := newHarness(t)
	h.size = image.Pt(400, 1600)
	h.snap.Threads = []*state.ThreadView{idleThread(threadA, "Main")}
	h.thread = threadA
	h.open(shell.Route{Panel: "usage", Thread: threadA})

	call := h.call(rpc.MethodUsageRead)
	h.answer(call, rpc.UsageReadResult{
		ReservePct:    10,
		ThreadCostUSD: "0.00",
		TotalCostUSD:  "0.00",
		Quotas: []rpc.ProviderQuotaSnapshot{
			{
				Provider: "anthropic",
				Kind:     rpc.QuotaKindWindows,
				Status:   "warning",
				UsedPct:  82,
				Windows: []rpc.QuotaWindow{
					{ID: "5h", Label: "5h", UsedPct: 82, HasUsedPct: true},
					{ID: "7d", Label: "7d", UsedPct: 35, HasUsedPct: true},
				},
			},
		},
	})

	h.want("5h · 82%", "7d · 35%")
	h.wait(theme.MotionEnter)
	_, _ = h.router.WakeupTime()
	for i := range 3 {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("usage narrow frame %d requested wakeup at %v", i, wake)
		}
	}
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
