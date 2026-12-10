package rpcserver

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const maxJournalScanBytes = 16 << 20

func presetUsageMethods() map[string]method {
	return map[string]method{
		rpc.MethodPresetList: deadline(MetadataDeadline, (*server).presetList),
		rpc.MethodPresetSet:  (*server).presetSet,
		rpc.MethodUsageRead:  deadline(PageDeadline, (*server).usageRead),
	}
}

func (s *server) quotaFetcher() *auth.QuotaFetcher {
	s.quotasOnce.Do(func() {
		if s.opts.Quotas != nil {
			s.quotas = s.opts.Quotas
			return
		}
		s.quotas = auth.NewQuotaFetcher(auth.QuotaOptions{Store: s.host.Auth()})
	})
	return s.quotas
}

func (s *server) presetList(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.PresetListParams
	if err := decodeParams(params, rpc.ThreadIDMember(&p.ThreadID)); err != nil {
		return nil, err
	}
	if err := s.requireOptionalThread(p.ThreadID); err != nil {
		return nil, err
	}
	return rpc.Marshal(buildPresetList(s.host.Config(), s.host.Auth()))
}

func (s *server) presetSet(_ context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.PresetSetParams
	if err := decodeParams(params, stringMembers(map[string]*string{"threadId": &p.ThreadID, "name": &p.Name})); err != nil {
		return nil, err
	}
	if err := s.requireOptionalThread(p.ThreadID); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return nil, invalidParams("name is required")
	}
	cfg := s.host.Config()
	spec, ok := cfg.LookupPreset(name, authenticatedProviders(s.host.Auth())...)
	if !ok {
		return nil, invalidParams("unknown preset " + name)
	}
	edits := presetSettingEdits(spec)
	if _, err := s.writeEdits("", edits...); err != nil {
		return nil, err
	}
	return rpc.Marshal(buildPresetList(s.host.Config(), s.host.Auth()))
}

func presetSettingEdits(spec config.PresetSpec) []config.SettingEdit {
	edits := []config.SettingEdit{{Key: "preset", Value: spec.Name}}
	if spec.Default != "" {
		edits = append(edits, config.SettingEdit{Key: "model", Value: spec.Default})
	}
	if spec.Effort != "" {
		edits = append(edits, config.SettingEdit{Key: "reasoning", Value: spec.Effort})
	}
	return edits
}

func (s *server) requireOptionalThread(threadID string) error {
	if threadID == "" {
		return nil
	}
	if _, ok := s.info(threadID); !ok {
		return unknownThread(threadID)
	}
	return nil
}

func buildPresetList(cfg config.Config, store *auth.Store) rpc.PresetListResult {
	resolved := cfg.ResolvedPresets(authenticatedProviders(store)...)
	active := cmp.Or(cfg.Preset, config.PresetBalanced)
	items := make([]rpc.PresetItem, 0, len(resolved))
	for _, spec := range resolved {
		items = append(items, presetItemOf(spec, strings.EqualFold(spec.Name, active)))
	}
	return rpc.PresetListResult{Active: active, Presets: items}
}

func presetItemOf(spec config.PresetSpec, active bool) rpc.PresetItem {
	roles := make(map[string]rpc.PresetRoleSpec, len(spec.Roles))
	for roleName, role := range spec.Roles {
		roles[roleName] = rpc.PresetRoleSpec{
			Model:     role.Model,
			Effort:    role.Effort,
			Fallbacks: slices.Clone(role.Fallbacks),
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

func authenticatedProviders(store *auth.Store) []string {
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

func (s *server) usageRead(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeUsageReadParams(params)
	if err != nil {
		return nil, err
	}
	if err = s.requireOptionalThread(p.ThreadID); err != nil {
		return nil, err
	}
	cfg := s.host.Config()
	spend := s.aggregateSpend(cfg, p.ThreadID)
	quotas := fetchQuotasRPC(ctx, s.quotaFetcher(), p.Refresh)
	return rpc.Marshal(rpc.UsageReadResult{
		ReservePct:    cfg.UsageReservePct,
		TotalCostUSD:  formatCostUSD(spend.totalMicros),
		ThreadCostUSD: formatCostUSD(spend.threadMicros),
		Models:        spend.rows,
		Quotas:        quotas,
	})
}

func decodeUsageReadParams(params jsontext.Value) (rpc.UsageReadParams, error) {
	var p rpc.UsageReadParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "threadId":
			p.ThreadID, readErr = rpc.ReadString(d)
		case "refresh":
			p.Refresh, readErr = rpc.ReadBool(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	return p, err
}

func fetchQuotasRPC(ctx context.Context, fetcher *auth.QuotaFetcher, refresh bool) []rpc.ProviderQuotaSnapshot {
	if fetcher == nil {
		return []rpc.ProviderQuotaSnapshot{}
	}
	snaps := fetcher.FetchAll(ctx, nil, refresh)
	out := make([]rpc.ProviderQuotaSnapshot, 0, len(snaps))
	for _, snap := range snaps {
		out = append(out, quotaSnapshotRPC(snap))
	}
	return out
}

func quotaSnapshotRPC(snap auth.QuotaSnapshot) rpc.ProviderQuotaSnapshot {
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

type spendSummary struct {
	totalMicros  int64
	threadMicros int64
	rows         []rpc.ModelSpendRow
}

type spendKey struct {
	provider string
	model    string
}

type spendRow struct {
	provider     string
	model        string
	inputTokens  int64
	outputTokens int64
	cachedTokens int64
	costMicros   int64
}

type spendCollector struct {
	cfg      config.Config
	byModel  map[spendKey]*spendRow
	byThread map[string]int64
	total    int64
}

func (s *server) aggregateSpend(cfg config.Config, threadID string) spendSummary {
	col := &spendCollector{
		cfg:      cfg,
		byModel:  map[spendKey]*spendRow{},
		byThread: map[string]int64{},
	}
	for _, info := range s.host.AllThreads() {
		col.scanSessionFile(filepath.Join(cfg.Home, "sessions", info.ID, "journal.jsonl"), info.ID)
	}
	return col.finish(threadID)
}

func (c *spendCollector) scanSessionFile(path, sessionID string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), maxJournalScanBytes)
	currentModel := ""
	for scanner.Scan() {
		c.scanLine(sessionID, &currentModel, scanner.Bytes())
	}
}

func (c *spendCollector) scanLine(sessionID string, currentModel *string, line []byte) {
	rawEv := extractJournalEvent(line)
	if len(rawEv) == 0 {
		return
	}
	ev, err := event.Decode(rawEv)
	if err != nil {
		return
	}
	c.applyEvent(sessionID, currentModel, ev)
}

func extractJournalEvent(line []byte) jsontext.Value {
	dec := jsontext.NewDecoder(bytes.NewReader(line))
	tok, err := dec.ReadToken()
	if err != nil || tok.Kind() != '{' {
		return nil
	}
	for dec.PeekKind() != '}' {
		key, keyErr := dec.ReadToken()
		if keyErr != nil || key.Kind() != '"' {
			return nil
		}
		if key.String() == "ev" {
			val, valErr := dec.ReadValue()
			if valErr != nil {
				return nil
			}
			return val
		}
		if err = dec.SkipValue(); err != nil {
			return nil
		}
	}
	return nil
}

func (c *spendCollector) applyEvent(sessionID string, currentModel *string, ev event.Event) {
	switch e := ev.(type) {
	case event.SessionCreated:
		*currentModel = e.Model
	case event.UserMessage:
		if e.Model != "" {
			*currentModel = e.Model
		}
	case event.AssistantMessage:
		if e.Usage != (event.Usage{}) {
			c.recordUsage(sessionID, *currentModel, e.Usage)
		}
	}
}

func (c *spendCollector) recordUsage(sessionID, modelID string, usage event.Usage) {
	prov, bare := splitSpendModel(modelID)
	key := spendKey{provider: prov, model: bare}
	row := c.byModel[key]
	if row == nil {
		row = &spendRow{provider: prov, model: bare}
		c.byModel[key] = row
	}
	row.inputTokens += int64(usage.Input)
	row.outputTokens += int64(usage.Output)
	row.cachedTokens += int64(usage.CacheRead) + int64(usage.CacheWrite)
	price, ok := config.ModelPrice(c.cfg, modelID)
	if !ok {
		return
	}
	counts := model.TokenCounts{
		Input: usage.Input, Output: usage.Output,
		CacheRead: usage.CacheRead, CacheWrite: usage.CacheWrite,
	}
	micros := price.CostMicros(counts)
	row.costMicros = addMicros(row.costMicros, micros)
	c.total = addMicros(c.total, micros)
	c.byThread[sessionID] = addMicros(c.byThread[sessionID], micros)
}

func (c *spendCollector) finish(threadID string) spendSummary {
	rows := make([]*spendRow, 0, len(c.byModel))
	for _, row := range c.byModel {
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b *spendRow) int {
		return cmp.Or(cmp.Compare(a.provider, b.provider), cmp.Compare(a.model, b.model))
	})
	wire := make([]rpc.ModelSpendRow, 0, len(rows))
	for _, row := range rows {
		wire = append(wire, rpc.ModelSpendRow{
			Provider:     row.provider,
			Model:        row.model,
			InputTokens:  row.inputTokens,
			OutputTokens: row.outputTokens,
			CachedTokens: row.cachedTokens,
			CostUSD:      formatCostUSD(row.costMicros),
		})
	}
	return spendSummary{
		totalMicros:  c.total,
		threadMicros: c.byThread[threadID],
		rows:         wire,
	}
}

func splitSpendModel(id string) (string, string) {
	prov, bare, err := model.ParseModelID(id)
	if err != nil {
		return "unknown", cmp.Or(id, "unknown")
	}
	return prov, bare
}

func addMicros(a, b int64) int64 {
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func formatCostUSD(micros int64) string {
	if micros <= 0 {
		return "0.0000"
	}
	units := micros / 100
	if micros%100 >= 50 && units < math.MaxInt64 {
		units++
	}
	return fmt.Sprintf("%d.%04d", units/10000, units%10000)
}
