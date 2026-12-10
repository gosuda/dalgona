package driftgate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	checkPlugins  = "starlark-plugin-surface"
	pluginFileRel = "internal/dalgona/orchestrate/plugin.go"
	scripthostRel = "internal/dalgona/orchestrate/scripthost.go"
	scriptDirRel  = "internal/dalgona/orchestrate"
)

type pluginSurface struct {
	events       []string
	methods      []string
	methodEvents map[string][]string
}

func CheckStarlarkPluginSurface(root string) []Finding {
	surface, findings := parsePluginSurface(root)
	if len(findings) > 0 {
		return findings
	}
	if _, err := readRepoFile(root, scripthostRel); err != nil {
		return []Finding{missingFileFinding(checkPlugins, scripthostRel, err)}
	}
	consumed, err := collectPluginConsumers(root)
	if err != nil {
		return []Finding{missingFileFinding(checkPlugins, scripthostRel, err)}
	}
	var out []Finding
	for _, method := range surface.methods {
		if !consumed[method] {
			out = append(out, Finding{
				Check:  checkPlugins,
				File:   scripthostRel,
				Symbol: method,
				Want:   "wired in scripthost or command router",
				Got:    "unreferenced",
			})
		}
	}
	for _, ev := range surface.events {
		if eventConsumed(ev, consumed, surface.methodEvents) {
			continue
		}
		out = append(out, Finding{
			Check:  checkPlugins,
			File:   scripthostRel,
			Symbol: ev,
			Want:   "wired in scripthost or command router",
			Got:    "unreferenced",
		})
	}
	sortFindings(out)
	return out
}

func eventConsumed(ev string, consumed map[string]bool, methodEvents map[string][]string) bool {
	if consumed[ev] {
		return true
	}
	for method, evs := range methodEvents {
		if consumed[method] && slices.Contains(evs, ev) {
			return true
		}
	}
	return false
}

func parsePluginSurface(root string) (pluginSurface, []Finding) {
	path := filepath.Join(root, filepath.FromSlash(pluginFileRel))
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return pluginSurface{}, []Finding{missingFileFinding(checkPlugins, pluginFileRel, err)}
	}
	s := pluginSurface{methodEvents: map[string][]string{}}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.CONST {
				s.events = append(s.events, extractExportedEventConsts(d)...)
			}
		case *ast.FuncDecl:
			collectPluginMethod(d, &s)
		}
	}
	slices.Sort(s.events)
	slices.Sort(s.methods)
	if len(s.events) == 0 && len(s.methods) == 0 {
		return s, []Finding{{Check: checkPlugins, File: pluginFileRel, Symbol: "Plugins", Want: "exported hooks and methods", Got: "none"}}
	}
	return s, nil
}

func extractExportedEventConsts(gen *ast.GenDecl) []string {
	var out []string
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, ident := range vs.Names {
			if strings.HasPrefix(ident.Name, "Event") {
				out = append(out, ident.Name)
			}
		}
	}
	return out
}

func collectPluginMethod(fn *ast.FuncDecl, s *pluginSurface) {
	if fn.Recv == nil || !fn.Name.IsExported() || fn.Name.Name == "WithHookTimeout" {
		return
	}
	if !isPluginsReceiver(fn.Recv) {
		return
	}
	name := fn.Name.Name
	s.methods = append(s.methods, name)
	if name == "Emit" || fn.Body == nil {
		return
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		ident, ok := n.(*ast.Ident)
		if ok && strings.HasPrefix(ident.Name, "Event") {
			s.methodEvents[name] = append(s.methodEvents[name], ident.Name)
		}
		return true
	})
}

func isPluginsReceiver(recv *ast.FieldList) bool {
	if len(recv.List) != 1 {
		return false
	}
	star, ok := recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	ident, ok := star.X.(*ast.Ident)
	return ok && ident.Name == "Plugins"
}

func collectPluginConsumers(root string) (map[string]bool, error) {
	consumed := map[string]bool{}
	fset := token.NewFileSet()
	if err := walkPluginDir(fset, root, scriptDirRel, true, consumed); err != nil {
		return nil, err
	}
	externalDirs := []string{
		"internal/dalgona/daemon",
		"internal/dalgona/battery",
		"cmd/dalgona",
		"internal/dal/rpcserver",
		"internal/dal/app",
	}
	for _, relDir := range externalDirs {
		if err := walkPluginDir(fset, root, relDir, false, consumed); err != nil {
			return nil, err
		}
	}
	return consumed, nil
}

func walkPluginDir(fset *token.FileSet, root, relDir string, samePackage bool, consumed map[string]bool) error {
	fullDir := filepath.Join(root, filepath.FromSlash(relDir))
	if _, err := os.Stat(fullDir); os.IsNotExist(err) {
		return nil
	}
	pluginFull := filepath.Join(root, filepath.FromSlash(pluginFileRel))
	return filepath.WalkDir(fullDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		if samePackage && path == pluginFull {
			return nil
		}
		return scanConsumerFile(fset, path, samePackage, consumed)
	})
}

func scanConsumerFile(fset *token.FileSet, path string, samePackage bool, consumed map[string]bool) error {
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return err
	}
	if !samePackage && !importsScriptPackage(file) {
		return nil
	}
	ast.Inspect(file, func(n ast.Node) bool {
		recordConsumerNode(n, samePackage, consumed)
		return true
	})
	return nil
}

func recordConsumerNode(n ast.Node, samePackage bool, consumed map[string]bool) {
	switch node := n.(type) {
	case *ast.SelectorExpr:
		if node.Sel != nil && node.Sel.IsExported() {
			consumed[node.Sel.Name] = true
		}
	case *ast.Ident:
		if samePackage && node.IsExported() {
			consumed[node.Name] = true
		}
	}
}

func importsScriptPackage(file *ast.File) bool {
	for _, imp := range file.Imports {
		if strings.Contains(imp.Path.Value, scriptDirRel) {
			return true
		}
	}
	return false
}
