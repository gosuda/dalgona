package agent

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/model"
)

type fixedModelLister struct{}

func (fixedModelLister) Stream(context.Context, model.Request) (model.Stream, error) {
	return nil, errors.New("stream is not used")
}

func (fixedModelLister) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "fixed"}}, nil
}

func TestModelsBuildsCredentialRegistryOnce(t *testing.T) {
	builds := 0
	h := newHarness(t, func(h *harness) {
		h.cfg.ProviderIDs = []string{"a", "b", "c"}
		h.cfg.Providers = func(RetryFunc) (*model.Registry, error) {
			builds++
			registry := model.NewRegistry()
			for _, id := range []string{"a", "b", "c"} {
				if err := registry.Register(id, fixedModelLister{}); err != nil {
					return nil, err
				}
			}
			return registry, nil
		}
	})
	builds = 0
	models, err := h.host.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if builds != 1 {
		t.Fatalf("Models built the credential registry %d times for 3 providers, want 1", builds)
	}
	if len(models) != 3 {
		t.Fatalf("Models returned %d models, want 3", len(models))
	}
}

type refusingChatGPT struct{ requested atomic.Value }

func (*refusingChatGPT) Models(context.Context) ([]model.Model, error) {
	return nil, errors.New("chatgpt: client version is unavailable: registry offline")
}

func (r *refusingChatGPT) Stream(_ context.Context, req model.Request) (model.Stream, error) {
	r.requested.Store(req.Model)
	return nil, errors.New("chatgpt: HTTP 403: model not allowed")
}

func refusingHarness(t *testing.T, refusing *refusingChatGPT) (*harness, *Thread) {
	t.Helper()
	h := newHarness(t, func(h *harness) {
		h.cfg.ProviderIDs = []string{"chatgpt", "other"}
		h.cfg.Providers = func(RetryFunc) (*model.Registry, error) {
			registry := model.NewRegistry()
			if err := registry.Register("chatgpt", refusing); err != nil {
				return nil, err
			}
			return registry, registry.Register("other", fixedModelLister{})
		}
	})
	thread, err := h.host.Start(t.Context(), ThreadSpec{Model: "chatgpt/gpt-unlisted"})
	if err != nil {
		t.Fatal(err)
	}
	return h, thread
}

func TestChatGPTDiscoveryFailureKeepsSettings(t *testing.T) {
	t.Parallel()
	h, thread := refusingHarness(t, &refusingChatGPT{})
	before, err := thread.Settings()
	if err != nil {
		t.Fatal(err)
	}
	models, err := h.host.Models(t.Context())
	if err != nil || len(models) != 1 || models[0].ID != "other/fixed" {
		t.Fatalf("Models = %v, %v, want only the other provider's row", models, err)
	}
	after, err := thread.Settings()
	if err != nil || after != before || after.Model != "chatgpt/gpt-unlisted" {
		t.Fatalf("settings = %+v, %v, want %+v unchanged", after, err, before)
	}
}

func TestUnlistedChatGPTModelReachesProviderRefusal(t *testing.T) {
	t.Parallel()
	refusing := &refusingChatGPT{}
	h, thread := refusingHarness(t, refusing)
	h.submit(thread, "hi")
	h.waitIdle(thread)
	if got, _ := refusing.requested.Load().(string); got != "gpt-unlisted" {
		t.Fatalf("provider saw model %q, want the unlisted model to reach the provider", got)
	}
	if done := lastTurn(h.events(thread.ID())); done.Status != statusFailed || !strings.Contains(done.Error, "HTTP 403: model not allowed") {
		t.Fatalf("turn = %+v, want the provider refusal", done)
	}
}
