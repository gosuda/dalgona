package ratchet

import (
	"go/ast"
	"go/token"
	"slices"
)

type binding struct {
	text     string
	constant bool
	ink      bool
	alias    string
	list     *ast.CompositeLit
	builder  *messageParts
}

type scope struct {
	end   token.Pos
	names map[string]binding
}

func (s source) lookup(name string) binding {
	if value, ok := s.local(name); ok {
		return value
	}
	return s.globals[name]
}

func (s source) local(name string) (binding, bool) {
	for _, block := range slices.Backward(s.scopes) {
		if value, ok := block.names[name]; ok {
			return value, true
		}
	}
	return binding{}, false
}

func (s source) define(name string, value binding) {
	if name == "_" {
		return
	}
	if len(s.scopes) == 0 {
		s.globals[name] = value
		return
	}
	block := &s.scopes[len(s.scopes)-1]
	if block.names == nil {
		block.names = make(map[string]binding)
	}
	block.names[name] = value
}

func (s source) declare(group *ast.GenDecl) {
	var values []ast.Expr
	for _, spec := range group.Specs {
		switch x := spec.(type) {
		case *ast.TypeSpec:
			s.define(x.Name.Name, s.alias(x))
		case *ast.ValueSpec:
			if x.Values != nil || group.Tok != token.CONST {
				values = x.Values
			}
			s.declareValues(x, values, group.Tok)
		}
	}
}

func (s source) alias(spec *ast.TypeSpec) binding {
	if !spec.Assign.IsValid() {
		return binding{}
	}
	if s.names(spec.Type, "image/color", "NRGBA") {
		return binding{ink: true}
	}
	if name, ok := ast.Unparen(spec.Type).(*ast.Ident); ok {
		return binding{alias: name.Name}
	}
	return binding{}
}

func (s source) declareValues(spec *ast.ValueSpec, values []ast.Expr, kind token.Token) {
	for i, name := range spec.Names {
		value := s.initial(spec.Type, values, i)
		value.constant = kind == token.CONST && value.text != ""
		s.define(name.Name, value)
	}
}

func (s source) initial(typ ast.Expr, values []ast.Expr, i int) binding {
	var value binding
	if i < len(values) {
		value.text = literalText(values[i])
		expr := ast.Unparen(values[i])
		value.list, _ = expr.(*ast.CompositeLit)
		if typ == nil {
			typ = constructedType(expr)
		}
	}
	if len(s.scopes) != 0 && s.names(typ, "strings", "Builder") {
		value.builder = new(messageParts)
	}
	return value
}

func constructedType(expr ast.Expr) ast.Expr {
	switch x := expr.(type) {
	case *ast.CompositeLit:
		return x.Type
	case *ast.UnaryExpr:
		if lit, ok := ast.Unparen(x.X).(*ast.CompositeLit); ok && x.Op == token.AND {
			return lit.Type
		}
	case *ast.CallExpr:
		if name, ok := x.Fun.(*ast.Ident); ok && name.Name == "new" && len(x.Args) == 1 {
			return x.Args[0]
		}
	}
	return nil
}

func (s source) assign(stmt *ast.AssignStmt) {
	if stmt.Tok != token.DEFINE && stmt.Tok != token.ASSIGN {
		return
	}
	for i, lhs := range stmt.Lhs {
		id, ok := lhs.(*ast.Ident)
		if !ok {
			continue
		}
		value := s.initial(nil, stmt.Rhs, i)
		if stmt.Tok == token.DEFINE {
			s.define(id.Name, value)
		} else {
			s.reassign(id.Name, value)
		}
	}
}

func (s source) reassign(name string, value binding) {
	for _, block := range slices.Backward(s.scopes) {
		if _, ok := block.names[name]; ok {
			block.names[name] = value
			return
		}
	}
	s.scopes = s.scopes[:1]
	s.define(name, value)
}

func (s source) bindRange(loop *ast.RangeStmt) {
	if loop.Tok != token.DEFINE {
		return
	}
	for _, variable := range []ast.Expr{loop.Key, loop.Value} {
		if id, ok := variable.(*ast.Ident); ok {
			s.define(id.Name, binding{})
		}
	}
}

func (s source) parameters(fields *ast.FieldList) {
	if fields == nil {
		return
	}
	for _, field := range fields.List {
		for _, id := range field.Names {
			s.define(id.Name, binding{})
		}
	}
}

func (s *source) observe(n ast.Node) {
	for len(s.scopes) > 0 && n.Pos() >= s.scopes[len(s.scopes)-1].end {
		s.scopes = s.scopes[:len(s.scopes)-1]
	}
	switch stmt := n.(type) {
	case *ast.FuncDecl:
		s.scopes = append(s.scopes, scope{end: n.End()})
		s.parameters(stmt.Recv)
		s.parameters(stmt.Type.Params)
		s.parameters(stmt.Type.Results)
	case *ast.FuncLit:
		s.scopes = append(s.scopes, scope{end: n.End()})
		s.parameters(stmt.Type.Params)
		s.parameters(stmt.Type.Results)
	case *ast.BlockStmt, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.CaseClause, *ast.CommClause:
		s.scopes = append(s.scopes, scope{end: n.End()})
	case *ast.GenDecl:
		if len(s.scopes) > 0 {
			s.declare(stmt)
		}
	case *ast.AssignStmt:
		s.assign(stmt)
	}
}
