package rewrite

import (
	"fmt"
	"reflect"
	"strings"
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
	src := []byte("abc")
	edits := []edit{
		{start: 0, end: 1, text: []byte("X")},
		{start: 2, end: 3, text: []byte("YY")},
	}
	if got := string(apply(src, edits)); got != "XbYY" {
		t.Fatalf("apply = %q, want %q", got, "XbYY")
	}
	want := []snapshot.Splice{{Start: 0, End: 1, Inserted: 1}}
	if got := splicesOf(src, edits); !reflect.DeepEqual(got, want) {
		t.Fatalf("splicesOf = %v, want %v", got, want)
	}
}

func TestSplicesOfBOMAndLineMerge(t *testing.T) {
	src := append([]byte{0xef, 0xbb, 0xbf}, []byte("alpha\nbeta\ngamma\n")...)
	shift := 3
	edits := []edit{{start: shift + 5, end: shift + 6, text: []byte(" ")}}
	got := splicesOf(src, edits)
	want := []snapshot.Splice{{Start: 0, End: 2, Inserted: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("splicesOf(BOM+merge) = %v, want %v", got, want)
	}
	post := apply(src, edits)
	store := snapshot.New()
	ref := store.Put("a.go", src, []snapshot.Range{{Start: 1, End: 3}})
	store.Record("a.go", src, post, got)
	mapped, err := store.ResolveSpan(ref, "a.go", post, snapshot.Span{Start: 2, End: 3})
	if err != nil || mapped != (snapshot.Span{Start: 1, End: 2}) {
		t.Fatalf("ResolveSpan = (%+v, %v), want ({1 2}, nil)", mapped, err)
	}
}

func TestSplicesOfMultiLineRewriteResolvesSpan(t *testing.T) {
	var b strings.Builder
	b.WriteString("package demo\n\n")
	for i := 1; i <= 28; i++ {
		fmt.Fprintf(&b, "func f%02d() int { return %d }\n", i, i)
	}
	src := []byte(b.String())
	idx1 := strings.Index(b.String(), "func f03() int { return 3 }")
	idx2 := strings.Index(b.String(), "func f10() int { return 10 }")
	edits := []edit{
		{start: idx1, end: idx1 + len("func f03() int { return 3 }"), text: []byte("func f03() int {\n\tx := 3\n\treturn x\n}")},
		{start: idx2, end: idx2 + len("func f10() int { return 10 }"), text: []byte("func f10() int {\n\treturn 100\n}")},
	}
	post := apply(src, edits)
	splices := splicesOf(src, edits)
	want := []snapshot.Splice{
		{Start: 4, End: 5, Inserted: 4},
		{Start: 11, End: 12, Inserted: 3},
	}
	if !reflect.DeepEqual(splices, want) {
		t.Fatalf("splicesOf(30-line) = %v, want %v", splices, want)
	}
	store := snapshot.New()
	ref := store.Put("demo.go", src, []snapshot.Range{{Start: 1, End: 30}})
	store.Record("demo.go", src, post, splices)
	mapped, err := store.ResolveSpan(ref, "demo.go", post, snapshot.Span{Start: 25, End: 28})
	if err != nil || mapped != (snapshot.Span{Start: 30, End: 33}) {
		t.Fatalf("ResolveSpan(25..28) = (%+v, %v), want ({30 33}, nil)", mapped, err)
	}
}

func TestSplicesOfWholeLineDeletionAndTrailingLineBreak(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		find      string
		rep       string
		want      snapshot.Splice
		preSpan   snapshot.Span
		wantAfter snapshot.Span
	}{
		{name: "single whole line delete", src: "a\nb\nc\n", find: "b\n", want: snapshot.Splice{Start: 1, End: 2, Inserted: 0}, preSpan: snapshot.Span{Start: 2, End: 3}, wantAfter: snapshot.Span{Start: 1, End: 2}},
		{name: "multi line whole delete", src: "a\nb\nc\nd\n", find: "b\nc\n", want: snapshot.Splice{Start: 1, End: 3, Inserted: 0}, preSpan: snapshot.Span{Start: 3, End: 4}, wantAfter: snapshot.Span{Start: 1, End: 2}},
		{name: "mid line through eol delete", src: "a\nxxb\nc\nd\n", find: "b\n", want: snapshot.Splice{Start: 1, End: 3, Inserted: 1}, preSpan: snapshot.Span{Start: 3, End: 4}, wantAfter: snapshot.Span{Start: 2, End: 3}},
		{name: "whole line non-newline replace", src: "a\nb\nc\nd\n", find: "b\n", rep: "X", want: snapshot.Splice{Start: 1, End: 3, Inserted: 1}, preSpan: snapshot.Span{Start: 3, End: 4}, wantAfter: snapshot.Span{Start: 2, End: 3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := strings.Index(tc.src, tc.find)
			edits := []edit{{start: idx, end: idx + len(tc.find), text: []byte(tc.rep)}}
			splices := splicesOf([]byte(tc.src), edits)
			if !reflect.DeepEqual(splices, []snapshot.Splice{tc.want}) {
				t.Fatalf("splicesOf = %+v, want [%+v]", splices, tc.want)
			}
			post := apply([]byte(tc.src), edits)
			store := snapshot.New()
			ref := store.Put("f.go", []byte(tc.src), []snapshot.Range{{Start: 1, End: countTextLines([]byte(tc.src)) + 1}})
			store.Record("f.go", []byte(tc.src), post, splices)
			mapped, err := store.ResolveSpan(ref, "f.go", post, tc.preSpan)
			if err != nil || mapped != tc.wantAfter {
				t.Fatalf("ResolveSpan(%+v) = (%+v, %v), want (%+v, nil)", tc.preSpan, mapped, err, tc.wantAfter)
			}
		})
	}
}
