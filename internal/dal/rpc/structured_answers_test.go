package rpc

import (
	"bytes"
	"encoding/json/jsontext"
	"strings"
	"testing"
)

func TestStructuredAnswersPreserveSkipDismissalAndTypedData(t *testing.T) {
	for _, tc := range []struct {
		answers StructuredAnswers
		want    string
	}{
		{StructuredAnswers{}, `{"answers":{}}`},
		{StructuredAnswers{"q1": {}, "q2": {Note: "skip"}}, `{"answers":{"q1":{},"q2":{"note":"skip"}}}`},
		{
			StructuredAnswers{
				"q1": {Picks: []string{"o2", "o1"}, Other: "Disk", Note: "  ", OptionNotes: map[string]string{"o2": "e\u0301\n", "o1": "\ufffd"}},
				"q2": {Text: "3.0"},
			},
			`{"answers":{"q1":{"picks":["o2","o1"],"other":"Disk","note":"  ","optionNotes":{"o1":"\ufffd","o2":"e\u0301\n"}},"q2":{"text":"3.0"}}}`,
		},
	} {
		got, err := Marshal(tc.answers)
		if err != nil {
			t.Fatal(err)
		}
		want := jsontext.Value(tc.want)
		if err := want.Canonicalize(); err != nil {
			t.Fatal(err)
		}
		if err := got.Canonicalize(); err != nil || !bytes.Equal(got, want) {
			t.Errorf("answer changed meaning for batch of %d questions: %v", len(tc.answers), err)
		}
	}
}

func TestStructuredAnswersRejectUnaddressableOrInvalidData(t *testing.T) {
	invalid := []StructuredAnswers{
		{"q2": {}},
		{"q0": {}},
		{"one": {}},
		{"q1": {}, "q2": {}, "q3": {}, "q4": {}, "q5": {}},
		{"q1": {Picks: []string{"o0"}}},
		{"q1": {Picks: []string{"o7"}}},
		{"q1": {Picks: []string{"yes"}}},
		{"q1": {Picks: []string{"o1", "o1"}}},
		{"q1": {Picks: []string{"o1"}, Text: "Yes"}},
		{"q1": {Other: "Free", Text: "Free"}},
		{"q1": {Picks: []string{"o2"}, OptionNotes: map[string]string{"o1": "not picked"}}},
		{"q1": {Note: "bad\x00note"}},
		{"q1": {Other: "\xff"}},
		{"q1": {Text: strings.Repeat("界", 2001)}},
		{"q1": {Picks: []string{"o1"}, OptionNotes: map[string]string{"o1": strings.Repeat("界", 2001)}}},
	}
	for i, answers := range invalid {
		if raw, err := Marshal(answers); err == nil || len(raw) != 0 {
			t.Errorf("invalid batch %d produced a result instead of an error", i)
		}
	}
}
