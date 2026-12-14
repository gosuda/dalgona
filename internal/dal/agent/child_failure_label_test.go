package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	model "github.com/gosuda/dalgona/llm"
)

func childTaskError(t *testing.T, reply response) (*Thread, string) {
	t.Helper()
	h := newHarness(t, withCatalog(t), func(h *harness) { h.cfg.Config.Model = "openai/A" })
	h.host.cacheModels("openai", []model.Model{{ID: "B"}}, time.Time{})
	h.model.route = newChildScript(map[string][]response{"inspect": {reply}}).route
	h.model.push(calls(call{id: "task", name: "task", args: `{"prompt":"inspect","model":"openai/B"}`}), text("done"))
	parent := h.idleThread("delegate")
	output := callOutputs(h.model.request(h.model.count() - 1))["task"]
	children := h.host.loadedChildren(parent.ID())
	if len(children) != 1 {
		t.Fatalf("children = %d, output = %q", len(children), output)
	}
	parsed, err := parseYield([]byte(output))
	if err != nil || !parsed.IsError {
		t.Fatalf("expected task error, got %q", output)
	}
	return children[0], parsed.Error
}

func TestFailedChildNamesTurnModelSameProvider(t *testing.T) {
	t.Parallel()
	_, got := childTaskError(t, failing(400, `{"error":{"message":"openai request failed"}}`))
	if !strings.HasPrefix(got, "child turn failed: openai/B: ") || !strings.HasSuffix(got, "openai request failed") {
		t.Fatalf("task error = %q", got)
	}
}

func TestYieldedErrorNamesYieldingModel(t *testing.T) {
	t.Parallel()
	_, got := childTaskError(t, calls(call{id: "yield", name: "yield", args: `{"error":"openai/A was unavailable"}`}))
	if got != "openai/B: openai/A was unavailable" {
		t.Fatalf("yielded error = %q", got)
	}
}

func TestFailedNudgeUsesItsOwnTurnIdentity(t *testing.T) {
	t.Parallel()
	history := scanChild([]event.Seqd{
		{Event: event.AssistantMessage{TurnID: "first", Model: "p/C", Text: "first answer"}},
		{Event: event.TurnCompleted{TurnID: "first", Status: "completed"}},
		{Event: event.UserMessage{Verbatim: true, Text: yieldNudge}},
		{Event: event.TurnEffort{TurnID: "nudge", Model: "p/B"}},
		{Event: event.TurnCompleted{TurnID: "nudge", Status: statusFailed, Error: "boom"}},
	})
	if got := history.failure(); got != "child turn failed: p/B: boom" {
		t.Fatalf("nudge failure = %q", got)
	}
}

func TestGraphAndTaskCarryOneLabel(t *testing.T) {
	t.Parallel()
	child, got := childTaskError(t, failing(400, `{"error":{"message":"openai request failed"}}`))
	_, _, err := finalText(t.Context(), child)
	if err == nil || err.Error() != "agent: "+got || strings.Count(got, "openai/B: ") != 1 {
		t.Fatalf("graph error = %v, task error = %q", err, got)
	}
}

func TestUnrecordedTurnGetsNoGuessedModel(t *testing.T) {
	t.Parallel()
	history := scanChild([]event.Seqd{{Event: event.TurnCompleted{TurnID: "crash", Status: statusFailed, Error: "boom"}}})
	if got := history.failure(); got != "child turn failed: boom" {
		t.Fatalf("unrecorded failure = %q", got)
	}
}
