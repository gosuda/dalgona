package ratchet

import "go/ast"

func (s source) rawInk(n ast.Node, parents []ast.Node) bool {
	lit, ok := n.(*ast.CompositeLit)
	if !ok || len(lit.Elts) == 0 || s.inkConversion() {
		return false
	}
	typ := literalType(lit, parents)
	if name, ok := ast.Unparen(typ).(*ast.Ident); ok && s.inkAlias(name.Name) {
		return true
	}
	return typ != nil && s.names(typ, "image/color", "NRGBA")
}

func (s source) inkAlias(name string) bool {
	value := s.lookup(name)
	if value.alias == "" {
		return value.ink
	}
	seen := make(map[string]bool)
	for value.alias != "" && !seen[value.alias] {
		seen[value.alias] = true
		value = s.lookup(value.alias)
	}
	return value.ink
}

func (s source) inkConversion() bool {
	switch s.path {
	case "terminal/palette.go":
		return s.owner == "*Palette.indexed" || s.owner == "*Palette.resolve" || s.owner == "blend"
	case "figure/draw.go":
		return s.owner == "nrgba"
	case "figure/image.go":
		return s.owner == "straightColor" || s.owner == "previewSum.color"
	case "figure/math/png.go":
		return s.owner == "inkAlpha"
	}
	return false
}

func literalType(lit *ast.CompositeLit, parents []ast.Node) ast.Expr {
	if lit.Type != nil {
		return lit.Type
	}
	i := len(parents) - 1
	pair, keyed := parents[i].(*ast.KeyValueExpr)
	if keyed {
		i--
	}
	outer := parents[i].(*ast.CompositeLit)
	var elem ast.Expr
	switch container := literalType(outer, parents[:i]).(type) {
	case *ast.ArrayType:
		elem = container.Elt
	case *ast.MapType:
		elem = container.Value
		if keyed && pair.Key == lit {
			elem = container.Key
		}
	}
	elem = ast.Unparen(elem)
	if ptr, ok := elem.(*ast.StarExpr); ok {
		return ast.Unparen(ptr.X)
	}
	return elem
}
