//go:build gui

package composer

import (
	"testing"

	"gioui.org/io/key"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func rolePicker(t *testing.T, text string) *harness {
	h := idleHarness(t, Host{})
	h.view.endpoints = []state.EndpointView{{ID: testEndpoint, Live: true, Settings: []rpc.Setting{{Key: "approval"}}, Models: []rpc.Model{{ID: "vendor/child"}}}}
	h.typeText(text)
	return h
}

func roleRequest(t *testing.T, h *harness, index int) state.CallID {
	t.Helper()
	for _, call := range intentsOf[state.Call](h) {
		if call.Method != rpc.MethodPresetList {
			continue
		}
		if index == 0 {
			return call.ID
		}
		index--
	}
	t.Fatal("missing fresh role lookup")
	return ""
}

func replyAdvisor(t *testing.T, h *harness, id state.CallID, model string) {
	t.Helper()
	raw, err := rpc.Marshal(rpc.PresetListResult{Roles: map[string]rpc.RoleOverrideState{rpc.PresetRoleAdvisor: {Model: model}}})
	if err != nil {
		t.Fatal(err)
	}
	h.view.calls[id] = state.CallView{ID: id, State: state.CallSucceeded, Result: raw}
	h.frame()
}

func TestRoleLookupOwnsEnterAndTabUntilReply(t *testing.T) {
	for _, tc := range []struct {
		text  string
		press key.Name
	}{{"Review this @m:advisor", key.NameReturn}, {"Review this @m:", key.NameTab}} {
		t.Run(tc.text, func(t *testing.T) {
			h := rolePicker(t, tc.text)
			id := roleRequest(t, h, 0)
			h.press(tc.press, 0)
			if len(intentsOf[state.Send](h)) != 0 || h.text() != tc.text {
				t.Fatalf("unfinished selector sent or replaced: %q", h.text())
			}
			if !h.showsPrefix("Loading") {
				t.Fatal("missing role loading status")
			}
			replyAdvisor(t, h, id, "vendor/child")
			h.press(tc.press, 0)
			if h.text() != "Review this @advisor " || len(intentsOf[state.Send](h)) != 0 {
				t.Fatalf("role was not accepted: %q", h.text())
			}
		})
	}
}

func TestRoleRefreshDropsObsoleteTargets(t *testing.T) {
	for _, order := range []string{"loaded", "old first", "new first", "reconnect"} {
		t.Run(order, func(t *testing.T) {
			checkRoleRefresh(t, order)
		})
	}
}

func refreshFromOtherWindow(h *harness, order string) {
	other := roleWindow("w2", testThread, h.view)
	if order == "reconnect" {
		other.view.endpoints[0].Link.Generation++
	} else {
		other.view.endpoints[0].Settings = []rpc.Setting{{Key: "approval"}}
	}
	h.frame()
}

func checkRoleRefresh(t *testing.T, order string) {
	h := rolePicker(t, "@m:")
	old := roleRequest(t, h, 0)
	if order == "loaded" {
		replyAdvisor(t, h, old, "vendor/old")
		if !h.shows("vendor/old") {
			t.Fatal("initial target missing")
		}
	}
	refreshFromOtherWindow(h, order)
	if h.shows("vendor/old") {
		t.Fatal("obsolete role remained after settings refresh")
	}
	fresh := roleRequest(t, h, 1)
	h.typeText("adv")
	if order == "old first" {
		replyAdvisor(t, h, old, "vendor/old")
		if h.shows("vendor/old") {
			t.Fatal("obsolete reply won")
		}
	}
	replyAdvisor(t, h, fresh, "vendor/new")
	if order == "new first" {
		replyAdvisor(t, h, old, "vendor/old")
	}
	if !h.shows("vendor/new") || h.shows("vendor/old") {
		t.Fatal("latest target lost")
	}
}

func TestRoleRefreshPrecedesSameFrameEnter(t *testing.T) {
	h := rolePicker(t, "@m:adv")
	replyAdvisor(t, h, roleRequest(t, h, 0), "vendor/old")
	h.view.endpoints[0].Settings = []rpc.Setting{{Key: "approval"}}
	h.press(key.NameReturn, 0)
	if h.text() != "@m:adv" || len(intentsOf[state.Send](h)) != 0 {
		t.Fatalf("accepted stale role during refresh: %q", h.text())
	}
	replyAdvisor(t, h, roleRequest(t, h, 1), "vendor/new")
	h.press(key.NameReturn, 0)
	if h.text() != "@advisor " {
		t.Fatalf("fresh role not accepted: %q", h.text())
	}
}

func TestRoleFailureKeepsDraftAndOffersRetry(t *testing.T) {
	for _, phase := range []state.CallState{state.CallFailed, state.CallSucceeded} {
		h := rolePicker(t, "@m:adv")
		id := roleRequest(t, h, 0)
		h.view.calls[id] = state.CallView{ID: id, State: phase, Result: []byte(`{`)}
		h.frame()
		h.press(key.NameReturn, 0)
		if !h.shows("Could not load roles. Press Escape and edit the mention to retry.") || len(intentsOf[state.Send](h)) != 0 || len(intentsOf[state.Call](h)) != 1 {
			t.Fatal("failed lookup lacked retry guidance or sent the draft")
		}
		h.press(key.NameEscape, 0)
		h.typeText("i")
		replyAdvisor(t, h, roleRequest(t, h, 1), "vendor/new")
		if !h.shows("vendor/new") {
			t.Fatal("retry did not recover")
		}
	}
}
