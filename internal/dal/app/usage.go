package app

import (
	"cmp"
	"context"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type ModelSpend struct {
	Provider     string
	Model        string
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
	CostMicros   int64
}

type SpendLedger struct {
	TotalMicros  int64
	ThreadMicros int64
	ByProvider   map[string]int64
	ByThread     map[string]int64
	Models       []ModelSpend
}

type UsageService struct {
	journal *journal.Store
	cfg     config.Config
	quotas  *auth.QuotaFetcher
	spend   *agent.SpendCache
}

func NewUsageService(store *journal.Store, cfg config.Config, quotas *auth.QuotaFetcher) *UsageService {
	return &UsageService{journal: store, cfg: cfg, quotas: quotas, spend: agent.NewSpendCache()}
}

func (u *UsageService) Read(ctx context.Context, params rpc.UsageReadParams) (rpc.UsageReadResult, error) {
	ledger, err := aggregateSpendWithCache(u.journal, u.spend, u.cfg, params.ThreadID)
	if err != nil {
		return rpc.UsageReadResult{}, err
	}
	models := make([]rpc.ModelSpendRow, 0, len(ledger.Models))
	for _, row := range ledger.Models {
		models = append(models, rpc.ModelSpendRow{
			Provider:     row.Provider,
			Model:        row.Model,
			InputTokens:  row.InputTokens,
			OutputTokens: row.OutputTokens,
			CachedTokens: row.CachedTokens,
			CostUSD:      FormatCostUSD(row.CostMicros),
		})
	}
	var quotas []rpc.ProviderQuotaSnapshot
	if u.quotas != nil {
		for _, snap := range u.quotas.FetchAll(ctx, nil, params.Refresh) {
			quotas = append(quotas, quotaToRPC(snap))
		}
	}
	return rpc.UsageReadResult{
		ReservePct:    u.cfg.UsageReservePct,
		TotalCostUSD:  FormatCostUSD(ledger.TotalMicros),
		ThreadCostUSD: FormatCostUSD(ledger.ThreadMicros),
		Models:        models,
		Quotas:        quotas,
	}, nil
}

func quotaToRPC(snap auth.QuotaSnapshot) rpc.ProviderQuotaSnapshot {
	cachedAt := ""
	if !snap.CachedAt.IsZero() {
		cachedAt = snap.CachedAt.UTC().Format(time.RFC3339)
	}
	return rpc.ProviderQuotaSnapshot{
		Provider:  snap.Provider,
		Account:   snap.Account,
		Status:    snap.Status,
		UsedPct:   snap.UsedPct,
		Remaining: snap.Remaining,
		ResetsAt:  snap.ResetsAt,
		CachedAt:  cachedAt,
	}
}

func PresetList(cfg config.Config, store *auth.Store) rpc.PresetListResult {
	authenticated := authenticatedProvidersOf(store)
	resolved := cfg.ResolvedPresets(authenticated...)
	active := cmp.Or(cfg.Preset, config.PresetBalanced)
	items := make([]rpc.PresetItem, 0, len(resolved))
	for _, spec := range resolved {
		items = append(items, presetSpecToRPC(spec, strings.EqualFold(spec.Name, active)))
	}
	return rpc.PresetListResult{Active: active, Presets: items}
}

func authenticatedProvidersOf(store *auth.Store) []string {
	if store == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, entry := range store.Entries() {
		seen[entry.ID] = true
	}
	for _, id := range auth.Providers() {
		if _, ok := store.EnvCredential(id, ""); ok {
			seen[id] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func presetSpecToRPC(spec config.PresetSpec, active bool) rpc.PresetItem {
	roles := make(map[string]rpc.PresetRoleSpec, len(spec.Roles))
	for roleName, roleSpec := range spec.Roles {
		roles[roleName] = rpc.PresetRoleSpec{
			Model:     roleSpec.Model,
			Effort:    roleSpec.Effort,
			Fallbacks: slices.Clone(roleSpec.Fallbacks),
		}
	}
	return rpc.PresetItem{
		Name:    spec.Name,
		Default: spec.Default,
		Slow:    spec.Slow,
		Smol:    spec.Smol,
		Active:  active,
		Builtin: spec.Builtin,
		Roles:   roles,
	}
}

var (
	storeSpendMu     sync.Mutex
	storeSpendCaches = map[weak.Pointer[journal.Store]]*agent.SpendCache{}
)

func spendCacheForStore(store *journal.Store) *agent.SpendCache {
	if store == nil {
		return nil
	}
	wp := weak.Make(store)
	storeSpendMu.Lock()
	defer storeSpendMu.Unlock()
	if cache, ok := storeSpendCaches[wp]; ok {
		return cache
	}
	cache := agent.NewSpendCache()
	storeSpendCaches[wp] = cache
	runtime.AddCleanup(store, func(key weak.Pointer[journal.Store]) {
		storeSpendMu.Lock()
		delete(storeSpendCaches, key)
		storeSpendMu.Unlock()
	}, wp)
	return cache
}

func AggregateSpend(store *journal.Store, cfg config.Config, threadID string) (SpendLedger, error) {
	return aggregateSpendWithCache(store, spendCacheForStore(store), cfg, threadID)
}

func aggregateSpendWithCache(store *journal.Store, cache *agent.SpendCache, cfg config.Config, threadID string) (SpendLedger, error) {
	raw, err := agent.AggregateJournalSpend(store, cache, cfg, threadID)
	if err != nil {
		return SpendLedger{}, err
	}
	models := make([]ModelSpend, len(raw.Models))
	for i, row := range raw.Models {
		models[i] = ModelSpend{
			Provider:     row.Provider,
			Model:        row.Model,
			InputTokens:  row.InputTokens,
			OutputTokens: row.OutputTokens,
			CachedTokens: row.CachedTokens,
			CostMicros:   row.CostMicros,
		}
	}
	return SpendLedger{
		TotalMicros:  raw.TotalMicros,
		ThreadMicros: raw.ThreadMicros,
		ByProvider:   raw.ByProvider,
		ByThread:     raw.ByThread,
		Models:       models,
	}, nil
}

func FormatCostUSD(micros int64) string {
	return agent.FormatCostUSD(micros)
}
