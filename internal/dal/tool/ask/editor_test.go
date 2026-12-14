package ask

import (
	"strings"
	"testing"
)

func TestEditorContract(t *testing.T) {
	const start = `{"questions":[{"header":"H","question":"Q",`
	const pair = `"options":[{"label":"Yes","description":"y"},{"label":"No","description":"n"}]`
	for _, fields := range []string{
		`"input":"range","min":1`, `"input":"range","min":2,"max":2`, `"input":"number","value":"01"`, `"input":"number","min":0,"value":"-1"`, `"input":"number","max":1e500`, `"input":"date","value":"2025-02-29"`, `"input":"text","min":0`, `"input":"unknown"`, `"input":"boolean"`, `"input":"boolean","multi_select":true,` + pair, `"input":"boolean",` + pair + `},{"header":"H","question":"Q2"`, `"value":"",` + pair, `"placeholder":"` + strings.Repeat("a", 81) + `"`, `"context":"` + strings.Repeat(`\n`, 40) + `"`, `"value":"` + strings.Repeat("界", 2001) + `"`, strings.ReplaceAll(pair, `"label"`, `"recommended":true,"label"`),
	} {
		if _, err := Parse([]byte(start + fields + `}]}`)); err == nil {
			t.Errorf("accepted %.100s", fields)
		}
	}
	questions, err := Parse([]byte(start + `"input":"boolean",` + pair + `},{"header":"B","question":"Q2","input":"boolean",` + strings.Replace(pair, `"label":"No"`, `"label":"No","recommended":true`, 1) + `}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := Format(questions, Reply{Outcome: OutcomeTimedOut})
	if string(got.Output) != `{"outcome":"timed_out","defaults":{"q1":{"status":"no answer"},"q2":{"verdict":false}}}` {
		t.Fatalf("unsafe verdict: %s", got.Output)
	}
}

func TestEditorTimeoutDoesNotInferDefaults(t *testing.T) {
	const options = `"options":[{"label":"Allow","description":"Proceed"},{"label":"Deny","description":"Stop"}]`
	for _, fields := range []string{
		options,
		`"multi_select":true,` + options,
		`"input":"text","placeholder":"Proceed"`,
		`"input":"range","min":1,"max":10`,
	} {
		questions, err := Parse([]byte(`{"questions":[{"header":"H","question":"Q",` + fields + `}]}`))
		if err != nil {
			t.Fatalf("%s: %v", fields, err)
		}
		got := Format(questions, Reply{Outcome: OutcomeTimedOut})
		if string(got.Output) != `{"outcome":"timed_out","defaults":{"q1":{"status":"no answer"}}}` {
			t.Errorf("inferred default for %s: %s", fields, got.Output)
		}
	}
}
