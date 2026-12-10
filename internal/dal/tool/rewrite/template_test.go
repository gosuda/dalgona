package rewrite

import "testing"

func TestParseTemplate(t *testing.T) {
	const src = "package a\n\nvar s = \"Hi\"\n"
	valid := []struct {
		name    string
		pattern string
		target  string
		replace string
		want    string
	}{
		{name: "escaped at", pattern: "(interpreted_string_literal_content) @name", target: "name", replace: "a@@b", want: "a@b"},
		{name: "capture then dot", pattern: "(interpreted_string_literal_content) @name", target: "name", replace: "x@name.y", want: "xHi.y"},
		{name: "braced dotted capture", pattern: "(interpreted_string_literal_content) @definition.function", target: "definition.function", replace: "x@{definition.function}y", want: "xHiy"},
		{name: "trailing dot", pattern: "(interpreted_string_literal_content) @name", target: "name", replace: "@name.", want: "Hi."},
		{name: "escape before capture", pattern: "(interpreted_string_literal_content) @name", target: "name", replace: "@@name", want: "@name"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			env := setup(t, map[string]string{"a.go": src})
			if _, err := run(t, env, goCall(tc.pattern, tc.target, tc.replace)); err != nil {
				t.Fatalf("run(%q): %v", tc.replace, err)
			}
			wantFile := "package a\n\nvar s = \"" + tc.want + "\"\n"
			if got := readFile(t, env, "a.go"); got != wantFile {
				t.Fatalf("a.go = %q, want %q", got, wantFile)
			}
		})
	}
	const lone = "rewrite: replace has a lone @ at byte "
	invalid := []struct {
		name    string
		replace string
		wantErr string
	}{
		{name: "lone at with space", replace: "@ x", wantErr: lone + "0; write @@ for a literal @"},
		{name: "empty braces", replace: "@{}", wantErr: lone + "0; write @@ for a literal @"},
		{name: "unclosed braces", replace: "@{name", wantErr: lone + "0; write @@ for a literal @"},
		{name: "unclosed braces mid text", replace: "x@{name", wantErr: lone + "1; write @@ for a literal @"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			env := setup(t, map[string]string{"a.go": src})
			wantErr(t, env, goCall("(interpreted_string_literal_content) @name", "name", tc.replace), tc.wantErr)
		})
	}
}
