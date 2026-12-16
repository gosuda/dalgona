package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestUsageStripsRawTokensAndUsesNarrowQuotaBar(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	res := &rpc.UsageReadResult{
		ReservePct:    15,
		TotalCostUSD:  "12.34",
		ThreadCostUSD: "0.45",
		Models: []rpc.ModelSpendRow{
			{
				Provider:     "anthropic",
				Model:        "claude-sonnet",
				InputTokens:  1200,
				OutputTokens: 300,
				CachedTokens: 450,
				CostUSD:      "0.45",
			},
		},
		Quotas: []rpc.ProviderQuotaSnapshot{
			{Provider: "anthropic", Status: "ok", UsedPct: 40},
		},
	}
	body := stripANSI(strings.Join(m.renderUsageBody(res), "\n"))
	assertContains(t, body, "anthropic/claude-sonnet", "$0.45", "▪▪▪▪▫▫▫▫▫▫")
	for _, forbidden := range []string{"1200", "300", "450", "in /", "out", "cached", "tokens", "█", "░"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("usage body contains forbidden %q:\n%s", forbidden, body)
		}
	}
	for _, tc := range []struct {
		pct  float64
		want string
	}{
		{0, "▫▫▫▫▫▫▫▫▫▫"},
		{40, "▪▪▪▪▫▫▫▫▫▫"},
		{100, "▪▪▪▪▪▪▪▪▪▪"},
	} {
		got := unicodeIcons.quotaBar(tc.pct)
		if got != tc.want {
			t.Fatalf("quotaBar(%v) = %q, want %q", tc.pct, got, tc.want)
		}
		if lipgloss.Width(got) != quotaBarLen {
			t.Fatalf("quotaBar(%v) width = %d, want %d", tc.pct, lipgloss.Width(got), quotaBarLen)
		}
		for _, r := range got {
			if !narrowRune(r) {
				t.Fatalf("quotaBar(%v) rune %U is not EAW narrow", tc.pct, r)
			}
		}
	}
}

func TestAdvisorStripsRawTokens(t *testing.T) {
	t.Parallel()
	state := rpc.AdvisorState{
		Name:   "advisor",
		Status: "idle",
		Model:  "gpt-test",
		Notes:  2,
		Usage:  rpc.AdvisorUsage{InputTokens: 900, OutputTokens: 120},
	}
	detail := unicodeIcons.advisorDetail(state)
	if detail != "gpt-test · 2 notes" {
		t.Fatalf("advisorDetail = %q, want %q", detail, "gpt-test · 2 notes")
	}
	status := advisorStatusText([]rpc.AdvisorState{state}, unicodeIcons.separator)
	if status != "advisor advisor · idle · gpt-test · 2 notes" {
		t.Fatalf("advisorStatusText = %q, want %q", status, "advisor advisor · idle · gpt-test · 2 notes")
	}
	for _, forbidden := range []string{"900", "120", "in /", "out", "tokens"} {
		if strings.Contains(detail, forbidden) || strings.Contains(status, forbidden) {
			t.Fatalf("advisor output contains forbidden %q: detail=%q status=%q", forbidden, detail, status)
		}
	}
}

func TestCompactConfirmStripsRawTokens(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.thread.usage = rpc.ThreadTokenUsage{
		ModelContextWindow: 200000,
		Last:               rpc.TokenUsageBreakdown{InputTokens: 100000},
	}
	m.openCompactConfirm()
	if m.confirm == nil || len(m.confirm.lines) != 1 {
		t.Fatalf("confirm = %#v, want 1 context line", m.confirm)
	}
	line := m.confirm.lines[0]
	if line != "ctx 50%" {
		t.Fatalf("compact line = %q, want %q", line, "ctx 50%")
	}
	for _, forbidden := range []string{"200000", "tokens"} {
		if strings.Contains(line, forbidden) {
			t.Fatalf("compact line contains forbidden %q: %q", forbidden, line)
		}
	}
}
