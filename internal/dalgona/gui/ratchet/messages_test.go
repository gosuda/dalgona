package ratchet

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"
)

var (
	formatVerb      = regexp.MustCompile(`%[-+# 0-9.*\[\]]*[%a-zA-Z]`)
	proseWord       = regexp.MustCompile(`\p{L}[\p{L}\p{M}]+`)
	proseBreak      = regexp.MustCompile(`[\s\p{Z}!?…]|[.:]$`)
	unspaced        = regexp.MustCompile(`[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}]`)
	measure         = regexp.MustCompile(`^# ?(?:[kKMG]i?B|B|ms|s|px|dp|sp)$`)
	qualifiedPrefix = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z_0-9]*\.){2,}$`)
)

func literalText(expr ast.Expr) string {
	lit, ok := ast.Unparen(expr).(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	text, _ := strconv.Unquote(lit.Value)
	return text
}

func authoredText(text string) bool {
	if qualifiedPrefix.MatchString(text) {
		return false
	}
	if strings.Contains(text, "%") {
		text = formatVerb.ReplaceAllString(text, "#")
		if measure.MatchString(text) {
			return false
		}
	}
	return unspaced.MatchString(text) || proseWord.MatchString(text) && proseBreak.MatchString(text)
}

func (s source) joinsText(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.BinaryExpr:
		return x.Op == token.ADD
	case *ast.AssignStmt:
		return x.Tok == token.ADD_ASSIGN
	case *ast.CallExpr:
		return s.names(x.Fun, "fmt", "Sprintf") || s.names(x.Fun, "fmt", "Sprint") || s.names(x.Fun, "strings", "Join")
	}
	return false
}

func (s source) nestedJoin(parents []ast.Node) bool {
	for i := len(parents) - 1; i >= 0; i-- {
		parent := parents[i]
		if _, ok := parent.(*ast.ParenExpr); ok {
			continue
		}
		if s.joinsText(parent) {
			return true
		}
		call, ok := parent.(*ast.CallExpr)
		return ok && (s.names(call.Fun, "path/filepath", "Join") || s.names(call.Fun, "path", "Join"))
	}
	return false
}

func (s source) assembled(n ast.Node, parents []ast.Node) bool {
	if s.serializedText() {
		return false
	}
	if call, ok := n.(*ast.CallExpr); ok && s.builderMessage(call) {
		return true
	}
	if !s.joinsText(n) || s.nestedJoin(parents) {
		return false
	}
	var parts messageParts
	parts.collect(s, n)
	return parts.sentence()
}

func (s source) serializedText() bool {
	switch s.path {
	case "figure/engine_script.go":
		return s.owner == "loadModule" || s.owner == "mermaidOptions" || s.owner == "nomnomlTheme"
	case "document/code/diff.go":
		return s.owner == "File.Patch"
	case "panel/changes.go":
		return s.owner == "formatDiffQuote"
	}
	return false
}

type messageParts struct {
	words    strings.Builder
	variable bool
}

func (p *messageParts) sentence() bool {
	return p.variable && authoredText(p.words.String())
}

func (p *messageParts) collect(s source, n ast.Node) {
	switch term := n.(type) {
	case *ast.BasicLit:
		p.words.WriteString(literalText(term))
	case *ast.Ident:
		value := s.lookup(term.Name)
		p.words.WriteString(value.text)
		p.variable = p.variable || !value.constant
	default:
		if s.joinsText(n) {
			p.collectJoin(s, n)
		} else {
			p.variable = true
		}
	}
}

func (p *messageParts) collectJoin(s source, n ast.Node) {
	switch x := n.(type) {
	case *ast.AssignStmt:
		p.variable = true
		p.collect(s, ast.Unparen(x.Lhs[0]))
		p.collect(s, ast.Unparen(x.Rhs[0]))
	case *ast.BinaryExpr:
		p.collect(s, ast.Unparen(x.X))
		p.collect(s, ast.Unparen(x.Y))
	case *ast.CallExpr:
		if s.names(x.Fun, "strings", "Join") && len(x.Args) == 2 {
			p.collectList(s, x.Args[0], x.Args[1])
			return
		}
		for _, arg := range x.Args {
			p.collect(s, ast.Unparen(arg))
		}
	}
}

func (p *messageParts) collectList(s source, list, separator ast.Expr) {
	items, _ := ast.Unparen(list).(*ast.CompositeLit)
	name, named := ast.Unparen(list).(*ast.Ident)
	if named {
		items = s.lookup(name.Name).list
	}
	if items == nil {
		p.collect(s, ast.Unparen(separator))
		p.variable = true
		return
	}
	for i, item := range items.Elts {
		if i != 0 {
			p.collect(s, ast.Unparen(separator))
		}
		part := ast.Unparen(item)
		if named && s.joinsText(part) {
			p.variable = true
			continue
		}
		p.collect(s, part)
	}
}

func (s source) builderMessage(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "WriteString" && sel.Sel.Name != "Reset" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	parts := s.lookup(id.Name).builder
	if parts == nil {
		return false
	}
	if sel.Sel.Name == "Reset" {
		*parts = messageParts{}
		return false
	}
	if len(call.Args) != 1 {
		return false
	}
	assembled := parts.sentence()
	parts.collect(s, ast.Unparen(call.Args[0]))
	return !assembled && parts.sentence()
}
