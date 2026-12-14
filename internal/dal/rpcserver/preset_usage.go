package rpcserver

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/dal/model"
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
		rpc.MethodRoleSet:    deadline(MetadataDeadline, (*server).roleSet),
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

func (s *server) presetList(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.PresetListParams
	if err := decodeParams(params, rpc.ThreadIDMember(&p.ThreadID)); err != nil {
		return nil, err
	}
	res, err := s.buildPresetList(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(res)
}

func (s *server) presetSet(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodePresetSetParams(params)
	if err != nil {
		return nil, err
	}
	scope, err := resolvePresetScope(p.Scope, p.ThreadID)
	if err != nil {
		return nil, err
	}
	name, spec, err := s.validatePresetSet(p)
	if err != nil {
		return nil, err
	}
	if err = s.applyPresetSet(ctx, scope, p, name, spec); err != nil {
		return nil, err
	}
	res, err := s.buildPresetList(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(res)
}

func decodePresetSetParams(params jsontext.Value) (rpc.PresetSetParams, error) {
	var p rpc.PresetSetParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "threadId":
			p.ThreadID, readErr = rpc.ReadString(d)
		case "name":
			p.Name, readErr = rpc.ReadString(d)
		case "scope":
			p.Scope, readErr = rpc.ReadString(d)
		case "reset":
			p.Reset, readErr = rpc.ReadBool(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	return p, err
}

func resolvePresetScope(rawScope, threadID string) (string, error) {
	scope := strings.TrimSpace(rawScope)
	if scope == "" {
		if threadID != "" {
			return rpc.PresetScopeThread, nil
		}
		return rpc.PresetScopeGlobal, nil
	}
	switch scope {
	case rpc.PresetScopeGlobal:
		return rpc.PresetScopeGlobal, nil
	case rpc.PresetScopeThread:
		if threadID == "" {
			return "", invalidParams("threadId is required for thread scope")
		}
		return rpc.PresetScopeThread, nil
	default:
		return "", invalidParams("unsupported scope " + rawScope)
	}
}

func (s *server) validatePresetSet(p rpc.PresetSetParams) (string, config.PresetSpec, error) {
	name := strings.TrimSpace(p.Name)
	if p.Reset {
		if name != "" {
			return "", config.PresetSpec{}, invalidParams("name must be empty when reset is true")
		}
		return "", config.PresetSpec{}, nil
	}
	if name == "" {
		return "", config.PresetSpec{}, invalidParams("name is required")
	}
	spec, ok := s.host.Config().LookupPreset(name, auth.AuthenticatedProviders(s.host.Auth())...)
	if !ok {
		return "", config.PresetSpec{}, invalidParams("unknown preset " + name)
	}
	return spec.Name, spec, nil
}

func (s *server) applyPresetSet(ctx context.Context, scope string, p rpc.PresetSetParams, name string, spec config.PresetSpec) error {
	if scope == rpc.PresetScopeThread {
		thread, err := s.open(ctx, p.ThreadID)
		if err != nil {
			return err
		}
		if err := thread.SetPreset(ctx, name, p.Reset, ""); err != nil {
			return presetOverrideError(err, p.ThreadID)
		}
		return nil
	}
	if err := s.requireOptionalThread(p.ThreadID); err != nil {
		return err
	}
	if p.Reset {
		return s.writeEdits(config.SettingEdit{Key: "preset", Value: ""})
	}
	err := s.writeEdits(presetSettingEdits(spec)...)
	if data, ok := rpc.ErrorDataOf(err); ok && data.Kind == rpc.ErrorUnavailable {
		return s.presetUnavailable(spec.Default, err)
	}
	return err
}

func (s *server) presetUnavailable(modelID string, cause error) error {
	provider, _, ok := strings.Cut(modelID, "/")
	if !ok || !slices.Contains(providerTargetIDs(), provider) || s.host.Auth() == nil {
		return cause
	}
	if s.providerSignedIn(rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: provider}) {
		return cause
	}
	err := rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: "signin"})
	err.Message = "Sign in with /login " + provider
	return err
}

func (s *server) roleSet(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeRoleSetParams(params)
	if err != nil {
		return nil, err
	}
	req, err := s.validateRoleSet(ctx, p)
	if err != nil {
		return nil, err
	}
	if err = s.applyRoleSet(ctx, req); err != nil {
		return nil, err
	}
	listThreadID := ""
	if req.scope == rpc.PresetScopeThread {
		listThreadID = req.threadID
	}
	list, err := s.buildPresetList(ctx, listThreadID)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(roleSetResultFromList(req.scope, req.threadID, req.role, list))
}

type validatedRoleSet struct {
	scope    string
	threadID string
	role     string
	modelID  string
	effort   string
	reset    bool
}

func decodeRoleSetParams(params jsontext.Value) (rpc.RoleSetParams, error) {
	var p rpc.RoleSetParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "threadId":
			p.ThreadID, readErr = rpc.ReadString(d)
		case "scope":
			p.Scope, readErr = rpc.ReadString(d)
		case "role":
			p.Role, readErr = rpc.ReadString(d)
		case "model":
			p.Model, readErr = rpc.ReadString(d)
		case "effort":
			p.Effort, readErr = rpc.ReadString(d)
		case "reset":
			p.Reset, readErr = rpc.ReadBool(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	return p, err
}

func (s *server) validateRoleSet(ctx context.Context, p rpc.RoleSetParams) (validatedRoleSet, error) {
	scope, err := resolvePresetScope(p.Scope, p.ThreadID)
	if err != nil {
		return validatedRoleSet{}, err
	}
	role := strings.ToLower(strings.TrimSpace(p.Role))
	if !config.ValidPresetRole(role) {
		return validatedRoleSet{}, invalidParams("unsupported role " + p.Role)
	}
	req := validatedRoleSet{
		scope:    scope,
		threadID: p.ThreadID,
		role:     role,
		modelID:  strings.TrimSpace(p.Model),
		effort:   strings.ToLower(strings.TrimSpace(p.Effort)),
		reset:    p.Reset,
	}
	if err := s.validateRolePayload(ctx, req); err != nil {
		return validatedRoleSet{}, err
	}
	return req, nil
}

func (s *server) validateRolePayload(ctx context.Context, req validatedRoleSet) error {
	if req.reset {
		if req.modelID != "" || req.effort != "" {
			return invalidParams("reset must leave model and effort empty")
		}
		return nil
	}
	if req.modelID == "" && req.effort == "" {
		return invalidParams("model or effort is required")
	}
	if req.modelID != "" {
		if _, _, err := model.ParseModelID(req.modelID); err != nil {
			return invalidParams(err.Error())
		}
	}
	return s.validateRoleEffort(ctx, req)
}

func (s *server) validateRoleEffort(ctx context.Context, req validatedRoleSet) error {
	if req.effort == "" {
		return nil
	}
	if _, err := effortMode(req.effort); err != nil {
		return err
	}
	targetModel := s.resolveRoleTargetModel(ctx, req)
	return s.refuseUnsupportedEffort(ctx, targetModel, req.effort)
}

func (s *server) resolveRoleTargetModel(ctx context.Context, req validatedRoleSet) string {
	if req.modelID != "" {
		return req.modelID
	}
	listThreadID := ""
	if req.scope == rpc.PresetScopeThread {
		listThreadID = req.threadID
	}
	list, err := s.buildPresetList(ctx, listThreadID)
	if err != nil {
		return s.host.Config().Model
	}
	return cmp.Or(list.Roles[req.role].Model, s.host.Config().Model)
}

func (s *server) applyRoleSet(ctx context.Context, req validatedRoleSet) error {
	if req.scope == rpc.PresetScopeThread {
		thread, err := s.open(ctx, req.threadID)
		if err != nil {
			return err
		}
		override := agent.RoleOverride{
			Role:   req.role,
			Model:  req.modelID,
			Effort: req.effort,
			Reset:  req.reset,
		}
		if err := thread.SetRole(ctx, override); err != nil {
			return presetOverrideError(err, req.threadID)
		}
		return nil
	}
	if err := s.requireOptionalThread(req.threadID); err != nil {
		return err
	}
	return s.applyGlobalRoleSet(req)
}

func (s *server) applyGlobalRoleSet(req validatedRoleSet) error {
	if req.role == rpc.PresetRoleDefault {
		edits := s.globalDefaultRoleEdits(req)
		if len(edits) == 0 {
			return nil
		}
		return s.writeEdits(edits...)
	}
	edits := globalNamedRoleEdits(req)
	if len(edits) == 0 {
		return nil
	}
	return s.writeEdits(edits...)
}

func globalNamedRoleEdits(req validatedRoleSet) []config.SettingEdit {
	if req.reset {
		return []config.SettingEdit{
			{Key: "roles." + req.role, Value: ""},
			{Key: "roles." + req.role + "_effort", Value: ""},
		}
	}
	var edits []config.SettingEdit
	if req.modelID != "" {
		edits = append(edits, config.SettingEdit{Key: "roles." + req.role, Value: req.modelID})
	}
	if req.effort != "" {
		edits = append(edits, config.SettingEdit{Key: "roles." + req.role + "_effort", Value: req.effort})
	}
	return edits
}

func (s *server) globalDefaultRoleEdits(req validatedRoleSet) []config.SettingEdit {
	if req.reset {
		edits := []config.SettingEdit{{Key: "reasoning", Value: string(config.ReasoningDefault)}}
		cfg := s.host.Config()
		active := cmp.Or(cfg.Preset, config.PresetBalanced)
		if spec, ok := cfg.LookupPreset(active, auth.AuthenticatedProviders(s.host.Auth())...); ok && spec.Default != "" {
			edits = append(edits, config.SettingEdit{Key: "model", Value: spec.Default})
		}
		return edits
	}
	var edits []config.SettingEdit
	if req.modelID != "" {
		edits = append(edits, config.SettingEdit{Key: "model", Value: req.modelID})
	}
	if req.effort != "" {
		edits = append(edits, config.SettingEdit{Key: "reasoning", Value: req.effort})
	}
	return edits
}

func presetOverrideError(err error, threadID string) error {
	if errors.Is(err, agent.ErrClosed) || errors.Is(err, agent.ErrArchived) || errors.Is(err, agent.ErrDamaged) {
		return hostError(err, threadID, "")
	}
	return invalidParams(err.Error())
}

func roleSetResultFromList(scope, threadID, role string, list rpc.PresetListResult) rpc.RoleSetResult {
	state := list.Roles[role]
	return rpc.RoleSetResult{
		Scope:     scope,
		ThreadID:  threadID,
		Role:      role,
		Model:     state.Model,
		Effort:    cleanWireEffort(state.Effort),
		Inherited: state.Inherited,
		Active:    list.Active,
		Roles:     list.Roles,
	}
}

func cleanWireEffort(effort string) string {
	if effort == "" || effort == string(config.ReasoningDefault) {
		return ""
	}
	return effort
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

func (s *server) buildPresetList(ctx context.Context, threadID string) (rpc.PresetListResult, error) {
	cfg := s.host.Config()
	providers := auth.AuthenticatedProviders(s.host.Auth())
	resolved := cfg.ResolvedPresets(providers...)
	globalActive := cmp.Or(cfg.Preset, config.PresetBalanced)
	if threadID == "" {
		return buildGlobalPresetList(cfg, resolved, providers, globalActive), nil
	}
	thread, err := s.open(ctx, threadID)
	if err != nil {
		return rpc.PresetListResult{}, err
	}
	records, _, err := thread.Records()
	if err != nil {
		return rpc.PresetListResult{}, hostError(err, threadID, "")
	}
	overrides := event.ResolveThreadOverrides(records)
	return buildThreadPresetList(cfg, resolved, providers, globalActive, overrides), nil
}

func buildGlobalPresetList(cfg config.Config, resolved []config.PresetSpec, providers []string, globalActive string) rpc.PresetListResult {
	items := presetItemsFor(resolved, globalActive)
	roles := globalRoleStates(cfg, providers, globalActive)
	return rpc.PresetListResult{
		Active:       globalActive,
		Presets:      items,
		Scope:        rpc.PresetScopeGlobal,
		GlobalActive: globalActive,
		Advisor:      roles[rpc.PresetRoleAdvisor].Model,
		Roles:        roles,
	}
}

func buildThreadPresetList(cfg config.Config, resolved []config.PresetSpec, providers []string, globalActive string, overrides event.ThreadOverrides) rpc.PresetListResult {
	active := cmp.Or(overrides.Preset, globalActive)
	items := presetItemsFor(resolved, active)
	roles := threadRoleStates(cfg, providers, globalActive, overrides)
	return rpc.PresetListResult{
		Active:          active,
		Presets:         items,
		Scope:           rpc.PresetScopeThread,
		GlobalActive:    globalActive,
		ThreadPreset:    overrides.Preset,
		PresetInherited: overrides.Preset == "",
		Advisor:         roles[rpc.PresetRoleAdvisor].Model,
		Roles:           roles,
	}
}

func presetItemsFor(resolved []config.PresetSpec, active string) []rpc.PresetItem {
	items := make([]rpc.PresetItem, 0, len(resolved))
	for _, spec := range resolved {
		items = append(items, presetItemOf(spec, strings.EqualFold(spec.Name, active)))
	}
	return items
}

func globalRoleStates(cfg config.Config, providers []string, globalActive string) map[string]rpc.RoleOverrideState {
	presetSpec, hasPreset := cfg.LookupPreset(globalActive, providers...)
	roles := make(map[string]rpc.RoleOverrideState, 4)
	for _, role := range config.PresetRoles() {
		roles[role] = globalRoleState(cfg, presetSpec, hasPreset, role)
	}
	return roles
}

func globalRoleState(cfg config.Config, spec config.PresetSpec, hasPreset bool, role string) rpc.RoleOverrideState {
	var presetRole config.PresetRoleSpec
	if hasPreset {
		presetRole, _ = spec.ResolveRole(role)
	}
	if role == rpc.PresetRoleDefault {
		modelID := cmp.Or(cfg.Model, presetRole.Model)
		effort := cmp.Or(effortName(cfg.Reasoning), cleanWireEffort(presetRole.Effort))
		inherited := (cfg.Model == "" || cfg.Model == presetRole.Model) && (effortName(cfg.Reasoning) == "" || effortName(cfg.Reasoning) == presetRole.Effort)
		return rpc.RoleOverrideState{Role: role, Model: modelID, Effort: effort, Inherited: inherited, Scope: rpc.PresetScopeGlobal}
	}
	explicitModel := explicitGlobalRoleModel(cfg.Roles, role)
	explicitEffort := cleanWireEffort(cfg.Roles.ExplicitEffort(role))
	modelID := cmp.Or(explicitModel, presetRole.Model)
	effort := cmp.Or(explicitEffort, cleanWireEffort(presetRole.Effort))
	inherited := explicitModel == "" && explicitEffort == ""
	return rpc.RoleOverrideState{Role: role, Model: modelID, Effort: effort, Inherited: inherited, Scope: rpc.PresetScopeGlobal}
}

func threadRoleStates(cfg config.Config, providers []string, globalActive string, overrides event.ThreadOverrides) map[string]rpc.RoleOverrideState {
	baseRoles := globalRoleStates(cfg, providers, globalActive)
	threadSpec, hasThreadPreset := cfg.LookupPreset(overrides.Preset, providers...)
	roles := make(map[string]rpc.RoleOverrideState, 4)
	for _, role := range config.PresetRoles() {
		base := baseRoles[role]
		if hasThreadPreset {
			if rs, ok := threadSpec.ResolveRole(role); ok {
				base.Model = cmp.Or(rs.Model, base.Model)
				base.Effort = cmp.Or(cleanWireEffort(rs.Effort), base.Effort)
			}
		}
		if ov, ok := overrides.Roles[role]; ok {
			roles[role] = rpc.RoleOverrideState{
				Role:      role,
				Model:     cmp.Or(ov.Model, base.Model),
				Effort:    cmp.Or(cleanWireEffort(ov.Effort), base.Effort),
				Inherited: false,
				Scope:     rpc.PresetScopeThread,
			}
			continue
		}
		roles[role] = rpc.RoleOverrideState{
			Role:      role,
			Model:     base.Model,
			Effort:    base.Effort,
			Inherited: true,
			Scope:     rpc.PresetScopeGlobal,
		}
	}
	return roles
}

func explicitGlobalRoleModel(roles config.RolesConfig, role string) string {
	switch role {
	case rpc.PresetRoleSlow:
		return roles.Slow
	case rpc.PresetRoleSmol:
		return roles.Smol
	case rpc.PresetRoleAdvisor:
		return roles.Advisor
	default:
		return ""
	}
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
	advisor := spec.Advisor
	if advisor == "" {
		if rs, ok := spec.ResolveRole(rpc.PresetRoleAdvisor); ok {
			advisor = rs.Model
		}
	}
	return rpc.PresetItem{
		Name:    spec.Name,
		Default: spec.Default,
		Slow:    spec.Slow,
		Smol:    spec.Smol,
		Advisor: advisor,
		Active:  active,
		Builtin: spec.Builtin,
		Roles:   roles,
	}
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
		Kind:      quotaKindRPC(snap),
		Status:    snap.Status,
		Plan:      snap.Plan,
		UsedPct:   snap.UsedPct,
		Remaining: snap.Remaining,
		ResetsAt:  snap.ResetsAt,
		CachedAt:  cachedAt,
		Windows:   quotaWindowsRPC(snap.Windows),
		Balance:   quotaBalanceRPC(snap.Balance),
	}
}

func quotaKindRPC(snap auth.QuotaSnapshot) string {
	switch snap.Kind {
	case auth.QuotaKindWindows:
		return rpc.QuotaKindWindows
	case auth.QuotaKindBalance:
		return rpc.QuotaKindBalance
	case auth.QuotaKindLocalOnly:
		return rpc.QuotaKindLocalOnly
	case auth.QuotaKindUnavailable:
		return rpc.QuotaKindUnavailable
	}
	if len(snap.Windows) > 0 || snap.HasUsedPct {
		return rpc.QuotaKindWindows
	}
	if snap.Balance != nil {
		return rpc.QuotaKindBalance
	}
	if snap.Status == auth.QuotaStatusLocalOnly {
		return rpc.QuotaKindLocalOnly
	}
	return rpc.QuotaKindUnavailable
}

func quotaWindowsRPC(windows []auth.QuotaWindow) []rpc.QuotaWindow {
	if len(windows) == 0 {
		return nil
	}
	out := make([]rpc.QuotaWindow, 0, len(windows))
	for _, w := range windows {
		out = append(out, rpc.QuotaWindow{
			ID:         w.ID,
			Label:      w.Label,
			UsedPct:    w.UsedPct,
			HasUsedPct: w.HasUsedPct,
			Used:       w.Used,
			Limit:      w.Limit,
			Remaining:  w.Remaining,
			Unit:       w.Unit,
			ResetsAt:   w.ResetsAt,
			Exhausted:  w.Exhausted,
		})
	}
	return out
}

func quotaBalanceRPC(bal *auth.QuotaBalance) *rpc.QuotaBalance {
	if bal == nil {
		return nil
	}
	return &rpc.QuotaBalance{
		Amount:    bal.Amount,
		Used:      bal.Used,
		Limit:     bal.Limit,
		HasLimit:  bal.HasLimit,
		Currency:  bal.Currency,
		Unit:      bal.Unit,
		Formatted: bal.Formatted,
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
