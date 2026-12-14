package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/keywords"
)

func (h *Host) Config() config.Config {
	h.settingsStateMu.Lock()
	defer h.settingsStateMu.Unlock()
	return h.live
}

func (h *Host) SettingsSnapshot() (config.Config, string, error) {
	h.settingsStateMu.Lock()
	defer h.settingsStateMu.Unlock()
	fresh, err := h.live.ReloadSettings()
	if err != nil {
		return config.Config{}, "", err
	}
	h.live = fresh
	return fresh, fresh.AppliedSettingsVersion(), nil
}

func (h *Host) PriceOf(modelID string) (model.Price, bool) {
	h.settingsStateMu.Lock()
	spec := h.live.Models[modelID]
	h.settingsStateMu.Unlock()
	var configured map[string]model.Price
	if spec.Price != nil {
		configured = map[string]model.Price{modelID: *spec.Price}
	}
	return model.PriceFor(modelID, configured)
}

func (h *Host) WriteSettings(edits ...config.SettingEdit) error {
	_, err := h.WriteCheckedSettings("", nil, edits...)
	return err
}

func (h *Host) WriteCheckedSettings(expectedVersion string, checkModel func(string) error, edits ...config.SettingEdit) (string, error) {
	h.settingsStateMu.Lock()
	defer h.settingsStateMu.Unlock()
	return h.live.CommitSettings(expectedVersion, checkModel, edits...)
}

func (h *Host) Auth() *auth.Store { return h.cfg.Auth }

func (h *Host) PrimaryDecisionClient(ctx context.Context, spec decide.Spec) (decide.Client, error) {
	if h.cfg.PrimaryDecision == nil {
		return nil, errors.New("agent: decision model is not configured")
	}
	return h.cfg.PrimaryDecision(ctx, spec)
}

func (h *Host) Quotas() *auth.QuotaFetcher { return h.cfg.Quotas }

func (h *Host) SpendCache() *SpendCache { return h.spend }

func (h *Host) Keywords() []keywords.Keyword { return slices.Clone(h.keywords) }

func (h *Host) Skills(cwd string) ([]prompt.Skill, error) {
	if h.cfg.Skills == nil {
		return prompt.LoadSkills(h.Config().Home, cwd)
	}
	return h.cfg.Skills(cwd)
}

func (h *Host) PromptTemplates(cwd string) ([]prompt.Template, error) {
	return prompt.LoadTemplates(h.Config().Home, cwd)
}

func (h *Host) MCPStatus(ctx context.Context, cwd string) []MCPServerStatus {
	if h.cfg.MCPStatus == nil {
		return nil
	}
	return h.cfg.MCPStatus(ctx, cwd)
}

var errNoMCPInventory = errors.New("agent: this product has no MCP configuration")

func (h *Host) MCPInventory(ctx context.Context, cwd string) (MCPInventory, error) {
	if h.cfg.MCPInventory == nil {
		return MCPInventory{}, errNoMCPInventory
	}
	return h.cfg.MCPInventory(ctx, cwd)
}

func (h *Host) Models(ctx context.Context) ([]model.Model, error) {
	registry, err := h.cfg.Providers(nil)
	if err != nil {
		return nil, fmt.Errorf("agent: providers: %w", err)
	}
	var out []model.Model
	var errs []error
	for _, provider := range h.cfg.ProviderIDs {
		models, err := h.listModels(ctx, registry, provider)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, models...)
	}
	if len(out) == 0 {
		return nil, errors.Join(errs...)
	}
	for _, err := range errs {
		h.log.Warn("agent: model listing skipped a provider", "error", err)
	}
	return out, nil
}

func (h *Host) listModels(ctx context.Context, registry *model.Registry, provider string) ([]model.Model, error) {
	identity := h.catalogIdentity(ctx, provider)
	models, err := adapterModels(ctx, registry, provider)
	if err != nil {
		return nil, err
	}
	if !h.storeCatalog(ctx, provider, identity, models) || len(models) == 0 {
		return nil, nil
	}
	out := make([]model.Model, 0, len(models))
	for _, item := range models {
		id := provider + "/" + item.ID
		capability := h.capabilities(ctx, registry, id)
		capability.ID = id
		out = append(out, capability)
	}
	return out, nil
}

func adapterModels(ctx context.Context, registry *model.Registry, provider string) ([]model.Model, error) {
	adapter, ok := registry.Provider(provider)
	if !ok {
		return nil, fmt.Errorf("agent: provider %s is not registered", provider)
	}
	models, err := adapter.Models(ctx)
	if err != nil {
		return nil, fmt.Errorf("agent: list %s models: %w", provider, err)
	}
	return models, nil
}

func (h *Host) VerifyAPIKey(ctx context.Context, provider, key string) error {
	if h.cfg.ProvidersWithKey == nil {
		return errors.New("agent: API key check is not configured")
	}
	registry, err := h.cfg.ProvidersWithKey(provider, key)
	if err != nil {
		return fmt.Errorf("agent: providers: %w", err)
	}
	ctx, cancel := context.WithTimeoutCause(ctx, keyVerifyTimeout, errKeyVerifyTimeout)
	defer cancel()
	_, err = adapterModels(ctx, registry, provider)
	return err
}

const keyVerifyTimeout = 20 * time.Second

var errKeyVerifyTimeout = errors.New("agent: API key check timed out")

func (h *Host) Blob(ref *event.BlobRef) ([]byte, error) {
	if ref == nil {
		return nil, errors.New("agent: nil blob reference")
	}
	data, err := h.journal.Blob(ref.Blob)
	if err != nil {
		return nil, fmt.Errorf("agent: blob %s: %w", ref.Blob, err)
	}
	return data, nil
}

func (t *Thread) Tree() ([]event.TurnNode, error) {
	return ask(context.Background(), t, func(a *actor) []event.TurnNode { return event.Tree(a.records) })
}

func (t *Thread) SetName(ctx context.Context, name string) error {
	_, err := t.appendEvents(ctx, event.ThreadNamed{Name: name, Operation: operationOf(ctx)})
	return err
}

func (h *Host) Archive(ctx context.Context, id string) error {
	thread, err := h.Resume(ctx, id)
	if err != nil {
		return err
	}
	return askErr(ctx, thread, func(a *actor) error {
		if a.closing {
			return ErrClosed
		}
		if a.busy || a.state.TurnID != "" {
			return runningError(id)
		}
		_, err := a.append(ctx, event.ThreadArchived{Archived: true, Operation: operationOf(ctx)})
		return err
	})
}

func (h *Host) Unarchive(ctx context.Context, id string) error {
	thread, err := h.Resume(ctx, id)
	if err != nil {
		return err
	}
	return askErr(ctx, thread, func(a *actor) error {
		if a.closing {
			return ErrClosed
		}
		_, err := a.append(ctx, event.ThreadArchived{Archived: false, Operation: operationOf(ctx)})
		return err
	})
}

func (h *Host) Archived(id string) bool {
	h.hostStateMu.Lock()
	defer h.hostStateMu.Unlock()
	return h.sessions[id].Archived
}

func (h *Host) RecordRunnerBound(ctx context.Context, threadID string, bound event.RunnerBound) error {
	if h.isClosed() {
		return hostClosedError()
	}
	h.hostStateMu.Lock()
	thread, open := h.threads[threadID]
	h.hostStateMu.Unlock()
	if !open {
		return fmt.Errorf("agent: thread %s is not open", threadID)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return askErr(ctx, thread, func(a *actor) error {
		if a.closing {
			return ErrClosed
		}
		if a.state.Runner != nil && *a.state.Runner == bound {
			return nil
		}
		_, err := a.append(ctx, bound)
		return err
	})
}
