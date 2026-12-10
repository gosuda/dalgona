package orchestrate_test

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

const formatPlugin = "def check(ctx, event):\n    return {'context': 'checked ' + event['tool'] + ' ' + event['call_id']}\non('tool_result', check)\n"

func withFormatHook(t *testing.T) func(*hostHarness) {
	return func(h *hostHarness) {
		h.scripts.Plugins = loadPlugins(t, map[string]string{"fmt.star": formatPlugin})
		h.scripts.Core.Mode = config.ToolModeNormal
	}
}

func hookNotes(events []event.Seqd) []event.AdvisorNote {
	var notes []event.AdvisorNote
	for _, item := range events {
		if note, ok := item.Event.(event.AdvisorNote); ok {
			notes = append(notes, note)
		}
	}
	return notes
}

func TestToolResultHookContextReachesTheModel(t *testing.T) {
	t.Parallel()
	h := newHostHarness(t, withFormatHook(t))
	h.model.push(toolCallReply("x", "exec", `{"command":"echo hi"}`), textReply("done"))
	events := h.idle(h.run("run it"))
	notes := hookNotes(events)
	if len(notes) != 1 || notes[0].Advisor != "hook:fmt.star:check" || notes[0].Note != "checked exec x" || notes[0].Severity != "concern" || notes[0].Delivery != "steer" {
		t.Fatalf("hook notes = %+v", notes)
	}
	if body := h.model.body(1); !strings.Contains(body, "hook:fmt.star:check") || !strings.Contains(body, "checked exec x") {
		t.Fatalf("the next model request holds no hook context: %s", body)
	}
	if got := outputs(events)["x"].Output; strings.Contains(got, "checked") {
		t.Fatalf("the hook changed the call output: %s", got)
	}
}

func TestToolResultHookRunsForANestedCall(t *testing.T) {
	t.Parallel()
	h := newHostHarness(t, withFormatHook(t))
	h.model.push(evalCallReply("tools.exec(command = \"echo hi\")"), textReply("done"))
	notes := hookNotes(h.idle(h.run("run the cell")))
	texts := make([]string, len(notes))
	for i, note := range notes {
		texts[i] = note.Note
	}
	if strings.Join(texts, "|") != "checked exec e/1|checked eval e" {
		t.Fatalf("hook notes = %q", texts)
	}
}
