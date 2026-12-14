package rpc

import (
	"encoding/json/jsontext"
	"testing"
)

func TestDeciderWirePreservesAutomaticResetAndFailureState(t *testing.T) {
	assertWireRoundtrip(t, DeciderSetParams{}, `"spec":""`)
	assertWireRoundtrip(t, DeciderCheckParams{}, `"spec":""`)
	assertWireRoundtrip(t, DeciderListResponse{
		Resolved:   "llm:smol",
		Candidates: []DeciderCandidate{{Spec: "decisions:typesafe/jev-latest", Provider: "typesafe", Label: "TypeSafe"}},
	}, `"selected":""`, `"authenticated":false`)
	assertWireRoundtrip(t, DeciderCheckResponse{Model: "jev-latest", Error: &DeciderCheckError{Kind: "rate", Message: "Try again later"}}, `"ok":false`, `"elapsedMs":0`)
	assertWireRoundtrip(t, DeciderCheckResponse{OK: true, Model: "jev-latest"}, `"error":null`)
}

func TestDeciderCheckSchemaRejectsContradictoryStates(t *testing.T) {
	for _, raw := range []jsontext.Value{
		jsontext.Value(`{"ok":false,"model":"x","elapsedMs":1,"error":null}`),
		jsontext.Value(`{"ok":true,"model":"x","elapsedMs":1,"error":{"kind":"network","message":"Failed"}}`),
		jsontext.Value(`{"ok":false,"model":"x","elapsedMs":1,"error":{"kind":"other","message":"Failed"}}`),
	} {
		if err := validateDalgona(t, "dalgona.decider.check.result.json", raw); err == nil {
			t.Fatalf("accepted invalid result: %s", raw)
		}
	}
}
