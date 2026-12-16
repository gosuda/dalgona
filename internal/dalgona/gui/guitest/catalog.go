//go:build gui

package guitest

import (
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func fixtureAuthProvidersResponse() rpc.AuthProvidersResponse {
	return rpc.AuthProvidersResponse{
		Targets: []rpc.AuthDescriptor{
			{
				Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
				DisplayName:  "Anthropic",
				SignedIn:     true,
				AccountLabel: "team@dalgona.dev",
				Flows:        []string{rpc.AuthFlowBrowserCallback, rpc.AuthFlowAPIKey},
				Group:        rpc.AuthGroupSignedIn,
				Order:        1,
				Aliases:      []string{"claude", "claudesub"},
				Slots: []rpc.AuthSlotSummary{
					{ID: "slot-1", Index: 0, Label: "team@dalgona.dev", Kind: "oauth", Source: "store", Status: "active", Active: true},
					{ID: "slot-2", Index: 1, Label: "ci-key", Kind: "apiKey", Source: "store", Status: "ready"},
				},
			},
			{
				Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"},
				DisplayName:  "OpenAI",
				SignedIn:     true,
				AccountLabel: "ops@dalgona.dev",
				Flows:        []string{rpc.AuthFlowAPIKey},
				Group:        rpc.AuthGroupSignedIn,
				Order:        2,
				Aliases:      []string{"gpt", "codex"},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"},
				DisplayName: "Cursor",
				Flows:       []string{rpc.AuthFlowCursorDeepLink},
				Group:       rpc.AuthGroupProviders,
				Order:       10,
				Aliases:     []string{"cursor-ide"},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "deepseek"},
				DisplayName: "DeepSeek",
				Flows:       []string{rpc.AuthFlowAPIKey},
				Group:       rpc.AuthGroupProviders,
				Order:       20,
				Aliases:     []string{"ds"},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindMCP, ID: "github-mcp", Name: "GitHub MCP"},
				DisplayName: "GitHub MCP",
				Flows:       []string{rpc.AuthFlowDeviceCode},
				Group:       rpc.AuthGroupRunners,
				Order:       30,
				Aliases:     []string{"gh"},
			},
		},
	}
}

func fixturePresetListResult() rpc.PresetListResult {
	return rpc.PresetListResult{
		Active:          "deep",
		Scope:           rpc.PresetScopeThread,
		GlobalActive:    "balanced",
		ThreadPreset:    "deep",
		PresetInherited: false,
		Advisor:         "claude-opus-4",
		Presets: []rpc.PresetItem{
			{
				Name: "balanced", Default: "claude-sonnet-4", Slow: "gpt-5.4", Smol: "claude-haiku-4",
				Advisor: "claude-sonnet-4", Builtin: true,
				Roles: map[string]rpc.PresetRoleSpec{
					rpc.PresetRoleDefault: {Model: "claude-sonnet-4", Effort: "medium"},
					rpc.PresetRoleSlow:    {Model: "gpt-5.4", Effort: "high"},
					rpc.PresetRoleSmol:    {Model: "claude-haiku-4", Effort: "low"},
					rpc.PresetRoleAdvisor: {Model: "claude-sonnet-4", Effort: "high"},
				},
			},
			{
				Name: "deep", Default: "claude-opus-4", Slow: "gpt-5.4", Smol: "claude-sonnet-4",
				Advisor: "claude-opus-4", Active: true, Builtin: true,
				Roles: map[string]rpc.PresetRoleSpec{
					rpc.PresetRoleDefault: {Model: "claude-opus-4", Effort: "high"},
					rpc.PresetRoleSlow:    {Model: "gpt-5.4", Effort: "high"},
					rpc.PresetRoleSmol:    {Model: "claude-sonnet-4", Effort: "medium"},
					rpc.PresetRoleAdvisor: {Model: "claude-opus-4", Effort: "high"},
				},
			},
		},
		Roles: map[string]rpc.RoleOverrideState{
			rpc.PresetRoleDefault: {Role: rpc.PresetRoleDefault, Model: "claude-opus-4", Effort: "high", Inherited: false, Scope: rpc.PresetScopeThread},
			rpc.PresetRoleSlow:    {Role: rpc.PresetRoleSlow, Model: "gpt-5.4", Effort: "high", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleSmol:    {Role: rpc.PresetRoleSmol, Model: "claude-sonnet-4", Effort: "medium", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleAdvisor: {Role: rpc.PresetRoleAdvisor, Model: "claude-opus-4", Effort: "high", Inherited: false, Scope: rpc.PresetScopeThread},
		},
	}
}

func fixtureUsageResult() rpc.UsageReadResult {
	resetSoon := time.Unix(BaseUnix+7200, 0).UTC().Format(time.RFC3339)
	resetWeek := time.Unix(BaseUnix+3*86400, 0).UTC().Format(time.RFC3339)
	return rpc.UsageReadResult{
		ReservePct:    24,
		TotalCostUSD:  "2.18",
		ThreadCostUSD: "0.42",
		Models: []rpc.ModelSpendRow{
			{Provider: "anthropic", Model: "claude-sonnet-4", InputTokens: 48200, OutputTokens: 6100, CachedTokens: 19400, CostUSD: "0.42"},
			{Provider: "openai", Model: "gpt-5.4", InputTokens: 12000, OutputTokens: 1800, CachedTokens: 4000, CostUSD: "0.19"},
		},
		Quotas: []rpc.ProviderQuotaSnapshot{
			{
				Provider: "anthropic", Account: "team@dalgona.dev", Kind: rpc.QuotaKindWindows,
				Status: "ok", Plan: "Pro", UsedPct: 62, ResetsAt: resetSoon,
				Windows: []rpc.QuotaWindow{
					{ID: "5h", Label: "5h", UsedPct: 38, HasUsedPct: true, ResetsAt: resetSoon},
					{ID: "7d", Label: "7d", UsedPct: 62, HasUsedPct: true, ResetsAt: resetWeek},
				},
			},
			{
				Provider: "openrouter", Account: "ops", Kind: rpc.QuotaKindBalance,
				Status: "ok",
				Balance: &rpc.QuotaBalance{
					Amount: 18.40, Used: 6.60, Limit: 25.00, HasLimit: true, Currency: "USD", Formatted: "$18.40",
				},
			},
			{
				Provider: "deepseek", Kind: rpc.QuotaKindLocalOnly, Status: "ok",
			},
			{
				Provider: "google", Kind: rpc.QuotaKindUnavailable, Status: "unavailable",
			},
		},
	}
}

func fixtureTopologyResult() rpc.TopologyReadResult {
	return rpc.TopologyReadResult{
		Recipe:      "diamond",
		ActiveCount: 2,
		DoneCount:   2,
		FailedCount: 1,
		D2Source:    "direction: right\nplan: \"Planner [done]\"\nresearch: \"Researcher [done]\"\nbuild: \"Builder [working]\"\nreview: \"Reviewer [waiting]\"\nverify: \"Verifier [failed]\"\nplan -> build: needs\nresearch -> build: needs\nplan -> review: needs\nbuild -> verify: checks\nreview -> verify: checks\n",
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", Role: "slow", State: "done", Model: "claude-sonnet-4", DurationMs: 1400, Summary: "Scoped module interfaces"},
			{ID: "research", Label: "Researcher", Role: "smol", State: "done", Model: "claude-haiku-4", DurationMs: 920, Summary: "Checked RPC schema contracts"},
			{ID: "build", Label: "Builder", Role: "default", State: "working", Model: "gpt-5.4", Needs: []string{"plan", "research"}, Writes: []string{"internal/dalgona/gui/**"}, DurationMs: 3200, Summary: "Rebuilding fixed-slot dock capsule"},
			{ID: "review", Label: "Reviewer", Role: "advisor", State: "waiting", Model: "claude-opus-4", Needs: []string{"plan"}, Summary: "Waiting on approval"},
			{ID: "verify", Label: "Verifier", Role: "default", State: "failed", Model: "claude-sonnet-4", Needs: []string{"build", "review"}, DurationMs: 640, Summary: "Static contrast gate failed"},
		},
		Edges: []rpc.TopologyEdge{
			{From: "plan", To: "build", Kind: "needs"},
			{From: "research", To: "build", Kind: "needs"},
			{From: "plan", To: "review", Kind: "needs"},
			{From: "build", To: "verify", Kind: "checks"},
			{From: "review", To: "verify", Kind: "checks"},
		},
	}
}

func fixtureModels() []rpc.Model {
	efforts := []rpc.ReasoningEffortOption{
		{ReasoningEffort: "low", Description: "Fast responses for routine edits"},
		{ReasoningEffort: "medium", Description: "Balanced reasoning depth"},
		{ReasoningEffort: "high", Description: "Deep analysis for complex changes"},
	}
	return []rpc.Model{
		{
			ID: "claude-sonnet-4", Model: "claude-sonnet-4", DisplayName: "Claude Sonnet 4",
			Description: "Balanced coding and interface engineering model", IsDefault: true,
			DefaultReasoningEffort: "high", SupportedReasoningEfforts: efforts,
			ContextWindow: 200_000, Provider: "anthropic", Presets: []string{"default"},
			InputModalities: []string{"text", "image"},
		},
		{
			ID: "gpt-5.4", Model: "gpt-5.4", DisplayName: "GPT-5.4",
			Description:            "High-precision synthesis and code review",
			DefaultReasoningEffort: "medium", SupportedReasoningEfforts: efforts,
			ContextWindow: 200_000, Provider: "openai", Presets: []string{"slow"},
			InputModalities: []string{"text", "image"},
		},
	}
}

func fixtureConfig() rpc.ConfigValues {
	return rpc.ConfigValues{
		Model:                "claude-sonnet-4",
		ModelProvider:        "anthropic",
		ApprovalPolicy:       "ask",
		SandboxMode:          "workspace-write",
		ModelReasoningEffort: "high",
	}
}
