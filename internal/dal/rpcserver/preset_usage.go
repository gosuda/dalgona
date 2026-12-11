package rpcserver

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const maxJournalScanBytes = 16 << 20

func presetUsageMethods() map[string]method {
	return map[string]method{
		rpc.MethodPresetList: deadline(MetadataDeadline, (*server).presetList),
		rpc.MethodPresetSet:  deadline(MetadataDeadline, (*server).presetSet),
		rpc.MethodUsageRead:  deadline(PageDeadline, (*server).usageRead),
	}
}

func (s *server) quotaFetcher() *auth.QuotaFetcher {
	s.quotasOnce.Do(func() {
		if s.opts.Quotas != nil {
			s.quotas = s.opts.Quotas
			return
		}
		if q := s.host.Quotas(); q != nil {
			s.quotas = q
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
	spend, err := s.aggregateSpend(cfg, p.ThreadID)
	if err != nil {
		s.log.Warn("rpc: read usage", "error", err)
		return nil, internalError(err)
	}
	quotas := fetchQuotasRPC(ctx, s.quotaFetcher(), p.Refresh)
	return rpc.Marshal(rpc.UsageReadResult{
		ReservePct:    cfg.UsageReservePct,
		TotalCostUSD:  agent.FormatCostUSD(spend.totalMicros),
		ThreadCostUSD: agent.FormatCostUSD(spend.threadMicros),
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

func (s *server) aggregateSpend(cfg config.Config, threadID string) (spendSummary, error) {
	threads := s.host.AllThreads()
	cache := s.host.SpendCache()
	sessions := make(map[string]*agent.CachedSessionSpend, len(threads))
	for _, info := range threads {
		path := filepath.Join(cfg.Home, "sessions", info.ID, "journal.jsonl")
		entry, err := cache.GetOrLoad(info.ID, info.Head, func() ([]event.Seqd, error) {
			return scanSessionEvents(path, info.ID)
		})
		if err != nil {
			return spendSummary{}, err
		}
		sessions[info.ID] = entry
	}
	ledger := agent.ReduceSpend(sessions, cfg, threadID)
	wire := make([]rpc.ModelSpendRow, 0, len(ledger.Models))
	for _, row := range ledger.Models {
		wire = append(wire, rpc.ModelSpendRow{
			Provider:     row.Provider,
			Model:        row.Model,
			InputTokens:  row.InputTokens,
			OutputTokens: row.OutputTokens,
			CachedTokens: row.CachedTokens,
			CostUSD:      agent.FormatCostUSD(row.CostMicros),
		})
	}
	return spendSummary{
		totalMicros:  ledger.TotalMicros,
		threadMicros: ledger.ThreadMicros,
		rows:         wire,
	}, nil
}

func scanSessionEvents(path, sessionID string) ([]event.Seqd, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("usage: open %s: %w", sessionID, err)
	}
	defer func() { _ = file.Close() }()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64<<10), maxJournalScanBytes)
	var records []event.Seqd
	var fallbackSeq uint64
	for scanner.Scan() {
		fallbackSeq++
		if rec, ok := scanSessionLine(scanner.Bytes(), fallbackSeq); ok {
			records = append(records, rec)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("usage: scan %s: %w", sessionID, err)
	}
	return records, nil
}

func scanSessionLine(line []byte, fallbackSeq uint64) (event.Seqd, bool) {
	seq, rawEv := extractJournalRecord(line)
	if len(rawEv) == 0 {
		return event.Seqd{}, false
	}
	ev, err := event.Decode(rawEv)
	if err != nil {
		return event.Seqd{}, false
	}
	if seq == 0 {
		seq = fallbackSeq
	}
	return event.Seqd{Seq: seq, Event: ev}, true
}

type journalLineEnvelope struct {
	Seq uint64         `json:"seq"`
	Ev  jsontext.Value `json:"ev"`
}

func extractJournalRecord(line []byte) (uint64, jsontext.Value) {
	var env journalLineEnvelope
	if err := json.Unmarshal(line, &env); err != nil {
		return 0, nil
	}
	return env.Seq, env.Ev
}
