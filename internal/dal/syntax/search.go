package syntax

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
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

type symbolFileResult struct {
	symbols []Symbol
	report  Report
}

type rankedSymbolMatch struct {
	rank  int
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
	needle := strings.TrimSpace(q.Query)
	lowerNeedle := strings.ToLower(needle)
	prefilter := symbolPrefilterNeedle(lowerNeedle)
	jobs, _, err := collectWorkspaceJobs(ctx, workspaceScan{
		root:   absRoot,
		budget: normalizeBudget(q.MaxFiles, q.MaxBytes),
		accept: func(lang Language) bool { return lang.HasDefinitions() },
		match:  func(data []byte) bool { return containsFold(data, prefilter) },
	})
	if err != nil {
		return nil, err
	}
	parsed, err := runWorkspaceJobs(jobs, func(parser *Parser, job workspaceJob) (symbolFileResult, error) {
		syms, report, parseErr := parser.Symbols(ctx, job.data)
		return symbolFileResult{symbols: syms, report: report}, parseErr
	})
	if err != nil {
		return nil, err
	}
	ranked := rankSymbolMatches(jobs, parsed, needle, lowerNeedle)
	return takeSymbolMatches(ranked, limit, lowerNeedle == ""), nil
}

func symbolPrefilterNeedle(lowerQuery string) string {
	if idx := strings.LastIndexByte(lowerQuery, '.'); idx >= 0 && idx+1 < len(lowerQuery) {
		return lowerQuery[idx+1:]
	}
	return lowerQuery
}

func rankSymbolMatches(jobs []workspaceJob, parsed []symbolFileResult, query, lowerQuery string) []rankedSymbolMatch {
	var ranked []rankedSymbolMatch
	for i, job := range jobs {
		if parsed[i].report.Stopped {
			continue
		}
		for _, sym := range parsed[i].symbols {
			rank, ok := scoreSymbolMatch(sym, query, lowerQuery)
			if !ok {
				continue
			}
			ranked = append(ranked, rankedSymbolMatch{
				rank: rank,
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
	return ranked
}

func scoreSymbolMatch(sym Symbol, query, lowerQuery string) (int, bool) {
	if lowerQuery == "" {
		return 0, true
	}
	nameRank, nameOK := scoreCandidate(sym.Name, query, lowerQuery)
	qual := sym.Qualified()
	if qual == sym.Name {
		return nameRank, nameOK
	}
	qualRank, qualOK := scoreCandidate(qual, query, lowerQuery)
	if !nameOK {
		return qualRank, qualOK
	}
	if !qualOK {
		return nameRank, true
	}
	return min(nameRank, qualRank), true
}

func scoreCandidate(candidate, query, lowerQuery string) (int, bool) {
	if candidate == query {
		return 0, true
	}
	if strings.EqualFold(candidate, query) {
		return 1, true
	}
	lower := strings.ToLower(candidate)
	if strings.HasPrefix(lower, lowerQuery) {
		return 2, true
	}
	if strings.Contains(lower, lowerQuery) {
		return 3, true
	}
	return 0, false
}

func takeSymbolMatches(ranked []rankedSymbolMatch, limit int, emptyQuery bool) []SymbolMatch {
	if emptyQuery {
		slices.SortFunc(ranked, compareBrowseSymbol)
	} else {
		slices.SortFunc(ranked, compareRankedSymbol)
	}
	kept := min(len(ranked), limit)
	out := make([]SymbolMatch, kept)
	for i := range kept {
		out[i] = ranked[i].match
	}
	return out
}

func compareRankedSymbol(a, b rankedSymbolMatch) int {
	return cmp.Or(
		cmp.Compare(a.rank, b.rank),
		cmp.Compare(len(a.match.Name), len(b.match.Name)),
		cmp.Compare(a.match.Name, b.match.Name),
		cmp.Compare(a.match.Path, b.match.Path),
		cmp.Compare(a.match.Line, b.match.Line),
		cmp.Compare(a.match.EndLine, b.match.EndLine),
		cmp.Compare(a.match.Kind, b.match.Kind),
	)
}

func compareBrowseSymbol(a, b rankedSymbolMatch) int {
	return cmp.Or(
		cmp.Compare(a.match.Path, b.match.Path),
		cmp.Compare(a.match.Line, b.match.Line),
		cmp.Compare(a.match.EndLine, b.match.EndLine),
		cmp.Compare(a.match.Name, b.match.Name),
		cmp.Compare(a.match.Kind, b.match.Kind),
	)
}
