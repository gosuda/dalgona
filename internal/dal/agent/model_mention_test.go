package agent

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
)

func withCatalog(t *testing.T, ids ...string) func(*harness) {
	return func(h *harness) {
		store, err := auth.NewWithPatterns(t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetAPIKey("openai", "sk-catalog-test-key-0001"); err != nil {
			t.Fatal(err)
		}
		h.cfg.Auth = store
		h.model.models = append(h.model.models, ids...)
	}
}

func withStubProvider(lister *stubModelLister) func(*harness) {
	return func(h *harness) {
		h.cfg.Providers = func(onRetry RetryFunc) (*model.Registry, error) {
			registry, err := h.providers(onRetry)
			if err != nil {
				return nil, err
			}
			return registry, registry.Register("stub", lister)
		}
	}
}

func effortCatalog(h *harness) {
	h.host.cacheModels("openai", []model.Model{
		{ID: "gpt-test"},
		{ID: "gpt-child", Efforts: []string{"low", "high"}},
	}, time.Time{})
}

func TestModelMentionNamesModelOnceAndKeepsThreadModel(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	effortCatalog(h)
	thread := h.start()
	h.submit(thread, "compare @openai/gpt-child:high with @openai/gpt-child:high and @openai/gpt-nope")
	h.waitIdle(thread)
	settings, err := thread.Settings()
	if err != nil || settings.Model != "openai/gpt-test" {
		t.Fatalf("thread model = %q, %v; a model mention switched the main model", settings.Model, err)
	}
	request := h.model.request(0)
	if request["model"] != "gpt-test" {
		t.Fatalf("request model = %v, want gpt-test", request["model"])
	}
	joined := strings.Join(userTexts(request), "\n")
	line := `<model-mention ids="openai/gpt-child:high" `
	if strings.Count(joined, line) != 1 || strings.Count(joined, "<model-mention") != 1 {
		t.Fatalf("prompt = %q, want one model line naming only the listed model once", joined)
	}
	if h.model.count() != 1 {
		t.Fatalf("model requests = %d; a model mention started work", h.model.count())
	}
}

func TestModelMentionStaysTextWhenCatalogNotLoaded(t *testing.T) {
	t.Parallel()
	lister := &stubModelLister{models: []model.Model{{ID: "m1"}}}
	h := newHarness(t, withCatalog(t), withStubProvider(lister))
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	thread := h.start()
	h.submit(thread, "use @stub/m1")
	h.waitIdle(thread)
	for _, item := range h.events(thread.ID()) {
		if message, ok := item.Event.(event.UserMessage); ok && len(message.Mentions) > 0 {
			t.Fatalf("mentions = %+v; an unloaded catalog produced a model mention", message.Mentions)
		}
	}
	if calls := lister.calls.Load(); calls != 0 {
		t.Fatalf("stub listing calls = %d; the prompt path fetched a catalog", calls)
	}
}

func TestTaskModelAcceptsOnlyRolesAndUsableCatalogModels(t *testing.T) {
	t.Parallel()
	broken := &stubModelLister{err: errStubModels}
	h := newHarness(t, withCatalog(t), withStubProvider(broken))
	effortCatalog(h)
	thread := h.start()
	current := Settings{Model: "openai/gpt-test"}
	accepted := map[string]ResolvedRole{
		"openai/gpt-child":      {Model: "openai/gpt-child"},
		"openai/gpt-child:HIGH": {Model: "openai/gpt-child", Effort: "high"},
		"openai/gpt-child:auto": {Model: "openai/gpt-child", Effort: "auto"},
	}
	for value, want := range accepted {
		spec, err := thread.childSpec(t.Context(), TaskRequest{Prompt: "p", Model: value}, current)
		if err != nil || spec.Model != want.Model || string(spec.Effort) != want.Effort {
			t.Fatalf("childSpec(%q) = %q %q, %v; want %+v", value, spec.Model, spec.Effort, err, want)
		}
	}
	rejected := map[string]string{
		"openai/gpt-nope":      "not in the model catalog",
		"openai/gpt-child:max": "supports low, high",
		"stub/m1":              "no usable credential",
		"wizard":               "not a role",
	}
	for value, reason := range rejected {
		assertTaskModelRejected(t, thread, value, reason)
	}
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	assertTaskModelRejected(t, thread, "stub/m1", "catalog is not loaded")
}

func assertTaskModelRejected(t *testing.T, thread *Thread, value, reason string) {
	t.Helper()
	_, err := thread.childSpec(t.Context(), TaskRequest{Prompt: "p", Model: value}, Settings{Model: "openai/gpt-test"})
	typed, ok := errors.AsType[*TaskModelError](err)
	if !ok || typed.Value != value {
		t.Fatalf("childSpec(%q) error = %v, want a TaskModelError naming the value", value, err)
	}
	if !strings.Contains(err.Error(), reason) || !strings.Contains(err.Error(), "dalgona models") {
		t.Fatalf("childSpec(%q) error = %q, want %q and the listing hint", value, err, reason)
	}
}
