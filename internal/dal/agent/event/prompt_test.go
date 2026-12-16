package event_test

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestPromptGenerationReferencesSurviveUpdates(t *testing.T) {
	t.Parallel()
	state, err := foldEvents(t,
		event.PromptBase{Generation: 1, Content: "frozen base"},
		event.MemoryUpdated{Generation: 1, Content: "old memory"},
		event.TurnStarted{TurnID: "t"},
		event.PromptBound{TurnID: "t", BaseGeneration: 1, MemoryGeneration: 1},
		event.PromptBase{Generation: 2, Content: "new base"},
		event.MemoryUpdated{Generation: 2, Content: "new memory"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if state.PromptBases[1] != "frozen base" || state.MemoryVersions[1] != "old memory" {
		t.Fatal("an open turn lost its referenced generations")
	}
	clone := state.Clone()
	clone.PromptBases[1] = "mutated clone"
	clone.MemoryVersions[1] = "mutated clone"
	delete(clone.PromptBindings, "t")
	if state.PromptBases[1] != "frozen base" || state.MemoryVersions[1] != "old memory" || state.PromptBindings["t"].TurnID != "t" {
		t.Fatal("cloned prompt state aliases the original")
	}
}

func TestPromptFoldRejectsUnknownAndChangedBindings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		tail []event.Event
	}{
		{name: "base gap", tail: []event.Event{event.PromptBase{Generation: 3, Content: "gap"}}},
		{name: "memory gap", tail: []event.Event{event.MemoryUpdated{Generation: 2, Content: "gap"}}},
		{name: "unknown base", tail: []event.Event{event.PromptBound{TurnID: "t", BaseGeneration: 2}}},
		{name: "unknown memory", tail: []event.Event{event.PromptBound{TurnID: "t", BaseGeneration: 1, MemoryGeneration: 1}}},
		{name: "changed binding", tail: []event.Event{
			event.PromptBound{TurnID: "t", BaseGeneration: 1},
			event.MemoryUpdated{Generation: 1, Content: "new"},
			event.PromptBound{TurnID: "t", BaseGeneration: 1, MemoryGeneration: 1},
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			prefix := []event.Event{event.PromptBase{Generation: 1, Content: "base"}, event.TurnStarted{TurnID: "t"}}
			if _, err := foldEvents(t, append(prefix, test.tail...)...); err == nil {
				t.Fatal("invalid generation reference was accepted")
			}
		})
	}
	if _, err := foldEvents(t, event.PromptBase{Generation: 1, Content: "base"}, event.TurnStarted{TurnID: "t"},
		event.PromptBound{TurnID: "t", BaseGeneration: 1}, event.PromptBound{TurnID: "t", BaseGeneration: 1}); err != nil {
		t.Fatalf("identical binding with empty memory was rejected: %v", err)
	}
}

func TestPromptContentValidation(t *testing.T) {
	t.Parallel()
	const mebibyte, memoryLimit = 1048576, 262144
	cases := []struct {
		name    string
		kind    string
		content string
		valid   bool
	}{
		{name: "base text", kind: "prompt.base", content: "base", valid: true},
		{name: "base at 1 MiB", kind: "prompt.base", content: strings.Repeat("a", mebibyte), valid: true},
		{name: "base with outer white space", kind: "prompt.base", content: " base\n", valid: true},
		{name: "base empty", kind: "prompt.base", content: ""},
		{name: "base above 1 MiB", kind: "prompt.base", content: strings.Repeat("a", mebibyte+1)},
		{name: "base invalid UTF-8", kind: "prompt.base", content: "a\xffb"},
		{name: "memory text", kind: "memory.updated", content: "note", valid: true},
		{name: "memory empty", kind: "memory.updated", content: "", valid: true},
		{name: "memory at 256 KiB", kind: "memory.updated", content: strings.Repeat("a", memoryLimit), valid: true},
		{name: "memory inner white space", kind: "memory.updated", content: "a \n b", valid: true},
		{name: "memory above 256 KiB", kind: "memory.updated", content: strings.Repeat("a", memoryLimit+1)},
		{name: "memory invalid UTF-8", kind: "memory.updated", content: "a\xffb"},
		{name: "memory leading space", kind: "memory.updated", content: " note"},
		{name: "memory trailing newline", kind: "memory.updated", content: "note\n"},
		{name: "memory only white space", kind: "memory.updated", content: "\t"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var value event.Event = event.PromptBase{Generation: 1, Content: test.content}
			if test.kind == "memory.updated" {
				value = event.MemoryUpdated{Generation: 1, Content: test.content}
			}
			if err := value.Validate(); (err == nil) != test.valid {
				t.Fatalf("Validate err = %v, want valid = %v", err, test.valid)
			}
			if utf8.ValidString(test.content) {
				requirePromptDecode(t, value, test.content, test.valid)
			}
		})
	}
}

func requirePromptDecode(t *testing.T, value event.Event, content string, valid bool) {
	t.Helper()
	quoted, err := jsontext.AppendQuote(nil, content)
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"type":"` + value.Type() + `","generation":1,"content":` + string(quoted) + `}`
	decoded, err := event.Decode([]byte(raw))
	if (err == nil) != valid {
		t.Fatalf("Decode err = %v, want valid = %v", err, valid)
	}
	if valid && decoded != value {
		t.Fatalf("Decode = %#v, want %#v", decoded, value)
	}
}

func TestPromptDecodeRejectsInvalidUTF8Content(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"prompt.base", "memory.updated"} {
		raw := []byte(`{"type":"` + kind + `","generation":1,"content":"a` + "\xff" + `b"}`)
		if _, err := event.Decode(raw); err == nil {
			t.Fatalf("%s with invalid UTF-8 content decoded", kind)
		}
	}
}
