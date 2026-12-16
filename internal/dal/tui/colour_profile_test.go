package tui

import (
	"image/color"
	"math"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func xtermRGB(index ansi.IndexedColor) uint32 {
	if index >= 232 {
		return (8 + 10*uint32(index-232)) * 0x010101
	}
	cube := [...]uint32{0, 95, 135, 175, 215, 255}
	n := index - 16
	return cube[n/36]<<16 | cube[n/6%6]<<8 | cube[n%6]
}

func cellRGB(t *testing.T, ink color.Color) uint32 {
	t.Helper()
	switch c := ink.(type) {
	case ansi.IndexedColor:
		if c >= 16 {
			return xtermRGB(c)
		}
	case color.RGBA:
		return uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
	}
	t.Fatalf("expected fixed ink, got %T %v", ink, ink)
	return 0
}

func lab(rgb uint32) [3]float64 {
	channel := func(v uint32) float64 {
		s := float64(v&255) / 255
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	f := func(v float64) float64 {
		if v > 216.0/24389 {
			return math.Cbrt(v)
		}
		return (24389.0/27*v + 16) / 116
	}
	r, g, b := channel(rgb>>16), channel(rgb>>8), channel(rgb)
	x := f((0.4124564*r + 0.3575761*g + 0.1804375*b) / 0.95047)
	y := f(0.2126729*r + 0.7151522*g + 0.072175*b)
	z := f((0.0193339*r + 0.119192*g + 0.9503041*b) / 1.08883)
	return [3]float64{116*y - 16, 500 * (x - y), 200 * (y - z)}
}

func colourCells(t *testing.T, text string) *cvt.Emulator {
	t.Helper()
	em := cvt.NewEmulator(120, 12)
	if _, err := em.WriteString(strings.ReplaceAll(text, "\n", "\r\n")); err != nil {
		t.Fatal(err)
	}
	return em
}

type referenceInks struct {
	name    string
	ground  uint32
	roles   [7]uint32
	fills   [4]uint32
	ink     uint32
	profile colorprofile.Profile
}

func (ref referenceInks) colour(value uint32) color.Color {
	if ref.profile == colorprofile.ANSI256 {
		return ansi.IndexedColor(value & 255)
	}
	return color.RGBA{R: byte(value >> 16 & 255), G: byte(value >> 8 & 255), B: byte(value & 255), A: 255}
}

func TestColourProfileVTContrast(t *testing.T) {
	t.Parallel()
	night := [4]uint32{0xB4A1ED, 0x3AA99F, 0x66A0C8, 0xE47DA8}
	day := [4]uint32{0x563790, 0x1C6C66, 0x1A4F8C, 0x87285E}
	light := [7]uint32{0x100F0F, 0x403E3C, 0x6F6E69, 0x71320D, 0x6C201C, 0x3D4C07, 0x664D01}
	for _, ref := range []referenceInks{
		{"night", 0x111113, [7]uint32{0xCECDC3, 0x9F9D96, 0x6F6E69, 0xDA702C, 0xE8705F, 0x879A39, 0xD0A215}, night, 0x100F0F, colorprofile.TrueColor},
		{"soft-night", 0x212225, [7]uint32{0xCECDC3, 0x9F9D96, 0x6F6E69, 0xEC8B49, 0xF89A8A, 0xA0AF54, 0xD0A215}, night, 0x100F0F, colorprofile.TrueColor},
		{"day", 0xFFFCF0, light, day, 0xFFFCF0, colorprofile.TrueColor},
		{"soft-day", 0xE6E4D9, light, day, 0xFFFCF0, colorprofile.TrueColor},
	} {
		for _, palette := range []referenceInks{ref, indexedReference(ref)} {
			t.Run(palette.name+"/"+palette.profile.String(), func(t *testing.T) {
				t.Parallel()
				m := newTestModel(nil, Options{})
				m.screen.themeSetting = palette.name
				m.applyColorProfile(tea.ColorProfileMsg{Profile: palette.profile})
				m.applyBackground(tea.BackgroundColorMsg{Color: ref.colour(ref.ground)})
				checkRoleInks(t, &m, palette)
				checkThreadInks(t, &m, palette)
			})
		}
	}
}

func indexedReference(ref referenceInks) referenceInks {
	if strings.HasSuffix(ref.name, "night") {
		return referenceInks{ref.name, ref.ground, [7]uint32{250, 246, 242, 215, 210, 149, 220}, [4]uint32{141, 80, 75, 212}, 233, colorprofile.ANSI256}
	}
	return referenceInks{ref.name, ref.ground, [7]uint32{233, 238, 242, 94, 88, 22, 58}, [4]uint32{54, 23, 24, 89}, 230, colorprofile.ANSI256}
}

func inkRatio(a, b uint32) float64 {
	x, y := wcagLuminance(a), wcagLuminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

func checkRoleInks(t *testing.T, m *model, ref referenceInks) {
	t.Helper()
	th := m.screen.theme
	row := th.paint(roleText, "T") + th.paint(roleDim, "D") + th.paintHairline("-") + th.paint(roleAccentText, "A") + th.paintBold(roleFailedText, "F") + th.paint(roleAddedText, "+") + th.paint(roleWarningText, "W")
	em := colourCells(t, m.screen.emit(row))
	for x, token := range ref.roles {
		minimum := 4.5
		if x == 2 {
			minimum = 3
		}
		want := ref.colour(token)
		if inkRatio(cellRGB(t, want), ref.ground) < minimum {
			want = nil
		}
		checkCellInk(t, em, string("TD-AF+W"[x]), want)
	}
	md := colourCells(t, m.screen.emit(m.renderMarkdown("# Heading\n\nBody `inline` [source](https://example.test).")))
	for word, column := range map[string]int{"Heading": 0, "inline": 0, "Body": 0, "source": 3} {
		checkCellInk(t, md, word, em.CellAt(column, 0).Style.Fg)
	}
}

func checkCellInk(t *testing.T, em *cvt.Emulator, word string, want color.Color) {
	t.Helper()
	y, x := markerPosition(t, em, word)
	cell := em.CellAt(x, y).Style
	if cell.Fg != want || cell.Bg != nil || cell.Attrs&emulatorFaint != 0 || want == nil && cell.Attrs&emulatorBold == 0 {
		t.Errorf("cell %d,%d: got %+v, want ink %v without dimming", x, y, cell, want)
	}
}

func checkThreadInks(t *testing.T, m *model, ref referenceInks) {
	t.Helper()
	th := m.screen.theme
	for hue, token := range ref.fills {
		em := colourCells(t, m.screen.emit(th.liveTag(hue, "W")+th.hueText(hue, m.iconSet().prompt)+th.paintBold(roleFailedText, "F")))
		point := renderedStyleAt(em, 0, 0)
		if fault := pointCellFault(point, ref.colour(token), ref.colour(ref.ink)); fault != "" {
			t.Fatalf("hue %d: %s", hue, fault)
		}
		if prompt := renderedStyleAt(em, 1, 0); prompt.fg != point.bg || prompt.bg != nil || !prompt.bold {
			t.Fatalf("hue %d prompt = %+v, point = %+v", hue, prompt, point)
		}
		fill := cellRGB(t, point.bg)
		checkTextContrast(t, themeName(ref.name), fill, cellRGB(t, point.fg))
		checkTextContrast(t, themeName(ref.name), ref.ground, fill)
		a, b := lab(fill), lab(cellRGB(t, em.CellAt(2, 0).Style.Fg))
		if distance := math.Hypot(a[0]-b[0], math.Hypot(a[1]-b[1], a[2]-b[2])); distance < 20 {
			t.Errorf("hue %d is only %.3f from failure red", hue, distance)
		}
	}
}

func TestANSI16OnlyColoursRedundantMarks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		ground color.Color
		marks  [7]ansi.BasicColor
	}{
		{color.Black, [7]ansi.BasicColor{14, 14, 12, 13, 10, 9, 11}},
		{color.White, [7]ansi.BasicColor{6, 6, 4, 5, 2, 1, 3}},
	} {
		m := newTestModel(nil, Options{})
		m.applyColorProfile(tea.ColorProfileMsg{Profile: colorprofile.ANSI})
		m.applyBackground(tea.BackgroundColorMsg{Color: tc.ground})
		th := m.screen.theme
		var row string
		for hue := range 4 {
			row += th.hueText(hue, m.iconSet().prompt)
		}
		row += diffBodyPaint(th, diffRow{kind: diffAdded, text: "+new"}) + diffBodyPaint(th, diffRow{kind: diffRemoved, text: "-old"})
		row += th.liveTag(0, "W") + th.paint(roleDim, "D") + th.paint(roleWarningText, "Offline") + th.paintBold(roleFailedText, "Failed")
		em := colourCells(t, m.screen.emit(row))
		checkANSIMarks(t, em, tc.marks)
		quota := m.renderScalarWindowRow(rpc.ProviderQuotaSnapshot{UsedPct: 80})
		bar := colourCells(t, m.screen.emit(quota))
		y, x := markerPosition(t, bar, "▪")
		if got := bar.CellAt(x, y).Style.Fg; got != tc.marks[6] {
			t.Errorf("warning bar = %v, want %v", got, tc.marks[6])
		}
	}
}

func checkANSIMarks(t *testing.T, em *cvt.Emulator, marks [7]ansi.BasicColor) {
	t.Helper()
	for i, x := range []int{0, 1, 2, 3, 4, 8} {
		if got := em.CellAt(x, 0).Style.Fg; got != marks[i] {
			t.Errorf("ANSI mark %d = %v, want %v", x, got, marks[i])
		}
	}
	for x := 5; x < 27; x++ {
		if x == 8 {
			continue
		}
		style := em.CellAt(x, 0).Style
		if style.Fg != nil || style.Bg != nil || style.Attrs&emulatorFaint != 0 {
			t.Errorf("ANSI text cell %d uses colour or faint: %+v", x, style)
		}
	}
	if fault := pointCellFault(renderedStyleAt(em, 12, 0), nil, nil); fault != "" {
		t.Fatal(fault)
	}
}

func TestColourFallbackUsesMeasuredGround(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.themeSetting = "soft-day"
	m.applyColorProfile(tea.ColorProfileMsg{Profile: colorprofile.ANSI256})
	checkRoleInks(t, &m, indexedReference(referenceInks{name: "soft-day", ground: 0xE6E4D9}))
	for _, ground := range []uint32{0xE7E5DA, 0xE6E4D9, 0x212225, 0xFFFCF0} {
		m.applyBackground(tea.BackgroundColorMsg{Color: referenceInks{}.colour(ground)})
		checkRoleInks(t, &m, indexedReference(referenceInks{name: "soft-day", ground: ground}))
	}
	m.screen.themeSetting = "night"
	m.applyColorProfile(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	for _, ground := range []uint32{0x484848, 0xB4A1ED} {
		ref := referenceInks{name: "night", ground: ground, profile: colorprofile.TrueColor, roles: [7]uint32{0xCECDC3, 0x9F9D96, 0x6F6E69, 0xDA702C, 0xE8705F, 0x879A39, 0xD0A215}}
		m.applyBackground(tea.BackgroundColorMsg{Color: ref.colour(ground)})
		checkRoleInks(t, &m, ref)
		th := m.screen.theme
		em := colourCells(t, m.screen.emit(th.liveTag(0, "W")+th.hueText(0, m.iconSet().prompt)))
		checkCellInk(t, em, "›", nil)
		fill, ink := ref.colour(0xB4A1ED), ref.colour(0x100F0F)
		if inkRatio(ground, 0xB4A1ED) < 3 {
			fill, ink = nil, nil
		}
		if fault := pointCellFault(renderedStyleAt(em, 0, 0), fill, ink); fault != "" {
			t.Errorf("ground #%06X: %s", ground, fault)
		}
	}
}

func TestAutoColourChangesOnlyDockAndFutureRows(t *testing.T) {
	t.Parallel()
	for _, setting := range []string{"auto", "auto-soft"} {
		m := newTestModel(nil, Options{})
		m.screen.themeSetting = setting
		m.applyColorProfile(tea.ColorProfileMsg{Profile: colorprofile.ANSI256})
		m.applyBackground(tea.BackgroundColorMsg{})
		for _, r := range "draft" {
			m, _ = drive(t, m, press(r, 0, string(r)))
		}
		m.commit("early", []string{m.screen.theme.paint(roleDim, "early")})
		if view := m.View().Content; colourSGR(t, view) || !strings.Contains(stripANSI(view), "draft") {
			t.Fatalf("%s before discovery: %q", setting, view)
		}
		m.applyBackground(tea.BackgroundColorMsg{Color: color.Black})
		m.commit("dark", []string{m.screen.theme.paint(roleDim, "dark")})
		if view := m.View().Content; !strings.Contains(view, "38;5;246") {
			t.Fatalf("%s dark dock: %q", setting, view)
		}
		m.applyBackground(tea.BackgroundColorMsg{Color: color.White})
		m.commit("light", []string{m.screen.theme.paint(roleDim, "light")})
		if view := m.View().Content; !strings.Contains(view, "38;5;238") {
			t.Fatalf("%s light dock: %q", setting, view)
		}
		checkCommittedInks(t, &m, setting)
	}
}

func checkCommittedInks(t *testing.T, m *model, setting string) {
	t.Helper()
	chunk, ok := m.nextChunk(12)
	if !ok {
		t.Fatal("no committed rows")
	}
	em := colourCells(t, chunk)
	for label, expected := range map[string]color.Color{"early": nil, "dark": ansi.IndexedColor(246), "light": ansi.IndexedColor(238)} {
		y, x := markerPosition(t, em, label)
		style := em.CellAt(x, y).Style
		if style.Fg != expected || style.Attrs&emulatorFaint != 0 {
			t.Fatalf("%s: %s row changed: %+v, want %v", setting, label, style, expected)
		}
	}
	m.applyBackground(tea.BackgroundColorMsg{Color: color.Black})
	if chunk, ok := m.nextChunk(12); ok {
		t.Fatalf("repainted history: %q", chunk)
	}
}

func TestColourOffVTDefaults(t *testing.T) {
	t.Parallel()
	for _, profile := range []colorprofile.Profile{colorprofile.ASCII, colorprofile.ANSI, colorprofile.ANSI256, colorprofile.TrueColor} {
		m := newTestModel(nil, Options{})
		if profile != colorprofile.ASCII {
			m.applyEnv(tea.EnvMsg{"NO_COLOR=0"})
		}
		m.applyColorProfile(tea.ColorProfileMsg{Profile: profile})
		m.applyBackground(tea.BackgroundColorMsg{Color: color.Black})
		m.thread.state = stateRunning
		m.input.composer.SetValue("draft")
		view := m.View().Content
		if colourSGR(t, view) {
			t.Fatalf("%s: disabled colour in %q", profile, view)
		}
		em := colourCells(t, view)
		y, x := markerPosition(t, em, "Working")
		if fault := pointCellFault(renderedStyleAt(em, x, y), nil, nil); fault != "" {
			t.Errorf("%s: %s", profile, fault)
		}
		y, x = markerPosition(t, em, "draft")
		if attrs := em.CellAt(x, y).Style.Attrs; attrs&emulatorFaint != 0 {
			t.Errorf("%s: draft is dimmed", profile)
		}
	}
}
