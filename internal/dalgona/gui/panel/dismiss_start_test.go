//go:build gui

package panel

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestDismissedStartPreservesResultForState(t *testing.T) {
	h := newThreadHarness(t, threadB)
	h.click("Start thread")
	checkDismissedStart(t, h, h.call("thread/start"))
}

func TestDismissedForkPreservesResultForState(t *testing.T) {
	h := threadPanel(t, "fork", "")
	h.loadTree(sampleTurns)
	h.choose("second Active")
	h.click("Fork here")
	checkDismissedStart(t, h, h.call("thread/fork"))
}

func checkDismissedStart(t *testing.T, h *harness, call state.Call) {
	t.Helper()
	h.running(call)
	h.take()
	h.press(key.NameEscape, 0)
	h.open(shell.Route{Panel: "new", Thread: threadA})
	for _, cancel := range submitted[state.CancelCall](h.take()) {
		if cancel.ID == call.ID {
			t.Fatalf("dismissal discarded the pending %s result", call.Method)
		}
	}
	h.answer(call, rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "late"}})
	if h.closed != 1 || len(h.navigated) != 0 || h.selected() != "local Connected" {
		t.Fatalf("late result affected replacement panel: closed %d, navigation %v, selection %q", h.closed, h.navigated, h.selected())
	}
}
