package math

import (
	"strconv"
	"strings"
)

func (p *parser) environment(tok token, _ command) (Node, error) {
	name, nameSpan, err := p.environmentName(tok)
	if err != nil {
		return nil, err
	}
	kind, ok := environments[name]
	if !ok {
		return nil, failure(CodeUnknownCommand, nameSpan, "unknown environment %s; use a supported environment such as aligned or pmatrix", name)
	}
	if kind.topLevel && p.depth != 0 {
		return nil, failure(CodeSyntax, nameSpan, "%s must be the outermost structure of a formula; use aligned or gathered inside other content", name)
	}
	env := &Environment{Name: name}
	if err = p.environmentArguments(tok, env, kind); err != nil {
		return nil, err
	}
	if err = p.enter(tok.span); err != nil {
		return nil, err
	}
	savedSlot, savedDepth := p.tagSlot, p.tagDepth
	err = p.rows(env, kind, nameSpan)
	p.tagSlot, p.tagDepth = savedSlot, savedDepth
	if err != nil {
		return nil, err
	}
	p.leave()
	env.Span = Span{tok.span.Start, p.pos}
	return env, p.count(env.Span)
}

func (p *parser) environmentName(owner token) (string, Span, error) {
	raw, span, err := p.rawArgument(owner)
	if err != nil {
		return "", span, err
	}
	for i := range len(raw) {
		if !isASCIILetter(raw[i]) && raw[i] != '*' {
			return "", span, failure(CodeSyntax, span, "environment name %q is not valid", raw)
		}
	}
	return raw, span, nil
}

func (p *parser) environmentArguments(tok token, env *Environment, kind environmentKind) error {
	if kind.arraySpec {
		raw, span, err := p.rawArgument(tok)
		if err != nil {
			return err
		}
		env.Columns, err = columnSpec(raw, span)
		if err != nil {
			return err
		}
	}
	if kind.pairsArg {
		raw, span, err := p.rawArgument(tok)
		if err != nil {
			return err
		}
		pairs, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || pairs < 1 || pairs > maxPairs {
			return failure(CodeSyntax, span, "alignedat needs a column-pair count from 1 to %d", maxPairs)
		}
		env.Pairs = pairs
	}
	return nil
}

func columnSpec(raw string, span Span) (string, error) {
	var spec strings.Builder
	columns := 0
	for i := range len(raw) {
		switch raw[i] {
		case 'l', 'c', 'r':
			columns++
			spec.WriteByte(raw[i])
		case '|':
			spec.WriteByte('|')
		case ' ':
		default:
			return "", failure(CodeSyntax, span, "array column specification %q accepts only l, c, r, and |", raw)
		}
	}
	if columns == 0 || columns > MaxColumns {
		return "", failure(CodeLimit, span, "array needs from 1 to %d columns", MaxColumns)
	}
	return spec.String(), nil
}

func (env *Environment) columnLimit(kind environmentKind) int {
	switch {
	case kind.arraySpec:
		return strings.Count(env.Columns, "l") + strings.Count(env.Columns, "c") + strings.Count(env.Columns, "r")
	case kind.pairsArg:
		return 2 * env.Pairs
	case kind.columns > 0:
		return kind.columns
	}
	return MaxColumns
}

type rowScan struct {
	env   *Environment
	kind  environmentKind
	limit int
	cells int
	name  Span
}

func (p *parser) rows(env *Environment, kind environmentKind, name Span) error {
	scan := rowScan{env: env, kind: kind, limit: env.columnLimit(kind), name: name}
	for {
		row := new(Row)
		p.tagSlot, p.tagDepth = nil, p.depth
		if kind.tags {
			p.tagSlot = &row.Tag
		}
		done, err := p.row(&scan, row)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
}

func (p *parser) row(scan *rowScan, row *Row) (bool, error) {
	for {
		body, err := p.list(ends)
		if err != nil {
			return false, err
		}
		row.Cells = append(row.Cells, body)
		scan.cells++
		tok, err := p.peek()
		if err != nil {
			return false, err
		}
		if err = scan.check(row, tok); err != nil {
			return false, err
		}
		p.advance(tok)
		switch {
		case tok.kind == tokAlign:
			continue
		case isCommand(tok, "\\"):
			return false, scan.append(row, tok)
		case isCommand(tok, "end"):
			return true, p.finish(scan, row, tok)
		}
		return false, p.unexpected(tok)
	}
}

func (s *rowScan) check(row *Row, tok token) error {
	switch {
	case s.cells > MaxCells:
		return failure(CodeLimit, tok.span, "%s has more than %d cells", s.env.Name, MaxCells)
	case tok.kind == tokAlign && len(row.Cells) >= s.limit:
		return failure(CodeLimit, tok.span, "%s allows at most %d columns per row", s.env.Name, s.limit)
	case isCommand(tok, "\\") && s.kind.singleRow:
		return failure(CodeSyntax, tok.span, "%s has one row; use align or gather for several rows", s.env.Name)
	case tok.kind == tokEOF:
		return failure(CodeSyntax, s.name, "\\begin{%s} has no matching \\end{%s}", s.env.Name, s.env.Name)
	}
	return nil
}

func (s *rowScan) append(row *Row, tok token) error {
	s.env.Rows = append(s.env.Rows, *row)
	if len(s.env.Rows) > MaxRows {
		return failure(CodeLimit, tok.span, "%s has more than %d rows", s.env.Name, MaxRows)
	}
	return nil
}

func (p *parser) finish(scan *rowScan, row *Row, end token) error {
	name, span, err := p.environmentName(end)
	if err != nil {
		return err
	}
	if name != scan.env.Name {
		return failure(CodeSyntax, span, "\\end{%s} does not match \\begin{%s}", name, scan.env.Name)
	}
	trailing := len(scan.env.Rows) > 0 && len(row.Cells) == 1 && len(row.Cells[0]) == 0 && row.Tag == nil
	if trailing {
		return nil
	}
	return scan.append(row, end)
}
