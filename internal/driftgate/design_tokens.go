package driftgate

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	checkDesignTokens = "design-tokens"
	designDocRel      = "DESIGN.md"
	tuiThemeRel       = "internal/dal/tui/theme.go"
	webPaletteRel     = "web/src/lib/theme/palette.ts"
	webScaleRel       = "web/src/lib/theme/scale.ts"
	gioThemeRel       = "internal/dalgona/gui/theme/theme.go"
	gioScaleRel       = "internal/dalgona/gui/theme/scale.go"
)

type huePairSpec struct {
	nightFill string
	nightInk  string
	dayFill   string
	dayInk    string
}

type designSpec struct {
	colors map[string]map[string]string
	hues   []huePairSpec
	scales map[string]string
}

var (
	themeOrder = []string{"night", "soft-night", "day", "soft-day"}
	allRoles   = []string{
		"canvas", "surface", "tone", "line", "strong",
		"text", "dim", "faint", "accent-text", "failed-text", "added-text", "warning-text",
	}
	tuiRoleMap = map[string]string{
		"text":         "roleText",
		"dim":          "roleDim",
		"faint":        "roleFaint",
		"accent-text":  "roleAccentText",
		"failed-text":  "roleFailedText",
		"added-text":   "roleAddedText",
		"warning-text": "roleWarningText",
	}
	tuiThemeMap = map[string]string{
		"night":      "themeNight",
		"soft-night": "themeSoftNight",
		"day":        "themeDay",
		"soft-day":   "themeSoftDay",
	}
	webRoleMap = map[string]string{
		"canvas":       "canvas",
		"surface":      "surface",
		"tone":         "tone",
		"line":         "line",
		"strong":       "strong",
		"text":         "text",
		"dim":          "dim",
		"faint":        "faint",
		"accent-text":  "accentText",
		"failed-text":  "failedText",
		"added-text":   "addedText",
		"warning-text": "warningText",
	}
	gioRoleMap = map[string]string{
		"canvas":       "Canvas",
		"surface":      "Surface",
		"tone":         "Tone",
		"line":         "Line",
		"strong":       "Strong",
		"text":         "Text",
		"dim":          "Dim",
		"faint":        "Faint",
		"accent-text":  "AccentText",
		"failed-text":  "FailedText",
		"added-text":   "AddedText",
		"warning-text": "WarningText",
	}
	gioThemeMap = map[string]string{
		"night":      "Night",
		"soft-night": "SoftNight",
		"day":        "Day",
		"soft-day":   "SoftDay",
	}
	coreScaleTokens = []struct {
		doc string
		gio string
	}{
		{"space1", "Space1"},
		{"space2", "Space2"},
		{"space3", "Space3"},
		{"space4", "Space4"},
		{"space5", "Space5"},
		{"space6", "Space6"},
		{"space7", "Space7"},
		{"space8", "Space8"},
		{"sizeCaption", "SizeCaption"},
		{"sizeSmall", "SizeSmall"},
		{"sizeLabel", "SizeLabel"},
		{"sizeBody", "SizeBody"},
		{"sizeHeading", "SizeHeading"},
		{"sizeTitle", "SizeTitle"},
		{"sizeDisplay", "SizeDisplay"},
		{"radiusTag", "RadiusTag"},
		{"radiusControl", "RadiusControl"},
		{"radiusCard", "RadiusCard"},
		{"radiusField", "RadiusField"},
		{"radiusDecision", "RadiusDecision"},
		{"borderWidth", "BorderWidth"},
		{"controlHeight", "ControlHeight"},
		{"targetMin", "TargetMin"},
		{"focusWidth", "FocusWidth"},
		{"focusOffset", "FocusOffset"},
		{"motionBreath", "MotionBreath"},
		{"motionQuick", "MotionQuick"},
		{"motionEnter", "MotionEnter"},
		{"breathFloor", "BreathFloor"},
		{"pressScale", "PressScale"},
		{"enterScale", "EnterScale"},
		{"trackingDisplay", "TrackingDisplay"},
		{"trackingTitle", "TrackingTitle"},
		{"trackingBody", "TrackingBody"},
		{"trackingCaption", "TrackingCaption"},
		{"chromeOpacity", "ChromeOpacity"},
		{"chromeBlur", "ChromeBlur"},
		{"scrimOpacity", "ScrimOpacity"},
	}
	tsHexFieldPattern   = regexp.MustCompile(`([a-zA-Z0-9_]+)\s*:\s*"(#[0-9a-fA-F]{6})"`)
	tsScaleEntryPattern = regexp.MustCompile(`([a-zA-Z0-9_]+)\s*:\s*"([^"]+)"`)
	tsHueBlockPattern   = regexp.MustCompile(`night\s*:\s*\{\s*point\s*:\s*"(#[0-9a-fA-F]{6})"\s*,\s*onPoint\s*:\s*"(#[0-9a-fA-F]{6})"\s*\}\s*,\s*day\s*:\s*\{\s*point\s*:\s*"(#[0-9a-fA-F]{6})"\s*,\s*onPoint\s*:\s*"(#[0-9a-fA-F]{6})"\s*\}`)
)

func CheckDesignTokenBijection(root string) []Finding {
	docText, err := readRepoFile(root, designDocRel)
	if err != nil {
		return []Finding{missingFileFinding(checkDesignTokens, designDocRel, err)}
	}
	spec := parseDesignDoc(docText)
	if len(spec.colors) == 0 || len(spec.hues) != 4 || len(spec.scales) == 0 {
		return []Finding{{Check: checkDesignTokens, File: designDocRel, Symbol: "tables", Want: "color, hue, and scale tables", Got: "incomplete"}}
	}
	var out []Finding
	out = append(out, checkTUITheme(root, spec)...)
	out = append(out, checkWebTheme(root, spec)...)
	out = append(out, checkGioTheme(root, spec)...)
	sortFindings(out)
	return out
}

func parseDesignDoc(text string) designSpec {
	spec := designSpec{
		colors: map[string]map[string]string{},
		scales: map[string]string{},
	}
	for _, name := range themeOrder {
		spec.colors[name] = map[string]string{}
	}
	mode := ""
	for _, raw := range strings.Split(text, "\n") {
		cells := tableCells(raw)
		if len(cells) == 0 {
			mode = ""
			continue
		}
		if isSeparatorRow(cells) {
			continue
		}
		if nextMode := detectDesignTable(cells); nextMode != "" {
			mode = nextMode
			continue
		}
		applyDesignRow(&spec, mode, cells)
	}
	return spec
}

func detectDesignTable(cells []string) string {
	headers := []struct {
		minCols int
		col0    string
		col1    string
		prefix  bool
		mode    string
	}{
		{5, "Role", "night", false, "color"},
		{6, "Index", "Hue", false, "hue"},
		{3, "Token", "CSS ", true, "scale"},
	}
	for _, h := range headers {
		if matchesTableHeader(cells, h.minCols, h.col0, h.col1, h.prefix) {
			return h.mode
		}
	}
	return ""
}

func matchesTableHeader(cells []string, minCols int, col0, col1 string, prefix bool) bool {
	if len(cells) < minCols || cells[0] != col0 {
		return false
	}
	if prefix {
		return strings.HasPrefix(cells[1], col1)
	}
	return cells[1] == col1
}

func applyDesignRow(spec *designSpec, mode string, cells []string) {
	switch mode {
	case "color":
		if len(cells) >= 5 {
			role := stripBackticks(cells[0])
			for i, name := range themeOrder {
				spec.colors[name][role] = strings.ToLower(stripBackticks(cells[i+1]))
			}
		}
	case "hue":
		if len(cells) >= 6 {
			spec.hues = append(spec.hues, huePairSpec{
				nightFill: strings.ToLower(cells[2]),
				nightInk:  strings.ToLower(cells[3]),
				dayFill:   strings.ToLower(cells[4]),
				dayInk:    strings.ToLower(cells[5]),
			})
		}
	case "scale":
		if len(cells) >= 3 {
			token := stripBackticks(cells[0])
			spec.scales[token] = normalizeDesignScaleValue(cells[2])
		}
	}
}

func normalizeDesignScaleValue(raw string) string {
	val := strings.TrimSpace(raw)
	if idx := strings.LastIndex(val, ","); idx >= 0 && !strings.HasPrefix(val, "cubic-bezier(") {
		val = strings.TrimSpace(val[idx+1:])
	}
	return stripBackticks(val)
}

func checkTUITheme(root string, spec designSpec) []Finding {
	path := filepath.Join(root, filepath.FromSlash(tuiThemeRel))
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return []Finding{missingFileFinding(checkDesignTokens, tuiThemeRel, err)}
	}
	pal := parseGoPaletteMap(file, "palettes")
	nightHues := parseGoTupleHues(file, "nightHues")
	dayHues := parseGoTupleHues(file, "dayHues")
	var out []Finding
	for _, themeName := range themeOrder {
		gotTheme := pal[tuiThemeMap[themeName]]
		for role, goKey := range tuiRoleMap {
			want := spec.colors[themeName][role]
			got := gotTheme[goKey]
			if got != want {
				out = append(out, Finding{Check: checkDesignTokens, File: tuiThemeRel, Symbol: themeName + "." + role, Want: want, Got: got})
			}
		}
	}
	out = append(out, compareHues(tuiThemeRel, spec.hues, nightHues, dayHues)...)
	return out
}

func checkWebTheme(root string, spec designSpec) []Finding {
	palText, err := readRepoFile(root, webPaletteRel)
	if err != nil {
		return []Finding{missingFileFinding(checkDesignTokens, webPaletteRel, err)}
	}
	scaleText, err := readRepoFile(root, webScaleRel)
	if err != nil {
		return []Finding{missingFileFinding(checkDesignTokens, webScaleRel, err)}
	}
	var out []Finding
	out = append(out, checkWebPalettes(palText, spec)...)
	out = append(out, checkWebHues(palText, spec)...)
	out = append(out, checkWebScales(scaleText, spec)...)
	return out
}

func checkWebPalettes(palText string, spec designSpec) []Finding {
	parsed := parseTSPalettes(palText)
	var out []Finding
	for _, themeName := range themeOrder {
		gotTheme := parsed[themeName]
		for _, role := range allRoles {
			want := spec.colors[themeName][role]
			got := gotTheme[webRoleMap[role]]
			if got != want {
				out = append(out, Finding{Check: checkDesignTokens, File: webPaletteRel, Symbol: themeName + "." + role, Want: want, Got: got})
			}
		}
	}
	return out
}

func parseTSPalettes(text string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, themeName := range themeOrder {
		block := extractTSThemeBlock(text, themeName)
		fields := map[string]string{}
		for _, m := range tsHexFieldPattern.FindAllStringSubmatch(block, -1) {
			fields[m[1]] = strings.ToLower(m[2])
		}
		out[themeName] = fields
	}
	return out
}

func extractTSThemeBlock(text, themeName string) string {
	for _, key := range []string{`"` + themeName + `": {`, themeName + `: {`} {
		idx := strings.Index(text, key)
		if idx < 0 {
			continue
		}
		open := strings.IndexByte(text[idx:], '{')
		if open < 0 {
			continue
		}
		start := idx + open
		closeIdx := strings.IndexByte(text[start:], '}')
		if closeIdx > 0 {
			return text[start : start+closeIdx+1]
		}
	}
	return ""
}

func checkWebHues(palText string, spec designSpec) []Finding {
	matches := tsHueBlockPattern.FindAllStringSubmatch(palText, -1)
	if len(matches) != len(spec.hues) {
		return []Finding{{Check: checkDesignTokens, File: webPaletteRel, Symbol: "hues", Want: strconv.Itoa(len(spec.hues)), Got: strconv.Itoa(len(matches))}}
	}
	var nightGot, dayGot [][2]string
	for _, m := range matches {
		nightGot = append(nightGot, [2]string{strings.ToLower(m[1]), strings.ToLower(m[2])})
		dayGot = append(dayGot, [2]string{strings.ToLower(m[3]), strings.ToLower(m[4])})
	}
	return compareHues(webPaletteRel, spec.hues, nightGot, dayGot)
}

func checkWebScales(scaleText string, spec designSpec) []Finding {
	got := map[string]string{}
	for _, m := range tsScaleEntryPattern.FindAllStringSubmatch(scaleText, -1) {
		got[m[1]] = strings.TrimSpace(m[2])
	}
	var out []Finding
	for _, tok := range coreScaleTokens {
		want := spec.scales[tok.doc]
		if got[tok.doc] != want {
			out = append(out, Finding{Check: checkDesignTokens, File: webScaleRel, Symbol: tok.doc, Want: want, Got: got[tok.doc]})
		}
	}
	return out
}

func checkGioTheme(root string, spec designSpec) []Finding {
	fset := token.NewFileSet()
	themeFile, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(gioThemeRel)), nil, 0)
	if err != nil {
		return []Finding{missingFileFinding(checkDesignTokens, gioThemeRel, err)}
	}
	scaleFile, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(gioScaleRel)), nil, 0)
	if err != nil {
		return []Finding{missingFileFinding(checkDesignTokens, gioScaleRel, err)}
	}
	pal := parseGoPaletteMap(themeFile, "palettes")
	nightHues := parseGoStructHues(themeFile, "nightHues")
	dayHues := parseGoStructHues(themeFile, "dayHues")
	var out []Finding
	for _, themeName := range themeOrder {
		gotTheme := pal[gioThemeMap[themeName]]
		for _, role := range allRoles {
			want := spec.colors[themeName][role]
			got := gotTheme[gioRoleMap[role]]
			if got != want {
				out = append(out, Finding{Check: checkDesignTokens, File: gioThemeRel, Symbol: themeName + "." + role, Want: want, Got: got})
			}
		}
	}
	out = append(out, compareHues(gioThemeRel, spec.hues, nightHues, dayHues)...)
	out = append(out, checkGioScales(scaleFile, spec)...)
	return out
}

func checkGioScales(scaleFile *ast.File, spec designSpec) []Finding {
	consts := parseGoNumericConsts(scaleFile)
	var out []Finding
	for _, tok := range coreScaleTokens {
		want := spec.scales[tok.doc]
		got, ok := consts[tok.gio]
		if !ok || !scaleNumericMatches(want, got) {
			out = append(out, Finding{Check: checkDesignTokens, File: gioScaleRel, Symbol: tok.gio, Want: want, Got: got})
		}
	}
	return out
}

func scaleNumericMatches(designVal, goExpr string) bool {
	if strings.HasSuffix(designVal, "ms") {
		wantMs, err := strconv.ParseFloat(strings.TrimSuffix(designVal, "ms"), 64)
		return err == nil && goExpr == fmt.Sprintf("%gms", wantMs)
	}
	if strings.HasSuffix(designVal, "s") {
		wantS, err := strconv.ParseFloat(strings.TrimSuffix(designVal, "s"), 64)
		return err == nil && goExpr == fmt.Sprintf("%gms", wantS*1000)
	}
	trimmed := strings.TrimSuffix(strings.TrimSuffix(designVal, "px"), "em")
	wantF, errW := strconv.ParseFloat(trimmed, 64)
	gotF, errG := strconv.ParseFloat(goExpr, 64)
	return errW == nil && errG == nil && wantF == gotF
}

func compareHues(file string, want []huePairSpec, nightGot, dayGot [][2]string) []Finding {
	var out []Finding
	if len(nightGot) != len(want) {
		out = append(out, Finding{Check: checkDesignTokens, File: file, Symbol: "nightHues", Want: strconv.Itoa(len(want)), Got: strconv.Itoa(len(nightGot))})
	}
	if len(dayGot) != len(want) {
		out = append(out, Finding{Check: checkDesignTokens, File: file, Symbol: "dayHues", Want: strconv.Itoa(len(want)), Got: strconv.Itoa(len(dayGot))})
	}
	if len(out) > 0 {
		return out
	}
	for i, w := range want {
		if nightGot[i][0] != w.nightFill || nightGot[i][1] != w.nightInk {
			out = append(out, Finding{Check: checkDesignTokens, File: file, Symbol: fmt.Sprintf("hue[%d].night", i), Want: w.nightFill + "/" + w.nightInk, Got: nightGot[i][0] + "/" + nightGot[i][1]})
		}
		if dayGot[i][0] != w.dayFill || dayGot[i][1] != w.dayInk {
			out = append(out, Finding{Check: checkDesignTokens, File: file, Symbol: fmt.Sprintf("hue[%d].day", i), Want: w.dayFill + "/" + w.dayInk, Got: dayGot[i][0] + "/" + dayGot[i][1]})
		}
	}
	return out
}

func findVarComposite(file *ast.File, name string) *ast.CompositeLit {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		if comp := findVarCompositeInSpecs(gen.Specs, name); comp != nil {
			return comp
		}
	}
	return nil
}

func findVarCompositeInSpecs(specs []ast.Spec, name string) *ast.CompositeLit {
	for _, spec := range specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		if comp := matchVarComposite(vs, name); comp != nil {
			return comp
		}
	}
	return nil
}

func matchVarComposite(vs *ast.ValueSpec, name string) *ast.CompositeLit {
	for i, ident := range vs.Names {
		if ident.Name != name || i >= len(vs.Values) {
			continue
		}
		if comp, ok := vs.Values[i].(*ast.CompositeLit); ok {
			return comp
		}
	}
	return nil
}

func parseGoPaletteMap(file *ast.File, varName string) map[string]map[string]string {
	comp := findVarComposite(file, varName)
	out := map[string]map[string]string{}
	if comp == nil {
		return out
	}
	for _, elt := range comp.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		val, okVal := kv.Value.(*ast.CompositeLit)
		if !ok || !okVal {
			continue
		}
		out[key.Name] = parseGoHexKeyValues(val)
	}
	return out
}

func parseGoHexKeyValues(comp *ast.CompositeLit) map[string]string {
	out := map[string]string{}
	for _, elt := range comp.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		if hex := parseGoHexExpr(kv.Value); hex != "" {
			out[key.Name] = hex
		}
	}
	return out
}

func parseGoTupleHues(file *ast.File, varName string) [][2]string {
	comp := findVarComposite(file, varName)
	if comp == nil {
		return nil
	}
	var out [][2]string
	for _, elt := range comp.Elts {
		row, ok := elt.(*ast.CompositeLit)
		if !ok || len(row.Elts) != 2 {
			continue
		}
		out = append(out, [2]string{parseGoHexExpr(row.Elts[0]), parseGoHexExpr(row.Elts[1])})
	}
	return out
}

func parseGoStructHues(file *ast.File, varName string) [][2]string {
	comp := findVarComposite(file, varName)
	if comp == nil {
		return nil
	}
	var out [][2]string
	for _, elt := range comp.Elts {
		row, ok := elt.(*ast.CompositeLit)
		if !ok {
			continue
		}
		kv := parseGoHexKeyValues(row)
		out = append(out, [2]string{kv["Fill"], kv["Ink"]})
	}
	return out
}

func parseGoHexExpr(expr ast.Expr) string {
	switch v := expr.(type) {
	case *ast.BasicLit:
		return formatHexLiteral(v.Value)
	case *ast.CallExpr:
		if len(v.Args) == 1 {
			return parseGoHexExpr(v.Args[0])
		}
	}
	return ""
}

func formatHexLiteral(raw string) string {
	val, err := strconv.ParseUint(raw, 0, 32)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("#%06x", val)
}

func parseGoNumericConsts(file *ast.File) map[string]string {
	out := map[string]string{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		collectNumericConstSpecs(gen.Specs, out)
	}
	return out
}

func collectNumericConstSpecs(specs []ast.Spec, out map[string]string) {
	for _, spec := range specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		recordNumericConstValues(vs, out)
	}
}

func recordNumericConstValues(vs *ast.ValueSpec, out map[string]string) {
	for i, ident := range vs.Names {
		if i >= len(vs.Values) {
			continue
		}
		if val := formatNumericExpr(vs.Values[i]); val != "" {
			out[ident.Name] = val
		}
	}
}

func formatNumericExpr(expr ast.Expr) string {
	switch v := expr.(type) {
	case *ast.BasicLit:
		return v.Value
	case *ast.UnaryExpr:
		if v.Op == token.SUB {
			return "-" + formatNumericExpr(v.X)
		}
	case *ast.BinaryExpr:
		return formatDurationExpr(v)
	}
	return ""
}

func formatDurationExpr(bin *ast.BinaryExpr) string {
	if bin.Op != token.MUL {
		return ""
	}
	left := formatNumericExpr(bin.X)
	sel, ok := bin.Y.(*ast.SelectorExpr)
	if !ok || left == "" {
		return ""
	}
	n, err := strconv.ParseFloat(left, 64)
	if err != nil {
		return ""
	}
	switch sel.Sel.Name {
	case "Millisecond":
		return fmt.Sprintf("%gms", n)
	case "Second":
		return fmt.Sprintf("%gms", n*1000)
	}
	return ""
}
