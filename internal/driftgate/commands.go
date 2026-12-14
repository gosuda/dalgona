package driftgate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	checkCommands  = "command-parity"
	tuiSlashRel    = "internal/dal/tui/slash.go"
	tuiDirRel      = "internal/dal/tui"
	webCommandsRel = "web/src/lib/commands.ts"
	gioCommandsRel = "internal/dalgona/gui/shell/commands.go"
	gioShellDirRel = "internal/dalgona/gui/shell"
)

var (
	tuiOnlyCommands = map[string]bool{
		"machines": true,
		"rename":   true,
	}
	gioOnlyCommands = map[string]bool{
		"changes":  true,
		"doctor":   true,
		"failures": true,
		"files":    true,
		"remote":   true,
		"runner":   true,
		"terminal": true,
	}
	webEntry   = regexp.MustCompile(`\{[^{}]*\}`)
	webField   = regexp.MustCompile(`\b(name|summary|panel)\s*:\s*("[^"]*"|null)`)
	webRow     = regexp.MustCompile("(?m)^\\| `/([a-z-]+)` \\| ([a-z-]+) \\| (.+?) \\|$")
	tuiRow     = regexp.MustCompile("(?m)^\\| `/([a-z-]+)( [^`]*)?` \\|")
	webRefusal = regexp.MustCompile(`"?([a-z-]+)"?\s*:\s*true\b`)
)

type surfaceCommands struct {
	name     string
	file     string
	commands map[string]bool
	only     map[string]bool
}

func CheckCommandParity(root string) []Finding {
	tuiCmds, f1 := parseGoCommands(root, tuiSlashRel, "commands")
	webCmds, f2 := parseWebCommands(root)
	gioCmds, f3 := parseGoCommands(root, gioCommandsRel, "Commands")
	var out []Finding
	out = append(out, f1...)
	out = append(out, f2...)
	out = append(out, f3...)
	if tuiCmds == nil || webCmds == nil || gioCmds == nil {
		sortFindings(out)
		return out
	}
	surfaces := []surfaceCommands{
		{name: "tui", file: tuiSlashRel, commands: tuiCmds, only: tuiOnlyCommands},
		{name: "web", file: webCommandsRel, commands: webCmds},
		{name: "gio", file: gioCommandsRel, commands: gioCmds, only: gioOnlyCommands},
	}
	shared := collectSharedCommands(surfaces)
	for _, s := range surfaces {
		out = append(out, checkSurfaceCommands(s, shared)...)
	}
	sortFindings(out)
	return out
}

func collectSharedCommands(surfaces []surfaceCommands) []string {
	set := map[string]bool{}
	for _, s := range surfaces {
		for cmd := range s.commands {
			if !s.only[cmd] {
				set[cmd] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for cmd := range set {
		out = append(out, cmd)
	}
	slices.Sort(out)
	return out
}

func checkSurfaceCommands(s surfaceCommands, shared []string) []Finding {
	var out []Finding
	for _, cmd := range shared {
		if !s.commands[cmd] {
			out = append(out, Finding{
				Check:  checkCommands,
				File:   s.file,
				Symbol: "/" + cmd,
				Want:   "registered in " + s.name + " command registry",
				Got:    "missing",
			})
		}
	}
	for cmd := range s.only {
		if !s.commands[cmd] {
			out = append(out, Finding{
				Check:  checkCommands,
				File:   s.file,
				Symbol: "/" + cmd,
				Want:   "present in " + s.name + " surface-only list",
				Got:    "stale exemption",
			})
		}
	}
	return out
}

const (
	webSpec    = "docs/dalgona/spec/web.md"
	tuiSpec    = "docs/dal/spec/tui.md"
	webPalette = "web/src/lib/palette.ts"
)

type commandChecks []Finding

func (checks *commandChecks) compare(file, name, field, want, got string) {
	if want != got {
		*checks = append(*checks, Finding{Check: checkCommands, File: file, Symbol: "/" + name, Want: field + " " + want, Got: got})
	}
}

func (checks *commandChecks) guards(file, name string, idle, thread bool) {
	switch name {
	case "clear", "compact", "fork", "tree", "revert", "undo-files", "handoff":
		checks.compare(file, name, "idle", "true", strconv.FormatBool(idle))
		if file != tuiSlashRel {
			checks.compare(file, name, "thread", "true", strconv.FormatBool(thread))
		}
	case "new":
		checks.compare(file, name, "idle", strconv.FormatBool(file != gioCommandsRel), strconv.FormatBool(idle))
	case "exit":
		checks.compare(file, name, "idle", "false", strconv.FormatBool(idle))
		checks.compare(file, name, "thread", "false", strconv.FormatBool(thread))
	case "review", "resume":
		if file == tuiSlashRel {
			checks.compare(file, name, "idle", "true", strconv.FormatBool(idle))
		}
	case "run":
		if file != webCommandsRel {
			checks.compare(file, name, "idle", "true", strconv.FormatBool(idle))
		}
	}
}

func parseGoCommands(root, rel, variable string) (map[string]bool, []Finding) {
	path := filepath.Join(root, rel)
	consts, err := loadPackageStringConsts(filepath.Dir(path))
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, rel, err)}
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, rel, err)}
	}
	entries := commandElements(file, variable)
	if len(entries) == 0 {
		return nil, []Finding{{Check: checkCommands, File: rel, Symbol: variable, Want: "command entries", Got: "none"}}
	}
	if rel == tuiSlashRel {
		return checkTUI(root, entries, commandElements(file, "busyThreadCommands"), consts)
	}
	var checks commandChecks
	names := map[string]bool{}
	for _, entry := range entries {
		name := resolveStringExpr(commandField(entry, "Name"), consts)
		names[name] = true
		needs := commandField(entry, "Needs")
		checks.guards(rel, name, hasNeed(needs, "NeedsIdle"), hasNeed(needs, "NeedsThread"))
	}
	return names, checks
}

func hasNeed(expr ast.Expr, flag string) bool {
	switch v := expr.(type) {
	case *ast.Ident:
		return v.Name == flag
	case *ast.BinaryExpr:
		return v.Op == token.OR && (hasNeed(v.X, flag) || hasNeed(v.Y, flag))
	case *ast.ParenExpr:
		return hasNeed(v.X, flag)
	}
	return false
}

func checkTUI(root string, entries, restrictions []ast.Expr, consts map[string]string) (map[string]bool, []Finding) {
	spec, err := readRepoFile(root, tuiSpec)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, tuiSpec, err)}
	}
	args := map[string]string{"run": "<target> [prompt]", "advisor": "[status|reset]", "mail": "[on|off]"}
	for _, row := range tuiRow.FindAllStringSubmatch(spec, -1) {
		if _, exists := args[row[1]]; !exists {
			args[row[1]] = strings.ReplaceAll(strings.TrimSpace(row[2]), `\|`, "|")
		}
	}
	idle := map[string]bool{}
	for _, entry := range restrictions {
		if kv, ok := entry.(*ast.KeyValueExpr); ok {
			value, ok := kv.Value.(*ast.Ident)
			idle[resolveStringExpr(kv.Key, consts)] = ok && value.Name == "true"
		}
	}
	var checks commandChecks
	names := map[string]bool{}
	for _, entry := range entries {
		name := resolveStringExpr(commandField(entry, "name"), consts)
		names[name] = true
		if want, ok := args[name]; ok {
			checks.compare(tuiSlashRel, name, "args", want, resolveStringExpr(commandField(entry, "args"), consts))
		}
		checks.guards(tuiSlashRel, name, idle[name], false)
	}
	return names, checks
}

func parseWebCommands(root string) (map[string]bool, []Finding) {
	text, err := readRepoFile(root, webCommandsRel)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, webCommandsRel, err)}
	}
	spec, err := readRepoFile(root, webSpec)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, webSpec, err)}
	}
	palette, err := readRepoFile(root, webPalette)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, webPalette, err)}
	}
	_, array, _ := strings.Cut(text, "export const slashCommands")
	array, _, _ = strings.Cut(array, "];")
	_, rules, _ := strings.Cut(text, "export const panelsRefusedWhileRunning")
	rules, _, _ = strings.Cut(rules, "};")
	idle := map[string]bool{}
	for _, match := range webRefusal.FindAllStringSubmatch(rules, -1) {
		idle[match[1]] = true
	}
	_, threads, _ := strings.Cut(palette, "const threadRequiredPanels")
	threads, _, _ = strings.Cut(threads, "]);")
	return checkWebEntries(array, spec, idle, threads)
}

func checkWebEntries(array, spec string, idle map[string]bool, threads string) (map[string]bool, []Finding) {
	var checks commandChecks
	names := map[string]bool{}
	entries := map[string]map[string]string{}
	for _, entry := range webEntry.FindAllString(array, -1) {
		fields := map[string]string{}
		for _, m := range webField.FindAllStringSubmatch(entry, -1) {
			fields[m[1]] = strings.Trim(m[2], `"`)
		}
		name, panel := fields["name"], fields["panel"]
		names[name] = true
		entries[name] = fields
		checks.guards(webCommandsRel, name, idle[panel], strings.Contains(threads, strconv.Quote(panel)))
	}
	rows := webRow.FindAllStringSubmatch(spec, -1)
	if len(rows) == 0 {
		return nil, []Finding{{Check: checkCommands, File: webSpec, Symbol: "slashCommands", Want: "command rows", Got: "none"}}
	}
	for _, row := range rows {
		name, panel := row[1], row[2]
		if panel == "none" {
			panel = "null"
		}
		checks.compare(webCommandsRel, name, "panel", panel, entries[name]["panel"])
		checks.compare(webCommandsRel, name, "summary", row[3], entries[name]["summary"])
	}
	return names, checks
}

func loadPackageStringConsts(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	out := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		collectStringConsts(file, out)
	}
	return out, nil
}

func collectStringConsts(file *ast.File, out map[string]string) {
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			recordConstValues(vs, out)
		}
	}
}

func recordConstValues(vs *ast.ValueSpec, out map[string]string) {
	for i, ident := range vs.Names {
		if i >= len(vs.Values) {
			continue
		}
		basic, ok := vs.Values[i].(*ast.BasicLit)
		if !ok || basic.Kind != token.STRING {
			continue
		}
		if s, err := strconv.Unquote(basic.Value); err == nil {
			out[ident.Name] = s
		}
	}
}

func commandElements(file *ast.File, variable string) []ast.Expr {
	for node := range ast.Preorder(file) {
		vs, ok := node.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != variable || len(vs.Values) != 1 {
			continue
		}
		if lit, ok := vs.Values[0].(*ast.CompositeLit); ok {
			return lit.Elts
		}
	}
	return nil
}

func commandField(entry ast.Expr, field string) ast.Expr {
	lit, ok := entry.(*ast.CompositeLit)
	if !ok {
		return nil
	}
	for _, item := range lit.Elts {
		kv, ok := item.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if key, ok := kv.Key.(*ast.Ident); ok && key.Name == field {
			return kv.Value
		}
	}
	return nil
}

func resolveStringExpr(expr ast.Expr, consts map[string]string) string {
	switch v := expr.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			if s, err := strconv.Unquote(v.Value); err == nil {
				return s
			}
		}
	case *ast.Ident:
		return consts[v.Name]
	}
	return ""
}
