package syntax

import (
	"cmp"
	"fmt"
	goast "go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"testing"

	golang "github.com/odvcencio/gotreesitter/grammars/go"
)

type goOwnerKey struct {
	name  string
	owner string
	start int
}

const goOwnerFixtureDir = "testdata/go/owners"

func TestSymbolsGoOwnersMatchGoParser(t *testing.T) {
	t.Parallel()
	files := goOwnerFiles(t)
	want := goParserMethodOwners(t, files)
	lang, ok := ByName("go")
	if !ok {
		t.Fatal("go language missing")
	}
	got := subjectMethodOwners(t, lang.NewParser(), files)
	if diff := goOwnerMismatch(want, got); diff != "" {
		t.Fatal(diff)
	}
	requireGoOwnerFixtureCoverage(t, want)
	requireGoOwnerComparisonRejectsWrongOracle(t, want, got)
	requireGoMethodOwnerEmptyWithoutOwnerRules(t)
}

func goOwnerMismatch(want, got []goOwnerKey) string {
	want = slices.Clone(want)
	got = slices.Clone(got)
	sortOwnerKeys(want)
	sortOwnerKeys(got)
	if slices.Equal(want, got) {
		return ""
	}
	return fmt.Sprintf("method owners from go/parser =\n%v\ngot\n%v", want, got)
}

func goOwnerFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(goOwnerFixtureDir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 5 {
		t.Fatalf("found %d owner fixtures under %s, want at least 5", len(files), goOwnerFixtureDir)
	}
	return files
}

var goOwnerFixtureCases = []struct{ label, owner, name string }{
	{"value receiver", "Counter", "Value"},
	{"pointer receiver", "Counter", "Add"},
	{"unnamed receiver", "Counter", "Kind"},
	{"unnamed pointer receiver", "Counter", "Reset"},
	{"blank receiver", "Counter", "Blank"},
	{"parenthesized receiver", "Counter", "Wrapped"},
	{"parenthesized pointer receiver", "Counter", "WrappedPointer"},
	{"receiver of a type declared after its methods", "Late", "Early"},
	{"generic receiver with one type parameter", "Box", "Get"},
	{"generic pointer receiver with one type parameter", "Box", "Set"},
	{"generic receiver with two type parameters", "Pair", "Key"},
	{"generic pointer receiver with two type parameters", "Pair", "Put"},
	{"parenthesized generic receiver", "Pair", "Both"},
	{"interface method", "Reader", "Read"},
	{"embedded interface with a method of its own", "ReadCloser", "Name"},
	{"interface with two methods", "Sizer", "Len"},
	{"constraint interface method", "Number", "String"},
	{"generic interface method", "Container", "Put"},
	{"method of a struct that embeds a struct", "Derived", "Name"},
	{"method of an embedded struct", "Base", "ID"},
	{"interface in a grouped declaration", "Store", "Save"},
	{"second interface in a grouped declaration", "Watcher", "Watch"},
	{"method of a struct in a grouped declaration", "Memory", "Load"},
	{"method of an array type in a grouped declaration", "Index", "First"},
	{"method of a function type in a grouped declaration", "Hook", "Run"},
	{"first interleaved type", "Left", "Push"},
	{"second interleaved type", "Right", "Push"},
}

func requireGoOwnerFixtureCoverage(t *testing.T, want []goOwnerKey) {
	t.Helper()
	for _, c := range goOwnerFixtureCases {
		if !slices.ContainsFunc(want, func(key goOwnerKey) bool { return key.owner == c.owner && key.name == c.name }) {
			t.Fatalf("fixtures under %s hold no %s %s.%s", goOwnerFixtureDir, c.label, c.owner, c.name)
		}
	}
}

func swapPushOwners(keys []goOwnerKey) []goOwnerKey {
	var pushes []int
	for i, key := range keys {
		if key.name == "Push" {
			pushes = append(pushes, i)
		}
	}
	a, b := pushes[0], pushes[1]
	keys[a].owner, keys[b].owner = keys[b].owner, keys[a].owner
	return keys
}

func requireGoOwnerComparisonRejectsWrongOracle(t *testing.T, want, got []goOwnerKey) {
	t.Helper()
	mutations := []struct {
		label  string
		mutate func([]goOwnerKey) []goOwnerKey
	}{
		{"a wrong owner", func(keys []goOwnerKey) []goOwnerKey { keys[0].owner += "X"; return keys }},
		{"a wrong name", func(keys []goOwnerKey) []goOwnerKey { keys[0].name += "X"; return keys }},
		{"a wrong line", func(keys []goOwnerKey) []goOwnerKey { keys[0].start++; return keys }},
		{"swapped owners of two methods with one name", swapPushOwners},
		{"a missing row", func(keys []goOwnerKey) []goOwnerKey { return keys[1:] }},
		{"an extra row", func(keys []goOwnerKey) []goOwnerKey { return append(keys, keys[0]) }},
	}
	for _, m := range mutations {
		if goOwnerMismatch(m.mutate(slices.Clone(want)), got) == "" {
			t.Fatalf("comparison accepted an oracle with %s", m.label)
		}
	}
}

func goParserMethodOwners(t *testing.T, files []string) []goOwnerKey {
	t.Helper()
	var want []goOwnerKey
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		file, err := goparser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatalf("go/parser %s: %v", path, err)
		}
		for _, decl := range file.Decls {
			want = appendGoParserOwner(want, fset, decl)
		}
	}
	if len(want) < 10 {
		t.Fatalf("go/parser found %d owned methods, want at least 10", len(want))
	}
	return want
}

func appendGoParserOwner(want []goOwnerKey, fset *token.FileSet, decl goast.Decl) []goOwnerKey {
	switch decl := decl.(type) {
	case *goast.FuncDecl:
		if decl.Recv == nil || len(decl.Recv.List) == 0 {
			return want
		}
		return append(want, goOwnerKey{decl.Name.Name, receiverTypeName(decl.Recv.List[0].Type), fset.Position(decl.Pos()).Line})
	case *goast.GenDecl:
		if decl.Tok != token.TYPE {
			return want
		}
		for _, spec := range decl.Specs {
			want = appendInterfaceOwners(want, fset, spec)
		}
	}
	return want
}

func appendInterfaceOwners(want []goOwnerKey, fset *token.FileSet, spec goast.Spec) []goOwnerKey {
	ts, ok := spec.(*goast.TypeSpec)
	if !ok {
		return want
	}
	it, ok := ts.Type.(*goast.InterfaceType)
	if !ok {
		return want
	}
	for _, field := range it.Methods.List {
		if len(field.Names) == 0 {
			continue
		}
		want = append(want, goOwnerKey{field.Names[0].Name, ts.Name.Name, fset.Position(field.Names[0].Pos()).Line})
	}
	return want
}

func subjectMethodOwners(t *testing.T, parser *Parser, files []string) []goOwnerKey {
	t.Helper()
	var got []goOwnerKey
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		symbols, report, err := parser.Symbols(t.Context(), src)
		if err != nil {
			t.Fatalf("Symbols %s: %v", path, err)
		}
		if report.Stopped {
			t.Fatalf("Symbols %s stopped", path)
		}
		for _, symbol := range symbols {
			if symbol.Kind == kindMethod {
				got = append(got, goOwnerKey{symbol.Name, symbol.Owner, symbol.Start})
			}
		}
	}
	return got
}

func requireGoMethodOwnerEmptyWithoutOwnerRules(t *testing.T) {
	t.Helper()
	ruleless := Language{l: newLanguage(languageSpec{name: "go", extensions: []string{".go"}, grammar: golang.Language, query: goQuery})}.NewParser()
	symbols, _, err := ruleless.Symbols(t.Context(), []byte("package p\n\ntype T struct{}\n\nfunc (t T) M() {}\n"))
	if err != nil {
		t.Fatalf("Symbols without owner rules: %v", err)
	}
	for _, symbol := range symbols {
		if symbol.Name == "M" && symbol.Owner != "" {
			t.Fatalf("method M owner = %q without owner rules, want empty", symbol.Owner)
		}
	}
}

func receiverTypeName(expr goast.Expr) string {
	switch expr := expr.(type) {
	case *goast.Ident:
		return expr.Name
	case *goast.StarExpr:
		return receiverTypeName(expr.X)
	case *goast.IndexExpr:
		return receiverTypeName(expr.X)
	case *goast.IndexListExpr:
		return receiverTypeName(expr.X)
	case *goast.ParenExpr:
		return receiverTypeName(expr.X)
	}
	return ""
}

func sortOwnerKeys(keys []goOwnerKey) {
	slices.SortFunc(keys, func(a, b goOwnerKey) int {
		return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.owner, b.owner), cmp.Compare(a.start, b.start))
	})
}

func TestSymbolsRustImplOwners(t *testing.T) {
	t.Parallel()
	src := `struct Plain;
struct Wrapper<T> { inner: T }
mod scope { pub struct Inner; pub struct Mux<T> { inner: T } }
impl Plain { fn plain(&self) {} }
impl Wrapper<u8> { fn generic(&self) {} }
impl scope::Inner { fn scoped(&self) {} }
impl scope::Mux<u8> { fn generic_scoped(&self) {} }
pub trait Tool { fn tool(&self); }
impl Tool for Plain { fn tool(&self) {} }
`
	want := []struct {
		name  string
		owner string
		depth int
	}{
		{"plain", "Plain", 0},
		{"generic", "Wrapper", 0},
		{"scoped", "Inner", 0},
		{"generic_scoped", "Mux", 0},
		{"tool", "Tool", 1},
		{"tool", "Plain", 0},
	}
	lang, ok := ByName("rust")
	if !ok {
		t.Fatal("rust language missing")
	}
	symbols, report, err := lang.NewParser().Symbols(t.Context(), []byte(src))
	if err != nil {
		t.Fatalf("Symbols: %v", err)
	}
	if report.Stopped || report.SyntaxErrors {
		t.Fatalf("report = %+v, want clean parse", report)
	}
	var got []struct {
		name  string
		owner string
		depth int
	}
	for _, symbol := range symbols {
		if symbol.Kind == kindOwner {
			t.Fatalf("owner-kind symbol leaked a row: %+v", symbol)
		}
		if symbol.Kind == kindMethod {
			got = append(got, struct {
				name  string
				owner string
				depth int
			}{symbol.Name, symbol.Owner, symbol.Depth})
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("method rows = %v, want %v", got, want)
	}
}
