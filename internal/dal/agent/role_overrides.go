package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type threadOverrideState struct {
	overrides    event.ThreadOverrides
	resetDefault bool
	baseModel    string
	path         []event.Seqd
}

func (t *Thread) SetPreset(ctx context.Context, name string, reset bool, op string) error {
	trimmed := strings.TrimSpace(name)
	operation := cmp.Or(strings.TrimSpace(op), operationOf(ctx))
	if reset {
		if trimmed != "" {
			return errors.New("thread.preset_set reset must leave preset empty")
		}
		return t.appendOverrideEvent(ctx, event.ThreadPresetSet{Reset: true, Operation: operation})
	}
	if trimmed == "" {
		return errors.New("preset must not be empty")
	}
	spec, ok := t.host.Config().LookupPreset(trimmed, t.host.authenticatedProviders()...)
	if !ok {
		return fmt.Errorf("agent: unknown preset %q", trimmed)
	}
	return t.appendOverrideEvent(ctx, event.ThreadPresetSet{Preset: spec.Name, Operation: operation})
}

type RoleOverride struct {
	Role      string
	Model     string
	Effort    string
	Reset     bool
	Operation string
}

func (t *Thread) SetRole(ctx context.Context, req RoleOverride) error {
	canonical := strings.ToLower(strings.TrimSpace(req.Role))
	if !config.ValidPresetRole(canonical) {
		return fmt.Errorf("agent: unknown role %q", req.Role)
	}
	modelID := strings.TrimSpace(req.Model)
	effort := strings.ToLower(strings.TrimSpace(req.Effort))
	operation := cmp.Or(strings.TrimSpace(req.Operation), operationOf(ctx))
	if !req.Reset && modelID != "" {
		if _, _, err := model.ParseModelID(modelID); err != nil {
			return err
		}
	}
	item := event.ThreadRoleSet{
		Role:      canonical,
		Model:     modelID,
		Effort:    effort,
		Reset:     req.Reset,
		Operation: operation,
	}
	return t.appendOverrideEvent(ctx, item)
}

func (t *Thread) appendOverrideEvent(ctx context.Context, item event.Event) error {
	if err := item.Validate(); err != nil {
		return err
	}
	return askErr(ctx, t, func(a *actor) error {
		if a.closing {
			return ErrClosed
		}
		if a.state.Archived {
			return archivedError(a.t.id)
		}
		_, err := a.append(ctx, item)
		return err
	})
}

type ResolvedRole struct {
	Model  string
	Effort string
}

func (h *Host) ResolveRoleForThread(ctx context.Context, threadID, role, fallbackModel string) (string, error) {
	resolved, err := h.ResolveRoleSpecForThread(ctx, threadID, role, fallbackModel)
	return resolved.Model, err
}

func (h *Host) ResolveRoleSpecForThread(ctx context.Context, threadID, role, fallbackModel string) (ResolvedRole, error) {
	if err := ctx.Err(); err != nil {
		return ResolvedRole{}, context.Cause(ctx)
	}
	trimmed := strings.TrimSpace(role)
	if strings.Contains(trimmed, "/") {
		return ResolvedRole{Model: trimmed}, nil
	}
	canonical := cmp.Or(trimmed, "default")
	var threadState threadOverrideState
	if threadID != "" {
		loaded, err := h.threadOverrideSnapshot(ctx, threadID)
		if err != nil {
			return ResolvedRole{}, err
		}
		threadState = loaded
	}
	cfg := h.Config()
	authProviders := h.authenticatedProviders()
	if resolved, ok := resolveThreadAndGlobalRole(cfg, authProviders, threadState, canonical); ok {
		return resolved, nil
	}
	resolved, err := h.resolveFallbackRole(ctx, cfg, threadState, canonical, fallbackModel)
	if err != nil {
		return ResolvedRole{}, err
	}
	return ResolvedRole{Model: resolved, Effort: cmp.Or(threadRoleEffort(threadState.overrides, canonical), cleanRoleEffort(cfg.Roles.ConfiguredEffort(canonical)))}, nil
}

func threadRoleEffort(overrides event.ThreadOverrides, role string) string {
	if ov, ok := overrides.Roles[role]; ok {
		return ov.Effort
	}
	return ""
}

func (t *Thread) effectivePreset(ctx context.Context) string {
	v, err := t.view(ctx)
	if err != nil {
		return ""
	}
	overrides, _ := resolvePathOverrides(v.records)
	return overrides.Preset
}

func resolveThreadAndGlobalRole(cfg config.Config, authProviders []string, state threadOverrideState, role string) (ResolvedRole, bool) {
	effortOverride := threadRoleEffort(state.overrides, role)
	if role == "default" {
		lookup := presetLookup{cfg: cfg, authProviders: authProviders}
		if resolved, ok := resolveThreadDefaultModel(lookup, state.path); ok {
			return ResolvedRole{Model: resolved, Effort: threadDefaultEffort(lookup, state.overrides, effortOverride)}, true
		}
		return resolveGlobalRoleOverride(cfg, authProviders, role, effortOverride)
	}
	if resolved, ok := resolveThreadRoleOverride(cfg, authProviders, state.overrides, role); ok {
		return resolved, true
	}
	return resolveGlobalRoleOverride(cfg, authProviders, role, effortOverride)
}

func threadDefaultEffort(lookup presetLookup, overrides event.ThreadOverrides, effortOverride string) string {
	if effortOverride != "" || overrides.Preset == "" {
		return effortOverride
	}
	if rs, found := lookup.defaultRole(overrides.Preset); found {
		return rs.Effort
	}
	return ""
}

type presetLookup struct {
	cfg           config.Config
	authProviders []string
}

func (l presetLookup) defaultRole(preset string) (config.PresetRoleSpec, bool) {
	if preset == "" {
		return config.PresetRoleSpec{}, false
	}
	spec, ok := l.cfg.LookupPreset(preset, l.authProviders...)
	if !ok {
		return config.PresetRoleSpec{}, false
	}
	return spec.ResolveRole("default")
}

func (l presetLookup) defaultModel(preset string) string {
	rs, ok := l.defaultRole(preset)
	if !ok {
		return ""
	}
	return rs.Model
}

func resolveThreadDefaultModel(lookup presetLookup, path []event.Seqd) (string, bool) {
	var activePreset, resolved string
	for _, item := range path {
		activePreset, resolved = stepThreadDefaultModel(lookup, activePreset, resolved, item.Event)
	}
	return resolved, resolved != ""
}

func stepThreadDefaultModel(lookup presetLookup, activePreset, current string, ev event.Event) (string, string) {
	switch value := ev.(type) {
	case event.UserMessage:
		return activePreset, cmp.Or(value.Model, current)
	case event.ThreadPresetSet:
		if value.Reset {
			return "", ""
		}
		return value.Preset, cmp.Or(lookup.defaultModel(value.Preset), current)
	case event.ThreadRoleSet:
		if value.Role != "default" {
			return activePreset, current
		}
		if value.Reset {
			return activePreset, lookup.defaultModel(activePreset)
		}
		return activePreset, cmp.Or(value.Model, current)
	default:
		return activePreset, current
	}
}

func resolveThreadRoleOverride(cfg config.Config, authProviders []string, overrides event.ThreadOverrides, role string) (ResolvedRole, bool) {
	if ov, ok := overrides.Roles[role]; ok && ov.Model != "" {
		return ResolvedRole{Model: ov.Model, Effort: ov.Effort}, true
	}
	if overrides.Preset == "" {
		return ResolvedRole{}, false
	}
	spec, ok := cfg.LookupPreset(overrides.Preset, authProviders...)
	if !ok {
		return ResolvedRole{}, false
	}
	rs, ok := spec.ResolveRole(role)
	if !ok || rs.Model == "" {
		return ResolvedRole{}, false
	}
	return ResolvedRole{Model: rs.Model, Effort: cmp.Or(threadRoleEffort(overrides, role), rs.Effort)}, true
}

func resolveGlobalRoleOverride(cfg config.Config, authProviders []string, role, effortOverride string) (ResolvedRole, bool) {
	globalEffort := cleanRoleEffort(cfg.Roles.ExplicitEffort(role))
	effectiveEffort := cmp.Or(effortOverride, globalEffort)
	if explicit := explicitGlobalRole(cfg.Roles, role); explicit != "" && strings.Contains(explicit, "/") {
		return ResolvedRole{Model: explicit, Effort: effectiveEffort}, true
	}
	if rs, ok := cfg.ResolvePresetRole(role, authProviders...); ok && rs.Model != "" {
		return ResolvedRole{Model: rs.Model, Effort: cmp.Or(effectiveEffort, rs.Effort)}, true
	}
	if configured := cfg.Roles.Configured(role); configured != "" && strings.Contains(configured, "/") {
		return ResolvedRole{Model: configured, Effort: cmp.Or(effortOverride, cleanRoleEffort(cfg.Roles.ConfiguredEffort(role)))}, true
	}
	return ResolvedRole{}, false
}

func cleanRoleEffort(effort string) string {
	if effort == "" || effort == string(config.ReasoningDefault) {
		return ""
	}
	return effort
}

func explicitGlobalRole(roles config.RolesConfig, role string) string {
	switch role {
	case "smol":
		return roles.Smol
	case "slow":
		return roles.Slow
	case "advisor":
		return roles.Advisor
	default:
		return ""
	}
}

func (h *Host) resolveFallbackRole(ctx context.Context, cfg config.Config, state threadOverrideState, role, fallbackModel string) (string, error) {
	if role == "default" {
		return resolveDefaultFallback(cfg, state, fallbackModel)
	}
	if configured := cfg.Roles.Configured(role); configured != "" {
		role = configured
	}
	baseModel := cmp.Or(fallbackModel, state.baseModel, cfg.Model)
	provider, _, err := model.ParseModelID(baseModel)
	if err != nil {
		return "", err
	}
	registry, err := h.cfg.Providers(nil)
	if err != nil {
		return "", err
	}
	models := h.providerModels(ctx, registry, provider)
	offered := make([]string, 0, len(models))
	for _, item := range models {
		offered = append(offered, provider+"/"+item.ID)
	}
	resolved, message := model.ResolveRole(role, baseModel, offered)
	if message != "" {
		h.logOnce(message, message)
	}
	return resolved, nil
}

func resolveDefaultFallback(cfg config.Config, state threadOverrideState, fallbackModel string) (string, error) {
	candidate := cmp.Or(fallbackModel, state.baseModel, cfg.Model)
	if state.resetDefault && cfg.Model != "" {
		candidate = cfg.Model
	}
	if _, _, err := model.ParseModelID(candidate); err != nil {
		return "", err
	}
	return candidate, nil
}

func (h *Host) threadOverrideSnapshot(ctx context.Context, threadID string) (threadOverrideState, error) {
	if thread, ok := h.loadedThread(threadID); ok {
		v, err := thread.view(ctx)
		if err != nil {
			return threadOverrideState{}, err
		}
		return buildThreadOverrideState(thread.created, v.records), nil
	}
	loaded, err := h.load(threadID)
	if err != nil {
		return threadOverrideState{}, err
	}
	return buildThreadOverrideState(loaded.created, loaded.records), nil
}

func buildThreadOverrideState(created event.SessionCreated, records []event.Seqd) threadOverrideState {
	path := event.ActivePath(records)
	overrides, resetDefault := resolveOverridesFromPath(path)
	return threadOverrideState{
		overrides:    overrides,
		resetDefault: resetDefault,
		baseModel:    baseModelFromPath(created, path),
		path:         path,
	}
}

func resolvePathOverrides(records []event.Seqd) (event.ThreadOverrides, bool) {
	return resolveOverridesFromPath(event.ActivePath(records))
}

func resolveOverridesFromPath(path []event.Seqd) (event.ThreadOverrides, bool) {
	var overrides event.ThreadOverrides
	resetDefault := false
	for _, item := range path {
		applyPathOverride(&overrides, &resetDefault, item.Event)
	}
	return overrides, resetDefault
}

func applyPathOverride(overrides *event.ThreadOverrides, resetDefault *bool, ev event.Event) {
	switch value := ev.(type) {
	case event.UserMessage:
		if value.Model != "" {
			*resetDefault = false
		}
	case event.ThreadPresetSet:
		overrides.Preset = value.Preset
		if value.Reset {
			overrides.Preset = ""
		}
		*resetDefault = value.Reset
	case event.ThreadRoleSet:
		updateRoleOverrideMap(overrides, value)
		if value.Role == "default" {
			*resetDefault = value.Reset
		}
	}
}

func baseModelFromPath(created event.SessionCreated, path []event.Seqd) string {
	modelID := created.Model
	for _, item := range path {
		if message, ok := item.Event.(event.UserMessage); ok {
			modelID = cmp.Or(message.Model, modelID)
		}
	}
	return modelID
}

func (h *Host) authenticatedProviders() []string {
	store := h.cfg.Auth
	if store == nil {
		return nil
	}
	seen := make(map[string]bool)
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

func (h *Host) effectiveSettings(created event.SessionCreated, records []event.Seqd, cfg config.Config) Settings {
	path := event.ActivePath(records)
	overrides, resetDefault := resolveOverridesFromPath(path)
	return effectiveSettingsForPath(created, path, settingsOverlay{
		cfg:           cfg,
		authProviders: h.authenticatedProviders(),
		overrides:     overrides,
		resetDefault:  resetDefault,
	})
}

type settingsOverlay struct {
	cfg           config.Config
	authProviders []string
	overrides     event.ThreadOverrides
	resetDefault  bool
}

type pathSettingsFold struct {
	created      event.SessionCreated
	overlay      settingsOverlay
	lookup       presetLookup
	cur          Settings
	pinned       Settings
	overrides    event.ThreadOverrides
	resetDefault bool
	matched      bool
}

func effectiveSettingsWith(created event.SessionCreated, records []event.Seqd, overlay settingsOverlay) Settings {
	return effectiveSettingsForPath(created, event.ActivePath(records), overlay)
}

func effectiveSettingsForPath(created event.SessionCreated, path []event.Seqd, overlay settingsOverlay) Settings {
	fold := pathSettingsFold{
		created: created,
		overlay: overlay,
		lookup:  presetLookup{cfg: overlay.cfg, authProviders: overlay.authProviders},
		cur: Settings{
			Model:     created.Model,
			Approval:  config.Approval(created.Approval),
			Sandbox:   config.SandboxMode(created.Sandbox),
			Effort:    config.Reasoning(created.Effort),
			EditStyle: created.Profile,
		},
	}
	fold.captureIfMatched()
	for _, item := range path {
		fold.apply(item.Event)
	}
	if fold.matched {
		return fold.pinned
	}
	return fold.cur
}

func (f *pathSettingsFold) apply(ev event.Event) {
	switch value := ev.(type) {
	case event.UserMessage:
		f.applyUserMessage(value)
	case event.ThreadPresetSet:
		f.applyPresetSet(value)
	case event.ThreadRoleSet:
		f.applyRoleSet(value)
	}
	f.captureIfMatched()
}

func (f *pathSettingsFold) applyUserMessage(msg event.UserMessage) {
	applyUserMessageSettings(&f.cur, msg)
	if f.matched {
		applyUserMessageSettings(&f.pinned, msg)
	}
	if msg.Model != "" {
		f.resetDefault = false
	}
}

func applyUserMessageSettings(out *Settings, msg event.UserMessage) {
	out.Model = cmp.Or(msg.Model, out.Model)
	out.Approval = cmp.Or(config.Approval(msg.Approval), out.Approval)
	out.Sandbox = cmp.Or(config.SandboxMode(msg.Sandbox), out.Sandbox)
}

func (f *pathSettingsFold) applyPresetSet(value event.ThreadPresetSet) {
	if value.Reset {
		f.overrides.Preset = ""
		f.resetDefault = true
		f.applyGlobalDefault()
		return
	}
	f.overrides.Preset = value.Preset
	f.resetDefault = false
	if rs, ok := f.lookup.defaultRole(value.Preset); ok {
		f.cur.Model = cmp.Or(rs.Model, f.cur.Model)
		f.cur.Effort = cmp.Or(config.Reasoning(rs.Effort), f.cur.Effort)
	}
}

func (f *pathSettingsFold) applyRoleSet(value event.ThreadRoleSet) {
	updateRoleOverrideMap(&f.overrides, value)
	if value.Role != "default" {
		return
	}
	f.resetDefault = value.Reset
	if value.Reset {
		f.restoreDefaultRole()
		return
	}
	f.cur.Model = cmp.Or(value.Model, f.cur.Model)
	f.cur.Effort = cmp.Or(config.Reasoning(value.Effort), f.cur.Effort)
}

func (f *pathSettingsFold) restoreDefaultRole() {
	if rs, ok := f.lookup.defaultRole(f.overrides.Preset); ok {
		f.cur.Model = cmp.Or(rs.Model, f.overlay.cfg.Model, f.created.Model, f.cur.Model)
		f.cur.Effort = cmp.Or(config.Reasoning(rs.Effort), f.overlay.cfg.Reasoning, config.Reasoning(f.created.Effort))
		return
	}
	f.applyGlobalDefault()
}

func (f *pathSettingsFold) applyGlobalDefault() {
	if rs, ok := f.overlay.cfg.ResolvePresetRole("default", f.overlay.authProviders...); ok {
		f.cur.Model = cmp.Or(rs.Model, f.overlay.cfg.Model, f.created.Model, f.cur.Model)
		f.cur.Effort = cmp.Or(config.Reasoning(rs.Effort), f.overlay.cfg.Reasoning, config.Reasoning(f.created.Effort))
		return
	}
	f.cur.Model = cmp.Or(f.overlay.cfg.Model, f.created.Model, f.cur.Model)
	f.cur.Effort = cmp.Or(f.overlay.cfg.Reasoning, config.Reasoning(f.created.Effort))
}

func (f *pathSettingsFold) captureIfMatched() {
	if f.resetDefault == f.overlay.resetDefault && overridesEqual(f.overrides, f.overlay.overrides) {
		f.pinned = f.cur
		f.matched = true
	}
}

func overridesEqual(a, b event.ThreadOverrides) bool {
	return a.Preset == b.Preset && maps.Equal(a.Roles, b.Roles)
}

func updateRoleOverrideMap(overrides *event.ThreadOverrides, value event.ThreadRoleSet) {
	if value.Reset {
		delete(overrides.Roles, value.Role)
		if len(overrides.Roles) == 0 {
			overrides.Roles = nil
		}
		return
	}
	if overrides.Roles == nil {
		overrides.Roles = make(map[string]event.ThreadRoleOverride)
	}
	overrides.Roles[value.Role] = event.ThreadRoleOverride{Model: value.Model, Effort: value.Effort}
}

func (t *Thread) emitFallbackNotice(role, msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}
	masked := t.host.maskedText(trimmed)
	t.host.log.Info("agent: model fallback", "thread", t.id, "role", role, "notice", masked)
	t.publish(Update{Kind: UpdateWarning, Thread: t.id, Warning: masked})
}
