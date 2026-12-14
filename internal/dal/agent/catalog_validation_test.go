package agent

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

func (h *Host) cacheModels(provider string, models []model.Model, expires time.Time) {
	identity := h.catalogIdentity(context.Background(), provider)
	h.hostStateMu.Lock()
	h.models[provider] = modelCache{identity: identity, models: models, expires: expires}
	h.hostStateMu.Unlock()
}

func TestCatalogRotationRevokesUnrefreshedModels(t *testing.T) {
	t.Parallel()
	lister := &stubModelLister{models: []model.Model{{ID: "restricted"}}}
	h := newHarness(t, withCatalog(t), withStubProvider(lister))
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.host.listModels(t.Context(), modelsRegistry(t, lister), "stub"); err != nil {
		t.Fatal(err)
	}
	if _, reason := h.host.mentionedModel(t.Context(), "", "stub/restricted"); reason != "" {
		t.Fatal("original account lost its listed model")
	}
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0002"); err != nil {
		t.Fatal(err)
	}
	lister.models = []model.Model{{ID: "public"}}
	if _, reason := h.host.mentionedModel(t.Context(), "", "stub/restricted"); reason == "" {
		t.Error("mention reused the previous account catalog")
	}
	assertTaskModelRejected(t, h.start(), "stub/restricted", "not in the model catalog")
}

func TestCatalogRotationSeparatesInflightLookups(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, withCatalog(t))
		old := &blockingModelLister{release: make(chan struct{})}
		first := modelsRegistry(t, old)
		second := modelsRegistry(t, &stubModelLister{models: []model.Model{{ID: "public"}}})
		if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
			t.Fatal(err)
		}
		go h.host.providerModels(t.Context(), first, "stub")
		synctest.Wait()
		if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0002"); err != nil {
			close(old.release)
			t.Fatal(err)
		}
		done := make(chan []model.Model, 1)
		go func() { done <- h.host.providerModels(t.Context(), second, "stub") }()
		synctest.Wait()
		close(old.release)
		synctest.Wait()
		if got := <-done; len(got) != 1 || got[0].ID != "public" {
			t.Errorf("new account joined old lookup: %v", got)
		}
		if _, reason := h.host.mentionedModel(t.Context(), "", "stub/public"); reason != "" {
			t.Error("late result displaced the current catalog")
		}
	})
}

func TestEmptyCatalogRefreshRevokesPreviousModels(t *testing.T) {
	t.Parallel()
	lister := &stubModelLister{models: []model.Model{{ID: "restricted"}}}
	h := newHarness(t, withCatalog(t), withStubProvider(lister))
	registry := modelsRegistry(t, lister)
	listed := lister.models
	for _, refresh := range []struct {
		key    string
		models []model.Model
	}{
		{"sk-stub-test-key-0001", listed},
		{"sk-stub-test-key-0002", nil},
		{"sk-stub-test-key-0002", listed},
		{"sk-stub-test-key-0002", nil},
	} {
		lister.models = refresh.models
		if err := h.cfg.Auth.SetAPIKey("stub", refresh.key); err != nil {
			t.Fatal(err)
		}
		if _, err := h.host.listModels(t.Context(), registry, "stub"); err != nil {
			t.Fatal(err)
		}
		_, reason := h.host.mentionedModel(t.Context(), "", "stub/restricted")
		ok := reason == ""
		if ok != (len(lister.models) > 0) {
			t.Errorf("restricted mention accepted = %t after listing %v", ok, lister.models)
		}
	}
	assertTaskModelRejected(t, h.start(), "stub/restricted", "catalog is not loaded")
}

func TestTaskRejectsUnpersistableCatalogEffort(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	registry := modelsRegistry(t, &stubModelLister{models: []model.Model{{ID: "m", Efforts: []string{"minimal", "high", "default"}}}})
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.host.listModels(t.Context(), registry, "stub"); err != nil {
		t.Fatal(err)
	}
	thread := h.start()
	assertTaskModelRejected(t, thread, "stub/m:minimal", "minimal")
	assertTaskModelRejected(t, thread, "stub/m:default", "default")
}

func TestCatalogRejectsShortenedNamespacedModel(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	registry := modelsRegistry(t, &stubModelLister{models: []model.Model{{ID: "stub/m"}}})
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.host.listModels(t.Context(), registry, "stub"); err != nil {
		t.Fatal(err)
	}
	if _, reason := h.host.mentionedModel(t.Context(), "", "stub/stub/m"); reason != "" {
		t.Fatal("listed namespaced model was not recognized")
	}
	if _, reason := h.host.mentionedModel(t.Context(), "", "stub/m"); reason == "" {
		t.Error("shortened namespaced model became a mention")
	}
	assertTaskModelRejected(t, h.start(), "stub/m", "not in the model catalog")
}
