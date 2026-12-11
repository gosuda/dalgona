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

func (h *Host) ResolveRoleForThread(ctx context.Context, threadID, role, fallbackModel string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", context.Cause(ctx)
	}
	trimmed := strings.TrimSpace(role)
	if strings.Contains(trimmed, "/") {
		return trimmed, nil
	}
	canonical := cmp.Or(trimmed, "default")
	var threadState threadOverrideState
	if threadID != "" {
		loaded, err := h.threadOverrideSnapshot(ctx, threadID)
		if err != nil {
			return "", err
		}
		threadState = loaded
	}
	cfg := h.Config()
	authProviders := h.authenticatedProviders()
	if resolved, ok := resolveThreadAndGlobalRole(cfg, authProviders, threadState, canonical); ok {
		return resolved, nil
	}
	return h.resolveFallbackRole(ctx, cfg, threadState, canonical, fallbackModel)
}

func resolveThreadAndGlobalRole(cfg config.Config, authProviders []string, state threadOverrideState, role string) (string, bool) {
	if resolved, ok := resolveThreadRoleOverride(cfg, authProviders, state.overrides, role); ok {
		return resolved, true
	}
	return resolveGlobalRoleOverride(cfg, authProviders, role)
}

func resolveThreadRoleOverride(cfg config.Config, authProviders []string, overrides event.ThreadOverrides, role string) (string, bool) {
	if ov, ok := overrides.Roles[role]; ok && ov.Model != "" {
		return ov.Model, true
	}
	if overrides.Preset == "" {
		return "", false
	}
	spec, ok := cfg.LookupPreset(overrides.Preset, authProviders...)
	if !ok {
		return "", false
	}
	rs, ok := spec.ResolveRole(role)
	return rs.Model, ok && rs.Model != ""
}

func resolveGlobalRoleOverride(cfg config.Config, authProviders []string, role string) (string, bool) {
	if explicit := explicitGlobalRole(cfg.Roles, role); explicit != "" && strings.Contains(explicit, "/") {
		return explicit, true
	}
	if rs, ok := cfg.ResolvePresetRole(role, authProviders...); ok && rs.Model != "" {
		return rs.Model, true
	}
	if configured := cfg.Roles.Configured(role); configured != "" && strings.Contains(configured, "/") {
		return configured, true
	}
	return "", false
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
	overrides, resetDefault := resolvePathOverrides(records)
	return threadOverrideState{
		overrides:    overrides,
		resetDefault: resetDefault,
		baseModel:    pathSettings(created, records).Model,
	}
}

func resolvePathOverrides(records []event.Seqd) (event.ThreadOverrides, bool) {
	path := event.ActivePath(records)
	overrides := event.ResolveThreadOverrides(records)
	resetDefault := false
	for _, item := range path {
		switch value := item.Event.(type) {
		case event.UserMessage:
			if value.Model != "" {
				resetDefault = false
			}
		case event.ThreadPresetSet:
			resetDefault = value.Reset
		case event.ThreadRoleSet:
			if value.Role == "default" {
				resetDefault = value.Reset
			}
		}
	}
	return overrides, resetDefault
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
	overrides, resetDefault := resolvePathOverrides(records)
	return effectiveSettingsWith(created, records, settingsOverlay{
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

func effectiveSettingsWith(created event.SessionCreated, records []event.Seqd, overlay settingsOverlay) Settings {
	out := pathSettings(created, records)
	applyPresetSettings(&out, overlay)
	if ov, ok := overlay.overrides.Roles["default"]; ok {
		out.Model = cmp.Or(ov.Model, out.Model)
		out.Effort = cmp.Or(config.Reasoning(ov.Effort), out.Effort)
	}
	return out
}

func applyPresetSettings(out *Settings, overlay settingsOverlay) {
	if overlay.overrides.Preset != "" {
		spec, ok := overlay.cfg.LookupPreset(overlay.overrides.Preset, overlay.authProviders...)
		if !ok {
			return
		}
		if rs, ok := spec.ResolveRole("default"); ok {
			out.Model = cmp.Or(rs.Model, out.Model)
			out.Effort = cmp.Or(config.Reasoning(rs.Effort), out.Effort)
		}
		return
	}
	if !overlay.resetDefault {
		return
	}
	if rs, ok := overlay.cfg.ResolvePresetRole("default", overlay.authProviders...); ok {
		out.Model = cmp.Or(rs.Model, overlay.cfg.Model, out.Model)
		out.Effort = cmp.Or(config.Reasoning(rs.Effort), overlay.cfg.Reasoning, out.Effort)
		return
	}
	out.Model = cmp.Or(overlay.cfg.Model, out.Model)
	out.Effort = cmp.Or(overlay.cfg.Reasoning, out.Effort)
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
