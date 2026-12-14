package agent

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/config"
)

const autoEffort = string(config.ReasoningAuto)

type TaskModelError struct {
	Value   string
	Reason  string
	Product config.Product
}

func (e *TaskModelError) Error() string {
	return fmt.Sprintf("agent: task model %q %s; pass a role (default, slow, smol, advisor) or a model that `%s models` lists", e.Value, e.Reason, cmp.Or(string(e.Product), string(config.ProductDal)))
}

type catalogChoice struct {
	model  string
	effort string
}

func (c catalogChoice) id() string {
	if c.effort == "" {
		return c.model
	}
	return c.model + ":" + c.effort
}

type catalogLister func(provider string, identity catalogIdentity) ([]model.Model, bool)

func (h *Host) mentionedModel(ctx context.Context, threadID, token string) (string, string) {
	var providerRole string
	if config.ValidPresetRole(token) {
		state, err := h.threadOverrideSnapshot(ctx, threadID)
		if err != nil {
			return "", "could not be checked against the thread preset"
		}
		cfg := h.Config()
		role, ok := resolveThreadAndGlobalRole(cfg, h.authenticatedProviders(), state, token)
		switch {
		case ok:
			token = role.Model
		case token == "default":
			token, err = resolveDefaultFallback(cfg, state, "")
			if err != nil {
				return "", "has no model in the active preset"
			}
		default:
			providerRole = token
			token = cmp.Or(state.baseModel, cfg.Model)
		}
	}
	choice, reason := h.catalogModel(ctx, token, providerRole, h.cachedModels)
	return choice.id(), reason
}

func (h *Host) taskModel(ctx context.Context, value string) (ResolvedRole, error) {
	registry, err := h.cfg.Providers(nil)
	if err != nil {
		return ResolvedRole{}, fmt.Errorf("agent: providers: %w", err)
	}
	loaded := func(provider string, identity catalogIdentity) ([]model.Model, bool) {
		models := h.modelsForIdentity(ctx, registry, provider, identity)
		return models, len(models) > 0
	}
	choice, reason := h.catalogModel(ctx, value, "", loaded)
	if reason != "" {
		return ResolvedRole{}, &TaskModelError{Value: value, Reason: reason, Product: h.Config().Product}
	}
	return ResolvedRole{Model: choice.model, Effort: choice.effort}, nil
}

func (h *Host) catalogModel(ctx context.Context, value, role string, list catalogLister) (catalogChoice, string) {
	provider, relative, err := model.ParseModelID(value)
	if err != nil {
		return catalogChoice{}, "is not <provider>/<model>"
	}
	identity := h.catalogIdentity(ctx, provider)
	if identity.account == "" {
		return catalogChoice{}, "has no usable credential for provider " + provider
	}
	models, ok := list(provider, identity)
	if !ok {
		return catalogChoice{}, "cannot be checked because the " + provider + " model catalog is not loaded"
	}
	if role != "" {
		offered := make([]string, len(models))
		for i, item := range models {
			offered[i] = provider + "/" + item.ID
		}
		resolved, message := model.ResolveRole(role, value, offered)
		if message != "" {
			h.logOnce(message, message)
		}
		value = resolved
		relative = strings.TrimPrefix(value, provider+"/")
	}
	if _, found := catalogEntry(models, relative); found {
		return catalogChoice{model: value}, ""
	}
	return effortChoice(models, provider, relative)
}

func effortChoice(models []model.Model, provider, relative string) (catalogChoice, string) {
	id, effort, _ := strings.CutLast(relative, ":")
	entry, found := catalogEntry(models, id)
	if effort == "" || !found {
		return catalogChoice{}, "is not in the model catalog"
	}
	effort = strings.ToLower(effort)
	base := provider + "/" + id
	supported := entryEfforts(entry, provider)
	if effort == autoEffort || slices.Contains(supported, effort) {
		switch config.Reasoning(effort) {
		case config.ReasoningAuto, config.ReasoningLow, config.ReasoningMedium, config.ReasoningHigh, config.ReasoningXHigh, config.ReasoningMax:
			return catalogChoice{model: base, effort: effort}, ""
		case config.ReasoningDefault:
			return catalogChoice{}, "names default, which is a role rather than an effort"
		default:
			return catalogChoice{}, "names effort " + effort + " which cannot be saved for a child thread"
		}
	}
	if len(supported) == 0 {
		return catalogChoice{}, "names effort " + effort + " but " + base + " lists no efforts"
	}
	return catalogChoice{}, "names effort " + effort + " but " + base + " supports " + strings.Join(supported, ", ")
}

func catalogEntry(models []model.Model, id string) (model.Model, bool) {
	for _, item := range models {
		if item.ID == id {
			return item, true
		}
	}
	return model.Model{}, false
}

func entryEfforts(entry model.Model, provider string) []string {
	if len(entry.Efforts) > 0 {
		return entry.Efforts
	}
	preset, _ := model.Capabilities(provider, entry.ID)
	return preset.Efforts
}

func (h *Host) catalogIdentity(ctx context.Context, provider string) catalogIdentity {
	spec := h.cfg.Config.Providers[provider]
	var identity catalogIdentity
	if store := h.cfg.Auth; store != nil {
		credential, err := store.TokenWithEnv(ctx, provider, spec.APIKeyEnv)
		if err == nil && cmp.Or(credential.Key, credential.Access, credential.Refresh) != "" {
			identity.account = credential.IdentityKey()
		}
	}
	return identity
}

func (h *Host) taskRole(ctx context.Context, threadID, value, fallbackModel string) (ResolvedRole, error) {
	trimmed := strings.TrimSpace(value)
	if strings.Contains(trimmed, "/") {
		return h.taskModel(ctx, trimmed)
	}
	if !config.ValidPresetRole(trimmed) {
		return ResolvedRole{}, &TaskModelError{Value: value, Reason: "is not a role or a model", Product: h.Config().Product}
	}
	resolved, err := h.ResolveRoleSpecForThread(ctx, threadID, trimmed, fallbackModel)
	if err != nil {
		return ResolvedRole{}, fmt.Errorf("agent: task model %q: %w", value, err)
	}
	return resolved, nil
}
