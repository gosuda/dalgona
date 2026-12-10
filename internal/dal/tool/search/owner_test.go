package search

import "testing"

const ownerFixture = "package a\n\ntype Router struct{}\n\nfunc (r Router) Handle() bool {\n\treturn true\n}\n\ntype Mux struct{}\n\nfunc (m Mux) Handle() bool {\n\treturn true\n}\n"

func TestDefinitionOwnerQualifiedPattern(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writeSearchFixture(t, root, "a.go", ownerFixture)
	cases := []struct {
		name, args, want string
	}{
		{
			"qualified owner selects one method",
			`{"mode":"definition","pattern":"Router.Handle"}`,
			"a.go:5-7: method func (r Router) Handle() bool {\na.go:5: func (r Router) Handle() bool {\na.go:6: \treturn true\na.go:7: }",
		},
		{
			"other owner selects the other method",
			`{"mode":"definition","pattern":"Mux.Handle"}`,
			"a.go:11-13: method func (m Mux) Handle() bool {\na.go:11: func (m Mux) Handle() bool {\na.go:12: \treturn true\na.go:13: }",
		},
		{
			"plain name selects both methods",
			`{"mode":"definition","pattern":"Handle"}`,
			"a.go:5-7: method func (r Router) Handle() bool {\na.go:5: func (r Router) Handle() bool {\na.go:6: \treturn true\na.go:7: }\na.go:11-13: method func (m Mux) Handle() bool {\na.go:11: func (m Mux) Handle() bool {\na.go:12: \treturn true\na.go:13: }",
		},
		{
			"owner name selects the type and not its method",
			`{"mode":"definition","pattern":"Router"}`,
			"a.go:3-3: type type Router struct{}\na.go:3: type Router struct{}",
		},
		{
			"symbols plain name still finds the method",
			`{"mode":"symbols","pattern":"Handle"}`,
			"a.go:5-7: method func (r Router) Handle() bool {\na.go:11-13: method func (m Mux) Handle() bool {",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runMain(t, tc.args).Text; got != tc.want {
				t.Fatalf("%s = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

func TestSplitOwnerPatternRules(t *testing.T) {
	const extendedFixture = ownerFixture + "\ntype RouterX struct{}\n\nfunc XHandle() {}\n"
	root := t.TempDir()
	t.Chdir(root)
	writeSearchFixture(t, root, "a.go", extendedFixture)
	cases := []struct {
		name string
		args string
		want string
	}{
		{
			name: "escaped dot splits owner and method in definition",
			args: `{"mode":"definition","pattern":"Router\\.Handle"}`,
			want: "a.go:5-7: method func (r Router) Handle() bool {\na.go:5: func (r Router) Handle() bool {\na.go:6: \treturn true\na.go:7: }",
		},
		{
			name: "escaped dot splits owner and method in symbols",
			args: `{"mode":"symbols","pattern":"Router\\.Handle"}`,
			want: "a.go:5-7: method func (r Router) Handle() bool {",
		},
		{
			name: "trailing dot does not split",
			args: `{"mode":"symbols","pattern":"Router."}`,
			want: "a.go:15-15: type type RouterX struct{}",
		},
		{
			name: "double dot trailing does not split",
			args: `{"mode":"symbols","pattern":"Router.H."}`,
			want: "No matches for Router.H.. Searched 1 files of supported languages.",
		},
		{
			name: "leading dot does not split",
			args: `{"mode":"symbols","pattern":".Handle"}`,
			want: "a.go:17-17: function func XHandle() {}",
		},
		{
			name: "escaped leading dot does not split",
			args: `{"mode":"symbols","pattern":"\\.Handle"}`,
			want: "No matches for \\.Handle. Searched 1 files of supported languages.",
		},
		{
			name: "non-plain regex tail does not split",
			args: `{"mode":"symbols","pattern":"Router.H.*"}`,
			want: "No matches for Router.H.*. Searched 1 files of supported languages.",
		},
		{
			name: "non-plain space tail does not split",
			args: `{"mode":"symbols","pattern":"Router.Han dle"}`,
			want: "No matches for Router.Han dle. Searched 1 files of supported languages.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := runMain(t, tc.args).Text; got != tc.want {
				t.Fatalf("%s = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}
