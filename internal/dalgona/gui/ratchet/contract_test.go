package ratchet

import (
	"testing"
	"testing/fstest"
)

func scanFile(path string, src []byte) ([]string, error) {
	return inventory(fstest.MapFS{path: {Data: src}})
}

func scanFragment(t *testing.T, path, declarations string) []string {
	t.Helper()
	const preamble = `package view
import (
	"fmt"
	ink "image/color"
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)
`
	items, err := scanFile(path, []byte(preamble+declarations))
	if err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	return items
}

func TestCleanInventoryRejectsEachNewOccurrence(t *testing.T) {
	for _, expr := range []string{
		`unit.Dp(8)`, `unit.Sp(13.5)`, `layout.Inset{Left: 4}`, `layout.Spacer{Height: 6}`,
		`layout.UniformInset(5)`, `ink.NRGBA{R: 32, A: 255}`,
		`"Could not open " + name`, `fmt.Sprintf("Could not open %s", name)`,
		`gtx.Dp(4)`, `gtx.Sp(12)`, `theme.Dp(2)`, `layout.Spacer{Width: 5}`,
		`[]ink.NRGBA{{}, {A: 1}}`, `map[int][]ink.NRGBA{1: {{A: 7}}}`,
		`"Go to /settings: " + name`, `"等待 " + name`,
		`name + " is here"`, `fmt.Sprintf("Waiting: %s", name) + " now"`,
		`layout.Inset{4, 0, 0, 4}`, `gtx.Sp(1<<3)`, `s.gtx.Dp(2)`, `"Failed:" + name`,
	} {
		items := scanFragment(t, "shell/messages.go", "func message(name string) any { return "+expr+" }")
		if len(items) != 1 || compareInventory(nil, items) == nil {
			t.Errorf("%s must produce one rejected addition, got %v", expr, items)
		}
	}
}

func TestRawClickableRejectedInEachFeature(t *testing.T) {
	for _, dir := range []string{"transcript", "manage", "panel", "composer", "decision"} {
		items := scanFragment(t, dir+"/view.go", `type view struct { open widget.Clickable }`)
		if len(items) != 1 || compareInventory(nil, items) == nil {
			t.Errorf("%s: expected one rejected clickable, got %v", dir, items)
		}
		replacement := scanFragment(t, dir+"/view.go", `type view struct { dismiss widget.Clickable }`)
		if compareInventory(items, replacement) == nil {
			t.Errorf("%s: accepted different clickable field at equal count, got %v", dir, replacement)
		}
		for _, variant := range []string{
			`type view struct { open, second widget.Clickable }`,
			`type view struct { open *widget.Clickable }`,
		} {
			if compareInventory(items, scanFragment(t, dir+"/view.go", variant)) == nil {
				t.Errorf("%s: accepted clickable variant %q", dir, variant)
			}
		}
	}
}

func TestGroupedControlsDoNotTradeAllowances(t *testing.T) {
	const file = "panel/window.go"
	before := scanFragment(t, file, "var open, second widget.Clickable")
	after := scanFragment(t, file, "var open, other widget.Clickable")
	if compareInventory(before, after) == nil {
		t.Fatal("a new control used a removed control’s allowance")
	}
}

func TestCleanInventoryAllowsTokensAndNonProse(t *testing.T) {
	items := scanFragment(t, "shell/messages.go", `
var zero = unit.Dp(0)
var empty = layout.Inset{Top: 0}
var transparent = ink.NRGBA{}
var size = unit.Sp(theme.InputTextSize)
var other = metrics.Dp(8)
var key = "endpoint_unavailable"
var proportional = unit.Dp(theme.Space4 / 2)
var label = "Show" + " details"
var keyID = fmt.Sprintf("notice:%d", seq)
var got = name + ": " + value
var neutral = gtx.Dp(1-1)
func format(value int) string { return fmt.Sprintf("%03d", value) }
func measure(n int) string { return fmt.Sprintf("%d ms", n) }
func sizeLabel(n int) string { return fmt.Sprintf("%d KiB", n) }
func keyLabel(name string) string { key := "Open: "; key = "id-"; return key + name }
`)
	if len(items) != 0 {
		t.Errorf("unexpected drift: %v", items)
	}
}

func TestInventoryTracksLocationExpressionAndMultiplicity(t *testing.T) {
	const path = "shell/view.go"
	const one = `func draw() { _ = unit.Dp(4) }`
	allowed := scanFragment(t, path, one)
	for _, change := range []struct{ path, body string }{
		{"shell/other.go", one},
		{path, `func resize() { _ = unit.Dp(4) }`},
		{path, `func draw() { _ = unit.Dp(6) }`},
		{path, `func draw() { _ = unit.Dp(4); _ = unit.Dp(4) }`},
		{path, `func draw() {}`},
	} {
		if compareInventory(allowed, scanFragment(t, change.path, change.body)) == nil {
			t.Errorf("accepted drift in %s: %s", change.path, change.body)
		}
	}
}

func TestInventoryRemovalRequiresMatchingBaselineReduction(t *testing.T) {
	const path = "panel/view.go"
	before := scanFragment(t, path, `func draw() { _ = unit.Dp(4); _ = unit.Dp(4); _ = unit.Dp(6) }`)
	swapped := scanFragment(t, path, `func draw() { _ = unit.Dp(4); _ = unit.Dp(6); _ = unit.Dp(6) }`)
	if compareInventory(before, swapped) == nil {
		t.Error("one duplicate paid for another at equal total count")
	}
	after := scanFragment(t, path, `func draw() { _ = unit.Dp(4); _ = unit.Dp(6) }`)
	if compareInventory(before, after) == nil {
		t.Error("accepted a stale duplicate allowance")
	}
	reduced := scanFragment(t, path, "func draw() {\n_ = unit.Dp( 4 )\n_ = unit.Dp(6)\n}")
	if err := compareInventory(reduced, after); err != nil {
		t.Errorf("matching reduction rejected after formatting: %v", err)
	}
}

func TestPaletteExceptionsStayWithTheirDefinitions(t *testing.T) {
	for _, tc := range []struct{ path, allowed string }{
		{"terminal/palette.go", `func (p *Palette) indexed() any {return ink.NRGBA{R: value, A: 255}}`},
		{"figure/draw.go", `func nrgba() any {return ink.NRGBA{G: value}}`},
	} {
		if items := scanFragment(t, tc.path, tc.allowed); len(items) != 0 {
			t.Errorf("%s: unexpected drift: %v", tc.path, items)
		}
		items := scanFragment(t, tc.path, `func drawButton() any { return ink.NRGBA{R: 8} }`)
		if len(items) != 1 || compareInventory(nil, items) == nil {
			t.Errorf("%s: expected one rejected addition, got %v", tc.path, items)
		}
	}
	items := scanFragment(t, "terminal/palette.go", `func (v *View) indexed() any {return ink.NRGBA{R: 1}}`)
	if len(items) != 1 || compareInventory(nil, items) == nil {
		t.Errorf("terminal/palette.go: expected lookalike method to be rejected, got %v", items)
	}
}

func TestNewDisplayCodeCannotInheritOldAllowances(t *testing.T) {
	for _, body := range []string{
		`const fieldHeight = 36`, `var margin unit.Dp = 8`, `func draw() { radius := 3 }`,
		`func text() { label += " failed" }`, `func text() string { return "Waiting " + count }`,
		`const size = 13; var terminal = unit.Sp(size)`, `const prefix = "Waiting: "; func status() string { return prefix + value }`,
		`func draw(){ size := 13; _ = unit.Dp(size) }`, `var list = []layout.Inset{{Left: 4}}`,
		`func label() string { return "Failed" + ": " + name }`, `func label() string { s := "Waiting: "; s += name; return s }`,
		`func status() string { state := "Ready"; state = next(); return "Thread " + state }`,
		`func label(name string) string { state := "Ready"; state = "Failed: "; return state + name }`,
	} {
		items := scanFragment(t, "messages/labels.go", body)
		if len(items) != 1 || compareInventory(nil, items) == nil {
			t.Errorf("%s must produce one rejected addition, got %v", body, items)
		}
	}
}
