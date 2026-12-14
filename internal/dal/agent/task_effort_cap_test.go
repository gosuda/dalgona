package agent

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/tool"
	model "github.com/gosuda/dalgona/llm"
)

func TestTaskCannotSelectMaxEffort(t *testing.T) {
	t.Parallel()
	for value, args := range map[string]string{
		"max":                  `{"prompt":"inspect","effort":"max"}`,
		"openai/gpt-child:max": `{"prompt":"inspect","model":"openai/gpt-child:max"}`,
		"openai/gpt-child:MAX": `{"prompt":"inspect","model":"openai/gpt-child:MAX","effort":"low"}`,
	} {
		t.Run(value, func(t *testing.T) {
			h := newHarness(t, withCatalog(t))
			h.host.cacheModels("openai", []model.Model{{ID: "gpt-child", Efforts: []string{"max"}}}, time.Time{})
			parent := h.start()
			seedSpawnCalls(t, h, parent, "task", 1)
			h.model.push(yieldData("answer", "1"))
			_, err := (taskTool{t: parent}).Run(t.Context(), tool.Call{ID: "task-0", Args: jsontext.Value(args)}, tool.Env{})
			typed, ok := errors.AsType[*TaskModelError](err)
			if !ok || typed.Value != value || !strings.Contains(typed.Reason, "auto, low, medium, high, or xhigh") || h.model.count() != 0 {
				t.Fatalf("task %q: error %v, model requests %d; want typed effort rejection before launch", value, err, h.model.count())
			}
		})
	}
}

func TestScriptSpawnRetainsMaxEffort(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-child", Efforts: []string{"max"}}}, time.Time{})
	parent := h.start()
	seedSpawnCalls(t, h, parent, "script", 1)
	h.model.push(yieldData("answer", "1"))
	id, err := parent.StartChild(t.Context(), "script-0", TaskRequest{Prompt: "inspect", Model: "openai/gpt-child:max"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parent.ChildText(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	assertRequestModelAndEffort(t, h.model.request(0), "gpt-child", "max")
}
