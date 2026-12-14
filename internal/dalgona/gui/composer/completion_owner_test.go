//go:build gui

package composer

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestRoleCompletionCannotConsumeAnotherWindowsReply(t *testing.T) {
	for _, thread := range []string{testThread, "other"} {
		for _, first := range []int{0, 1} {
			checkRoleReplies(t, thread, first)
		}
	}
}

func checkRoleReplies(t *testing.T, thread string, first int) {
	t.Helper()
	view := newFakeView()
	a, b := roleWindow(testWindow, testThread, view), roleWindow("w2", thread, view)
	windows := []*harness{a, b}
	var popups [2]completion
	for i, h := range windows {
		popups[i].loadRoles(h.dock, h.env)
	}
	for _, i := range []int{first, 1 - first} {
		h := windows[i]
		call, ok := h.intents[0].(state.Call)
		if !ok {
			t.Fatalf("expected role lookup, got %T", h.intents[0])
		}
		model := string(h.env.Window) + "/" + h.env.Thread.Thread
		raw, err := rpc.Marshal(rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{rpc.PresetRoleDefault: {Model: model}}})
		if err != nil {
			t.Fatal(err)
		}
		a.view.calls[call.ID] = state.CallView{ID: call.ID, Endpoint: call.Endpoint, State: state.CallSucceeded, Result: raw}
		for j, window := range windows {
			popups[j].loadRoles(window.dock, window.env)
		}
		if len(popups[i].roles) != 1 || popups[i].roles[0].Fields[1] != model {
			t.Fatalf("window %s consumed another window's roles: %v", h.env.Window, popups[i].roles)
		}
	}
}

func roleWindow(id state.WindowID, thread string, view *fakeView) *harness {
	h := &harness{dock: new(Dock), view: view}
	h.env.Window, h.env.Thread, h.env.view = id, state.ThreadKey{Endpoint: testEndpoint, Thread: thread}, view
	h.env.Submit = func(i state.Intent) { h.intents = append(h.intents, i) }
	return h
}
