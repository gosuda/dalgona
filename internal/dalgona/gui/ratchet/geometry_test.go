package ratchet

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"regexp"
	"strings"
)

const geometryGUI = "github.com/gosuda/dalgona/internal/dalgona/gui/"

var geometrySuffix = regexp.MustCompile(`((^|_)(space|spacing|gap|pad|padding|margin|inset|radius|height)|Space|Spacing|Gap|Pad|Padding|Margin|Inset|Radius|Height)(X|Y|Inline|Block)?$`)

func (s source) geometry(n ast.Node, parents []ast.Node) bool {
	switch node := n.(type) {
	case *ast.CallExpr:
		return rawDimension(s.dimensionArg(node))
	case *ast.CompositeLit:
		return s.layoutGeometry(node, literalType(node, parents))
	case *ast.KeyValueExpr:
		return namedGeometry(node.Key, node.Value)
	case *ast.ValueSpec:
		return s.geometryValues(node)
	case *ast.AssignStmt:
		return s.assignedDimension(node)
	}
	return false
}

func (s source) assignedDimension(node *ast.AssignStmt) bool {
	if len(node.Rhs) > len(node.Lhs) {
		return false
	}
	for i, value := range node.Rhs {
		id, local := node.Lhs[i].(*ast.Ident)
		if namedGeometry(node.Lhs[i], value) || local && s.dimensions[id.Name] && rawDimension(value) {
			return true
		}
	}
	return false
}

func (s source) geometryValues(spec *ast.ValueSpec) bool {
	if len(spec.Values) > len(spec.Names) {
		return false
	}
	typed := spec.Type != nil && s.geometryUnit(ast.Unparen(spec.Type))
	for i, value := range spec.Values {
		if (typed || s.dimensions[spec.Names[i].Name] || geometrySuffix.MatchString(spec.Names[i].Name)) && rawDimension(value) {
			return true
		}
	}
	return false
}

func namedGeometry(key, value ast.Expr) bool {
	switch name := ast.Unparen(key).(type) {
	case *ast.Ident:
		return geometrySuffix.MatchString(name.Name) && rawDimension(value)
	case *ast.SelectorExpr:
		return geometrySuffix.MatchString(name.Sel.Name) && rawDimension(value)
	}
	return false
}

func (s source) geometryUnit(expr ast.Expr) bool {
	return s.names(expr, "gioui.org/unit", "Dp") || s.names(expr, "gioui.org/unit", "Sp") ||
		s.names(expr, geometryGUI+"theme", "Dp") || s.names(expr, geometryGUI+"theme", "Sp")
}

func (s source) dimensionArg(call *ast.CallExpr) ast.Expr {
	fun := ast.Unparen(call.Fun)
	switch len(call.Args) {
	case 1:
		if s.geometryUnit(fun) || metricConversion(fun) || s.names(fun, "gioui.org/layout", "UniformInset") {
			return ast.Unparen(call.Args[0])
		}
	case 2:
		if s.chromeConversion(fun) {
			return ast.Unparen(call.Args[1])
		}
	}
	return nil
}

func metricConversion(fun ast.Expr) bool {
	sel, ok := fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Dp" && sel.Sel.Name != "Sp" {
		return false
	}
	switch receiver := ast.Unparen(sel.X).(type) {
	case *ast.Ident:
		return metricName(receiver.Name)
	case *ast.SelectorExpr:
		return metricName(receiver.Sel.Name)
	}
	return false
}

func metricName(name string) bool {
	return name == "gtx" || name == "metric" || name == "Metric" || strings.HasSuffix(name, "Gtx")
}

func (s source) chromeConversion(fun ast.Expr) bool {
	id, local := fun.(*ast.Ident)
	return s.names(fun, geometryGUI+"chrome", "Dp") || local && id.Name == "Dp" && strings.HasPrefix(s.path, "chrome/")
}

func (s source) layoutGeometry(lit *ast.CompositeLit, typ ast.Expr) bool {
	inset := s.names(typ, "gioui.org/layout", "Inset")
	if !inset && !s.names(typ, "gioui.org/layout", "Spacer") {
		return false
	}
	for _, elem := range lit.Elts {
		if pair, ok := elem.(*ast.KeyValueExpr); ok {
			if !inset && types.ExprString(pair.Key) == "Height" {
				continue
			}
			elem = pair.Value
		}
		if rawDimension(elem) {
			return true
		}
	}
	return false
}

func rawDimension(expr ast.Expr) bool {
	switch ast.Unparen(expr).(type) {
	case *ast.BasicLit, *ast.UnaryExpr, *ast.BinaryExpr:
		info := types.Info{Types: make(map[ast.Expr]types.TypeAndValue)}
		if types.CheckExpr(token.NewFileSet(), nil, token.NoPos, expr, &info) != nil {
			return false
		}
		v := info.Types[expr].Value
		return v != nil && (v.Kind() == constant.Int || v.Kind() == constant.Float) && constant.Sign(v) != 0
	}
	return false
}
