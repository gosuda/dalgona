package tui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestLoginGroupedSectionsFilterBinaryAndSlots(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 28})
	m.executeSlash("login", "")
	m, _ = drive(t, m, resultMsg{op: "providers", value: &rpc.AuthProvidersResponse{
		Targets: []rpc.AuthDescriptor{
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"},
				DisplayName: "OpenAI",
				SignedIn:    true,
				Group:       rpc.AuthGroupSignedIn,
				Order:       1,
				Aliases:     []string{"gpt"},
				Flows:       []string{rpc.AuthFlowAPIKey},
				Slots: []rpc.AuthSlotSummary{
					{ID: "slot-work", Index: 0, Label: "work@example.com", Kind: "apiKey", Active: true},
					{ID: "slot-personal", Index: 1, Label: "personal@example.com", Kind: "apiKey"},
				},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "chatgpt"},
				DisplayName: "ChatGPT",
				Group:       rpc.AuthGroupProviders,
				Order:       1,
				Aliases:     []string{"codex"},
				Flows:       []string{rpc.AuthFlowBrowserCallback, rpc.AuthFlowManualCode, rpc.AuthFlowDeviceCode},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"},
				DisplayName: "Cursor",
				Group:       rpc.AuthGroupProviders,
				Order:       2,
				Flows:       []string{rpc.AuthFlowCursorDeepLink},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindMCP, ID: "linear"},
				DisplayName: "Linear MCP",
				Group:       rpc.AuthGroupRunners,
				Order:       1,
				Flows:       []string{rpc.AuthFlowBrowserCallback},
			},
		},
	}})

	view := stripANSI(m.View().Content)
	assertContains(t, view, "Signed in", "Providers", "Runners", "Signed in (2 slots)", "Sign in", "API key")
	for _, forbidden := range []string{"browser, manual code", "device code"} {
		if strings.Contains(view, forbidden) {
			t.Fatalf("login view leaked raw flow %q:\n%s", forbidden, view)
		}
	}

	m = typeText(t, m, "codex")
	filtered := stripANSI(m.View().Content)
	assertContains(t, filtered, "Filter: codex", "chatgpt")
	if strings.Contains(filtered, "openai") || strings.Contains(filtered, "linear") {
		t.Fatalf("filter 'codex' did not narrow providers:\n%s", filtered)
	}

	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.login == nil || m.login.filter != "" {
		t.Fatalf("first Esc did not clear filter: %+v", m.login)
	}

	assertLoginSlotRemoval(t, m, caller)
}

func assertLoginSlotRemoval(t *testing.T, m model, caller *fakeCaller) {
	t.Helper()
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	methodsView := stripANSI(m.View().Content)
	assertContains(t, methodsView, "Slots (2)", "work@example.com", "personal@example.com", "Remove work@example.com", "Sign out all")

	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	runCommand(t, m, cmd, "remove slot produced no command")
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.AuthTargetParams)
	if last.method != rpc.MethodAuthLogout || !ok || params.Target.Name != "slot-work" {
		t.Fatalf("remove slot call = %s %#v, want logout slot-work", last.method, last.params)
	}
}

func TestLoginHidesEmptySignedInSection(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m.executeSlash("login", "")
	m, _ = drive(t, m, resultMsg{op: "providers", value: &rpc.AuthProvidersResponse{
		Targets: []rpc.AuthDescriptor{
			{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"}, DisplayName: "Anthropic", Group: rpc.AuthGroupProviders, Flows: []string{rpc.AuthFlowAPIKey}},
		},
	}})
	view := stripANSI(m.View().Content)
	assertContains(t, view, "Providers", "anthropic", "API key")
	if strings.Contains(view, "\n│   Signed in\n") {
		t.Fatalf("empty Signed in section was rendered:\n%s", view)
	}
}

func TestUsageFourKindsAndZeroRawTokens(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	fixedNow := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	m.conn.clock = func() time.Time { return fixedNow }

	res := &rpc.UsageReadResult{
		ReservePct:    20,
		TotalCostUSD:  "8.50",
		ThreadCostUSD: "1.25",
		Models: []rpc.ModelSpendRow{
			{Provider: "anthropic", Model: "claude-sonnet", InputTokens: 98765, OutputTokens: 43210, CachedTokens: 11111, CostUSD: "1.25"},
		},
		Quotas: []rpc.ProviderQuotaSnapshot{
			{
				Provider: "anthropic",
				Kind:     rpc.QuotaKindWindows,
				Status:   "ok",
				Plan:     "Pro",
				Windows: []rpc.QuotaWindow{
					{ID: "5h", Label: "5h", UsedPct: 40, HasUsedPct: true, ResetsAt: "2026-12-11T14:30:00Z"},
					{ID: "7d", Label: "7d", UsedPct: 80, HasUsedPct: true, ResetsAt: "2026-12-13T12:00:00Z"},
				},
			},
			{
				Provider: "deepseek",
				Kind:     rpc.QuotaKindBalance,
				Status:   "ok",
				Balance:  &rpc.QuotaBalance{Amount: 14.5, Currency: "USD"},
			},
			{
				Provider: "qwen",
				Kind:     rpc.QuotaKindLocalOnly,
				Status:   "localOnly",
			},
			{
				Provider: "cursor",
				Kind:     rpc.QuotaKindUnavailable,
				Status:   "unavailable",
			},
		},
	}

	body := stripANSI(strings.Join(m.renderUsageBody(res), "\n"))
	assertContains(t, body,
		"anthropic · Pro",
		"5h", "▪▪▪▪▫▫▫▫▫▫", "40%", "resets in 2h 30m",
		"7d", "▪▪▪▪▪▪▪▪▫▫", "80%", "resets in 2d 00h",
		"deepseek", "$14.50",
		"qwen", "local only",
		"cursor", "unavailable",
	)
	for _, forbidden := range []string{"98765", "43210", "11111", "tokens", "█", "░"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("usage body leaked forbidden %q:\n%s", forbidden, body)
		}
	}
	for _, bar := range []string{"▪▪▪▪▫▫▫▫▫▫", "▪▪▪▪▪▪▪▪▫▫"} {
		if lipgloss.Width(bar) != quotaBarLen {
			t.Fatalf("bar %q width = %d, want %d", bar, lipgloss.Width(bar), quotaBarLen)
		}
	}
}

func TestPresetScopeToggleAndRoleOverrides(t *testing.T) {
	t.Parallel()
	caller := &humaneCaller{
		presets: rpc.PresetListResult{
			Active:       "Balanced",
			Scope:        rpc.PresetScopeThread,
			GlobalActive: "Balanced",
			Presets: []rpc.PresetItem{
				{Name: "Balanced", Default: "sonnet", Slow: "opus", Smol: "haiku", Advisor: "gpt-5", Active: true, Builtin: true},
			},
			Roles: map[string]rpc.RoleOverrideState{
				rpc.PresetRoleDefault: {Role: rpc.PresetRoleDefault, Model: "sonnet", Inherited: true},
				rpc.PresetRoleSlow:    {Role: rpc.PresetRoleSlow, Model: "openai/gpt-5", Inherited: false, Scope: rpc.PresetScopeThread},
				rpc.PresetRoleSmol:    {Role: rpc.PresetRoleSmol, Model: "haiku", Inherited: true},
				rpc.PresetRoleAdvisor: {Role: rpc.PresetRoleAdvisor, Model: "gpt-5", Inherited: true},
			},
		},
	}
	m := humaneModel(t, caller, "")
	m.thread.id = "thread-42"
	m, cmd := submitSlash(t, m, "/preset")
	m = runCommand(t, m, cmd, "/preset produced no command")

	view := dockText(m)
	assertContains(t, view, "Choose a preset · This thread", "role default", "Inherited", "role slow", "openai/gpt-5 · This thread · Reset", "role smol", "role advisor")

	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	assertContains(t, dockText(m), "Choose a preset · Global default")

	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, cmd = drive(t, m, press(tea.KeyDelete, 0, ""))
	runCommand(t, m, cmd, "Delete on role slow produced no command")

	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.RoleSetParams)
	if last.method != rpc.MethodRoleSet || !ok || params.Role != rpc.PresetRoleSlow || !params.Reset || params.Scope != rpc.PresetScopeGlobal {
		t.Fatalf("role reset call = %s %#v, want dalgona/role/set slow reset=true global", last.method, last.params)
	}
}

func TestModelPickerHasNoDuplicatePresetsSection(t *testing.T) {
	t.Parallel()
	list := newModelList([]rpc.Model{
		{ID: "openai/gpt-5", DisplayName: "GPT-5", Presets: []string{"default", "slow"}},
		{ID: "openai/gpt-mini", DisplayName: "GPT-Mini", Presets: []string{"smol"}},
	}, "openai/gpt-5", "")
	if len(list.items) != 2 {
		t.Fatalf("model list has %d items, want 2 (no duplicate presets): %+v", len(list.items), list.items)
	}
	for _, item := range list.items {
		for _, prefix := range []string{"default · ", "slow · ", "smol · "} {
			if strings.HasPrefix(item.label, prefix) {
				t.Fatalf("model item %q still has duplicate preset prefix %q", item.label, prefix)
			}
		}
	}
	if !slices.ContainsFunc(list.items, func(it listItem) bool { return it.id == "openai/gpt-5" && it.active }) {
		t.Fatalf("active model not marked active: %+v", list.items)
	}
}

type slotLogoutCaller struct {
	fakeCaller
	signedIn bool
}

func (c *slotLogoutCaller) Call(ctx context.Context, method string, params, result any) error {
	if out, ok := result.(*rpc.AuthLogoutResponse); ok && method == rpc.MethodAuthLogout {
		c.calls = append(c.calls, callRecord{method: method, params: params})
		out.SignedIn = c.signedIn
		return nil
	}
	return c.fakeCaller.Call(ctx, method, params, result)
}

func openMultiSlotLogin(t *testing.T, caller *slotLogoutCaller) model {
	t.Helper()
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 28})
	m.executeSlash("login", "")
	m, _ = drive(t, m, resultMsg{op: "providers", value: &rpc.AuthProvidersResponse{
		Targets: []rpc.AuthDescriptor{
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"},
				DisplayName: "OpenAI",
				SignedIn:    true,
				Group:       rpc.AuthGroupSignedIn,
				Flows:       []string{rpc.AuthFlowAPIKey},
				Slots: []rpc.AuthSlotSummary{
					{ID: "slot-0", Index: 0, Label: "zero@example.com", Kind: "apiKey", Active: true},
					{ID: "slot-1", Index: 1, Label: "one@example.com", Kind: "apiKey"},
				},
			},
		},
	}})
	return m
}

func TestLoginRemoveSlotPreservesRemainingAndFinalSlotSignsOut(t *testing.T) {
	t.Parallel()
	caller := &slotLogoutCaller{signedIn: true}
	m := openMultiSlotLogin(t, caller)

	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "remove slot 1 produced no command")

	got := m.login.providers[0]
	if !got.SignedIn || got.Group != rpc.AuthGroupSignedIn || len(got.Slots) != 1 || got.Slots[0].ID != "slot-0" {
		t.Fatalf("after removing slot-1, provider = %+v, want SignedIn=true Group=signedIn Slots=[slot-0]", got)
	}
	if strings.Contains(m.notice, "Signed out of") {
		t.Fatalf("single-slot removal emitted full sign-out notice: %q", m.notice)
	}

	caller.signedIn = false
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "sign out final slot produced no command")

	got = m.login.providers[0]
	if got.SignedIn || got.Group != rpc.AuthGroupProviders || len(got.Slots) != 0 {
		t.Fatalf("after removing final slot, provider = %+v, want SignedIn=false Group=providers Slots=[]", got)
	}
}

func TestLoginConcurrentSlotLogoutRepliesDoNotClobber(t *testing.T) {
	t.Parallel()
	caller := &slotLogoutCaller{signedIn: true}
	m := openMultiSlotLogin(t, caller)

	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	_, cmd0 := drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd0 == nil {
		t.Fatal("remove slot-0 produced no command")
	}
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	_, cmd1 := drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd1 == nil {
		t.Fatal("remove slot-1 produced no command")
	}

	msg1 := cmd1()
	msg0 := cmd0()
	m, _ = drive(t, m, msg1)
	if slots := m.login.providers[0].Slots; len(slots) != 1 || slots[0].ID != "slot-0" {
		t.Fatalf("first reply (slot-1) left slots = %+v, want [slot-0]", slots)
	}
	caller.signedIn = false
	m, _ = drive(t, m, resultMsg{
		op:    "logoutSlot",
		text:  "openai\x00slot-0",
		value: &rpc.AuthLogoutResponse{SignedIn: false},
	})
	if got := msg0.(resultMsg); got.text != "openai\x00slot-0" {
		t.Fatalf("slot-0 reply text = %q, want openai\\x00slot-0", got.text)
	}
	if len(m.login.providers[0].Slots) != 0 || m.login.providers[0].SignedIn {
		t.Fatalf("second reply left provider = %+v, want signed out with 0 slots", m.login.providers[0])
	}
}
