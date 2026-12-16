package ratchet

import (
	"testing"
	"testing/fstest"
)

func TestLocalControlsCannotTradeAllowances(t *testing.T) {
	const file = "panel/window.go"
	before := scanFragment(t, file, `func draw(){ var open widget.Clickable; _ = open }`)
	for _, decl := range []string{
		`func draw(){ var other widget.Clickable; _ = other }`,
		`func draw(){ var open, extra widget.Clickable; _, _ = open, extra }`,
	} {
		if compareInventory(before, scanFragment(t, file, decl)) == nil {
			t.Errorf("reused another control’s allowance: %s", decl)
		}
	}
}

func TestInventoryFollowsPackageDeclarationsAcrossFiles(t *testing.T) {
	for _, names := range [][2]string{{"a.go", "b.go"}, {"b.go", "a.go"}} {
		files := fstest.MapFS{
			"shell/" + names[0]: {Data: []byte(`package shell; import ink "image/color"; type Shade = ink.NRGBA; const failed = "Failed: "`)},
			"shell/" + names[1]: {Data: []byte(`package shell; var background = Shade{A:255}; func warn(name string) string { return failed + name }`)},
			"panel/other.go":    {Data: []byte(`package panel; const failed = "id-"; func key(name string) string {return failed + name}`)},
		}
		rows, err := inventory(files)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || compareInventory(nil, rows) == nil {
			t.Errorf("%v: missing color or prose, or leaked declarations: %v", names, rows)
		}
	}
}

func TestSentenceBindingsRespectBlockAndParameterScope(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{`const p = "Failed: "; func key(name string) { for p := range map[string]int{} { _ = p + name } }`, 0},
		{`const (a = "Failed: "; b); func label(name string) string { return b + name }`, 1},
		{`var p = "id-"; func label(name string) string { { p = "Failed: " }; return p + name }`, 1},
		{`func label(name string) string { p := "Failed: "; { p := "id-"; _ = p + name }; return p + name }`, 1},
		{`func label(name string) string { p := "id-"; { p := "Failed: "; _ = p + name }; return p + name }`, 1},
		{`const p = "Failed: "; func key(p, name string) string { return p + name }`, 0},
		{`func key(name string) string { p := "Failed: "; _ = p; f := func(p string) string {return p + name}; return f("id-") }`, 0},
		{`func label(name string) string { var p = "Failed: "; return p + name }; func key(p,name string) string { return p + name }`, 1},
	} {
		if rows := scanFragment(t, "shell/text.go", tc.body); len(rows) != tc.want {
			t.Errorf("%s: expected %d assembled sentences, got %v", tc.body, tc.want, rows)
		}
	}
}

func TestJoinedSentencesUseOnlyTheMatchingBuilder(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int
	}{
		{`return str.Join([]string{"Waiting for ", name}, "")`, 1},
		{`return str.Join([]string{"Waiting", "for", name}, " ")`, 1},
		{`return str.Join([]string{"Open", "settings"}, " ")`, 0},
		{`b := new(str.Builder); b.WriteString("Waiting for "); b.WriteString(name); return b.String()`, 1},
		{`b := &str.Builder{}; b.WriteString("Waiting for "); b.WriteString(name); return b.String()`, 1},
		{`parts := []string{"Waiting for ", name}; return str.Join(parts, "")`, 1},
		{`names := namesFor(name); return str.Join(names, " are waiting for ")`, 1},
		{`var b str.Builder; b.WriteString("Waiting for "); b.WriteString(name); return b.String()`, 1},
		{`var b str.Builder; b.WriteString(name); b.WriteString(" is waiting"); return b.String()`, 1},
		{`var b str.Builder; b.WriteString("Waiting for "); b.Reset(); b.WriteString(name); return b.String()`, 0},
		{`var b, c str.Builder; b.WriteString("Waiting for "); c.WriteString(name); return c.String()`, 0},
	} {
		src := `package shell; import str "strings"; func label(name string) string { ` + tc.body + ` }`
		rows, err := scanFile("shell/text.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != tc.want {
			t.Errorf("%s: expected %d assembled sentences, got %v", tc.body, tc.want, rows)
		}
	}
}

func TestStaticLabelAndQualifiedMemberRemainNonDynamic(t *testing.T) {
	files := fstest.MapFS{
		"view/labels.go": {Data: []byte(`package view; const name = "Start thread"; const service = "org.example.Cache"`)},
		"view/draw.go": {Data: []byte(`package view
import "strings"
func title() string { return "+ " + name }
func event(member string) string { return service + "." + member }
func text() string { var out strings.Builder; out.WriteString("Show "); out.WriteString(name); return out.String() }`)},
	}
	rows, err := inventory(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("reported static display text or a qualified member as a dynamic sentence: %v", rows)
	}
}

func TestLocalColorAliasesRemainSubjectToThePalette(t *testing.T) {
	for _, decl := range []string{
		`type Base = ink.NRGBA; type Tone = Base; var face = Tone{A: 255}`,
		`type Tone = Base; type Base = ink.NRGBA; var face = Tone{R: 10}`,
		`func draw() { type Base = ink.NRGBA; type Tone = Base; _ = Tone{B: 20} }`,
	} {
		if rows := scanFragment(t, "shell/view.go", decl); len(rows) != 1 || compareInventory(nil, rows) == nil {
			t.Errorf("alias hid a raw color: %s, got %v", decl, rows)
		}
	}
}

func TestLocalMethodDoesNotBorrowAnImportName(t *testing.T) {
	rows := scanFragment(t, "shell/view.go", `
func render() {
	unit := struct{ Dp func(int) int }{Dp: func(n int) int { return n }}
	_ = unit.Dp(8)
}`)
	if len(rows) != 0 {
		t.Fatalf("a local method was mistaken for a unit conversion: %v", rows)
	}
}
