package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func deciderMethods() map[string]method {
	return map[string]method{
		rpc.MethodDeciderList:  deadline(MetadataDeadline, (*server).deciderList),
		rpc.MethodDeciderSet:   deadline(MetadataDeadline, (*server).deciderSet),
		rpc.MethodDeciderCheck: deadline(MetadataDeadline, (*server).deciderCheck),
	}
}

func deciderParam(params jsontext.Value) (string, error) {
	var spec string
	var present bool
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		if name != "spec" {
			return d.SkipValue()
		}
		if d.PeekKind() != jsontext.KindString {
			return errors.New("expected a string")
		}
		present = true
		var err error
		spec, err = rpc.ReadString(d)
		return err
	})
	if err != nil {
		return "", err
	}
	if !present {
		return "", invalidParams("spec is required")
	}
	return spec, nil
}

func (s *server) deciderSet(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	spec, err := deciderParam(params)
	if err != nil {
		return nil, err
	}
	if err := s.writeEdits(config.SettingEdit{Key: "approval_decider.decider", Value: spec}); err != nil {
		return nil, err
	}
	return s.deciderList(ctx, nil)
}

func (s *server) deciderList(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	if err := decodeParams(params, func(_ string, d *jsontext.Decoder) error { return d.SkipValue() }); err != nil {
		return nil, err
	}
	cfg := s.host.Config()
	ids := auth.AuthenticatedProviders(s.host.Auth())
	ready := make(map[string]bool, len(ids))
	for _, id := range ids {
		ready[id] = true
	}
	r := rpc.DeciderListResponse{Selected: cfg.ApprovalDecider.Decider}
	r.Resolved = decide.Resolve(r.Selected, func(id string) bool { return ready[id] })
	for v := range decide.Vendors() {
		r.Candidates = append(r.Candidates, rpc.DeciderCandidate{
			Spec: v.Spec(), Label: v.Label + " · " + v.Model, Provider: v.ID, Authenticated: ready[v.ID],
		})
	}
	if store := s.host.Auth(); store != nil {
		for id, provider := range cfg.Providers {
			if _, ok := store.EnvCredential(id, provider.APIKeyEnv); ok && !ready[id] {
				ids = append(ids, id)
			}
		}
	}
	for _, id := range cfg.SmolTier(ids) {
		provider, _, _ := strings.Cut(id, "/")
		r.Candidates = append(r.Candidates, rpc.DeciderCandidate{Spec: "llm:" + id, Label: "Smol · " + id, Provider: strings.ToLower(provider), Authenticated: true})
	}
	r.Candidates = append(r.Candidates, s.smolCandidate(ctx, cfg, ids))
	return rpc.Marshal(r)
}

func (s *server) smolCandidate(ctx context.Context, cfg config.Config, ids []string) rpc.DeciderCandidate {
	smol := cfg.Roles.Smol
	if !strings.Contains(smol, "/") {
		role, _ := cfg.ResolvePresetRole("smol", ids...)
		smol = role.Model
	}
	provider, _, _ := strings.Cut(smol, "/")
	provider = strings.ToLower(provider)
	candidate := rpc.DeciderCandidate{Spec: "llm:smol", Label: "Smol", Provider: provider, Authenticated: provider == ""}
	if store := s.host.Auth(); store != nil && provider != "" {
		_, err := store.TokenWithEnv(ctx, provider, cfg.Providers[provider].APIKeyEnv)
		candidate.Authenticated = err == nil
	}
	return candidate
}

var activeDeciderProbes sync.Map

type deciderProbe struct {
	selected string
	model    atomic.Pointer[string]
}

type deciderProbeKey struct{}

func PublishDeciderModel(ctx context.Context, modelID string) {
	if probe, ok := ctx.Value(deciderProbeKey{}).(*deciderProbe); ok {
		probe.model.Store(&modelID)
	}
}

func (p *deciderProbe) failure(selected string, start time.Time, cause error) (jsontext.Value, error) {
	_, modelID, _ := strings.Cut(selected, ":")
	if resolved := p.model.Load(); resolved != nil && p.selected == selected {
		modelID = *resolved
	}
	return rpc.Marshal(rpc.DeciderCheckResponse{
		Model: modelID, ElapsedMs: time.Since(start).Milliseconds(), Error: deciderFailure(cause),
	})
}

func (s *server) deciderCheck(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	selected, err := deciderParam(params)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	if selected == "" {
		selected = s.host.Config().ApprovalDecider.Decider
	}
	probe := &deciderProbe{selected: selected}
	if active, busy := activeDeciderProbes.LoadOrStore(s.host, probe); busy {
		return active.(*deciderProbe).failure(selected, start, context.DeadlineExceeded)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	done := make(chan struct{})
	var response rpc.DeciderCheckResponse
	go func() {
		defer close(done)
		defer activeDeciderProbes.Delete(s.host)
		response, err = s.checkPrimary(ctx, probe)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	if cause := ctx.Err(); cause != nil {
		return probe.failure(selected, start, cause)
	}
	if err != nil {
		return nil, err
	}
	response.ElapsedMs = time.Since(start).Milliseconds()
	return rpc.Marshal(response)
}

func (s *server) checkPrimary(ctx context.Context, probe *deciderProbe) (rpc.DeciderCheckResponse, error) {
	signedIn := func(id string) bool {
		if s.host.Auth() == nil {
			return false
		}
		_, err := s.host.Auth().Token(ctx, id)
		return err == nil
	}
	spec, err := decide.Parse(decide.Resolve(probe.selected, signedIn))
	if err != nil {
		return rpc.DeciderCheckResponse{}, invalidParams(err.Error())
	}
	probe.model.Store(&spec.Model)
	ctx = context.WithValue(ctx, deciderProbeKey{}, probe)
	result, err := s.probeDecider(ctx, spec, signedIn)
	response := rpc.DeciderCheckResponse{OK: err == nil}
	if err != nil {
		response.Model = *probe.model.Load()
		response.Error = deciderFailure(err)
		if response.Error.Kind == "signin" {
			response.Error.Message = signInMessage(response.Error.Message, spec.Adapter, response.Model, signedIn)
		}
	} else {
		response.Model = result.Model
	}
	return response, nil
}

func (s *server) probeDecider(ctx context.Context, spec decide.Spec, signedIn func(string) bool) (decide.Result, error) {
	if spec.Adapter == decide.AdapterDecisions {
		provider, _, _ := strings.Cut(spec.Model, "/")
		if !signedIn(provider) {
			return decide.Result{}, decide.ErrSignIn
		}
	}
	if err := ctx.Err(); err != nil {
		return decide.Result{}, err
	}
	client, err := s.host.PrimaryDecisionClient(ctx, spec)
	if err != nil {
		return decide.Result{}, err
	}
	questions := map[string]decide.Question{"check": {Type: decide.TypeNoul, Instructions: "Is the color blue?"}}
	result, err := client.Ask(ctx, jsontext.Value(`{"color":"blue"}`), questions)
	if err != nil {
		return decide.Result{}, err
	}
	answer := result.Answers["check"].Noul
	if answer == nil || *answer < 0 || *answer > 1 {
		return decide.Result{}, decide.ErrAnswer
	}
	return result, context.Cause(ctx)
}

func decisionStatus(err error) int {
	if native, ok := errors.AsType[*decide.HTTPError](err); ok {
		return native.Status
	} else if provider, ok := errors.AsType[*model.HTTPError](err); ok {
		return provider.Status
	}
	return 0
}

func signInMessage(message, adapter, modelID string, signedIn func(string) bool) string {
	if provider, _, ok := strings.Cut(modelID, "/"); ok {
		message += " " + provider
	}
	if adapter == decide.AdapterDecisions {
		if selection := decide.AlternateSelection(modelID, signedIn); selection != "" {
			message += " or select " + selection
		}
	}
	return message
}

func deciderFailure(err error) *rpc.DeciderCheckError {
	status := decisionStatus(err)
	switch {
	case errors.Is(err, context.DeadlineExceeded), status == http.StatusRequestTimeout:
		return &rpc.DeciderCheckError{Kind: "timeout", Message: "The check timed out. Try again"}
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return &rpc.DeciderCheckError{Kind: "signin", Message: "Credential rejected. Sign in again with /login"}
	case errors.Is(err, decide.ErrSignIn), errors.Is(err, auth.ErrNoCredential):
		return &rpc.DeciderCheckError{Kind: "signin", Message: "You are not signed in. Sign in with /login"}
	case status == http.StatusTooManyRequests:
		return &rpc.DeciderCheckError{Kind: "rate", Message: "Rate limit reached. Try again later"}
	case errors.Is(err, decide.ErrAnswer), errors.Is(err, decide.ErrRefusal):
		return &rpc.DeciderCheckError{Kind: "answer", Message: "The model did not return a valid answer. Select another model"}
	case errors.Is(err, decide.ErrMissingSmolHead):
		return &rpc.DeciderCheckError{Kind: "network", Message: "No smol model is configured. Set roles.smol or select a preset with a smol model"}
	default:
		return &rpc.DeciderCheckError{Kind: "network", Message: "The decision model is unavailable. Check your connection or select another model"}
	}
}
