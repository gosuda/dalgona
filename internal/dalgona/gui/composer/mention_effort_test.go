//go:build gui

package composer

import (
	"testing"

	"gioui.org/io/key"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestMentionOffersOnlyDelegableEfforts(t *testing.T) {
	h := idleHarness(t, Host{})
	h.view.endpoints = []state.EndpointView{{ID: testEndpoint, Models: []rpc.Model{{ID: "vendor/child", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "turbo"}, {ReasoningEffort: "high"}}}}}}
	h.typeText("@m:vendor/child:")
	h.wait(settleDelay)
	if !h.shows("vendor/child:high") || h.shows("vendor/child:turbo") {
		t.Fatal("picker did not show only the delegable effort")
	}
	h.press(key.NameTab, 0)
	if got := h.text(); got != "@vendor/child:high " {
		t.Fatalf("accepted %q", got)
	}
}

func TestMentionWarningRendered(t *testing.T) {
	h := idleHarness(t, Host{})
	const message = "@local/missing is not in the model catalog"
	h.view.threads[testThreadKey].Warning = message
	h.frame()
	if !h.shows(message) {
		t.Fatal("missing model notice in composer")
	}
}

func TestMentionRolePrecedesModels(t *testing.T) {
	h := idleHarness(t, Host{})
	h.view.endpoints = []state.EndpointView{{ID: testEndpoint, Models: []rpc.Model{{ID: "vendor/child"}}}}
	h.typeText("@m:")
	call := findMethodCall(intentsOf[state.Call](h), rpc.MethodPresetList)
	if call.ID == "" {
		t.Fatal("missing preset lookup")
	}
	h.view.calls[call.ID] = state.CallView{ID: call.ID, State: state.CallSucceeded, Result: []byte(`{"roles":{"advisor":{"role":"advisor","model":"vendor/mentor"}}}`)}
	h.frame()
	if !h.shows("vendor/mentor") {
		t.Fatal("missing role target")
	}
	h.press(key.NameTab, 0)
	if got := h.text(); got != "@advisor " {
		t.Fatalf("accepted %q", got)
	}
}
