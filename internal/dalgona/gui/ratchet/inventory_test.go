package ratchet

import (
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type source struct {
	path       string
	owner      string
	imports    map[string]string
	dimensions map[string]bool
	file       *ast.File
	globals    map[string]binding
	scopes     []scope
}

func imports(file *ast.File) map[string]string {
	aliases := make(map[string]string, len(file.Imports))
	for _, spec := range file.Imports {
		pkg, _ := strconv.Unquote(spec.Path.Value)
		alias := path.Base(pkg)
		if spec.Name != nil {
			alias = spec.Name.Name
		}
		aliases[pkg] = alias
	}
	return aliases
}

func (s source) names(expr ast.Expr, pkg, member string) bool {
	alias := s.imports[pkg]
	switch e := ast.Unparen(expr).(type) {
	case *ast.SelectorExpr:
		id, ok := ast.Unparen(e.X).(*ast.Ident)
		if !ok || id.Name != alias || e.Sel.Name != member {
			return false
		}
	case *ast.Ident:
		if alias != "." || e.Name != member {
			return false
		}
		alias = member
	default:
		return false
	}
	_, shadowed := s.local(alias)
	return !shadowed
}

func (s source) rawControl(n ast.Node) bool {
	expr, ok := n.(ast.Expr)
	if !ok || expr != ast.Unparen(expr) {
		return false
	}
	dir, _, _ := strings.Cut(s.path, "/")
	switch dir {
	case "composer", "decision", "manage", "panel", "transcript":
		return s.names(expr, "gioui.org/widget", "Clickable")
	}
	return false
}

func (s source) category(n ast.Node, parents []ast.Node) string {
	if path.Dir(s.path) != "theme" {
		switch {
		case s.geometry(n, parents):
			return "geometry"
		case s.rawInk(n, parents):
			return "color"
		}
	}
	if s.rawControl(n) {
		return "clickable"
	}
	if s.assembled(n, parents) {
		return "message"
	}
	return ""
}

func topLevelName(n ast.Node, parents []ast.Node) string {
	switch decl := n.(type) {
	case *ast.FuncDecl:
		if decl.Recv != nil {
			return types.ExprString(decl.Recv.List[0].Type) + "." + decl.Name.Name
		}
		return decl.Name.Name
	case *ast.TypeSpec:
		if len(parents) == 2 {
			return decl.Name.Name
		}
	case *ast.ValueSpec:
		if len(parents) == 2 {
			return fieldNames(decl.Names)
		}
	}
	return ""
}

func fieldNames(names []*ast.Ident) string {
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = name.Name
	}
	return strings.Join(parts, ",")
}

func (s source) controlSite(n ast.Node, parents []ast.Node) (string, ast.Node) {
	for _, parent := range slices.Backward(parents) {
		switch p := parent.(type) {
		case *ast.StarExpr, *ast.ArrayType, *ast.MapType, *ast.ParenExpr:
			n = p
		case *ast.Field:
			if len(p.Names) != 0 {
				return s.owner + "." + fieldNames(p.Names), p.Type
			}
			return s.owner, p.Type
		case *ast.ValueSpec:
			if len(parents) > 3 {
				return s.owner + "." + fieldNames(p.Names), n
			}
			return s.owner, n
		case *ast.CompositeLit, *ast.CallExpr:
			return s.owner, p
		default:
			return s.owner, n
		}
	}
	return s.owner, n
}

func (s source) row(category string, n ast.Node, parents []ast.Node) (string, error) {
	owner := s.owner
	if category == "clickable" {
		owner, n = s.controlSite(n, parents)
	}
	var text strings.Builder
	if err := format.Node(&text, token.NewFileSet(), n); err != nil {
		return "", err
	}
	return category + "\t" + s.path + ":" + owner + "\t" + strconv.Quote(text.String()), nil
}

func (s *source) index() {
	for _, decl := range s.file.Decls {
		if group, ok := decl.(*ast.GenDecl); ok {
			s.declare(group)
		}
	}
	for n := range ast.Preorder(s.file) {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := s.dimensionArg(call).(*ast.Ident); ok {
				s.dimensions[id.Name] = true
			}
		}
	}
}

func (s *source) scan(rows []string) ([]string, error) {
	var err error
	ast.PreorderStack(s.file, nil, func(n ast.Node, parents []ast.Node) bool {
		if owner := topLevelName(n, parents); owner != "" {
			s.owner = owner
		}
		s.observe(n)
		if _, ok := n.(*ast.BlockStmt); ok {
			if loop, ok := parents[len(parents)-1].(*ast.RangeStmt); ok {
				s.bindRange(loop)
			}
		}
		category := s.category(n, parents)
		if category == "" || err != nil {
			return err == nil
		}
		var row string
		row, err = s.row(category, n, parents)
		rows = append(rows, row)
		return err == nil
	})
	return rows, err
}

func inventory(root fs.FS) ([]string, error) {
	dirs := make(map[string][]string)
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			dir := path.Dir(name)
			dirs[dir] = append(dirs[dir], name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var rows []string
	for _, names := range dirs {
		rows, err = scanDirectory(root, names, rows)
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(rows)
	return rows, nil
}

func scanDirectory(root fs.FS, names, rows []string) ([]string, error) {
	packages := make(map[string]map[string]binding)
	files := make([]source, len(names))
	for i, name := range names {
		src, err := fs.ReadFile(root, name)
		if err != nil {
			return nil, err
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		pkg := file.Name.Name
		if packages[pkg] == nil {
			packages[pkg] = make(map[string]binding)
		}
		files[i] = source{path: name, file: file, imports: imports(file), dimensions: make(map[string]bool), globals: packages[pkg]}
		files[i].index()
	}
	for i := range files {
		var err error
		rows, err = files[i].scan(rows)
		if err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func compareInventory(allowed, observed []string) error {
	counts := make(map[string]int, len(allowed))
	for _, row := range allowed {
		counts[row]++
	}
	for _, row := range observed {
		counts[row]--
	}
	var drift []string
	for row, count := range counts {
		switch {
		case count < 0:
			drift = append(drift, fmt.Sprintf("new desktop debt (%d): %s", -count, row))
		case count > 0:
			drift = append(drift, fmt.Sprintf("remove retired debt from testdata/existing.txt (%d): %s", count, row))
		}
	}
	if len(drift) == 0 {
		return nil
	}
	slices.Sort(drift)
	return errors.New(strings.Join(drift, "\n"))
}

func TestDesktopDesignDebtOnlyShrinks(t *testing.T) {
	observed, err := inventory(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := os.ReadFile("testdata/existing.txt")
	if err != nil {
		t.Fatal(err)
	}
	var allowed []string
	for line := range strings.Lines(string(baseline)) {
		allowed = append(allowed, strings.TrimRight(line, "\r\n"))
	}
	if err := compareInventory(allowed, observed); err != nil {
		t.Fatal(err)
	}
}
