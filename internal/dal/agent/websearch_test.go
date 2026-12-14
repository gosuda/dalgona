package agent

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestWebSearchUsesServingModelWithoutHistory(t *testing.T) {
	t.Setenv("DALGONA_WEBSEARCH_URL", "http://127.0.0.1:1/")
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(calls(call{id: "lookup", name: "websearch", args: `{"query":"public query"}`}), response{body: `data: {"type":"response.output_item.done","item":{"type":"web_search_call","action":{"sources":[{"url":"https://example.org/page","title":"Result"}]}}}

`}, text("finished"))
	thread := h.start()
	h.submit(thread, "private thread context")
	h.waitIdle(thread)
	result := completedOutputs(h.events(thread.ID()))["lookup"]
	if !result.OK || !strings.Contains(result.Output, "https://example.org/page") {
		t.Fatalf("no native source: %+v", result)
	}
	h.model.mu.Lock()
	defer h.model.mu.Unlock()
	body := string(h.model.requests[1])
	if strings.Contains(body, "private thread context") || !strings.Contains(body, "public query") || !strings.Contains(body, `"model":"gpt-test"`) || strings.Contains(body, `"type":"function"`) {
		t.Fatalf("side request: %s", body)
	}
}
