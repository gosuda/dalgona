package advisor

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func sizedAdvice(size int) jsontext.Value {
	frame := `{"note":"","severity":"nit"}`
	return jsontext.Value(`{"note":"` + strings.Repeat("a", size-len(frame)) + `","severity":"nit"}`)
}

func TestAdviseRun_rejectsArgumentsOverTheInlineLimit(t *testing.T) {
	h := newHarness(t, nil)
	_, rt := h.start()
	run := adviseTool{a: rt.advisors[0]}
	over := sizedAdvice(event.MaxInlineBytes + 1)
	if len(over) != event.MaxInlineBytes+1 {
		t.Fatalf("fixture size = %d, want %d", len(over), event.MaxInlineBytes+1)
	}
	if _, err := run.Run(t.Context(), tool.Call{Args: over}, tool.Env{}); err == nil || err.Error() != "advise: note is too long" {
		t.Fatalf("Run(%d bytes) error = %v, want advise: note is too long", len(over), err)
	}
	at := sizedAdvice(event.MaxInlineBytes)
	result, err := run.Run(t.Context(), tool.Call{Args: at}, tool.Env{})
	if err != nil || string(result.Output) != string(VerdictAccepted) {
		t.Fatalf("Run(%d bytes) = %q, %v, want accepted", len(at), result.Output, err)
	}
}

func TestParseAdvice_modelArguments(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		args    string
		want    advice
		wantErr string
	}{
		{name: "object", args: `{"note":"check the loop","severity":"concern"}`, want: advice{note: "check the loop", severity: SeverityConcern}},
		{name: "unknown member is ignored", args: `{"extra":[1],"note":"x","severity":"blocker"}`, want: advice{note: "x", severity: SeverityBlocker}},
		{name: "numeric note reads as empty", args: `{"note":42,"severity":"nit"}`, want: advice{note: "", severity: SeverityNit}},
		{name: "array", args: `["note","nit"]`, wantErr: "advise: arguments must be an object"},
		{name: "string", args: `"note"`, wantErr: "advise: arguments must be an object"},
		{name: "missing severity", args: `{"note":"x"}`, wantErr: "advise: severity must be one of nit, concern, blocker"},
		{name: "unknown severity", args: `{"note":"x","severity":"major"}`, wantErr: "advise: severity must be one of nit, concern, blocker"},
		{name: "numeric severity", args: `{"note":"x","severity":3}`, wantErr: "advise: severity must be one of nit, concern, blocker"},
		{name: "empty", args: ``, wantErr: "advise: read arguments: "},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseAdvice(jsontext.Value(test.args))
			if test.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), test.wantErr) {
					t.Fatalf("parseAdvice(%s) error = %v, want %q", test.args, err, test.wantErr)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("parseAdvice(%s) = %+v, %v, want %+v", test.args, got, err, test.want)
			}
		})
	}
}
