package script

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/syntax"
)

func (e *Eval) callHint(parse *parseError) string {
	list, _ := errors.AsType[resolve.ErrorList](parse.err)
	undefined := make(map[syntax.Position]bool)
	var literal bool
	for _, item := range list {
		name, ok := strings.CutPrefix(item.Msg, "undefined: ")
		if !ok {
			continue
		}
		undefined[item.Pos] = true
		word, _, _ := strings.Cut(name, " ")
		switch word {
		case "undefined", "null", "true", "false":
			literal = true
		}
	}
	var hints []string
	if len(undefined) != 0 && e.hasBareParameter(parse.file, undefined) {
		hints = append(hints, "keyword arguments")
	}
	if literal {
		hints = append(hints, "None, True, False")
	}
	if len(hints) == 0 {
		return ""
	}
	return "\nuse " + strings.Join(hints, " and ")
}

func (e *Eval) hasBareParameter(file *syntax.File, undefined map[syntax.Position]bool) bool {
	var found bool
	syntax.Walk(file, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if !ok || found || len(call.Args) != 1 {
			return !found
		}
		dict, ok := call.Args[0].(*syntax.DictExpr)
		if !ok {
			return true
		}
		name := calledTool(call.Fn)
		for _, spec := range e.tools {
			if spec.Name == name {
				found = matchesParameter(dict, undefined, spec.Schema)
				break
			}
		}
		return !found
	})
	return found
}

func calledTool(fn syntax.Expr) string {
	var receiver syntax.Expr
	var name string
	switch fn := fn.(type) {
	case *syntax.DotExpr:
		receiver, name = fn.X, fn.Name.Name
	case *syntax.IndexExpr:
		if key, ok := fn.Y.(*syntax.Literal); ok {
			receiver = fn.X
			name, _ = key.Value.(string)
		}
	}
	switch x := receiver.(type) {
	case *syntax.Ident:
		if x.Name == "tools" {
			return name
		}
	case *syntax.DotExpr:
		if x.Name.Name == "tools" {
			return name
		}
	}
	return ""
}

func matchesParameter(dict *syntax.DictExpr, undefined map[syntax.Position]bool, schema jsontext.Value) bool {
	var params struct {
		Properties map[string]jsontext.Value `json:"properties"`
	}
	if json.Unmarshal(schema, &params) != nil {
		return false
	}
	for _, entry := range dict.List {
		key, ok := entry.(*syntax.DictEntry).Key.(*syntax.Ident)
		if ok && undefined[key.NamePos] && params.Properties[key.Name] != nil {
			return true
		}
	}
	return false
}
