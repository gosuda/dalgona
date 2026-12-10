package rewrite

import (
	"reflect"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func mustTemplate(t *testing.T, text string) template {
	t.Helper()
	tmpl, err := parseTemplate(text)
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func TestEditsOfRefusesAbsentTarget(t *testing.T) {
	env := setup(t, map[string]string{"a.go": "package a\n\nvar v = 1\n"})
	pattern := "[(function_declaration name: (identifier) @name) (var_spec name: (identifier) @other)]"
	wantErr(t, env, goCall(pattern, "name", "X"), "rewrite: target name is not in the match at line 3")
}

func TestEditsOfRefusesZeroWidthTarget(t *testing.T) {
	groups := []group{{line: 3, spans: map[string]span{"name": {start: 5, end: 5}}}}
	_, err := editsOf("a.go", []byte("0123456789"), groups, "name", mustTemplate(t, "X"))
	if err == nil || err.Error() != "rewrite: target name has zero width at line 3" {
		t.Fatalf("editsOf error = %v", err)
	}
}

func TestEditsOfRefusesAbsentCapture(t *testing.T) {
	env := setup(t, map[string]string{"a.go": "package a\n\nfunc F() {}\n"})
	pattern := "[(function_declaration name: (identifier) @name) (type_spec name: (type_identifier) @name type: (type_identifier) @other)]"
	wantErr(t, env, goCall(pattern, "name", "@other"), "rewrite: @other is not in the match at line 3")
}

func TestGroupMatchesRefusesRepeatedName(t *testing.T) {
	env := setup(t, map[string]string{"a.go": "package a\n\nvar z = a + b\n"})
	pattern := "(binary_expression left: (identifier) @name right: (identifier) @name)"
	wantErr(t, env, goCall(pattern, "name", "x"), "rewrite: @name occurs twice in one match at line 3")
}

func TestApplyAndSplicesOf(t *testing.T) {
	edits := []edit{
		{start: 0, end: 1, text: []byte("X")},
		{start: 2, end: 3, text: []byte("YY")},
	}
	if got := string(apply([]byte("abc"), edits)); got != "XbYY" {
		t.Fatalf("apply = %q, want %q", got, "XbYY")
	}
	want := []snapshot.Splice{{Start: 0, End: 1, Inserted: 1}, {Start: 2, End: 3, Inserted: 2}}
	if got := splicesOf(edits); !reflect.DeepEqual(got, want) {
		t.Fatalf("splicesOf = %v, want %v", got, want)
	}
}
