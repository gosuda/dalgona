package textdiff

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/syntax"
)

func fortyLineGoSource(op string, offset int) []byte {
	var b strings.Builder
	b.WriteString("package guard\n\n")
	b.WriteString("func WithinBudget(used, limit int) int {\n")
	b.WriteString("\tscore := 0\n")
	for i := 1; i <= 34; i++ {
		if i == 17 {
			fmt.Fprintf(&b, "\tif used %s limit {\n", op)
			b.WriteString("\t\tscore += limit\n")
			b.WriteString("\t}\n")
			continue
		}
		fmt.Fprintf(&b, "\tscore += %d\n", i+offset)
	}
	b.WriteString("\treturn score\n")
	b.WriteString("}\n")
	return []byte(b.String())
}

func TestNegativeControl2OperatorChangeInFortyLineGoFuncStaysVerbatim(t *testing.T) {
	t.Parallel()
	pre := fortyLineGoSource("<=", 0)
	assertOperatorChangeVerbatim(t, pre, fortyLineGoSource("<", 0), false)
	assertOperatorChangeVerbatim(t, pre, fortyLineGoSource("<", 50), true)
}

func assertOperatorChangeVerbatim(t *testing.T, pre, post []byte, requireOverThreshold bool) {
	t.Helper()
	res, err := Adaptive(t.Context(), "guard.go", pre, post, 3)
	if err != nil {
		t.Fatalf("Adaptive operator change: %v", err)
	}
	if requireOverThreshold && res.Summary.ChangedLines <= syntax.AdaptiveCollapseThreshold {
		t.Fatalf("ChangedLines = %d, want > %d", res.Summary.ChangedLines, syntax.AdaptiveCollapseThreshold)
	}
	if res.Summary.HasStructuralDelta() || res.Summary.CollapseBody {
		t.Fatalf("unexpected collapse or delta: %+v", res.Summary)
	}
	rendered := res.Render()
	if rendered != res.Unified {
		t.Fatalf("Render() collapsed body:\ngot:\n%s\nwant:\n%s", rendered, res.Unified)
	}
	if !strings.Contains(rendered, "-\tif used <= limit {") || !strings.Contains(rendered, "+\tif used < limit {") {
		t.Fatalf("rendered diff missing exact operator lines:\n%s", rendered)
	}
}

func TestAdaptiveCollapsesMultiSymbolGoRefactorOver24Lines(t *testing.T) {
	t.Parallel()
	pre := []byte(`package app

func Handle(x int) int {
	return x + 1
}
`)
	post := []byte(`package app

import "errors"

func Handle(x int, strict bool) (int, error) {
	if err := validate(x); err != nil {
		return 0, err
	}
	if strict {
		return transform(x), nil
	}
	return normalize(x), nil
}

func validate(x int) error {
	if x < 0 {
		return errors.New("negative")
	}
	if x == 0 {
		return errors.New("zero")
	}
	return nil
}

func transform(x int) int {
	y := x * 2
	z := y + 3
	return z
}

func normalize(x int) int {
	return x + 1
}
`)
	res, err := Adaptive(t.Context(), "app.go", pre, post, 3)
	if err != nil {
		t.Fatalf("Adaptive refactor: %v", err)
	}
	if res.Summary.ChangedLines <= syntax.AdaptiveCollapseThreshold || !res.Summary.CollapseBody {
		t.Fatalf("expected collapse above threshold: %+v", res.Summary)
	}
	assertRefactorHeaderAndCalls(t, res)
}

func assertRefactorHeaderAndCalls(t *testing.T, res AdaptiveResult) {
	t.Helper()
	if res.Header == "" || res.Render() != res.Header {
		t.Fatalf("Render() = %q, want header %q", res.Render(), res.Header)
	}
	for _, want := range []string{"+3 funcs", "~1 signature", "+1 import", "4 calls"} {
		if !strings.Contains(res.Header, want) {
			t.Fatalf("Header = %q, missing %q", res.Header, want)
		}
	}
	wantCalls := []string{"New", "normalize", "transform", "validate"}
	if strings.Join(res.Summary.CallsChanged, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("CallsChanged = %v, want %v", res.Summary.CallsChanged, wantCalls)
	}
	if !strings.Contains(res.Unified, "func validate(x int) error") {
		t.Fatalf("Unified diff not retained for expansion:\n%s", res.Unified)
	}
}

func TestAdaptiveSmallRefactorStaysExpanded(t *testing.T) {
	t.Parallel()
	pre := []byte("package p\nfunc A() {}\n")
	post := []byte("package p\nfunc A() {}\nfunc B() {}\n")
	res, err := Adaptive(t.Context(), "p.go", pre, post, 3)
	if err != nil {
		t.Fatalf("Adaptive small edit: %v", err)
	}
	if res.Summary.CollapseBody {
		t.Fatalf("CollapseBody = true for 1-line edit, want false")
	}
	if res.Header != "+1 func" {
		t.Fatalf("Header = %q, want %q", res.Header, "+1 func")
	}
	if res.Render() != res.Unified {
		t.Fatalf("Render() = %q, want verbatim Unified diff", res.Render())
	}
}

func TestAdaptiveNonGraphLanguageStaysVerbatim(t *testing.T) {
	t.Parallel()
	var pre, post strings.Builder
	for i := range 30 {
		fmt.Fprintf(&pre, "# Heading %d\nold line %d\n", i, i)
		fmt.Fprintf(&post, "# Heading %d\nnew line %d\n", i, i)
	}
	res, err := Adaptive(t.Context(), "README.md", []byte(pre.String()), []byte(post.String()), 3)
	if err != nil {
		t.Fatalf("Adaptive markdown: %v", err)
	}
	if res.Summary.CollapseBody {
		t.Fatalf("CollapseBody = true for non-graph markdown, want false")
	}
	if res.Render() != res.Unified {
		t.Fatalf("Render() collapsed non-graph language diff")
	}
}

func TestFormatHeaderMatchesSpecShape(t *testing.T) {
	t.Parallel()
	got := FormatHeader(syntax.DiffSummary{
		Symbols: []syntax.SymbolDelta{
			{Kind: "function", Name: "A", Change: syntax.SymbolAdded},
			{Kind: "method", Name: "S.B", Change: syntax.SymbolAdded},
			{Kind: "function", Name: "C", Change: syntax.SymbolSignature},
		},
		CallsChanged: []string{"x", "y", "z"},
	})
	if want := "+2 funcs · ~1 signature · 3 calls"; got != want {
		t.Fatalf("FormatHeader = %q, want %q", got, want)
	}
	if empty := FormatHeader(syntax.DiffSummary{}); empty != "" {
		t.Fatalf("FormatHeader(empty) = %q, want empty", empty)
	}
}
