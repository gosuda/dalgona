package app

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
)

type roleResolver struct {
	mu   sync.Mutex
	host *agent.Host
}

func (r *roleResolver) set(host *agent.Host) {
	r.mu.Lock()
	r.host = host
	r.mu.Unlock()
}

func (r *roleResolver) current() *agent.Host {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.host
}

var errHostNotReady = errors.New("decider: host is not ready")

func (r *roleResolver) resolve(ctx context.Context, target, threadModel string) (string, error) {
	if strings.Contains(target, "/") {
		return target, nil
	}
	host := r.current()
	if host == nil {
		return "", errHostNotReady
	}
	return host.ResolveRole(ctx, target, threadModel)
}

func (r *roleResolver) threadModel(threadID, fallback string) string {
	host := r.current()
	if host == nil {
		return fallback
	}
	for _, info := range host.Threads() {
		if info.ID == threadID && info.Model != "" {
			return info.Model
		}
	}
	return fallback
}

func (r *roleResolver) config(fallback config.Config) config.Config {
	host := r.current()
	if host == nil {
		return fallback
	}
	return host.Config()
}

type judges struct {
	cfg       config.Config
	creds     *credentials
	roles     *roleResolver
	cooldowns *decide.Cooldowns

	fallbackLogOnce sync.Once
}

func newJudges(_ context.Context, cfg config.Config, creds *credentials, roles *roleResolver) (*judges, error) {
	if value := cfg.ApprovalDecider.Decider; value != "" {
		if _, err := decide.Parse(value); err != nil {
			return nil, fmt.Errorf("config: [approval_decider] decider: %w", err)
		}
	}
	return &judges{cfg: cfg, creds: creds, roles: roles, cooldowns: decide.NewCooldowns(nil)}, nil
}

type liveDecider struct {
	judges *judges
}

func (j *judges) decider() agent.Decider {
	return liveDecider{judges: j}
}

func (d liveDecider) Decide(ctx context.Context, action agent.Action) (agent.Decision, error) {
	j := d.judges
	client, name, err := j.resolve(ctx, action.Thread)
	if err != nil {
		return agent.Decision{}, err
	}
	return agent.NewDecider(client, name, j.cfg.ApprovalDecider.Threshold, j.cfg.Product).Decide(ctx, action)
}

func (j *judges) primaryClient(ctx context.Context, spec decide.Spec) (decide.Client, error) {
	cfg := j.roles.config(j.cfg)
	if spec.Adapter == decide.AdapterLLM && spec.Model == "smol" {
		spec.Model = cfg.Roles.Smol
		if spec.Model == "" && cfg.Preset == "" {
			return decide.WithFallback(decide.Named{}, nil, j.smolCandidates(cfg)...), nil
		}
		if spec.Model == "" {
			role, _ := cfg.ResolvePresetRole("smol", j.smolProviders(cfg)...)
			if role.Model == "" {
				return nil, decide.ErrMissingSmolHead
			}
			spec.Model = role.Model
		}
	}
	return j.buildClient(ctx, spec, cfg.Model)
}

func (j *judges) resolve(ctx context.Context, threadID string) (decide.Client, string, error) {
	return j.client(ctx, "", j.roles.threadModel(threadID, j.cfg.Model))
}

func (j *judges) judge(ctx context.Context, modelSpec, threadModel string) (decide.Client, error) {
	client, _, err := j.client(ctx, modelSpec, threadModel)
	return client, err
}

func (j *judges) primarySpec(ctx context.Context, configured, override string) (decide.Spec, error) {
	if override != "" {
		spec, err := decide.Parse(override)
		if err != nil && !strings.HasPrefix(override, decide.AdapterDecisions+":") && !strings.HasPrefix(override, decide.AdapterLLM+":") {
			return decide.Spec{Adapter: decide.AdapterLLM, Model: override}, nil
		}
		return spec, err
	}
	return decide.Parse(decide.Resolve(configured, func(id string) bool {
		_, err := j.creds.stored(ctx, id, "")
		return err == nil
	}))
}

func (j *judges) client(ctx context.Context, override, threadModel string) (decide.Client, string, error) {
	cfg := j.roles.config(j.cfg)
	spec, err := j.primarySpec(ctx, cfg.ApprovalDecider.Decider, override)
	if err != nil {
		return nil, "", fmt.Errorf("config: [approval_decider] decider: %w", err)
	}
	tier := j.smolCandidates(cfg)
	if spec.Adapter == decide.AdapterLLM && spec.Model == "smol" && j.roles.current() != nil {
		return decide.WithFallback(decide.Named{}, j.cooldowns, tier...), spec.Model, nil
	}
	if spec.Adapter == decide.AdapterLLM && !strings.Contains(spec.Model, "/") {
		lookup, cancel := context.WithTimeout(ctx, 8*time.Second)
		resolved, resolveErr := j.roles.resolve(lookup, spec.Model, threadModel)
		cancel()
		if resolveErr == nil {
			spec.Model = resolved
		}
	}
	primary := decide.Named{
		Client: lazyJudgeClient{j: j, spec: spec, threadModel: threadModel},
		Model:  spec.Adapter + ":" + spec.Model,
	}
	return decide.WithFallback(primary, j.cooldowns, tier...), spec.Model, nil
}

func (j *judges) smolProviders(cfg config.Config) []string {
	signedIn := auth.AuthenticatedProviders(j.creds.store)
	for id, provider := range cfg.Providers {
		if _, ok := j.creds.store.EnvCredential(id, provider.APIKeyEnv); ok {
			signedIn = append(signedIn, id)
		}
	}
	return signedIn
}

func (j *judges) smolCandidates(cfg config.Config) []decide.Named {
	if j.roles.current() == nil {
		return nil
	}
	ids := cfg.SmolTier(j.smolProviders(cfg))
	tier := make([]decide.Named, 0, len(ids))
	for _, id := range ids {
		provider, _, _ := strings.Cut(strings.ToLower(id), "/")
		if !j.creds.usable(provider, cfg.Providers[provider].APIKeyEnv) {
			continue
		}
		spec := decide.Spec{Adapter: decide.AdapterLLM, Model: id}
		tier = append(tier, decide.Named{Client: lazyJudgeClient{j: j, spec: spec, smol: true}, Model: decide.AdapterLLM + ":" + id})
	}
	return tier
}

type lazyJudgeClient struct {
	j           *judges
	spec        decide.Spec
	threadModel string
	smol        bool
}

func (l lazyJudgeClient) Ask(ctx context.Context, state jsontext.Value, questions map[string]decide.Question) (decide.Result, error) {
	client, err := l.j.buildClient(ctx, l.spec, l.threadModel)
	if err != nil {
		if l.smol {
			l.j.fallbackLogOnce.Do(func() {
				l.j.creds.log.Error("judge fallback unavailable: " + l.j.creds.store.Mask(err.Error()))
			})
		}
		return decide.Result{}, err
	}
	result, err := client.Ask(ctx, state, questions)
	if errors.Is(err, decide.ErrSignIn) {
		l.j.creds.log.Error("decision sign-in failed", "error", l.signInDetail(err))
	}
	return result, err
}

func (l lazyJudgeClient) signInDetail(err error) string {
	provider, _, _ := strings.Cut(l.spec.Model, "/")
	provider = strings.ToLower(provider)
	env := l.j.roles.config(l.j.cfg).Providers[provider].APIKeyEnv
	detail := err.Error()
	for _, credential := range l.j.creds.store.EnvCredentials(provider, env) {
		if credential.Key != "" {
			detail = strings.ReplaceAll(detail, credential.Key, "[redacted]")
		}
	}
	return l.j.creds.store.Mask(detail)
}

func (j *judges) decisionToken(modelID string) decide.TokenFunc {
	vendor, _, _ := strings.Cut(modelID, "/")
	token := j.creds.apiKey(vendor, "")
	return func(ctx context.Context) (string, error) {
		key, err := token(ctx)
		if err == nil {
			return key, nil
		}
		selection := decide.AlternateSelection(modelID, func(id string) bool {
			_, routeErr := j.creds.apiKey(id, "")(ctx)
			return routeErr == nil
		})
		if selection != "" {
			return "", &decide.AlternateRouteError{Cause: err, Selection: selection}
		}
		return "", err
	}
}

func (j *judges) buildClient(ctx context.Context, spec decide.Spec, threadModel string) (decide.Client, error) {
	if spec.Adapter == decide.AdapterDecisions {
		return decide.NewDecisions(decide.DecisionsConfig{Model: spec.Model, Token: j.decisionToken(spec.Model)}), nil
	}
	resolved, err := j.roles.resolve(ctx, spec.Model, threadModel)
	if err != nil {
		return nil, fmt.Errorf("judge model %s: %w", spec.Model, err)
	}
	rpcserver.PublishDeciderModel(ctx, resolved)
	providerID, modelName, err := model.ParseModelID(resolved)
	if err != nil {
		return nil, fmt.Errorf("judge model %s: %w", resolved, err)
	}
	providerID = strings.ToLower(providerID)
	provider, err := j.judgeProvider(j.roles.config(j.cfg), providerID)
	if err != nil {
		return nil, fmt.Errorf("judge model %s: unknown provider %s: %w", resolved, providerID, err)
	}
	return decide.NewLLM(providerID+"/"+modelName, provider, modelName), nil
}

func (j *judges) judgeProvider(cfg config.Config, id string) (model.Provider, error) {
	retry := model.DefaultRetryOptions()
	retry.StartTimeout, retry.IdleTimeout = cfg.StreamStartTimeout, cfg.StreamIdleTimeout
	return buildProvider(providerBuildSpec{
		id: id, cfg: cfg, creds: j.creds, retry: retry,
		windows: contextWindows(cfg.Models)[id], cacheDir: filepath.Join(cfg.Home, "cache"),
	})
}
