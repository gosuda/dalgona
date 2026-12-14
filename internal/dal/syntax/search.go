package syntax

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/completion"
)

const defaultSymbolSearchLimit = 50

type SymbolQuery struct {
	Root     string
	Query    string
	Limit    int
	MaxFiles int
	MaxBytes int64
}

type SymbolMatch struct {
	Name    string
	Kind    Kind
	Path    string
	Line    int
	EndLine int
}

type symbolCandidate struct {
	plain string
	match SymbolMatch
}

func SearchSymbols(ctx context.Context, q SymbolQuery) ([]SymbolMatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("syntax: %w", err)
	}
	absRoot, err := resolveWorkspaceRoot(q.Root)
	if err != nil {
		return nil, err
	}
	limit := defaultSymbolSearchLimit
	if q.Limit > 0 {
		limit = q.Limit
	}
	query := strings.TrimSpace(q.Query)
	needle := []byte(strings.ToLower(query))
	jobs, _, err := collectWorkspaceJobs(ctx, workspaceScan{
		root:   absRoot,
		budget: normalizeBudget(q.MaxFiles, q.MaxBytes),
		accept: func(lang Language) bool { return lang.HasDefinitions() },
		prefer: func(rel string, data []byte) bool {
			return len(needle) == 0 || strings.Contains(strings.ToLower(rel), string(needle)) || containsSymbol(data, needle)
		},
	})
	if err != nil {
		return nil, err
	}
	parsed, err := runWorkspaceJobs(jobs, func(parser *Parser, job workspaceJob) (symbolFileResult, error) {
		return workspaceSymbols.lookup(ctx, parser, job)
	})
	if err != nil {
		return nil, err
	}
	return rankSymbolMatches(jobs, parsed, query, limit), nil
}

func containsSymbol(data, needle []byte) bool {
	if len(needle) == 0 {
		return true
	}
	for i, c := range data {
		if c >= utf8.RuneSelf {
			return bytes.Contains(bytes.ToLower(data), needle)
		}
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c == needle[0] && len(data)-i >= len(needle) && matchesSymbolASCII(data[i:], needle) {
			return true
		}
	}
	return false
}

func matchesSymbolASCII(data, needle []byte) bool {
	for i, want := range needle {
		c := data[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != want {
			return false
		}
	}
	return true
}

func matchingSymbols(jobs []workspaceJob, parsed []symbolFileResult, query string) []symbolCandidate {
	var symbols []symbolCandidate
	for i, job := range jobs {
		if !mayMatchSymbol(parsed[i].letters, query) && !mayMatchSymbol(symbolLetters(job.rel), query) {
			continue
		}
		for _, sym := range parsed[i].symbols {
			symbols = append(symbols, symbolCandidate{
				plain: sym.Name,
				match: SymbolMatch{
					Name:    sym.Qualified(),
					Kind:    sym.Kind,
					Path:    job.rel,
					Line:    sym.Start,
					EndLine: sym.End,
				},
			})
		}

	}
	return symbols
}

func rankSymbolMatches(jobs []workspaceJob, parsed []symbolFileResult, query string, limit int) []SymbolMatch {
	symbols := matchingSymbols(jobs, parsed, query)
	slices.SortFunc(symbols, compareBrowseSymbol)
	if query == "" {
		out := make([]SymbolMatch, min(limit, len(symbols)))
		for i := range out {
			out[i] = symbols[i].match
		}
		return out
	}
	candidates := make([]completion.Candidate, len(symbols))
	for i, sym := range symbols {
		fields := []string{sym.plain, sym.match.Name, sym.match.Path}
		if sym.plain == sym.match.Name {
			fields[1] = ""
		}
		candidates[i].Fields = fields
	}
	ranked := completion.Rank(query, candidates, limit)
	out := make([]SymbolMatch, len(ranked))
	for i, hit := range ranked {
		out[i] = symbols[hit.Index].match
	}
	return out
}

func compareBrowseSymbol(a, b symbolCandidate) int {
	return cmp.Or(
		cmp.Compare(a.match.Path, b.match.Path),
		cmp.Compare(a.match.Line, b.match.Line),
		cmp.Compare(a.match.EndLine, b.match.EndLine),
		cmp.Compare(a.match.Name, b.match.Name),
		cmp.Compare(a.match.Kind, b.match.Kind),
	)
}
