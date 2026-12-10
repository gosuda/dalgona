package model_test

import (
	"encoding/json/jsontext"
	"regexp"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
)

func TestClampEffortRespectsCeilingAndOrder(t *testing.T) {
	t.Parallel()
	cases := []struct {
		requested string
		supported []string
		want      string
	}{
		{"high", []string{"low", "medium", "high"}, "high"},
		{"max", []string{"low", "medium", "high"}, "high"},
		{"xhigh", []string{"low", "medium"}, "medium"},
		{"minimal", []string{"low", "high"}, ""},
		{"default", []string{"low", "high"}, ""},
		{"", []string{"low", "high"}, ""},
		{"high", nil, ""},
		{"custom-unknown", []string{"low", "high"}, ""},
	}
	for _, tc := range cases {
		if got := model.ClampEffort(tc.requested, tc.supported); got != tc.want {
			t.Errorf("ClampEffort(%q, %v) = %q, want %q", tc.requested, tc.supported, got, tc.want)
		}
	}
}

func TestProjectMessagesPreservesJournalStripsForeignSignaturesAndBijectsIDs(t *testing.T) {
	t.Parallel()
	longBase := strings.Repeat("a", 64)
	idA := longBase + ":1"
	idB := longBase + ":2"
	idSpecial := "call/foo:bar baz!"
	original := []model.Message{
		{
			Role:      "assistant",
			Reasoning: "internal thought",
			Text:      "running tools",
			ToolCalls: []model.ToolCall{
				{ID: idA, Name: "read", Args: jsontext.Value(`{}`), Signature: "sig-anthropic-1", RedactedThinking: []string{"redacted-blob"}},
				{ID: idB, Name: "read", Args: jsontext.Value(`{}`), Signature: "sig-anthropic-2"},
				{ID: idSpecial, Name: "exec", Args: jsontext.Value(`{}`)},
			},
		},
		{
			Role: "user",
			ToolResults: []model.ToolResult{
				{ID: idA, Name: "read", Output: jsontext.Value(`"ok-a"`)},
				{ID: idB, Name: "read", Output: jsontext.Value(`"ok-b"`)},
				{ID: idSpecial, Name: "exec", Output: jsontext.Value(`"ok-s"`)},
			},
		},
	}

	projected := model.ProjectMessages(original, "anthropic-messages", "openai-responses")
	if original[0].ToolCalls[0].Signature != "sig-anthropic-1" || len(original[0].ToolCalls[0].RedactedThinking) != 1 || original[0].ToolCalls[0].ID != idA {
		t.Fatalf("ProjectMessages mutated caller journal slice: %+v", original[0].ToolCalls[0])
	}
	checkProjectedToolBijection(t, projected)
	sameWire := model.ProjectMessages(original, "anthropic-messages", "anthropic-messages")
	if sameWire[0].ToolCalls[0].Signature != "sig-anthropic-1" || len(sameWire[0].ToolCalls[0].RedactedThinking) != 1 {
		t.Fatalf("same-wire projection dropped signatures: %+v", sameWire[0].ToolCalls[0])
	}
}

func checkProjectedToolBijection(t *testing.T, projected []model.Message) {
	t.Helper()
	validPattern := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	seen := map[string]bool{}
	for i, call := range projected[0].ToolCalls {
		if call.Signature != "" || len(call.RedactedThinking) != 0 {
			t.Fatalf("cross-wire call %d kept foreign signature/redacted: %+v", i, call)
		}
		if !validPattern.MatchString(call.ID) || seen[call.ID] {
			t.Fatalf("invalid or colliding projected call ID %q", call.ID)
		}
		seen[call.ID] = true
		if projected[1].ToolResults[i].ID != call.ID {
			t.Fatalf("tool result %d ID %q != call ID %q", i, projected[1].ToolResults[i].ID, call.ID)
		}
	}
}
