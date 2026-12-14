package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
)

func TestMentionExcludesEffortsChildCannotSave(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	h.host.cacheModels("openai", []model.Model{{ID: "child", Efforts: []string{"high", "turbo"}}}, time.Time{})
	thread := h.start()
	h.submit(thread, "compare @openai/child:turbo and @openai/child:high")
	h.waitIdle(thread)
	text := strings.Join(userTexts(h.model.request(0)), "\n")
	if !strings.Contains(text, `<model-mention ids="openai/child:high" `) {
		t.Fatalf("delegation offered an unsavable effort: %s", text)
	}
	spec, err := thread.childSpec(t.Context(), TaskRequest{Prompt: "check", Model: "openai/child:high"}, Settings{Model: "openai/gpt-test"})
	if err != nil || spec.Model != "openai/child" || spec.Effort != "high" {
		t.Fatalf("delegated task model %q effort %q: %v", spec.Model, spec.Effort, err)
	}
}
