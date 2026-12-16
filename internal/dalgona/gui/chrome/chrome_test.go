//go:build gui

package chrome

import (
	"image"
	"image/color"
	"math"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"golang.org/x/image/math/fixed"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

var allThemes = []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay}

type testRig struct {
	t      *testing.T
	router *input.Router
	shaper *text.Shaper
	now    time.Time
	size   image.Point
}

func newRig(t *testing.T) *testRig {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	return &testRig{
		t:      t,
		router: new(input.Router),
		shaper: shaper,
		now:    time.Unix(1_800_000_000, 0),
		size:   image.Pt(600, 400),
	}
}

func (r *testRig) frameAt(w layout.Widget) (layout.Dimensions, time.Time, bool) {
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Constraints{Max: r.size},
		Source:      r.router.Source(),
	}
	dims := w(gtx)
	r.router.Frame(ops)
	due, woke := r.router.WakeupTime()
	return dims, due, woke
}

func (r *testRig) frame(w layout.Widget) (layout.Dimensions, bool) {
	dims, _, woke := r.frameAt(w)
	return dims, woke
}

func compositeOver(fg, bg color.NRGBA) color.NRGBA {
	a := float64(fg.A) / 255
	blend := func(f, b uint8) uint8 {
		return uint8(math.Round(float64(f)*a + float64(b)*(1-a)))
	}
	return color.NRGBA{R: blend(fg.R, bg.R), G: blend(fg.G, bg.G), B: blend(fg.B, bg.B), A: 255}
}

func luminance(c color.NRGBA) float64 {
	linear := func(v uint8) float64 {
		s := float64(v) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}

func contrastRatio(a, b color.NRGBA) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func assertSettledFrames(t *testing.T, r *testRig, draw layout.Widget, gotScale *float32, want float32) {
	t.Helper()
	for i := range 5 {
		r.now = r.now.Add(16 * time.Millisecond)
		_, woke := r.frame(draw)
		if woke || *gotScale != want {
			t.Fatalf("settled frame %d: woke=%v scale=%v, want false and %v", i, woke, *gotScale, want)
		}
	}
}

func assertInterpolating(t *testing.T, r *testRig, draw layout.Widget, gotScale *float32, label string) {
	t.Helper()
	r.now = r.now.Add(theme.MotionQuick / 3)
	_, woke := r.frame(draw)
	if !woke || *gotScale <= theme.PressScale || *gotScale >= 1 {
		t.Fatalf("%s: woke=%v scale=%v, want true and strictly between %v and 1", label, woke, *gotScale, theme.PressScale)
	}
}

func TestPressScaleAnimatesThenStopsInvalidating(t *testing.T) {
	r := newRig(t)
	var click widget.Clickable
	var lastScale float32
	draw := func(gtx layout.Context) layout.Dimensions {
		return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			lastScale = PressScale(gtx, &click, false, false)
			return TextButtonFace(gtx, r.shaper, TextButton{
				Click: &click, Label: "Save", Kind: ButtonPoint, Palette: theme.Night.Palette(), Hue: theme.Night.Point("t1"),
			})
		})
	}
	dims, woke := r.frame(draw)
	if woke || lastScale != 1 {
		t.Fatalf("idle button: woke=%v scale=%v, want false and 1", woke, lastScale)
	}
	center := f32.Pt(float32(dims.Size.X)/2, float32(dims.Size.Y)/2)
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: center})
	if _, woke := r.frame(draw); !woke {
		t.Fatal("press start did not request animation frame")
	}
	assertInterpolating(t, r, draw, &lastScale, "mid-press")
	r.now = r.now.Add(theme.MotionQuick)
	assertSettledFrames(t, r, draw, &lastScale, theme.PressScale)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: center})
	if _, woke := r.frame(draw); !woke {
		t.Fatal("release start did not request animation frame")
	}
	assertInterpolating(t, r, draw, &lastScale, "mid-release")
	r.now = r.now.Add(theme.MotionQuick)
	assertSettledFrames(t, r, draw, &lastScale, 1)
}

func checkPressInactive(t *testing.T, name string, disabled, still bool) {
	t.Helper()
	r := newRig(t)
	var click widget.Clickable
	var scale float32
	draw := func(gtx layout.Context) layout.Dimensions {
		return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			scale = PressScale(gtx, &click, disabled, still)
			return TextButtonFace(gtx, r.shaper, TextButton{
				Click: &click, Label: "Run", Kind: ButtonSecondary, Disabled: disabled, Still: still, Palette: theme.Night.Palette(),
			})
		})
	}
	dims, _ := r.frame(draw)
	center := f32.Pt(float32(dims.Size.X)/2, float32(dims.Size.Y)/2)
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: center})
	if _, woke := r.frame(draw); woke || scale != 1 {
		t.Fatalf("press under %s: woke=%v scale=%v, want false and 1", name, woke, scale)
	}
	r.now = r.now.Add(32 * time.Millisecond)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: center})
	if _, woke := r.frame(draw); woke || scale != 1 {
		t.Fatalf("release under %s: woke=%v scale=%v, want false and 1", name, woke, scale)
	}
}

func checkHoverIdle(t *testing.T) {
	t.Helper()
	r := newRig(t)
	var click widget.Clickable
	draw := func(gtx layout.Context) layout.Dimensions {
		return click.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return TextButtonFace(gtx, r.shaper, TextButton{
				Click: &click, Label: "Close", Kind: ButtonQuiet, Palette: theme.Night.Palette(),
			})
		})
	}
	dims, _ := r.frame(draw)
	center := f32.Pt(float32(dims.Size.X)/2, float32(dims.Size.Y)/2)
	r.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Position: center})
	if _, woke := r.frame(draw); !click.Hovered() || woke {
		t.Fatalf("hovered=%v woke=%v, want true and false", click.Hovered(), woke)
	}
	for i := range 4 {
		r.now = r.now.Add(16 * time.Millisecond)
		if _, woke := r.frame(draw); woke {
			t.Fatalf("quiescent hover frame %d requested wakeup", i)
		}
	}
}

func TestPressScaleRespectsReducedMotionDisabledAndHoverIdle(t *testing.T) {
	t.Run("reduced motion", func(t *testing.T) { checkPressInactive(t, "reduced motion", false, true) })
	t.Run("disabled", func(t *testing.T) { checkPressInactive(t, "disabled", true, false) })
	t.Run("hover requests no polling frames", checkHoverIdle)
}

func TestFrostedAndHoverSurfacesMeetWCAGContrast(t *testing.T) {
	for _, name := range allThemes {
		p := name.Palette()
		checkFrostedTheme(t, name, p)
		checkOpaqueFallbacks(t, name)
		checkButtonsContrast(t, name, p)
		if cr := contrastRatio(p.Text, p.Tone); cr < 4.5 {
			t.Errorf("theme %d keycap contrast %.2f < 4.5", name, cr)
		}
	}
}

func checkFrostedTheme(t *testing.T, name theme.Name, p theme.Palette) {
	t.Helper()
	fill := FrostedFill(name, false)
	if fill.A == 255 {
		t.Fatalf("theme %d frosted fill is opaque", name)
	}
	if FrostedBlur(name, false) != theme.ChromeBlur {
		t.Fatalf("theme %d frosted blur = %v, want %v", name, FrostedBlur(name, false), theme.ChromeBlur)
	}
	underlays := []color.NRGBA{p.Canvas, p.Surface, p.Tone, p.Text}
	textRoles := []color.NRGBA{p.Text, p.Dim, p.FailedText, p.AddedText, p.WarningText, p.AccentText}
	for _, under := range underlays {
		ground := compositeOver(fill, under)
		for _, ink := range textRoles {
			if cr := contrastRatio(ink, ground); cr < 4.5 {
				t.Errorf("theme %d frosted over %v: ink %v contrast %.2f < 4.5", name, under, ink, cr)
			}
		}
		if cr := contrastRatio(p.Strong, ground); cr < 3.0 {
			t.Errorf("theme %d frosted over %v: strong edge contrast %.2f < 3.0", name, under, cr)
		}
	}
}

func checkOpaqueFallbacks(t *testing.T, name theme.Name) {
	t.Helper()
	hc := name.WithHighContrast()
	if !IsHighContrast(hc) || IsHighContrast(name) {
		t.Fatalf("IsHighContrast mismatch for theme %d", name)
	}
	for _, pair := range []struct {
		n      theme.Name
		opaque bool
	}{
		{name, true},
		{hc, false},
		{hc, true},
	} {
		if !OpaqueChrome(pair.n, pair.opaque) {
			t.Errorf("OpaqueChrome(%d, %v) = false, want true", pair.n, pair.opaque)
		}
		if got := FrostedFill(pair.n, pair.opaque); got.A != 255 {
			t.Errorf("FrostedFill(%d, %v).A = %d, want 255", pair.n, pair.opaque, got.A)
		}
		if got := FrostedBlur(pair.n, pair.opaque); got != 0 {
			t.Errorf("FrostedBlur(%d, %v) = %v, want 0", pair.n, pair.opaque, got)
		}
		if got := ScrimFill(pair.n, pair.opaque); got.A != 255 {
			t.Errorf("ScrimFill(%d, %v).A = %d, want 255", pair.n, pair.opaque, got.A)
		}
	}
}

func checkButtonsContrast(t *testing.T, name theme.Name, p theme.Palette) {
	t.Helper()
	kinds := []ButtonKind{ButtonQuiet, ButtonSecondary, ButtonPoint, ButtonDestructive, ButtonDecision}
	threads := []string{"a", "b", "c", "d", "thread-0", "thread-1", "thread-2", "thread-3"}
	for _, id := range threads {
		hue := name.Point(id)
		for _, kind := range kinds {
			checkButtonKindContrast(t, name, kind, p, hue)
		}
	}
}

func checkButtonKindContrast(t *testing.T, name theme.Name, kind ButtonKind, p theme.Palette, hue theme.Hue) {
	t.Helper()
	for _, hovered := range []bool{false, true} {
		look := ResolveButtonLook(kind, false, hovered, p, hue)
		bg := buttonGround(p.Surface, look)
		if cr := contrastRatio(look.Ink, bg); cr < 4.5 {
			t.Errorf("theme %d kind %d hovered=%v: contrast %.2f < 4.5", name, kind, hovered, cr)
		}
	}
}

func buttonGround(surface color.NRGBA, look ButtonLook) color.NRGBA {
	bg := surface
	if look.Fill.A > 0 {
		bg = compositeOver(look.Fill, bg)
	}
	if look.HoverOverlay.A > 0 {
		bg = compositeOver(look.HoverOverlay, bg)
	}
	return bg
}

func TestConcentricCornerRadii(t *testing.T) {
	if got := InnerRadius(12, 8); got != 4 {
		t.Fatalf("InnerRadius(12, 8) = %d, want 4", got)
	}
	if got := InnerRadius(8, 12); got != 0 {
		t.Fatalf("InnerRadius(8, 12) = %d, want 0", got)
	}
	if got := InnerRadiusDp(theme.RadiusCard, theme.Space2); got != theme.RadiusEdit {
		t.Fatalf("InnerRadiusDp(RadiusCard, Space2) = %v, want %v", got, theme.RadiusEdit)
	}
	if got := OuterRadius(10, 3); got != 13 {
		t.Fatalf("OuterRadius(10, 3) = %d, want 13", got)
	}
	if got := OuterRadius(0, 3); got != 0 {
		t.Fatalf("OuterRadius(0, 3) = %d, want 0", got)
	}
}

func TestOpticalTrackingChangesMeasuredWidth(t *testing.T) {
	if TrackingFor(theme.SizeDisplay) != theme.TrackingDisplay ||
		TrackingFor(theme.SizeTitle) != theme.TrackingDisplay ||
		TrackingFor(theme.SizeHeading) != theme.TrackingTitle ||
		TrackingFor(theme.SizeBody) != theme.TrackingBody ||
		TrackingFor(theme.SizeCaption) != theme.TrackingCaption {
		t.Fatal("TrackingFor does not match registered theme tracking tokens")
	}
	r := newRig(t)
	p := theme.Night.Palette()
	measure := func(size theme.Sp, tracking float32) int {
		dims, _ := r.frame(func(gtx layout.Context) layout.Dimensions {
			return PaintText(gtx, r.shaper, TextStyle{
				Face: platform.TitleFace, Weight: theme.WeightTitle, Size: size,
				Leading: theme.LeadingCardTitle, Tracking: tracking, Color: p.Text, MaxLines: 1,
			}, "Confirm the change to this thread")
		})
		return dims.Size.X
	}
	baseDisplay := measure(theme.SizeTitle, 0)
	tightDisplay := measure(theme.SizeTitle, theme.TrackingDisplay)
	if tightDisplay >= baseDisplay {
		t.Fatalf("negative display tracking did not tighten width: tracked=%d base=%d", tightDisplay, baseDisplay)
	}
	baseCaption := measure(theme.SizeCaption, 0)
	wideCaption := measure(theme.SizeCaption, theme.TrackingCaption)
	if wideCaption <= baseCaption {
		t.Fatalf("positive caption tracking did not widen width: tracked=%d base=%d", wideCaption, baseCaption)
	}
}

func TestChromeSurfacesAndKeycapsRenderWithoutIdleFrames(t *testing.T) {
	r := newRig(t)
	p := theme.Night.Palette()
	dims, woke := r.frame(func(gtx layout.Context) layout.Dimensions {
		return Card(gtx, theme.Night, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return FrostedBar(gtx, BarStyle{Theme: theme.Night, Edge: BarBottom}, func(gtx layout.Context) layout.Dimensions {
						return KeySequence(gtx, r.shaper, p, "Ctrl+X, Ctrl+C, Ctrl+V")
					})
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return InlineKeycap(gtx, r.shaper, p.Text, "esc")
				}),
			)
		})
	})
	if dims.Size.X == 0 || dims.Size.Y == 0 {
		t.Fatalf("empty chrome render: %v", dims.Size)
	}
	if woke {
		t.Fatal("static chrome surface requested an idle frame")
	}
	nodes := r.router.AppendSemantics(nil)
	var labels []string
	for _, n := range nodes {
		if n.Desc.Label != "" {
			labels = append(labels, n.Desc.Label)
		}
	}
	for _, want := range []string{"Ctrl+X", "Ctrl+C", "Ctrl+V", "esc"} {
		if !slices.Contains(labels, want) {
			t.Errorf("missing keycap semantic label %q among %v", want, labels)
		}
	}
}

func TestOpticalTrackingIgnoresTrailingParagraphBreakGlyph(t *testing.T) {
	line := paragraphBreakGlyphs()
	if got := shiftLineClusters(line, fixed.I(2)); got != fixed.I(2) {
		t.Fatalf("shiftLineClusters with paragraph break = %v, want 2:00", got)
	}
	wantGlyphX(t, "shifted", line, [3]fixed.Int26_6{0, fixed.I(12), fixed.I(22)})
	for _, tc := range []struct {
		name  string
		align text.Alignment
		want  [3]fixed.Int26_6
	}{
		{"end", text.End, [3]fixed.Int26_6{-fixed.I(2), fixed.I(10), fixed.I(20)}},
		{"middle", text.Middle, [3]fixed.Int26_6{-fixed.I(1), fixed.I(11), fixed.I(21)}},
	} {
		aligned := paragraphBreakGlyphs()
		applyLineTracking(aligned, fixed.I(2), tc.align)
		wantGlyphX(t, tc.name, aligned, tc.want)
	}
	r := newRig(t)
	st := TextStyle{
		Face: platform.TitleFace, Weight: theme.WeightTitle, Size: theme.SizeTitle,
		Leading: theme.LeadingCardTitle, Tracking: 0.2, Color: theme.Night.Palette().Text,
	}
	single, _ := r.frame(func(gtx layout.Context) layout.Dimensions { return PaintText(gtx, r.shaper, st, "ab") })
	multi, _ := r.frame(func(gtx layout.Context) layout.Dimensions { return PaintText(gtx, r.shaper, st, "ab\nab") })
	if multi.Size.X != single.Size.X {
		t.Fatalf("multiline tracked width = %d, single line = %d; paragraph break expanded bounds", multi.Size.X, single.Size.X)
	}
}

func paragraphBreakGlyphs() []text.Glyph {
	return []text.Glyph{
		{X: 0, Advance: fixed.I(10), Flags: text.FlagClusterBreak},
		{X: fixed.I(10), Advance: fixed.I(10), Flags: text.FlagClusterBreak},
		{X: fixed.I(20), Advance: 0, Flags: text.FlagClusterBreak | text.FlagLineBreak | text.FlagParagraphBreak},
	}
}

func wantGlyphX(t *testing.T, label string, line []text.Glyph, want [3]fixed.Int26_6) {
	t.Helper()
	got := [3]fixed.Int26_6{line[0].X, line[1].X, line[2].X}
	if got != want {
		t.Fatalf("%s glyph X = %v, want %v", label, got, want)
	}
}

func TestFrostedBarTopPlacesSheenBelowBorder(t *testing.T) {
	if got := barSheenY(BarTop, 2); got != 2 {
		t.Fatalf("barSheenY(BarTop, 2) = %d, want 2", got)
	}
	if got := barSheenY(BarBottom, 2); got != 0 {
		t.Fatalf("barSheenY(BarBottom, 2) = %d, want 0", got)
	}
	if got := barSheenY(BarNone, 2); got != 0 {
		t.Fatalf("barSheenY(BarNone, 2) = %d, want 0", got)
	}
	r := newRig(t)
	for _, edge := range []BarEdge{BarTop, BarBottom, BarNone} {
		dims, woke := r.frame(func(gtx layout.Context) layout.Dimensions {
			return FrostedBar(gtx, BarStyle{Theme: theme.Night, Edge: edge}, func(gtx layout.Context) layout.Dimensions {
				return layout.Dimensions{Size: image.Pt(120, 24)}
			})
		})
		if dims.Size != image.Pt(120, 24) || woke {
			t.Fatalf("FrostedBar edge=%d size=%v woke=%v, want (120,24) false", edge, dims.Size, woke)
		}
	}
}

func (r *testRig) wantScalar(label string, woke, wantWoke bool, got, want float32) {
	r.t.Helper()
	if woke != wantWoke || got != want {
		r.t.Fatalf("%s: woke=%v value=%v, want %v and %v", label, woke, got, wantWoke, want)
	}
}

func (r *testRig) wantScalarBetween(label string, woke bool, got, lo, hi float32) {
	r.t.Helper()
	if !woke || got <= lo || got >= hi {
		r.t.Fatalf("%s: woke=%v value=%v, want true and (%v..%v)", label, woke, got, lo, hi)
	}
}

func (r *testRig) wantTip(label string, woke, wantWoke, visible, wantVisible bool) {
	r.t.Helper()
	if woke != wantWoke || visible != wantVisible {
		r.t.Fatalf("%s: woke=%v visible=%v, want %v and %v", label, woke, visible, wantWoke, wantVisible)
	}
}

func TestEnterMotionAnimatesThenStopsAndRespectsStill(t *testing.T) {
	r := newRig(t)
	var m EnterMotion
	var scale float32
	draw := func(still bool) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			scale = m.Scale(gtx, still)
			return layout.Dimensions{Size: image.Pt(100, 100)}
		}
	}
	_, woke := r.frame(draw(false))
	r.wantScalar("idle EnterMotion", woke, false, scale, 1)
	m.Trigger()
	_, woke = r.frame(draw(false))
	r.wantScalar("EnterMotion start", woke, true, scale, theme.EnterScale)
	r.now = r.now.Add(theme.MotionEnter / 2)
	_, woke = r.frame(draw(false))
	r.wantScalarBetween("EnterMotion mid", woke, scale, theme.EnterScale, 1)
	r.now = r.now.Add(theme.MotionEnter)
	assertSettledFrames(t, r, draw(false), &scale, 1)
	m.Trigger()
	_, woke = r.frame(draw(true))
	r.wantScalar("EnterMotion still", woke, false, scale, 1)
}

func TestTransitionAnimatesReversesAndStops(t *testing.T) {
	r := newRig(t)
	var tr Transition
	var got float32
	draw := func(still bool) layout.Widget {
		return func(gtx layout.Context) layout.Dimensions {
			got = tr.Value(gtx, still)
			return layout.Dimensions{Size: image.Pt(100, 100)}
		}
	}
	tr.Set(1, false)
	_, woke := r.frame(draw(false))
	r.wantScalar("initial Set", woke, false, got, 1)
	tr.Set(0, false)
	_, woke = r.frame(draw(false))
	r.wantScalar("transition start", woke, true, got, 1)
	r.now = r.now.Add(theme.MotionEnter / 2)
	_, woke = r.frame(draw(false))
	r.wantScalarBetween("transition mid", woke, got, 0, 1)
	mid := got
	tr.Set(1, false)
	_, woke = r.frame(draw(false))
	r.wantScalar("transition reverse start", woke, true, got, mid)
	r.now = r.now.Add(theme.MotionEnter / 2)
	_, woke = r.frame(draw(false))
	r.wantScalarBetween("transition reverse", woke, got, mid, 1)
	r.now = r.now.Add(theme.MotionEnter)
	assertSettledFrames(t, r, draw(false), &got, 1)
	tr.Set(0, true)
	_, woke = r.frame(draw(true))
	r.wantScalar("transition still", woke, false, got, 0)
}

func TestTooltipUsesOneShotTimerAndZeroIdleFrames(t *testing.T) {
	r := newRig(t)
	p := theme.Night.Palette()
	var tip Tooltip
	hovered := false
	draw := func(gtx layout.Context) layout.Dimensions {
		return tip.Layout(gtx, TooltipSpec{
			Shaper: r.shaper, Palette: p, Text: "Sandbox off", Hovered: hovered,
		}, func(gtx layout.Context) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(80, 28)}
		})
	}
	_, woke := r.frame(draw)
	r.wantTip("unhovered", woke, false, tip.Visible(), false)
	hovered = true
	start := r.now
	_, due, woke := r.frameAt(draw)
	r.wantTip("hover start", woke, true, tip.Visible(), false)
	if !due.Equal(start.Add(TooltipDelay)) {
		t.Fatalf("tooltip wakeup = %v, want %v", due, start.Add(TooltipDelay))
	}
	r.now = start.Add(TooltipDelay)
	_, woke = r.frame(draw)
	r.wantTip("tooltip shown", woke, false, tip.Visible(), true)
	for range 4 {
		r.now = r.now.Add(16 * time.Millisecond)
		_, woke = r.frame(draw)
		r.wantTip("settled visible", woke, false, tip.Visible(), true)
	}
	hovered = false
	_, woke = r.frame(draw)
	r.wantTip("hover exit", woke, false, tip.Visible(), false)
}

func TestScrollbarScrollsOverflowListWithoutIdleFrames(t *testing.T) {
	r := newRig(t)
	r.size = image.Pt(200, 120)
	p := theme.Night.Palette()
	var bar Scrollbar
	list := layout.List{Axis: layout.Vertical}
	draw := func(gtx layout.Context) layout.Dimensions {
		return bar.LayoutList(gtx, p, &list, 20, func(gtx layout.Context, i int) layout.Dimensions {
			return layout.Dimensions{Size: image.Pt(gtx.Constraints.Max.X, 30)}
		})
	}
	if _, woke := r.frame(draw); woke {
		t.Fatal("idle overflow list requested wakeup")
	}
	if list.Position.First != 0 {
		t.Fatalf("initial First = %d, want 0", list.Position.First)
	}
	trackX := float32(r.size.X - 4)
	r.router.Queue(pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(trackX, 16)})
	r.frame(draw)
	r.router.Queue(pointer.Event{Kind: pointer.Move, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(trackX, 90)})
	r.frame(draw)
	r.router.Queue(pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: f32.Pt(trackX, 90)})
	r.frame(draw)
	r.frame(draw)
	for i := range 5 {
		r.now = r.now.Add(16 * time.Millisecond)
		if _, woke := r.frame(draw); woke {
			t.Fatalf("post-drag scrollbar frame %d requested idle frame", i)
		}
	}
	if list.Position.First == 0 && list.Position.Offset == 0 {
		t.Fatalf("scrollbar drag did not advance list position: %+v", list.Position)
	}
}

func TestInlineKeycapBorderMeetsWCAGContrast(t *testing.T) {
	if inlineKeycapAlpha < 0xd8 {
		t.Fatalf("inlineKeycapAlpha = 0x%x, want >= 0xd8", inlineKeycapAlpha)
	}
	kinds := []ButtonKind{ButtonQuiet, ButtonSecondary, ButtonPoint, ButtonDestructive, ButtonDecision}
	threads := []string{"a", "b", "c", "d", "thread-0", "thread-1", "thread-2", "thread-3"}
	for _, name := range allThemes {
		p := name.Palette()
		for _, id := range threads {
			hue := name.Point(id)
			for _, kind := range kinds {
				checkInlineKeycapContrast(t, name, kind, p, hue)
			}
		}
	}
}

func checkInlineKeycapContrast(t *testing.T, name theme.Name, kind ButtonKind, p theme.Palette, hue theme.Hue) {
	t.Helper()
	for _, hovered := range []bool{false, true} {
		look := ResolveButtonLook(kind, false, hovered, p, hue)
		bg := buttonGround(p.Surface, look)
		edge := look.Ink
		edge.A = inlineKeycapAlpha
		blended := compositeOver(edge, bg)
		if cr := contrastRatio(blended, bg); cr < 3.0 {
			t.Errorf("theme %d kind %d hovered=%v: inline keycap border contrast %.2f < 3.0", name, kind, hovered, cr)
		}
	}
}

func configureHeadlessTestEnv(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return
	}
	if os.Getenv("EGL_PLATFORM") == "" {
		t.Setenv("EGL_PLATFORM", "surfaceless")
	}
	if os.Getenv("LIBGL_ALWAYS_SOFTWARE") == "" {
		t.Setenv("LIBGL_ALWAYS_SOFTWARE", "1")
	}
}

func renderHeadless(t *testing.T, size image.Point, ops *op.Ops) *image.RGBA {
	t.Helper()
	w, err := headless.NewWindow(size.X, size.Y)
	if err != nil {
		t.Fatalf("headless.NewWindow: %v", err)
	}
	defer w.Release()
	if err := w.Frame(ops); err != nil {
		t.Fatalf("headless.Frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: size})
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless.Screenshot: %v", err)
	}
	return img
}

func TestPaintedControlEdgeContrast(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	for _, density := range []int{1, 2} {
		checkPaintedEdges(t, r, density)
	}
}

type paintedControl struct {
	name    theme.Name
	role    string
	bounds  image.Rectangle
	offsets []int
}

func checkPaintedEdges(t *testing.T, r *testRig, density int) {
	t.Helper()
	var samples []paintedControl
	gtx := layout.Context{
		Ops:         new(op.Ops),
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: float32(density), PxPerSp: float32(density)},
		Constraints: layout.Constraints{Max: image.Pt(128, 64).Mul(density)},
		Source:      r.router.Source(),
	}
	row := image.Pt(5*gtx.Constraints.Max.X, gtx.Constraints.Max.Y)
	y := 0
	for _, base := range allThemes {
		for _, name := range []theme.Name{base, base.WithHighContrast()} {
			p := name.Palette()
			FillRect(gtx, p.Surface, image.Rectangle{Max: row}.Add(image.Pt(0, y)))
			stroke := []int{-1, Dp(gtx, theme.BorderWidth)}
			origin := image.Pt(8*density, y+8*density)
			draw := func(role string, offsets []int, w layout.Widget) {
				stack := op.Offset(origin).Push(gtx.Ops)
				size := w(gtx).Size
				stack.Pop()
				samples = append(samples, paintedControl{name, role, image.Rectangle{Min: origin, Max: origin.Add(size)}, offsets})
				origin.X += gtx.Constraints.Max.X
			}
			draw("secondary", stroke, func(gtx layout.Context) layout.Dimensions {
				return TextButtonFace(gtx, r.shaper, TextButton{Kind: ButtonSecondary, Palette: p, Label: "Edit"})
			})
			draw("decision", stroke, func(gtx layout.Context) layout.Dimensions {
				return TextButtonFace(gtx, r.shaper, TextButton{Kind: ButtonDecision, Palette: p, Label: "Allow"})
			})
			draw("keycap", stroke, func(gtx layout.Context) layout.Dimensions {
				return Keycap(gtx, r.shaper, p, "Esc")
			})
			draw("destructive", stroke, func(gtx layout.Context) layout.Dimensions {
				return TextButtonFace(gtx, r.shaper, TextButton{Kind: ButtonDestructive, Palette: p, Label: "Delete"})
			})
			draw("point", []int{-1}, func(gtx layout.Context) layout.Dimensions {
				look := ResolveButtonLook(ButtonPoint, false, false, p, name.Point("thread-0"))
				size := image.Pt(96, 40).Mul(density)
				box := ButtonBox{Look: look, Size: size, Radius: Dp(gtx, theme.RadiusDecision)}
				call, dims := Record(gtx, func(gtx layout.Context) layout.Dimensions {
					return InlineKeycap(gtx, r.shaper, look.Ink, "esc")
				})
				at := size.Sub(dims.Size).Div(2)
				PaintButtonBox(gtx, box, func(gtx layout.Context) {
					Place(gtx, at, call)
				})
				bounds := image.Rectangle{Max: dims.Size}.Add(origin.Add(at))
				samples = append(samples, paintedControl{name, "inline keycap", bounds, stroke})
				return layout.Dimensions{Size: size}
			})
			y += row.Y
		}
	}
	img := renderHeadless(t, image.Pt(row.X, y), gtx.Ops)
	for _, s := range samples {
		s.checkEdges(t, img, density)
	}
}

func (s paintedControl) checkEdges(t *testing.T, img *image.RGBA, density int) {
	t.Helper()
	mid := s.bounds.Min.Add(s.bounds.Size().Div(2))
	check := func(at, inward image.Point) {
		t.Helper()
		edge := color.NRGBA(img.RGBAAt(at.X, at.Y))
		for _, offset := range s.offsets {
			adjacent := at.Add(inward.Mul(offset))
			ground := color.NRGBA(img.RGBAAt(adjacent.X, adjacent.Y))
			if ratio := contrastRatio(edge, ground); ratio < 3 {
				t.Errorf("theme %d %dx %s edge %v at %v against %v at %v: %.3f < 3", s.name, density, s.role, edge, at, ground, adjacent, ratio)
			}
		}
	}
	check(image.Pt(s.bounds.Min.X, mid.Y), image.Pt(1, 0))
	check(image.Pt(s.bounds.Max.X-1, mid.Y), image.Pt(-1, 0))
	check(image.Pt(mid.X, s.bounds.Min.Y), image.Pt(0, 1))
	check(image.Pt(mid.X, s.bounds.Max.Y-1), image.Pt(0, -1))
}

func TestClickableFocusRingPaintsOutsideClipBoundary(t *testing.T) {
	configureHeadlessTestEnv(t)
	r := newRig(t)
	r.size = image.Pt(180, 96)
	p := theme.Night.Palette()
	var click widget.Clickable
	origin := image.Pt(24, 24)
	radius := int(theme.RadiusControl)
	render := func(focus bool) (*image.RGBA, layout.Dimensions) {
		ops := new(op.Ops)
		gtx := layout.Context{
			Ops:         ops,
			Now:         r.now,
			Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
			Constraints: layout.Exact(r.size),
			Source:      r.router.Source(),
		}
		if focus {
			gtx.Execute(key.FocusCmd{Tag: &click})
		}
		FillRect(gtx, p.Canvas, image.Rectangle{Max: r.size})
		stack := op.Offset(origin).Push(gtx.Ops)
		child := gtx
		child.Constraints = layout.Constraints{Max: r.size.Sub(origin)}
		dims := Clickable(child, &click, p.Text, radius, func(gtx layout.Context) layout.Dimensions {
			return TextButtonFace(gtx, r.shaper, TextButton{
				Click: &click, Label: "Save", Kind: ButtonSecondary, Still: true, Palette: p,
			})
		})
		stack.Pop()
		r.router.Frame(ops)
		return renderHeadless(t, r.size, ops), dims
	}
	unfocused, dims := render(false)
	render(true)
	focused, _ := render(true)
	ringOffset := int(theme.FocusOffset) + int(theme.FocusWidth)/2
	midX := origin.X + dims.Size.X/2
	midY := origin.Y + dims.Size.Y/2
	probes := []image.Point{
		{X: midX, Y: origin.Y - ringOffset},
		{X: midX, Y: origin.Y + dims.Size.Y + ringOffset - 1},
		{X: origin.X - ringOffset, Y: midY},
		{X: origin.X + dims.Size.X + ringOffset - 1, Y: midY},
	}
	for _, pt := range probes {
		if unfocused.RGBAAt(pt.X, pt.Y) == focused.RGBAAt(pt.X, pt.Y) {
			t.Fatalf("focus ring pixel at %v outside button %v did not paint (got %v)", pt, image.Rectangle{Min: origin, Max: origin.Add(dims.Size)}, focused.RGBAAt(pt.X, pt.Y))
		}
	}
}
