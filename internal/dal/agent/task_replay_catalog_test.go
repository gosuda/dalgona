package agent

import (
	"encoding/json/jsontext"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/tool"
	model "github.com/gosuda/dalgona/llm"
)

func TestTaskCapDoesNotRejectRecordedYield(t *testing.T) {
	t.Parallel()
	for name, args := range map[string]string{
		"explicit": `{"prompt":"inspect","model":"openai/gpt-child","effort":"max"}`,
		"suffix":   `{"prompt":"inspect","model":"openai/gpt-child:max"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withCatalog(t))
			h.host.cacheModels("openai", []model.Model{{ID: "gpt-child", Efforts: []string{"max"}}}, time.Time{})
			parent := h.start()
			seedSpawnCalls(t, h, parent, "task", 1)
			h.model.push(yieldData("answer", `"recorded"`))
			call := tool.Call{ID: "task-0", Args: jsontext.Value(args)}
			req, err := parseTask(call.Args)
			if err != nil {
				t.Fatal(err)
			}
			initial, err := parent.spawnChild(t.Context(), call.ID, req)
			if err != nil || !initial.OK {
				t.Fatalf("initial task = %+v, %v", initial, err)
			}
			result, err := (taskTool{t: parent}).Run(t.Context(), call, tool.Env{})
			if err != nil || !result.OK || string(result.Output) != `{"data":"recorded"}` || h.model.count() != 1 {
				t.Fatalf("replayed task = %s, %v, requests = %d", result.Output, err, h.model.count())
			}
		})
	}
}

func TestLateEmptyCatalogCannotEvictNewAccount(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0001"); err != nil {
		t.Fatal(err)
	}
	old := h.host.catalogIdentity(t.Context(), "stub")
	clock := h.host.clock
	h.host.clock = func() time.Time {
		if err := h.cfg.Auth.SetAPIKey("stub", "sk-stub-test-key-0002"); err != nil {
			t.Fatal(err)
		}
		h.host.cacheModels("stub", []model.Model{{ID: "current"}}, time.Time{})
		return clock()
	}
	published := h.host.storeCatalog(t.Context(), "stub", old, nil)
	h.host.clock = clock
	if _, reason := h.host.mentionedModel(t.Context(), "", "stub/current"); reason != "" || published {
		t.Fatalf("current model visible = %t, stale result published = %t", reason == "", published)
	}
}
