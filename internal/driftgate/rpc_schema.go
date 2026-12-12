package driftgate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	checkRPCSchema        = "rpc-schema-bijection"
	rpcSchemaDirRel       = "internal/dal/rpc/testdata/dalgona-schema"
	rpcServerDupSchemaRel = "internal/dal/rpcserver/testdata/dalgona-schema"
	rpcPkgDirRel          = "internal/dal/rpc"
	rpcServerPkgDirRel    = "internal/dal/rpcserver"
	textParamsRel         = "internal/dal/rpcserver/textparams.go"
	protocolSpecRel       = "docs/dal/spec/protocol.md"
	nativeProtocolSpecRel = "docs/dalgona/spec/native-protocol.md"
)

var (
	protocolDalgonaRefPattern = regexp.MustCompile("`(dalgona/[a-zA-Z0-9_/]+)")
	nativeOnlyTextMethods     = map[string]bool{
		"dalgona/workspace/exec": true,
	}
)

type schemaInventory struct {
	params map[string]bool
	result map[string]bool
	notif  map[string]bool
}

type rpcServerSurface struct {
	methods       map[string]bool
	notifications map[string]bool
}

func CheckRPCSchemaBijection(root string) []Finding {
	var out []Finding
	out = append(out, checkDuplicateSchemaDir(root)...)
	inv, invFindings := loadSchemaInventory(root)
	out = append(out, invFindings...)
	if len(invFindings) > 0 {
		sortFindings(out)
		return out
	}

	consts, constFindings := loadDalgonaConsts(root)
	out = append(out, constFindings...)
	surface, surfFindings := loadRPCServerSurface(root, consts)
	out = append(out, surfFindings...)
	textMethods, textFindings := loadTextParamMethods(root, consts)
	out = append(out, textFindings...)

	protoText, err := readRepoFile(root, protocolSpecRel)
	if err != nil {
		out = append(out, missingFileFinding(checkRPCSchema, protocolSpecRel, err))
	}
	nativeText, err := readRepoFile(root, nativeProtocolSpecRel)
	if err != nil {
		out = append(out, missingFileFinding(checkRPCSchema, nativeProtocolSpecRel, err))
	}
	if len(out) > 0 {
		sortFindings(out)
		return out
	}

	out = append(out, checkSchemaCompleteness(inv)...)
	out = append(out, checkSurfaceSchemas(surface, inv)...)
	out = append(out, checkTextParamAlignment(textMethods, protoText, inv)...)
	out = append(out, checkProtocolDocBijection(protoText, nativeText, inv)...)
	sortFindings(out)
	return out
}

func checkDuplicateSchemaDir(root string) []Finding {
	dup := filepath.Join(root, filepath.FromSlash(rpcServerDupSchemaRel))
	if _, err := os.Stat(dup); err == nil {
		return []Finding{{
			Check:  checkRPCSchema,
			File:   rpcServerDupSchemaRel,
			Symbol: "dalgona-schema",
			Want:   "absent (consolidated into " + rpcSchemaDirRel + ")",
			Got:    "duplicate directory exists",
		}}
	}
	return nil
}

func loadSchemaInventory(root string) (schemaInventory, []Finding) {
	dir := filepath.Join(root, filepath.FromSlash(rpcSchemaDirRel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return schemaInventory{}, []Finding{missingFileFinding(checkRPCSchema, rpcSchemaDirRel, err)}
	}
	inv := schemaInventory{
		params: map[string]bool{},
		result: map[string]bool{},
		notif:  map[string]bool{},
	}
	var findings []Finding
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		classifySchemaFile(entry.Name(), &inv, &findings)
	}
	if len(inv.params) == 0 && len(inv.result) == 0 && len(inv.notif) == 0 {
		findings = append(findings, Finding{
			Check:  checkRPCSchema,
			File:   rpcSchemaDirRel,
			Symbol: "schemas",
			Want:   "dalgona JSON schema files",
			Got:    "none",
		})
	}
	return inv, findings
}

func classifySchemaFile(name string, inv *schemaInventory, findings *[]Finding) {
	if !strings.HasSuffix(name, ".json") {
		*findings = append(*findings, Finding{
			Check:  checkRPCSchema,
			File:   rpcSchemaDirRel + "/" + name,
			Symbol: name,
			Want:   ".json schema file",
			Got:    "unexpected file",
		})
		return
	}
	if base, ok := strings.CutSuffix(name, ".params.json"); ok {
		inv.params[strings.ReplaceAll(base, ".", "/")] = true
		return
	}
	if base, ok := strings.CutSuffix(name, ".result.json"); ok {
		inv.result[strings.ReplaceAll(base, ".", "/")] = true
		return
	}
	base, _ := strings.CutSuffix(name, ".json")
	inv.notif[strings.ReplaceAll(base, ".", "/")] = true
}

func checkSchemaCompleteness(inv schemaInventory) []Finding {
	var out []Finding
	for method := range inv.params {
		if !inv.result[method] {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   rpcSchemaDirRel,
				Symbol: method,
				Want:   schemaFileName(method, ".result.json"),
				Got:    "missing result schema",
			})
		}
	}
	for method := range inv.result {
		if !inv.params[method] {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   rpcSchemaDirRel,
				Symbol: method,
				Want:   schemaFileName(method, ".params.json"),
				Got:    "missing params schema",
			})
		}
	}
	return out
}

func schemaFileName(method, suffix string) string {
	return strings.ReplaceAll(method, "/", ".") + suffix
}

func loadDalgonaConsts(root string) (map[string]string, []Finding) {
	consts := map[string]string{}
	fset := token.NewFileSet()
	for _, relDir := range []string{rpcPkgDirRel, rpcServerPkgDirRel} {
		files, findings := parseNonTestGoFiles(fset, root, relDir)
		if len(findings) > 0 {
			return nil, findings
		}
		for _, file := range files {
			collectConstsFromFile(file, consts)
		}
	}
	return consts, nil
}

func parseNonTestGoFiles(fset *token.FileSet, root, relDir string) ([]*ast.File, []Finding) {
	fullDir := filepath.Join(root, filepath.FromSlash(relDir))
	entries, err := os.ReadDir(fullDir)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkRPCSchema, relDir, err)}
	}
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(fullDir, name), nil, 0)
		if err != nil {
			return nil, []Finding{missingFileFinding(checkRPCSchema, relDir+"/"+name, err)}
		}
		files = append(files, file)
	}
	return files, nil
}

func collectConstsFromFile(file *ast.File, consts map[string]string) {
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
			collectConstSpec(vs, consts)
		}
	}
}

func collectConstSpec(vs *ast.ValueSpec, consts map[string]string) {
	for i, ident := range vs.Names {
		if i >= len(vs.Values) {
			continue
		}
		if s, ok := stringLitValue(vs.Values[i]); ok && strings.HasPrefix(s, "dalgona/") {
			consts[ident.Name] = s
		}
	}
}

func loadRPCServerSurface(root string, consts map[string]string) (rpcServerSurface, []Finding) {
	fset := token.NewFileSet()
	files, findings := parseNonTestGoFiles(fset, root, rpcServerPkgDirRel)
	if len(findings) > 0 {
		return rpcServerSurface{}, findings
	}
	surface := rpcServerSurface{
		methods:       map[string]bool{},
		notifications: map[string]bool{},
	}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			collectSurfaceNode(n, consts, &surface)
			return true
		})
	}
	return surface, nil
}

func collectSurfaceNode(n ast.Node, consts map[string]string, surface *rpcServerSurface) {
	switch node := n.(type) {
	case *ast.CompositeLit:
		if isMethodMapLit(node) {
			collectMapLiteralKeys(node, consts, surface.methods)
		}
	case *ast.CallExpr:
		if notif, ok := extractNotifyMethod(node, consts); ok && strings.HasPrefix(notif, "dalgona/") {
			surface.notifications[notif] = true
		}
	}
}

func isMethodMapLit(lit *ast.CompositeLit) bool {
	mt, ok := lit.Type.(*ast.MapType)
	if !ok {
		return false
	}
	keyIdent, ok := mt.Key.(*ast.Ident)
	valIdent, vok := mt.Value.(*ast.Ident)
	return ok && vok && keyIdent.Name == "string" && valIdent.Name == "method"
}

func collectMapLiteralKeys(lit *ast.CompositeLit, consts map[string]string, dst map[string]bool) {
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		if name, ok := resolveMethodExpr(kv.Key, consts); ok {
			dst[name] = true
		}
	}
}

func extractNotifyMethod(call *ast.CallExpr, consts map[string]string) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "notify" || len(call.Args) == 0 {
		return "", false
	}
	return resolveMethodExpr(call.Args[0], consts)
}

func resolveMethodExpr(expr ast.Expr, consts map[string]string) (string, bool) {
	if s, ok := stringLitValue(expr); ok {
		return s, true
	}
	switch e := expr.(type) {
	case *ast.Ident:
		v, ok := consts[e.Name]
		return v, ok
	case *ast.SelectorExpr:
		v, ok := consts[e.Sel.Name]
		return v, ok
	}
	return "", false
}

func stringLitValue(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

func checkSurfaceSchemas(surface rpcServerSurface, inv schemaInventory) []Finding {
	var out []Finding
	for method := range surface.methods {
		if !strings.HasPrefix(method, "dalgona/") {
			continue
		}
		if !inv.params[method] || !inv.result[method] {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   rpcSchemaDirRel,
				Symbol: method,
				Want:   "params and result JSON schemas",
				Got:    "missing schema for registered rpcserver method",
			})
		}
	}
	for notif := range surface.notifications {
		if !inv.notif[notif] {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   rpcSchemaDirRel,
				Symbol: notif,
				Want:   schemaFileName(notif, ".json"),
				Got:    "missing schema for emitted notification",
			})
		}
	}
	return out
}

func loadTextParamMethods(root string, consts map[string]string) (map[string]bool, []Finding) {
	fset := token.NewFileSet()
	path := filepath.Join(root, filepath.FromSlash(textParamsRel))
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, []Finding{missingFileFinding(checkRPCSchema, textParamsRel, err)}
	}
	out := map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		extractMethodTextsKeys(gen, consts, out)
	}
	if len(out) == 0 {
		return nil, []Finding{{
			Check:  checkRPCSchema,
			File:   textParamsRel,
			Symbol: "methodTexts",
			Want:   "registered text parameter extractors",
			Got:    "none",
		}}
	}
	return out, nil
}

func extractMethodTextsKeys(gen *ast.GenDecl, consts map[string]string, out map[string]bool) {
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, ident := range vs.Names {
			if ident.Name != "methodTexts" || i >= len(vs.Values) {
				continue
			}
			if lit, ok := vs.Values[i].(*ast.CompositeLit); ok {
				collectMapLiteralKeys(lit, consts, out)
			}
		}
	}
}

func checkTextParamAlignment(textMethods map[string]bool, protoText string, inv schemaInventory) []Finding {
	tableMethods := parseProtocolTextTable(protoText)
	if len(tableMethods) == 0 {
		return []Finding{{
			Check:  checkRPCSchema,
			File:   protocolSpecRel,
			Symbol: "Text inputs",
			Want:   "documented text input method table",
			Got:    "none",
		}}
	}
	var out []Finding
	for method := range tableMethods {
		if !textMethods[method] {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   textParamsRel,
				Symbol: method,
				Want:   "registered in methodTexts",
				Got:    "documented in protocol.md Text inputs but missing in textparams.go",
			})
		}
	}
	for method := range textMethods {
		out = append(out, checkTextMethodEntry(method, tableMethods, inv)...)
	}
	return out
}

func checkTextMethodEntry(method string, tableMethods map[string]bool, inv schemaInventory) []Finding {
	var out []Finding
	if !tableMethods[method] && !nativeOnlyTextMethods[method] {
		out = append(out, Finding{
			Check:  checkRPCSchema,
			File:   protocolSpecRel,
			Symbol: method,
			Want:   "documented in protocol.md Text inputs table",
			Got:    "present in textparams.go but undocumented in protocol.md",
		})
	}
	if strings.HasPrefix(method, "dalgona/") && !inv.hasMethod(method) {
		out = append(out, Finding{
			Check:  checkRPCSchema,
			File:   rpcSchemaDirRel,
			Symbol: method,
			Want:   "params and result JSON schemas",
			Got:    "present in textparams.go without schema",
		})
	}
	return out
}

func (inv schemaInventory) hasMethod(name string) bool {
	return inv.params[name] && inv.result[name]
}

func parseProtocolTextTable(docText string) map[string]bool {
	out := map[string]bool{}
	inTable := false
	for _, line := range strings.Split(docText, "\n") {
		if strings.HasPrefix(line, "|Method|Checked locations|") {
			inTable = true
			continue
		}
		if !inTable {
			continue
		}
		cells := tableCells(line)
		if len(cells) == 0 {
			break
		}
		if isSeparatorRow(cells) {
			continue
		}
		for _, part := range strings.Split(cells[0], ",") {
			if name := stripBackticks(strings.TrimSpace(part)); name != "" {
				out[name] = true
			}
		}
	}
	return out
}

func checkProtocolDocBijection(protoText, nativeText string, inv schemaInventory) []Finding {
	protoRefs := extractDalgonaRefs(protoText)
	nativeRefs := extractDalgonaRefs(nativeText)
	var out []Finding
	for method := range inv.params {
		if !protoRefs[method] && !nativeRefs[method] {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   protocolSpecRel,
				Symbol: method,
				Want:   "documented in protocol.md or native-protocol.md",
				Got:    "schema exists without protocol documentation",
			})
		}
	}
	for notif := range inv.notif {
		if !protoRefs[notif] && !nativeRefs[notif] {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   protocolSpecRel,
				Symbol: notif,
				Want:   "documented in protocol.md or native-protocol.md",
				Got:    "notification schema exists without protocol documentation",
			})
		}
	}
	for ref := range protoRefs {
		if !inv.has(ref) {
			out = append(out, Finding{
				Check:  checkRPCSchema,
				File:   rpcSchemaDirRel,
				Symbol: ref,
				Want:   "dalgona JSON schema in " + rpcSchemaDirRel,
				Got:    "documented in protocol.md without schema",
			})
		}
	}
	return out
}

func (inv schemaInventory) has(name string) bool {
	return (inv.params[name] && inv.result[name]) || inv.notif[name]
}

func extractDalgonaRefs(docText string) map[string]bool {
	out := map[string]bool{}
	for _, m := range protocolDalgonaRefPattern.FindAllStringSubmatch(docText, -1) {
		out[m[1]] = true
	}
	return out
}
