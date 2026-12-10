package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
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
}

func NewUsageService(store *journal.Store, cfg config.Config, quotas *auth.QuotaFetcher) *UsageService {
	return &UsageService{journal: store, cfg: cfg, quotas: quotas}
}

func (u *UsageService) Read(ctx context.Context, params rpc.UsageReadParams) (rpc.UsageReadResult, error) {
	ledger, err := AggregateSpend(u.journal, u.cfg, params.ThreadID)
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

type spendAccumulator struct {
	cfg        config.Config
	byModel    map[modelKey]*ModelSpend
	byProvider map[string]int64
	byThread   map[string]int64
	total      int64
}

type modelKey struct {
	provider string
	model    string
}

func AggregateSpend(store *journal.Store, cfg config.Config, threadID string) (SpendLedger, error) {
	acc := &spendAccumulator{
		cfg:        cfg,
		byModel:    make(map[modelKey]*ModelSpend),
		byProvider: make(map[string]int64),
		byThread:   make(map[string]int64),
	}
	if store == nil {
		return acc.finish(threadID), nil
	}
	heads, err := store.Sessions()
	if err != nil {
		return SpendLedger{}, fmt.Errorf("usage: list sessions: %w", err)
	}
	for _, head := range heads {
		if err := acc.scanSession(store, head.ID); err != nil {
			return SpendLedger{}, err
		}
	}
	return acc.finish(threadID), nil
}

func (a *spendAccumulator) scanSession(store *journal.Store, sessionID string) error {
	var currentModel string
	err := store.Replay(sessionID, func(_ uint64, raw []byte) error {
		ev, decErr := event.Decode(raw)
		if decErr != nil {
			return nil
		}
		a.applyEvent(sessionID, &currentModel, ev)
		return nil
	})
	if err != nil {
		if _, damaged := errors.AsType[*journal.DamageError](err); damaged {
			return nil
		}
		return fmt.Errorf("usage: replay %s: %w", sessionID, err)
	}
	return nil
}

func (a *spendAccumulator) applyEvent(sessionID string, currentModel *string, ev event.Event) {
	switch e := ev.(type) {
	case event.SessionCreated:
		*currentModel = e.Model
	case event.UserMessage:
		if e.Model != "" {
			*currentModel = e.Model
		}
	case event.AssistantMessage:
		if e.Usage != (event.Usage{}) {
			a.recordAssistant(sessionID, *currentModel, e.Usage)
		}
	}
}

func (a *spendAccumulator) recordAssistant(sessionID, modelID string, usage event.Usage) {
	provider, bare := splitModelID(modelID)
	key := modelKey{provider: provider, model: bare}
	row := a.byModel[key]
	if row == nil {
		row = &ModelSpend{Provider: provider, Model: bare}
		a.byModel[key] = row
	}
	row.InputTokens += int64(usage.Input)
	row.OutputTokens += int64(usage.Output)
	row.CachedTokens += int64(usage.CacheRead) + int64(usage.CacheWrite)
	price, ok := config.ModelPrice(a.cfg, modelID)
	if !ok {
		return
	}
	counts := model.TokenCounts{
		Input: usage.Input, Output: usage.Output,
		CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite,
	}
	micros := price.CostMicros(counts)
	row.CostMicros = addSaturating(row.CostMicros, micros)
	a.total = addSaturating(a.total, micros)
	a.byProvider[provider] = addSaturating(a.byProvider[provider], micros)
	a.byThread[sessionID] = addSaturating(a.byThread[sessionID], micros)
}

func (a *spendAccumulator) finish(threadID string) SpendLedger {
	rows := make([]ModelSpend, 0, len(a.byModel))
	for _, row := range a.byModel {
		rows = append(rows, *row)
	}
	slices.SortFunc(rows, func(x, y ModelSpend) int {
		if c := cmp.Compare(x.Provider, y.Provider); c != 0 {
			return c
		}
		return cmp.Compare(x.Model, y.Model)
	})
	return SpendLedger{
		TotalMicros:  a.total,
		ThreadMicros: a.byThread[threadID],
		ByProvider:   a.byProvider,
		ByThread:     a.byThread,
		Models:       rows,
	}
}

func splitModelID(id string) (string, string) {
	provider, name, err := model.ParseModelID(id)
	if err != nil {
		return "unknown", cmp.Or(id, "unknown")
	}
	return provider, name
}

func addSaturating(a, b int64) int64 {
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func FormatCostUSD(micros int64) string {
	if micros <= 0 {
		return "0.0000"
	}
	units := micros / 100
	if micros%100 >= 50 && units < math.MaxInt64 {
		units++
	}
	return fmt.Sprintf("%d.%04d", units/10000, units%10000)
}
