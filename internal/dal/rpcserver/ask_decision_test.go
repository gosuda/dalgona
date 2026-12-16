package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

type labelNote struct {
	Label string `json:"label"`
	Note  string `json:"note"`
}

type modelDecision struct {
	Selected    []string    `json:"selected"`
	OptionNotes []labelNote `json:"optionNotes"`
	Status      string      `json:"status"`
	Note        string      `json:"note"`
	Text        string      `json:"text"`
}

type modelDecisions struct {
	Outcome  string                   `json:"outcome"`
	Answers  map[string]modelDecision `json:"answers"`
	Defaults map[string]modelDecision `json:"defaults"`
}

func checkModelDecisions(t *testing.T, output []byte, want modelDecisions) {
	t.Helper()
	var got modelDecisions
	if err := json.Unmarshal(output, &got, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("invalid decision result %s: %v", output, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decisions = %+v, want %+v", got, want)
	}
}

type selectionSubset struct {
	picks, notes string
	selected     []string
	attached     []labelNote
}

func TestStructuredAskSubsetsKeepNotesInOfferOrder(t *testing.T) {
	questions := []asktool.Question{{MultiSelect: true, Options: []asktool.Option{{Label: "A"}, {Label: "B", Recommended: true}, {Label: "C"}}}}
	a, b, c := labelNote{"A", "alpha"}, labelNote{"B", "beta"}, labelNote{"C", "gamma"}
	subsets := []selectionSubset{
		{`[]`, `{}`, nil, nil},
		{`["o1"]`, `{"o1":"alpha"}`, []string{"A"}, []labelNote{a}},
		{`["o2"]`, `{"o2":"beta"}`, []string{"B"}, []labelNote{b}},
		{`["o3"]`, `{"o3":"gamma"}`, []string{"C"}, []labelNote{c}},
		{`["o2","o1"]`, `{"o2":"beta","o1":"alpha"}`, []string{"A", "B"}, []labelNote{a, b}},
		{`["o3","o1"]`, `{"o3":"gamma","o1":"alpha"}`, []string{"A", "C"}, []labelNote{a, c}},
		{`["o3","o2"]`, `{"o3":"gamma","o2":"beta"}`, []string{"B", "C"}, []labelNote{b, c}},
		{`["o3","o2","o1"]`, `{"o3":"gamma","o2":"beta","o1":"alpha"}`, []string{"A", "B", "C"}, []labelNote{a, b, c}},
	}
	for _, picked := range subsets {
		for _, noted := range subsets {
			checkSelectionSubset(t, questions, picked, noted)
		}
	}
}

func checkSelectionSubset(t *testing.T, questions []asktool.Question, picked, noted selectionSubset) {
	t.Helper()
	raw := `{"answers":{"q1":{"picks":` + picked.picks + `,"optionNotes":` + noted.notes + `,"note":"  keep  "}}}`
	reply, problem := readDecisions(questions, jsontext.Value(raw))
	if slices.ContainsFunc(noted.attached, func(n labelNote) bool { return !slices.Contains(picked.selected, n.Label) }) {
		if problem == nil || problem.field != "answers.q1.optionNotes" {
			t.Fatalf("orphaned note in %s: correction = %#v", raw, problem)
		}
		return
	}
	if problem != nil {
		t.Fatalf("valid subset %s: %v", raw, problem)
	}
	want := modelDecision{Selected: picked.selected, OptionNotes: noted.attached, Note: "  keep  "}
	if len(picked.selected) == 0 {
		want.Status = "skipped"
	}
	checkModelDecisions(t, asktool.Format(questions, reply).Output, modelDecisions{Outcome: "answered", Answers: map[string]modelDecision{"q1": want}})
}

func expectedOptionNote(value string) (string, bool) {
	var note string
	valid := jsontext.Value(value).Kind() == '"' && json.Unmarshal([]byte(value), &note) == nil && utf8.RuneCountInString(note) <= 2000 && !strings.ContainsRune(note, 0)
	return note, valid
}

func FuzzStructuredAskNotePreservesScalars(f *testing.F) {
	for _, value := range []string{`"\ud83d\ude00"`, `"\ud800"`, `"\udc00"`, `"\ufffd"`, `"\u0000"`, `"\r\n\u001b[31"`, `null`, `"truncated`, `"` + strings.Repeat("界", 2000) + `"`, `"` + strings.Repeat("界", 2001) + `"`} {
		f.Add(value)
	}
	f.Add(`""}}}}`)
	questions := testQuestionList()
	f.Fuzz(func(t *testing.T, value string) {
		if !jsontext.Value(value).IsValid() {
			quoted, err := jsontext.AppendQuote(nil, value)
			if err != nil {
				return
			}
			value = string(quoted)
		}
		raw := jsontext.Value(`{"answers":{"q1":{"picks":["o1"],"optionNotes":{"o1":` + value + `}}}}`)
		note, valid := expectedOptionNote(value)
		valid = valid && len(raw) <= 1<<20
		reply, problem := readDecisions(questions, raw)
		if valid != (problem == nil) {
			t.Fatalf("valid = %v, correction = %#v", valid, problem)
		}
		if valid && reply.Decisions[0].OptionNotes["o1"] != note {
			t.Fatal("accepted note changed during decoding")
		}
	})
}
