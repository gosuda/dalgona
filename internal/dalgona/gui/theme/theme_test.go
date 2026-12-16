package theme

import (
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func wcagChannel(c uint8) float64 {
	s := float64(c) / 255
	if s <= 0.04045 {
		return s / 12.92
	}
	return math.Pow((s+0.055)/1.055, 2.4)
}

func wcagLuminance(c color.NRGBA) float64 {
	return 0.2126*wcagChannel(c.R) + 0.7152*wcagChannel(c.G) + 0.0722*wcagChannel(c.B)
}

func wcagRatio(a, b color.NRGBA) float64 {
	la, lb := wcagLuminance(a), wcagLuminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

type roleOf func(Palette) color.NRGBA

var (
	textRoles = map[string]roleOf{
		"text":         func(p Palette) color.NRGBA { return p.Text },
		"dim":          func(p Palette) color.NRGBA { return p.Dim },
		"accent-text":  func(p Palette) color.NRGBA { return p.AccentText },
		"failed-text":  func(p Palette) color.NRGBA { return p.FailedText },
		"added-text":   func(p Palette) color.NRGBA { return p.AddedText },
		"warning-text": func(p Palette) color.NRGBA { return p.WarningText },
	}
	groundRoles = map[string]roleOf{
		"canvas":  func(p Palette) color.NRGBA { return p.Canvas },
		"surface": func(p Palette) color.NRGBA { return p.Surface },
		"tone":    func(p Palette) color.NRGBA { return p.Tone },
	}
	fixedThemes = []Name{Night, SoftNight, Day, SoftDay}
)

type contrastRule struct {
	fg, bg string
	min    float64
}

func contrastRules() []contrastRule {
	var rules []contrastRule
	for bg := range groundRoles {
		for fg := range textRoles {
			rules = append(rules, contrastRule{fg: fg, bg: bg, min: 4.5})
		}
		rules = append(rules, contrastRule{fg: "strong", bg: bg, min: 3})
	}
	return rules
}

func role(name string) roleOf {
	if name == "strong" {
		return func(p Palette) color.NRGBA { return p.Strong }
	}
	if r, ok := textRoles[name]; ok {
		return r
	}
	return groundRoles[name]
}

func TestEveryThemeMeetsTextAndEdgeContrast(t *testing.T) {
	for _, name := range fixedThemes {
		p := name.Palette()
		for _, rule := range contrastRules() {
			if r := wcagRatio(role(rule.fg)(p), role(rule.bg)(p)); r < rule.min {
				t.Errorf("theme %d %s on %s = %.2f, want at least %v", name, rule.fg, rule.bg, r, rule.min)
			}
		}
	}
}

func TestEveryThreadHueHasLegibleInkAndVisibleFill(t *testing.T) {
	for _, name := range fixedThemes {
		p := name.Palette()
		for index := range HueCount {
			hue := name.hueAt(index)
			if hue.Fill == p.AccentText {
				t.Errorf("%v hue %d uses the accent as thread identity", name, index)
			}
			if r := wcagRatio(hue.Ink, hue.Fill); r < 4.5 {
				t.Errorf("%v hue %d ink on fill = %.2f, want at least 4.5", name, index, r)
			}
			if r := wcagRatio(hue.Fill, p.Canvas); r < 3 {
				t.Errorf("%v hue %d fill on canvas = %.2f, want at least 3", name, index, r)
			}
		}
	}
}

func fnv1a32(s string) uint32 {
	h := uint32(2166136261)
	for i := range len(s) {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func TestThreadHueIndexIsFNV1aOfUTF8Bytes(t *testing.T) {
	ids := []string{"a", "thread-1", "019a2b3c-4d5e-7f80-9a1b-2c3d4e5f6071", "스레드", "👩‍💻", "t\x00z"}
	for _, id := range ids {
		want := int(fnv1a32(id) % 4)
		got, ok := ThreadHueIndex(id)
		if !ok || got != want {
			t.Errorf("ThreadHueIndex(%q) = %d, %v; want %d, true", id, got, ok, want)
		}
		if again, _ := ThreadHueIndex(id); again != got {
			t.Errorf("ThreadHueIndex(%q) changed from %d to %d", id, got, again)
		}
	}
}

func TestThreadHueFollowsTheNightOrDayPair(t *testing.T) {
	id := "thread-1"
	night, okNight := Night.ThreadHue(id)
	softNight, okSoftNight := SoftNight.ThreadHue(id)
	day, okDay := Day.ThreadHue(id)
	softDay, okSoftDay := SoftDay.ThreadHue(id)
	if !okNight || !okSoftNight || !okDay || !okSoftDay {
		t.Fatal("an open thread carries no hue")
	}
	if night != softNight {
		t.Errorf("soft-night hue %v differs from night hue %v", softNight, night)
	}
	if day != softDay {
		t.Errorf("soft-day hue %v differs from day hue %v", softDay, day)
	}
	if night == day {
		t.Errorf("night and day share hue %v", night)
	}
}

func TestViewWithoutThreadCarriesNoHue(t *testing.T) {
	if hue, ok := Night.ThreadHue(""); ok {
		t.Fatalf("empty thread id carries hue %v", hue)
	}
}

func TestPointUsesThreadHueElseTheBrowserEmptyViewCyan(t *testing.T) {
	cyanNight := color.NRGBA{R: 0x3A, G: 0xA9, B: 0x9F, A: 0xff}
	cyanDay := color.NRGBA{R: 0x1C, G: 0x6C, B: 0x66, A: 0xff}
	if got := Night.Point("").Fill; got != cyanNight {
		t.Errorf("night empty-view point = %v, want cyan %v", got, cyanNight)
	}
	if got := SoftDay.Point("").Fill; got != cyanDay {
		t.Errorf("soft-day empty-view point = %v, want cyan %v", got, cyanDay)
	}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		hue, _ := Day.ThreadHue(id)
		if got := Day.Point(id); got != hue {
			t.Errorf("point of thread %q = %v, want its hue %v", id, got, hue)
		}
	}
}

func TestStoredSettingParsesAndResolves(t *testing.T) {
	cases := []struct {
		stored string
		dark   bool
		want   Name
	}{
		{"auto", true, Night},
		{"auto", false, Day},
		{"auto-soft", true, SoftNight},
		{"auto-soft", false, SoftDay},
		{"night", false, Night},
		{"soft-night", false, SoftNight},
		{"day", true, Day},
		{"soft-day", true, SoftDay},
		{"sepia", true, Night},
		{"", false, Day},
	}
	for _, c := range cases {
		if got := ParseSetting(c.stored).Resolve(c.dark); got != c.want {
			t.Errorf("ParseSetting(%q).Resolve(%v) = %v, want %v", c.stored, c.dark, got, c.want)
		}
	}
	if got := ParseSetting("sepia"); got != SettingAuto {
		t.Errorf("unknown setting displays as %q, want auto", got)
	}
}

func TestSpaceTokensFollowFourPixelSteps(t *testing.T) {
	steps := []Dp{Space1, Space2, Space3, Space4, Space5, Space6, Space7, Space8}
	for i, value := range steps {
		if want := Dp(4 * (i + 1)); value != want {
			t.Errorf("space%d = %v, want %v", i+1, value, want)
		}
	}
}

func TestRemOriginTokensUseTheSixteenPixelBaseline(t *testing.T) {
	rems := []struct {
		name  string
		value Dp
		rem   float32
	}{
		{"transcriptMaxWidth", TranscriptMaxWidth, 56},
		{"shellStackWidth", ShellStackWidth, 52},
		{"threadListStackCap", ThreadListStackCap, 18},
		{"statusCompactWidth", StatusCompactWidth, 40},
		{"statusDropFolderWidth", StatusDropFolderWidth, 30},
		{"statusDropQueueWidth", StatusDropQueueWidth, 26},
		{"statusDropEffortWidth", StatusDropEffortWidth, 16},
		{"statusDropMarkWidth", StatusDropMarkWidth, 12},
		{"modalMaxWidth", ModalMaxWidth, 70},
		{"idleDockClearance", IdleDockClearance, 6},
		{"titleBasis", TitleBasis, 16},
		{"bandMinWidth", BandMinWidth, 8},
	}
	for _, r := range rems {
		if want := Dp(r.rem * 16); r.value != want {
			t.Errorf("%s = %v, want %v from %vrem", r.name, r.value, want, r.rem)
		}
	}
}

func TestHighContrastDrawsEdgesInTextInkAndKeepsEveryOtherRole(t *testing.T) {
	for _, n := range fixedThemes {
		base, contrast := n.Palette(), n.WithHighContrast().Palette()
		if contrast.Line != base.Text || contrast.Strong != base.Text {
			t.Errorf("theme %d high contrast edges line %v strong %v, want text %v", n, contrast.Line, contrast.Strong, base.Text)
		}
		contrast.Line, contrast.Strong = base.Line, base.Strong
		if contrast != base {
			t.Errorf("theme %d high contrast changed a role other than the edges", n)
		}
		if got, want := n.WithHighContrast().Point("t1"), n.Point("t1"); got != want {
			t.Errorf("theme %d high contrast changed the thread hue %v to %v", n, want, got)
		}
		if n.WithHighContrast().WithHighContrast() != n.WithHighContrast() {
			t.Errorf("theme %d high contrast is not idempotent", n)
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		mod, readErr := os.ReadFile(filepath.Join(dir, "go.mod"))
		if readErr == nil && strings.HasPrefix(string(mod), "module github.com/gosuda/dalgona") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod above %s", dir)
		}
		dir = parent
	}
}

func readRepoFile(t *testing.T, root string, parts ...string) string {
	t.Helper()
	path := filepath.Join(append([]string{root}, parts...)...)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func stripOuterTicks(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return s[1 : len(s)-1]
	}
	return s
}

func splitMarkdownRow(line string) []string {
	body := strings.TrimSpace(line)
	body = strings.TrimPrefix(body, "|")
	body = strings.TrimSuffix(body, "|")
	var cells []string
	var cur strings.Builder
	inTicks := false
	for _, r := range body {
		if r == '`' {
			inTicks = !inTicks
		}
		if r == '|' && !inTicks {
			cells = append(cells, stripOuterTicks(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	cells = append(cells, stripOuterTicks(cur.String()))
	return cells
}

func parseTablesUnderHeading(t *testing.T, markdown, heading string) [][][]string {
	t.Helper()
	lines := strings.Split(markdown, "\n")
	var tables [][][]string
	inSection := false
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "#") {
			title := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			inSection = title == heading
			continue
		}
		if !inSection || !strings.HasPrefix(trimmed, "|") {
			continue
		}
		rows, next := readMarkdownTable(lines, i)
		tables = append(tables, rows)
		i = next
	}
	if len(tables) == 0 {
		t.Fatalf("no table under %q", heading)
	}
	return tables
}

func readMarkdownTable(lines []string, headerLine int) ([][]string, int) {
	var rows [][]string
	for i := headerLine; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "|") {
			return rows, i - 1
		}
		if i != headerLine+1 {
			rows = append(rows, splitMarkdownRow(trimmed))
		}
	}
	return rows, len(lines) - 1
}

func parseTableUnderHeading(t *testing.T, markdown, heading string) [][]string {
	t.Helper()
	tables := parseTablesUnderHeading(t, markdown, heading)
	if len(tables) != 1 || len(tables[0]) < 2 {
		t.Fatalf("expected 1 non-empty table under %q, got %d", heading, len(tables))
	}
	return tables[0][1:]
}

func skipSpaceAndComma(src string, pos int) int {
	for pos < len(src) && (src[pos] == ' ' || src[pos] == '\t' || src[pos] == '\n' || src[pos] == ',') {
		pos++
	}
	return pos
}

func readQuotedString(t *testing.T, src string, pos int) (string, int) {
	t.Helper()
	quote := src[pos]
	if quote != '"' && quote != '\'' {
		t.Fatalf("expected quote in scale.ts at %d, got %q", pos, src[pos:])
	}
	end := strings.IndexByte(src[pos+1:], quote)
	if end < 0 {
		t.Fatalf("unterminated string in scale.ts at %d", pos)
	}
	return src[pos+1 : pos+1+end], pos + end + 2
}

func parseScaleTS(t *testing.T, src string) map[string]string {
	t.Helper()
	start := strings.Index(src, "{")
	end := strings.LastIndex(src, "}")
	if start < 0 || end <= start {
		t.Fatalf("cannot locate object literal in scale.ts")
	}
	body := src[start+1 : end]
	out := map[string]string{}
	for pos := skipSpaceAndComma(body, 0); pos < len(body); pos = skipSpaceAndComma(body, pos) {
		colon := strings.IndexByte(body[pos:], ':')
		if colon < 0 {
			t.Fatalf("malformed entry in scale.ts at %q", body[pos:])
		}
		key := strings.TrimSpace(body[pos : pos+colon])
		valStart := skipSpaceAndComma(body, pos+colon+1)
		val, nextPos := readQuotedString(t, body, valStart)
		out[key] = val
		pos = nextPos
	}
	return out
}

func evalGoConstExpr(t *testing.T, expr ast.Expr) float64 {
	t.Helper()
	switch e := expr.(type) {
	case *ast.BasicLit:
		v, err := strconv.ParseFloat(e.Value, 64)
		if err != nil {
			t.Fatalf("cannot parse literal %q: %v", e.Value, err)
		}
		return v
	case *ast.UnaryExpr:
		if e.Op == token.SUB {
			return -evalGoConstExpr(t, e.X)
		}
	case *ast.BinaryExpr:
		return evalGoBinaryExpr(t, e)
	}
	t.Fatalf("unsupported constant expression %T", expr)
	return 0
}

func evalGoBinaryExpr(t *testing.T, e *ast.BinaryExpr) float64 {
	t.Helper()
	if e.Op == token.QUO {
		return evalGoConstExpr(t, e.X) / evalGoConstExpr(t, e.Y)
	}
	if e.Op == token.MUL {
		if sel, ok := e.Y.(*ast.SelectorExpr); ok && sel.Sel.Name == "Millisecond" {
			return evalGoConstExpr(t, e.X)
		}
	}
	t.Fatalf("unsupported binary operator %s", e.Op)
	return 0
}

func parseScaleGoConsts(t *testing.T, path string) map[string]float64 {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		collectConstSpecs(t, gen, out)
	}
	return out
}

func collectConstSpecs(t *testing.T, gen *ast.GenDecl, out map[string]float64) {
	t.Helper()
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, name := range vs.Names {
			if !name.IsExported() {
				continue
			}
			out[name.Name] = evalGoConstExpr(t, vs.Values[i])
		}
	}
}

func stripDesignUnit(s string) (string, string, bool) {
	for _, suffix := range []string{"px", "ms", "s", "ch", "em", "dp", "sp"} {
		if stripped, ok := strings.CutSuffix(s, suffix); ok {
			return strings.TrimSpace(stripped), suffix, true
		}
	}
	return s, "", false
}

func parseDesignScalar(t *testing.T, raw string) (float64, string) {
	t.Helper()
	trimmed := strings.TrimSpace(raw)
	if num, den, ok := strings.Cut(trimmed, "/"); ok {
		a, errA := strconv.ParseFloat(strings.TrimSpace(num), 64)
		b, errB := strconv.ParseFloat(strings.TrimSpace(den), 64)
		if errA != nil || errB != nil || b == 0 {
			t.Fatalf("invalid ratio %q", raw)
		}
		return a / b, ""
	}
	numStr, unit, hasUnit := stripDesignUnit(trimmed)
	v, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		t.Fatalf("invalid number %q: %v", raw, err)
	}
	if hasUnit && unit == "s" {
		return v * 1000, "ms"
	}
	return v, unit
}

func parseDesignCurve(t *testing.T, raw string) [4]float32 {
	t.Helper()
	trimmed := strings.TrimSpace(raw)
	inner, ok := strings.CutPrefix(trimmed, "cubic-bezier(")
	if !ok || !strings.HasSuffix(inner, ")") {
		t.Fatalf("invalid curve %q", raw)
	}
	parts := strings.Split(strings.TrimSuffix(inner, ")"), ",")
	if len(parts) != 4 {
		t.Fatalf("curve %q does not have 4 coordinates", raw)
	}
	var out [4]float32
	for i, part := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(part), 32)
		if err != nil {
			t.Fatalf("invalid curve coordinate %q: %v", part, err)
		}
		out[i] = float32(v)
	}
	return out
}

type goScalarBinding struct {
	goName string
	val    float64
}

type goCurveBinding struct {
	names  [4]string
	points [4]float32
}

func goSharedScalars() map[string]goScalarBinding {
	return map[string]goScalarBinding{
		"sizeCaption":           {"SizeCaption", float64(SizeCaption)},
		"sizeSmall":             {"SizeSmall", float64(SizeSmall)},
		"sizeLabel":             {"SizeLabel", float64(SizeLabel)},
		"sizeBody":              {"SizeBody", float64(SizeBody)},
		"sizeHeading":           {"SizeHeading", float64(SizeHeading)},
		"sizeTitle":             {"SizeTitle", float64(SizeTitle)},
		"sizeDisplay":           {"SizeDisplay", float64(SizeDisplay)},
		"leadingTight":          {"LeadingTight", float64(LeadingTight)},
		"leadingBody":           {"LeadingBody", float64(LeadingBody)},
		"leadingCode":           {"LeadingCode", float64(LeadingCode)},
		"leadingCardTitle":      {"LeadingCardTitle", float64(LeadingCardTitle)},
		"leadingCommand":        {"LeadingCommand", float64(LeadingCommand)},
		"leadingDirectory":      {"LeadingDirectory", float64(LeadingDirectory)},
		"leadingReason":         {"LeadingReason", float64(LeadingReason)},
		"leadingLabel":          {"LeadingLabel", float64(LeadingLabel)},
		"leadingQuestion":       {"LeadingQuestion", float64(LeadingQuestion)},
		"leadingOption":         {"LeadingOption", float64(LeadingOption)},
		"leadingDescription":    {"LeadingDescription", float64(LeadingDescription)},
		"weightText":            {"WeightText", float64(WeightText)},
		"weightTitle":           {"WeightTitle", float64(WeightTitle)},
		"weightControl":         {"WeightControl", float64(WeightControl)},
		"weightStrong":          {"WeightStrong", float64(WeightStrong)},
		"space1":                {"Space1", float64(Space1)},
		"space2":                {"Space2", float64(Space2)},
		"space3":                {"Space3", float64(Space3)},
		"space4":                {"Space4", float64(Space4)},
		"space5":                {"Space5", float64(Space5)},
		"space6":                {"Space6", float64(Space6)},
		"space7":                {"Space7", float64(Space7)},
		"space8":                {"Space8", float64(Space8)},
		"radiusTag":             {"RadiusTag", float64(RadiusTag)},
		"radiusControl":         {"RadiusControl", float64(RadiusControl)},
		"radiusCard":            {"RadiusCard", float64(RadiusCard)},
		"radiusField":           {"RadiusField", float64(RadiusField)},
		"radiusDecision":        {"RadiusDecision", float64(RadiusDecision)},
		"radiusDiffLine":        {"RadiusDiffLine", float64(RadiusDiffLine)},
		"radiusEdit":            {"RadiusEdit", float64(RadiusEdit)},
		"borderWidth":           {"BorderWidth", float64(BorderWidth)},
		"controlHeight":         {"ControlHeight", float64(ControlHeight)},
		"targetMin":             {"TargetMin", float64(TargetMin)},
		"focusWidth":            {"FocusWidth", float64(FocusWidth)},
		"focusOffset":           {"FocusOffset", float64(FocusOffset)},
		"fieldHeight":           {"FieldHeight", float64(FieldHeight)},
		"fieldActionHeight":     {"FieldActionHeight", float64(FieldActionHeight)},
		"tagHeight":             {"TagHeight", float64(TagHeight)},
		"tagMinWidth":           {"TagMinWidth", float64(TagMinWidth)},
		"dotSize":               {"DotSize", float64(DotSize)},
		"threadDotSize":         {"ThreadDotSize", float64(ThreadDotSize)},
		"commandMinHeight":      {"CommandMinHeight", float64(CommandMinHeight)},
		"commandMargin":         {"CommandMargin", float64(CommandMargin)},
		"commandPaddingBlock":   {"CommandPaddingBlock", float64(CommandPaddingBlock)},
		"directoryMargin":       {"DirectoryMargin", float64(DirectoryMargin)},
		"reasonMargin":          {"ReasonMargin", float64(ReasonMargin)},
		"decisionHeight":        {"DecisionHeight", float64(DecisionHeight)},
		"decisionPadding":       {"DecisionPadding", float64(DecisionPadding)},
		"primaryDecisionHeight": {"PrimaryDecisionHeight", float64(PrimaryDecisionHeight)},
		"quietDecisionGap":      {"QuietDecisionGap", float64(QuietDecisionGap)},
		"questionMargin":        {"QuestionMargin", float64(QuestionMargin)},
		"optionHeight":          {"OptionHeight", float64(OptionHeight)},
		"optionPaddingBlock":    {"OptionPaddingBlock", float64(OptionPaddingBlock)},
		"optionPaddingInline":   {"OptionPaddingInline", float64(OptionPaddingInline)},
		"optionMarkColumn":      {"OptionMarkColumn", float64(OptionMarkColumn)},
		"optionDescriptionRow":  {"OptionDescriptionRow", float64(OptionDescriptionRow)},
		"optionGap":             {"OptionGap", float64(OptionGap)},
		"optionMarkSize":        {"OptionMarkSize", float64(OptionMarkSize)},
		"selectionBarWidth":     {"SelectionBarWidth", float64(SelectionBarWidth)},
		"otherGap":              {"OtherGap", float64(OtherGap)},
		"questionActionWidth":   {"QuestionActionWidth", float64(QuestionActionWidth)},
		"questionActionHeight":  {"QuestionActionHeight", float64(QuestionActionHeight)},
		"metaHeight":            {"MetaHeight", float64(MetaHeight)},
		"diffLineHeight":        {"DiffLineHeight", float64(DiffLineHeight)},
		"diffNumberWidth":       {"DiffNumberWidth", float64(DiffNumberWidth)},
		"diffSignWidth":         {"DiffSignWidth", float64(DiffSignWidth)},
		"diffPadding":           {"DiffPadding", float64(DiffPadding)},
		"targetNoteWidth":       {"TargetNoteWidth", float64(TargetNoteWidth)},
		"elapsedWidth":          {"ElapsedWidthChars", float64(ElapsedWidthChars)},
		"motionBreath":          {"MotionBreath", float64(MotionBreath / time.Millisecond)},
		"motionQuick":           {"MotionQuick", float64(MotionQuick / time.Millisecond)},
		"motionEnter":           {"MotionEnter", float64(MotionEnter / time.Millisecond)},
		"breathFloor":           {"BreathFloor", float64(BreathFloor)},
		"pressScale":            {"PressScale", float64(PressScale)},
		"enterScale":            {"EnterScale", float64(EnterScale)},
		"trackingDisplay":       {"TrackingDisplay", float64(TrackingDisplay)},
		"trackingTitle":         {"TrackingTitle", float64(TrackingTitle)},
		"trackingBody":          {"TrackingBody", float64(TrackingBody)},
		"trackingCaption":       {"TrackingCaption", float64(TrackingCaption)},
		"chromeOpacity":         {"ChromeOpacity", float64(ChromeOpacity)},
		"chromeBlur":            {"ChromeBlur", float64(ChromeBlur)},
		"scrimOpacity":          {"ScrimOpacity", float64(ScrimOpacity)},
	}
}

func goSharedCurves() map[string]goCurveBinding {
	return map[string]goCurveBinding{
		"easeOutCurve": {
			names:  [4]string{"EaseOutCurveX1", "EaseOutCurveY1", "EaseOutCurveX2", "EaseOutCurveY2"},
			points: [4]float32{EaseOutCurveX1, EaseOutCurveY1, EaseOutCurveX2, EaseOutCurveY2},
		},
		"easeInOutCurve": {
			names:  [4]string{"EaseInOutCurveX1", "EaseInOutCurveY1", "EaseInOutCurveX2", "EaseInOutCurveY2"},
			points: [4]float32{EaseInOutCurveX1, EaseInOutCurveY1, EaseInOutCurveX2, EaseInOutCurveY2},
		},
	}
}

func goNativeOnlyScalars() map[string]any {
	return map[string]any{
		"inputTextSize":            InputTextSize,
		"windowDefaultWidth":       WindowDefaultWidth,
		"windowDefaultHeight":      WindowDefaultHeight,
		"windowMinWidth":           WindowMinWidth,
		"windowMinHeight":          WindowMinHeight,
		"railDefault":              RailDefault,
		"railMin":                  RailMin,
		"railMax":                  RailMax,
		"transcriptMaxWidth":       TranscriptMaxWidth,
		"shellStackWidth":          ShellStackWidth,
		"threadListStackCap":       ThreadListStackCap,
		"statusCompactWidth":       StatusCompactWidth,
		"statusDropFolderWidth":    StatusDropFolderWidth,
		"statusDropQueueWidth":     StatusDropQueueWidth,
		"statusDropEffortWidth":    StatusDropEffortWidth,
		"statusDropMarkWidth":      StatusDropMarkWidth,
		"followDistance":           FollowDistance,
		"requestScrollStep":        RequestScrollStep,
		"modalMaxWidth":            ModalMaxWidth,
		"idleDockClearance":        IdleDockClearance,
		"titleBasis":               TitleBasis,
		"bandMinWidth":             BandMinWidth,
		"drawerDockWidth":          DrawerDockWidth,
		"drawerMinWidth":           DrawerMinWidth,
		"drawerDefaultWidth":       DrawerDefaultWidth,
		"drawerMaxWidth":           DrawerMaxWidth,
		"workspaceMinWidth":        WorkspaceMinWidth,
		"leadingWrapped":           LeadingWrapped,
		"railMaxFraction":          RailMaxFraction,
		"headerWideMaxHeight":      HeaderWideMaxHeight,
		"headerCompactMaxHeight":   HeaderCompactMaxHeight,
		"smallHeaderHeight":        SmallHeaderHeight,
		"smallZoomHeaderHeight":    SmallZoomHeaderHeight,
		"smallReadingHeight":       SmallReadingHeight,
		"smallDockHeight":          SmallDockHeight,
		"smallZoomDockHeight":      SmallZoomDockHeight,
		"requestToolbarHeight":     RequestToolbarHeight,
		"requestViewportHeight":    RequestViewportHeight,
		"requestHeadingHeight":     RequestHeadingHeight,
		"requestEvidenceHeight":    RequestEvidenceHeight,
		"requestFooterHeight":      RequestFooterHeight,
		"resizeEdgeWidth":          ResizeEdgeWidth,
		"scrollTrackWidth":         ScrollTrackWidth,
		"scrollThumbWidth":         ScrollThumbWidth,
		"scrollThumbActiveWidth":   ScrollThumbActiveWidth,
		"scrollInset":              ScrollInset,
		"scrollThumbMinLength":     ScrollThumbMinLength,
		"terminalCursorWidth":      TerminalCursorWidth,
		"turnRailWidth":            TurnRailWidth,
		"turnRailTickWidth":        TurnRailTickWidth,
		"turnRailTickHeight":       TurnRailTickHeight,
		"turnRailActiveTickHeight": TurnRailActiveTickHeight,
		"emptyMarkSize":            EmptyMarkSize,
		"folderPopoverWidth":       FolderPopoverWidth,
		"tooltipMaxWidth":          TooltipMaxWidth,
		"choiceRowHeight":          ChoiceRowHeight,
		"selectorWidth":            SelectorWidth,
		"selectorMaxHeight":        SelectorMaxHeight,
		"paletteTopOffset":         PaletteTopOffset,
		"paletteMaxWidth":          PaletteMaxWidth,
		"paletteListMaxHeight":     PaletteListMaxHeight,
		"paletteRowHeight":         PaletteRowHeight,
		"panelCompactSpan":         PanelCompactSpan,
		"panelCompactTextHeight":   PanelCompactTextHeight,
		"topologyMinWidth":         TopologyMinWidth,
		"topologyCanvasHeight":     TopologyCanvasHeight,
		"findBarWidth":             FindBarWidth,
		"filePreviewHeight":        FilePreviewHeight,
		"thumbnailHeight":          ThumbnailHeight,
		"figureDefaultHeight":      FigureDefaultHeight,
		"figureMinHeight":          FigureMinHeight,
		"figureMaxHeight":          FigureMaxHeight,
	}
}

func collectDesignTokens(t *testing.T, designMD string) map[string]string {
	t.Helper()
	tokens := map[string]string{}
	for _, row := range parseTableUnderHeading(t, designMD, "Scale") {
		tokens[row[0]] = row[2]
	}
	for _, row := range parseTableUnderHeading(t, designMD, "Component token bindings") {
		idx := strings.LastIndex(row[2], ",")
		if idx < 0 {
			t.Fatalf("binding %q missing value: %q", row[0], row[2])
		}
		tokens[row[0]] = strings.TrimSpace(row[2][idx+1:])
	}
	return tokens
}

func checkScalarTokenMatch(t *testing.T, name, designVal, tsVal string, goVal float64) {
	t.Helper()
	dv, du := parseDesignScalar(t, designVal)
	tv, tu := parseDesignScalar(t, tsVal)
	if du != tu || math.Abs(dv-tv) > 1e-6 {
		t.Errorf("%s: DESIGN.md=%q (%v %s) != scale.ts=%q (%v %s)", name, designVal, dv, du, tsVal, tv, tu)
	}
	if math.Abs(dv-goVal) > 1e-6 {
		t.Errorf("%s: DESIGN.md=%v != scale.go=%v", name, dv, goVal)
	}
}

func checkCurveTokenMatch(t *testing.T, name, designVal, tsVal string, goPts [4]float32) {
	t.Helper()
	dc := parseDesignCurve(t, designVal)
	tc := parseDesignCurve(t, tsVal)
	for i := range 4 {
		if math.Abs(float64(dc[i]-tc[i])) > 1e-6 {
			t.Errorf("%s[%d]: DESIGN.md=%v != scale.ts=%v", name, i, dc[i], tc[i])
		}
		if math.Abs(float64(dc[i]-goPts[i])) > 1e-6 {
			t.Errorf("%s[%d]: DESIGN.md=%v != scale.go=%v", name, i, dc[i], goPts[i])
		}
	}
}

func pascalCase(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func findV05Table(t *testing.T, tables [][][]string, firstHeader string) [][]string {
	t.Helper()
	for _, table := range tables {
		if len(table) > 1 && len(table[0]) > 0 && table[0][0] == firstHeader {
			return table[1:]
		}
	}
	t.Fatalf("V05 table starting with %q not found", firstHeader)
	return nil
}

func checkNativeSharedRow(t *testing.T, row []string, scalars map[string]goScalarBinding, curves map[string]goCurveBinding) {
	t.Helper()
	name := row[0]
	if curve, isCurve := curves[name]; isCurve {
		parts := strings.Split(row[2], ",")
		if len(parts) != 4 {
			t.Fatalf("V05 shared curve %s = %q", name, row[2])
		}
		for i, p := range parts {
			v, err := strconv.ParseFloat(strings.TrimSpace(p), 32)
			if err != nil || math.Abs(v-float64(curve.points[i])) > 1e-6 {
				t.Errorf("V05 shared %s[%d] = %q, want %v", name, i, p, curve.points[i])
			}
		}
		return
	}
	entry, ok := scalars[name]
	if !ok {
		t.Errorf("V05 shared token %q missing from Go scalars", name)
		return
	}
	v, _ := parseDesignScalar(t, row[2])
	if math.Abs(v-entry.val) > 1e-6 {
		t.Errorf("V05 shared %s = %v, want %v", name, v, entry.val)
	}
}

func nativeScalar(t *testing.T, token any) (float64, string) {
	t.Helper()
	switch v := token.(type) {
	case Dp:
		return float64(v), "dp"
	case Sp:
		return float64(v), "sp"
	case float32:
		return float64(v), ""
	default:
		t.Fatalf("unsupported native scalar type %T", token)
		return 0, ""
	}
}

func checkNativeDesignV05(t *testing.T, nativeMD string, goConsts map[string]float64, seen map[string]bool) {
	t.Helper()
	tables := parseTablesUnderHeading(t, nativeMD, "V05: Native token bindings")
	sharedRows := findV05Table(t, tables, "Shared token")
	scalars := goSharedScalars()
	curves := goSharedCurves()
	for _, row := range sharedRows {
		checkNativeSharedRow(t, row, scalars, curves)
	}
	nativeScalars := goNativeOnlyScalars()
	nativeRows := findV05Table(t, tables, "Native-only token")
	for _, row := range nativeRows {
		name := row[0]
		want, ok := nativeScalars[name]
		if !ok {
			t.Errorf("V05 native-only token %q missing from Go map", name)
			continue
		}
		v, unit := parseDesignScalar(t, row[1])
		wantValue, wantUnit := nativeScalar(t, want)
		if unit != wantUnit || math.Abs(v-wantValue) > 1e-6 {
			t.Errorf("V05 %s=%v%s != scale.go=%v%s", name, v, unit, wantValue, wantUnit)
		}
		goName := pascalCase(name)
		if _, exists := goConsts[goName]; !exists {
			t.Errorf("scale.go missing native constant %s", goName)
		}
		seen[goName] = true
	}
	if len(nativeRows) != len(nativeScalars) {
		t.Errorf("V05 native-only row count = %d, want %d", len(nativeRows), len(nativeScalars))
	}
}

type tokenSources struct {
	designTokens map[string]string
	scaleTS      map[string]string
	goConsts     map[string]float64
	nativeMD     string
}

func checkSharedTokenEntry(t *testing.T, src tokenSources, name, designVal string, seenGo map[string]bool) {
	t.Helper()
	tsVal, ok := src.scaleTS[name]
	if !ok {
		t.Errorf("scale.ts missing DESIGN.md token %q", name)
		return
	}
	if curve, isCurve := goSharedCurves()[name]; isCurve {
		checkCurveTokenMatch(t, name, designVal, tsVal, curve.points)
		for _, cn := range curve.names {
			seenGo[cn] = true
		}
		return
	}
	cssOnly := map[string]bool{"ease": true, "controlHeightCoarse": true}
	if cssOnly[name] {
		return
	}
	goEntry, hasGo := goSharedScalars()[name]
	if !hasGo {
		t.Errorf("scale.go bijection map missing DESIGN.md token %q", name)
		return
	}
	checkScalarTokenMatch(t, name, designVal, tsVal, goEntry.val)
	if parsed, exists := src.goConsts[goEntry.goName]; !exists || math.Abs(parsed-goEntry.val) > 1e-6 {
		t.Errorf("scale.go AST constant %s = %v (present=%v), want %v", goEntry.goName, parsed, exists, goEntry.val)
	}
	seenGo[goEntry.goName] = true
}

func TestScaleTokensMatchDesignAndWebBijection(t *testing.T) {
	root := repoRoot(t)
	designMD := readRepoFile(t, root, "DESIGN.md")
	src := tokenSources{
		designTokens: collectDesignTokens(t, designMD),
		scaleTS:      parseScaleTS(t, readRepoFile(t, root, "web", "src", "lib", "theme", "scale.ts")),
		goConsts:     parseScaleGoConsts(t, filepath.Join(root, "internal", "dalgona", "gui", "theme", "scale.go")),
		nativeMD:     readRepoFile(t, root, "docs", "dalgona", "spec", "native-design.md"),
	}
	seenGo := map[string]bool{}
	for name, designVal := range src.designTokens {
		checkSharedTokenEntry(t, src, name, designVal, seenGo)
	}
	verifyNoExtraTokens(t, src, seenGo)
}

func verifyNoExtraTokens(t *testing.T, src tokenSources, seenGo map[string]bool) {
	t.Helper()
	typeOnly := map[string]bool{"faceTitle": true, "faceText": true, "faceMono": true}
	for name := range src.scaleTS {
		if !typeOnly[name] && src.designTokens[name] == "" {
			t.Errorf("scale.ts has extra token %q absent from DESIGN.md", name)
		}
	}
	checkNativeDesignV05(t, src.nativeMD, src.goConsts, seenGo)
	verifyNoUnmappedGoConsts(t, src.goConsts, seenGo)
}

func verifyNoUnmappedGoConsts(t *testing.T, goConsts map[string]float64, seenGo map[string]bool) {
	t.Helper()
	themeNames := map[string]bool{"Night": true, "SoftNight": true, "Day": true, "SoftDay": true}
	for goName := range goConsts {
		if !themeNames[goName] && !seenGo[goName] {
			t.Errorf("scale.go exports unmapped constant %s", goName)
		}
	}
}

func TestOpticalTrackingAndTactileScaleBounds(t *testing.T) {
	if TrackingDisplay >= TrackingTitle || TrackingTitle >= TrackingBody {
		t.Errorf("tracking order broken: display=%v title=%v body=%v", TrackingDisplay, TrackingTitle, TrackingBody)
	}
	if TrackingBody >= 0 || TrackingCaption <= 0 {
		t.Errorf("tracking sign broken: body=%v caption=%v", TrackingBody, TrackingCaption)
	}
	if PressScale <= 0 || PressScale >= 1 {
		t.Errorf("pressScale %v outside (0, 1)", PressScale)
	}
	if EnterScale <= 0 || EnterScale >= 1 {
		t.Errorf("enterScale %v outside (0, 1)", EnterScale)
	}
}

func TestMotionDurationBounds(t *testing.T) {
	if MotionQuick <= 0 || MotionQuick >= MotionEnter || MotionEnter >= MotionBreath {
		t.Errorf("motion durations out of order: quick=%v enter=%v breath=%v", MotionQuick, MotionEnter, MotionBreath)
	}
}

func TestChromeOpacityAndBlurBounds(t *testing.T) {
	if ChromeOpacity <= 0 || ChromeOpacity >= 1 {
		t.Errorf("chromeOpacity %v outside (0, 1)", ChromeOpacity)
	}
	if ScrimOpacity <= 0 || ScrimOpacity >= 1 {
		t.Errorf("scrimOpacity %v outside (0, 1)", ScrimOpacity)
	}
	if ChromeBlur <= 0 || ChromeBlur >= 20 {
		t.Errorf("chrome blur %v dp outside (0, 20) budget", ChromeBlur)
	}
}

func TestBezierCurveBounds(t *testing.T) {
	for _, x := range []float32{EaseOutCurveX1, EaseOutCurveX2, EaseInOutCurveX1, EaseInOutCurveX2} {
		if x < 0 || x > 1 {
			t.Errorf("cubic-bezier X coordinate %v outside [0, 1]", x)
		}
	}
	if EaseOutCurveY1 <= EaseOutCurveX1 {
		t.Errorf("ease-out curve must start fast: (%v, %v)", EaseOutCurveX1, EaseOutCurveY1)
	}
}

func blendChannel(fg, bg uint8, alpha float32) uint8 {
	return uint8(math.Round(float64(alpha)*float64(fg) + float64(1-alpha)*float64(bg)))
}

func blendNRGBA(fg, bg color.NRGBA, alpha float32) color.NRGBA {
	return color.NRGBA{
		R: blendChannel(fg.R, bg.R, alpha),
		G: blendChannel(fg.G, bg.G, alpha),
		B: blendChannel(fg.B, bg.B, alpha),
		A: 0xff,
	}
}

func checkThemeTranslucentGround(t *testing.T, name Name, p Palette, under color.NRGBA) {
	t.Helper()
	composited := blendNRGBA(p.Surface, under, ChromeOpacity)
	for roleName, getter := range textRoles {
		if r := wcagRatio(getter(p), composited); r < 4.5 {
			t.Errorf("theme %d %s over translucent chrome on %v = %.2f, want >= 4.5", name, roleName, under, r)
		}
	}
	if r := wcagRatio(p.Strong, composited); r < 3 {
		t.Errorf("theme %d strong over translucent chrome on %v = %.2f, want >= 3", name, under, r)
	}
}

func checkThemeHighContrastEdges(t *testing.T, name Name) {
	t.Helper()
	hc := name.WithHighContrast().Palette()
	for groundName, getter := range groundRoles {
		if r := wcagRatio(hc.Line, getter(hc)); r < 3 {
			t.Errorf("theme %d high-contrast line on %s = %.2f, want >= 3", name, groundName, r)
		}
		if r := wcagRatio(hc.Strong, getter(hc)); r < 3 {
			t.Errorf("theme %d high-contrast strong on %s = %.2f, want >= 3", name, groundName, r)
		}
	}
}

func TestTranslucentChromePreservesWCAGContrastAcrossAllThemes(t *testing.T) {
	for _, name := range fixedThemes {
		p := name.Palette()
		grounds := []color.NRGBA{p.Canvas, p.Surface, p.Tone, p.Text}
		for index := range HueCount {
			grounds = append(grounds, name.hueAt(index).Fill)
		}
		for _, under := range grounds {
			checkThemeTranslucentGround(t, name, p, under)
		}
		checkThemeHighContrastEdges(t, name)
	}
	softNight := SoftNight.Palette()
	unsafe := blendNRGBA(softNight.Surface, softNight.Text, 0.85)
	if r := wcagRatio(softNight.Dim, unsafe); r >= 4.5 {
		t.Errorf("negative control 0.85 opacity ratio = %.2f, expected < 4.5", r)
	}
}
