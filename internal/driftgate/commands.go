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
	webCommandsRel = "web/src/lib/commands.ts"
	gioCommandsRel = "internal/dalgona/gui/shell/commands.go"
	gioShellDirRel = "internal/dalgona/gui/shell"
)

var (
	tuiOnlyCommands = map[string]bool{
		"copy":     true,
		"machines": true,
		"rename":   true,
	}
	webOnlyCommands = map[string]bool{}
	gioOnlyCommands = map[string]bool{
		"changes":  true,
		"doctor":   true,
		"failures": true,
		"files":    true,
		"mcp":      true,
		"remote":   true,
		"runner":   true,
		"terminal": true,
	}
	webCommandNamePattern = regexp.MustCompile(`\bname\s*:\s*"([a-z][a-z0-9_-]*)"`)
)

type surfaceCommands struct {
	name     string
	file     string
	commands map[string]bool
	only     map[string]bool
}

func CheckCommandParity(root string) []Finding {
	tuiCmds, f1 := parseTUICommands(root)
	webCmds, f2 := parseWebCommands(root)
	gioCmds, f3 := parseGioCommands(root)
	var out []Finding
	out = append(out, f1...)
	out = append(out, f2...)
	out = append(out, f3...)
	if len(out) > 0 {
		sortFindings(out)
		return out
	}
	surfaces := []surfaceCommands{
		{name: "tui", file: tuiSlashRel, commands: tuiCmds, only: tuiOnlyCommands},
		{name: "web", file: webCommandsRel, commands: webCmds, only: webOnlyCommands},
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

func parseTUICommands(root string) (map[string]bool, []Finding) {
	path := filepath.Join(root, filepath.FromSlash(tuiSlashRel))
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, tuiSlashRel, err)}
	}
	cmds := extractCommandStructNames(file, "commands", "name", nil)
	if len(cmds) == 0 {
		return nil, []Finding{{Check: checkCommands, File: tuiSlashRel, Symbol: "commands", Want: "command entries", Got: "none"}}
	}
	return cmds, nil
}

func parseWebCommands(root string) (map[string]bool, []Finding) {
	text, err := readRepoFile(root, webCommandsRel)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, webCommandsRel, err)}
	}
	start := strings.Index(text, "export const slashCommands")
	if start < 0 {
		return nil, []Finding{{Check: checkCommands, File: webCommandsRel, Symbol: "slashCommands", Want: "exported array", Got: "missing"}}
	}
	eq := strings.IndexByte(text[start:], '=')
	if eq < 0 {
		return nil, []Finding{{Check: checkCommands, File: webCommandsRel, Symbol: "slashCommands", Want: "assigned array", Got: "missing"}}
	}
	block := extractBracketBlock(text[start+eq:])
	cmds := map[string]bool{}
	for _, m := range webCommandNamePattern.FindAllStringSubmatch(block, -1) {
		cmds[m[1]] = true
	}
	if len(cmds) == 0 {
		return nil, []Finding{{Check: checkCommands, File: webCommandsRel, Symbol: "slashCommands", Want: "command entries", Got: "none"}}
	}
	return cmds, nil
}

func extractBracketBlock(s string) string {
	open := strings.IndexByte(s, '[')
	if open < 0 {
		return ""
	}
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return s[open : i+1]
			}
		}
	}
	return ""
}

func parseGioCommands(root string) (map[string]bool, []Finding) {
	consts, err := loadPackageStringConsts(filepath.Join(root, filepath.FromSlash(gioShellDirRel)))
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, gioShellDirRel, err)}
	}
	path := filepath.Join(root, filepath.FromSlash(gioCommandsRel))
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkCommands, gioCommandsRel, err)}
	}
	cmds := extractCommandStructNames(file, "Commands", "Name", consts)
	if len(cmds) == 0 {
		return nil, []Finding{{Check: checkCommands, File: gioCommandsRel, Symbol: "Commands", Want: "command entries", Got: "none"}}
	}
	return cmds, nil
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

func extractCommandStructNames(file *ast.File, varName, fieldName string, consts map[string]string) map[string]bool {
	out := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			collectCommandVar(vs, varName, fieldName, consts, out)
		}
	}
	return out
}

func collectCommandVar(vs *ast.ValueSpec, varName, fieldName string, consts map[string]string, out map[string]bool) {
	for i, ident := range vs.Names {
		if ident.Name != varName || i >= len(vs.Values) {
			continue
		}
		lit, ok := vs.Values[i].(*ast.CompositeLit)
		if !ok {
			continue
		}
		for _, elt := range lit.Elts {
			if name := extractStructFieldString(elt, fieldName, consts); name != "" {
				out[name] = true
			}
		}
	}
}

func extractStructFieldString(elt ast.Expr, fieldName string, consts map[string]string) string {
	comp, ok := elt.(*ast.CompositeLit)
	if !ok {
		return ""
	}
	for _, item := range comp.Elts {
		kv, ok := item.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != fieldName {
			continue
		}
		return resolveStringExpr(kv.Value, consts)
	}
	return ""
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
