package agent

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
)

func TestRecoveredYieldSurvivesChildModelRemoval(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withCatalog(t))
	effortCatalog(h)
	parent := h.start()
	seedSpawnCalls(t, h, parent, "work", 1)
	h.model.push(yieldData("answer", `"recorded"`))
	req := TaskRequest{Prompt: "compute", Model: "openai/gpt-child"}
	if result, err := parent.spawnChild(t.Context(), "work-0", req); err != nil || !result.OK {
		t.Fatalf("initial task = %+v, %v", result, err)
	}
	h.host.cacheModels("openai", []model.Model{{ID: "gpt-test"}}, time.Time{})
	assertTaskModelRejected(t, parent, req.Model, "not in the model catalog")
	result, err := parent.spawnChild(t.Context(), "work-0", req)
	if err != nil || !result.OK || string(result.Output) != `{"data":"recorded"}` {
		t.Fatalf("recovered yield = %s, %v", result.Output, err)
	}
}
