package agent

import (
	"strings"
	"testing"
)

func TestMentionResolvesThreadRole(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	effortCatalog(h)
	thread := h.start()
	if err := thread.SetRole(t.Context(), RoleOverride{Role: "smol", Model: "openai/gpt-child", Operation: "mention-role"}); err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "use @smol")
	h.waitIdle(thread)
	text := strings.Join(userTexts(h.model.request(0)), "\n")
	if !strings.Contains(text, `<model-mention ids="openai/gpt-child" `) {
		t.Fatalf("role not resolved: %s", text)
	}
}

func TestMentionWarnsOnceAndSendsText(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	effortCatalog(h)
	thread := h.start()
	updates := thread.Subscribe()
	const input = "use @openai/missing and @openai/missing"
	h.submit(thread, input)
	h.waitIdle(thread)
	warnings := collectFallbackWarnings(updates)
	if len(warnings) != 1 || strings.Count(warnings[0], "@openai/missing") != 1 || !strings.Contains(warnings[0], "not in the model catalog") {
		t.Fatalf("want one notice naming the missing model once, got %q", warnings)
	}
	if text := strings.Join(userTexts(h.model.request(0)), "\n"); !strings.Contains(text, input) || strings.Contains(text, "<model-mention") {
		t.Fatalf("prompt changed: %s", text)
	}
}

func TestMentionDefaultUsesConfiguredModelWithoutPreset(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	effortCatalog(h)
	thread := h.start()
	h.submit(thread, "use @default")
	h.waitIdle(thread)
	text := strings.Join(userTexts(h.model.request(0)), "\n")
	if !strings.Contains(text, `<model-mention ids="openai/gpt-test" `) {
		t.Fatalf("default not resolved: %s", text)
	}
}

func TestMentionDistinguishesUnloadedAndUnsignedProviders(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	thread := h.start()
	updates := thread.Subscribe()
	h.submit(thread, "compare @openai/missing and @stub/missing")
	h.waitIdle(thread)
	warnings := collectFallbackWarnings(updates)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "@openai/missing cannot be checked because the openai model catalog is not loaded") || !strings.Contains(warnings[0], "@stub/missing has no usable credential") {
		t.Fatalf("wrong model notices: %q", warnings)
	}
}
