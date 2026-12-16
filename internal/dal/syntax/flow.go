package syntax

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

const (
	defaultFlowMaxCallers = 200
	maxSnippetBytes       = 160
)

type FlowQuery struct {
	Root          string
	Symbols       []string
	TargetPath    string
	ModifiedPaths []string
	MaxFiles      int
	MaxBytes      int64
	MaxCallers    int
}

type FlowCaller struct {
	Path    string
	Line    int
	Symbol  string
	Updated bool
	Snippet string
}

type FlowResult struct {
	Symbols   []string
	Updated   []FlowCaller
	Untouched []FlowCaller
	Truncated bool
}

type flowCallerKey struct {
	path   string
	line   int
	symbol string
}

type flowFileGraph struct {
	graph  Graph
	report Report
}

func QueryFlow(ctx context.Context, q FlowQuery) (FlowResult, error) {
	if err := ctx.Err(); err != nil {
		return FlowResult{}, fmt.Errorf("syntax: %w", err)
	}
	absRoot, err := resolveWorkspaceRoot(q.Root)
	if err != nil {
		return FlowResult{}, err
	}
	symbols, targetCut, err := resolveFlowTargets(ctx, absRoot, q)
	if err != nil || len(symbols) == 0 {
		return FlowResult{Truncated: targetCut}, err
	}
	return runFlowScan(ctx, absRoot, symbols, q)
}

func runFlowScan(ctx context.Context, absRoot string, symbols []string, q FlowQuery) (FlowResult, error) {
	needles, needleBytes := flowNeedles(symbols)
	jobs, scanCut, err := collectWorkspaceJobs(ctx, workspaceScan{
		root:   absRoot,
		budget: normalizeBudget(q.MaxFiles, q.MaxBytes),
		accept: func(lang Language) bool { return lang.HasGraph() },
		match:  func(data []byte) bool { return containsAnyBytes(data, needleBytes) },
	})
	if err != nil {
		return FlowResult{}, err
	}
	graphs, err := runWorkspaceJobs(jobs, func(parser *Parser, job workspaceJob) (flowFileGraph, error) {
		graph, report, parseErr := parser.Graph(ctx, job.data)
		return flowFileGraph{graph: graph, report: report}, parseErr
	})
	if err != nil {
		return FlowResult{}, err
	}
	modified := normalizeModifiedPaths(absRoot, q.ModifiedPaths)
	updated, untouched, graphCut := collectFlowCallers(jobs, graphs, needles, modified)
	return finishFlowResult(symbols, updated, untouched, scanCut || graphCut, flowCallerLimit(q.MaxCallers)), nil
}

func flowCallerLimit(limit int) int {
	if limit > 0 {
		return limit
	}
	return defaultFlowMaxCallers
}

func finishFlowResult(symbols []string, updated, untouched []FlowCaller, scanCut bool, limit int) FlowResult {
	updated, cutUpdated := trimCallers(updated, limit)
	untouched, cutUntouched := trimCallers(untouched, limit)
	return FlowResult{
		Symbols:   symbols,
		Updated:   updated,
		Untouched: untouched,
		Truncated: scanCut || cutUpdated || cutUntouched,
	}
}

func resolveFlowTargets(ctx context.Context, absRoot string, q FlowQuery) ([]string, bool, error) {
	if auth.ContainsSecretPlaceholder(q.TargetPath) {
		return nil, false, nil
	}
	var out []string
	for _, raw := range q.Symbols {
		if sym := strings.TrimSpace(raw); sym != "" {
			out = append(out, sym)
		}
	}
	if len(out) == 0 && strings.TrimSpace(q.TargetPath) != "" {
		found, stopped, err := symbolsFromTargetPath(ctx, absRoot, q.TargetPath)
		if err != nil || stopped {
			return nil, stopped, err
		}
		out = found
	}
	slices.Sort(out)
	return slices.Compact(out), false, nil
}

func symbolsFromTargetPath(ctx context.Context, absRoot, targetPath string) ([]string, bool, error) {
	rel, err := cleanWorkspaceRel(absRoot, targetPath)
	if err != nil {
		return nil, false, err
	}
	lang, ok := ForPath(rel)
	if !ok || !lang.HasDefinitions() {
		return nil, false, nil
	}
	absPath := filepath.Join(absRoot, filepath.FromSlash(rel))
	if pathErr := checkPathWithinRoot(absRoot, absPath); pathErr != nil {
		return nil, false, pathErr
	}
	data, ok := readBoundedWithinRoot(absRoot, absPath, defaultWorkspaceMaxFileBytes)
	if !ok {
		return nil, false, nil
	}
	symbols, report, err := lang.NewParser().Symbols(ctx, data)
	if err != nil || report.Stopped {
		return nil, report.Stopped, err
	}
	out := make([]string, 0, len(symbols))
	for _, sym := range symbols {
		out = append(out, sym.Qualified())
	}
	return out, false, nil
}

func checkPathWithinRoot(absRoot, absPath string) error {
	cur := absPath
	for {
		realPath, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if !withinWorkspaceRoot(absRoot, realPath) {
				return fmt.Errorf("syntax: path %q escapes workspace root", absPath)
			}
			return nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

func cleanWorkspaceRel(absRoot, path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if strings.IndexByte(trimmed, 0) >= 0 {
		return "", fmt.Errorf("syntax: invalid path %q", path)
	}
	var rel string
	if filepath.IsAbs(trimmed) {
		var err error
		rel, err = filepath.Rel(absRoot, trimmed)
		if err != nil {
			return "", fmt.Errorf("syntax: path escapes root: %w", err)
		}
	} else {
		rel = filepath.Clean(trimmed)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("syntax: path %q escapes workspace root", path)
	}
	return filepath.ToSlash(rel), nil
}

func flowNeedles(symbols []string) (map[string]bool, [][]byte) {
	set := make(map[string]bool, len(symbols)*2)
	for _, sym := range symbols {
		set[sym] = true
		if idx := strings.LastIndexByte(sym, '.'); idx >= 0 && idx+1 < len(sym) {
			set[sym[idx+1:]] = true
		}
	}
	raw := make([][]byte, 0, len(set))
	for name := range set {
		raw = append(raw, []byte(name))
	}
	slices.SortFunc(raw, bytes.Compare)
	return set, raw
}

func normalizeModifiedPaths(absRoot string, paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, raw := range paths {
		rel, err := cleanWorkspaceRel(absRoot, raw)
		if err == nil && rel != "." && rel != "" {
			set[rel] = true
		}
	}
	return set
}

func collectFlowCallers(jobs []workspaceJob, graphs []flowFileGraph, needles map[string]bool, modified map[string]bool) ([]FlowCaller, []FlowCaller, bool) {
	var updated, untouched []FlowCaller
	stopped := false
	for i, job := range jobs {
		if graphs[i].report.Stopped {
			stopped = true
			continue
		}
		isUpdated := modified[job.rel]
		callers := extractFileCallers(job, graphs[i].graph, needles, isUpdated)
		if isUpdated {
			updated = append(updated, callers...)
		} else {
			untouched = append(untouched, callers...)
		}
	}
	slices.SortFunc(updated, compareFlowCaller)
	slices.SortFunc(untouched, compareFlowCaller)
	return updated, untouched, stopped
}

func extractFileCallers(job workspaceJob, graph Graph, needles map[string]bool, isUpdated bool) []FlowCaller {
	var lines []string
	seen := make(map[flowCallerKey]struct{})
	var out []FlowCaller
	for _, ref := range graph.Refs {
		if (ref.Kind != RefCall && ref.Kind != RefType) || !needles[ref.Name] {
			continue
		}
		enclosing := enclosingSymbolName(graph.Symbols, ref.Scope)
		key := flowCallerKey{path: job.rel, line: ref.Line, symbol: enclosing}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if lines == nil {
			lines = strings.Split(string(job.data), "\n")
		}
		out = append(out, FlowCaller{
			Path:    job.rel,
			Line:    ref.Line,
			Symbol:  enclosing,
			Updated: isUpdated,
			Snippet: snippetAtLine(lines, ref.Line),
		})
	}
	return out
}

func enclosingSymbolName(symbols []Symbol, scope int) string {
	if scope < 0 || scope >= len(symbols) {
		return ""
	}
	return symbols[scope].Qualified()
}

func snippetAtLine(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	text := strings.TrimSpace(strings.TrimSuffix(lines[line-1], "\r"))
	return clipSignature(text, maxSnippetBytes)
}

func trimCallers(callers []FlowCaller, limit int) ([]FlowCaller, bool) {
	if len(callers) <= limit {
		return callers, false
	}
	return callers[:limit], true
}

func compareFlowCaller(a, b FlowCaller) int {
	return cmp.Or(
		cmp.Compare(a.Path, b.Path),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Symbol, b.Symbol),
		cmp.Compare(a.Snippet, b.Snippet),
	)
}
