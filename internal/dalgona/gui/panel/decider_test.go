//go:build gui

package panel

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func TestDeciderAutomaticSmolAcceptsConcreteModel(t *testing.T) {
	h := openDecider(t, "")
	h.click("Decider · Automatic · Smol · Not checked")
	h.answer(h.call(rpc.MethodDeciderCheck), rpc.DeciderCheckResponse{OK: true, Model: "local/tiny"})
	h.want("Automatic · Smol · Checking")
	h.answer(h.call(rpc.MethodDeciderList), deciderOptions(""))
	h.want("Automatic · Smol · Ready")
	if len(h.announced) == 0 {
		t.Fatal("no announcements")
	}
	if got := h.announced[len(h.announced)-1].Text; got != "Automatic · Smol · Ready" {
		t.Fatalf("last announcement = %q, want %q", got, "Automatic · Smol · Ready")
	}
}

func TestDeciderChangedSelectionInvalidatesCheckEvenWithSameResolution(t *testing.T) {
	h := openDecider(t, "")
	h.click("Decider · Automatic · Smol · Not checked")
	check := h.call(rpc.MethodDeciderCheck)
	h.answer(h.call(rpc.MethodDeciderList), deciderOptions("llm:smol"))
	h.answer(check, rpc.DeciderCheckResponse{OK: true, Model: "smol"})
	h.want("Decider · Smol · Not checked")
	h.reject("Ready", "Automatic · Smol")
}

func TestDeciderAutomaticTimeoutKeepsAccessibleFailure(t *testing.T) {
	h := openDecider(t, "")
	h.click("Decider · Automatic · Smol · Not checked")
	const reason = "check timed out"
	h.answer(h.call(rpc.MethodDeciderCheck), rpc.DeciderCheckResponse{Error: &rpc.DeciderCheckError{Kind: "timeout", Message: reason}})
	h.answer(h.call(rpc.MethodDeciderList), deciderOptions(""))
	if n, ok := h.button("Decider · Automatic · Smol · Unavailable"); !ok || n.Desc.Description != reason {
		t.Fatalf("automatic timeout lost its accessible reason: %+v", n.Desc)
	}
	h.want(reason)
}

func TestDeciderChangedResolutionCannotClaimReadyOrSignIn(t *testing.T) {
	for _, reply := range []rpc.DeciderCheckResponse{{OK: true, Model: "gpt-6-luna"}, {Model: "openai/gpt-6-luna", Error: &rpc.DeciderCheckError{Kind: "signin", Message: "expired"}}} {
		h := openDecider(t, "")
		list := deciderOptions("")
		list.Resolved = deciderRoute
		h.open(shell.Route{Panel: "preset", Thread: threadB})
		h.answer(h.call(rpc.MethodDeciderList), list)
		h.take()
		h.click("Decider · Automatic · OpenRouter Jev · Not checked")
		check := h.call(rpc.MethodDeciderCheck)
		list.Resolved = list.Candidates[1].Spec
		list.Candidates[1].Authenticated = reply.OK
		h.answer(h.call(rpc.MethodDeciderList), list)
		h.answer(check, reply)
		h.want("Automatic · Luna")
		h.reject("Ready", "Sign in with /login openrouter")
	}
}

func TestDeciderAutomaticEarlySuccessCannotAnnounceChangedResolution(t *testing.T) {
	h := openDecider(t, "")
	h.click("Decider · Automatic · Smol · Not checked")
	h.answer(h.call(rpc.MethodDeciderCheck), rpc.DeciderCheckResponse{OK: true, Model: "typesafe/jev-1.14"})
	list := deciderOptions("")
	list.Resolved = deciderRoute
	h.answer(h.call(rpc.MethodDeciderList), list)
	h.want("Automatic · OpenRouter Jev · Not checked")
	for _, a := range h.announced {
		if strings.Contains(a.Text, "Ready") {
			t.Fatalf("announced unconfirmed resolution: %s", a.Text)
		}
	}
}

func TestDeciderAutomaticFailedListDiscardsEarlySuccess(t *testing.T) {
	h := openDecider(t, "")
	h.click("Decider · Automatic · Smol · Not checked")
	h.answer(h.call(rpc.MethodDeciderCheck), rpc.DeciderCheckResponse{OK: true, Model: "typesafe/jev-1.14"})
	h.fail(h.call(rpc.MethodDeciderList), "confirmation failed")
	h.want("confirmation failed", "Automatic · Smol · Not checked")
	h.reject("Ready")
}
