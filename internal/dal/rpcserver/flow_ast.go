package rpcserver

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/syntax"
)

const maxSymbolSearchLimit = 500

func flowASTMethods() map[string]method {
	return map[string]method{
		rpc.MethodFlowQuery:    deadline(PageDeadline, (*server).flowQuery),
		rpc.MethodSymbolSearch: deadline(PageDeadline, (*server).symbolSearch),
	}
}

func (s *server) flowQuery(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.FlowQueryParams
	err := decodeParams(params, stringMembers(map[string]*string{
		"threadId": &p.ThreadID,
		"symbol":   &p.Symbol,
		"path":     &p.Path,
	}))
	if err != nil {
		return nil, err
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	records, _, err := thread.Records()
	if err != nil {
		return nil, hostError(err, p.ThreadID, "")
	}
	cwd := s.threadCwd(p.ThreadID, records)
	modified := modifiedThreadPaths(event.ActivePath(records))
	query := buildFlowQuery(cwd, p, modified)
	result, err := syntax.QueryFlow(ctx, query)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	return rpc.Marshal(rpc.FlowQueryResult{
		Symbols:   result.Symbols,
		Updated:   flowCallersRPC(result.Updated),
		Untouched: flowCallersRPC(result.Untouched),
	})
}

func (s *server) threadCwd(threadID string, records []event.Seqd) string {
	if created, ok := sessionCreated(records); ok && created.Cwd != "" {
		return created.Cwd
	}
	if info, ok := s.info(threadID); ok && info.Cwd != "" {
		return info.Cwd
	}
	return s.host.Config().Cwd
}

func buildFlowQuery(cwd string, p rpc.FlowQueryParams, modified []string) syntax.FlowQuery {
	var symbols []string
	if sym := strings.TrimSpace(p.Symbol); sym != "" {
		symbols = []string{sym}
	}
	target := strings.TrimSpace(p.Path)
	if len(symbols) == 0 && target == "" {
		target = lastSyntaxPath(modified)
	}
	return syntax.FlowQuery{
		Root:          cwd,
		Symbols:       symbols,
		TargetPath:    target,
		ModifiedPaths: modified,
	}
}

func lastSyntaxPath(paths []string) string {
	for _, candidate := range slices.Backward(paths) {
		if lang, ok := syntax.ForPath(candidate); ok && lang.HasDefinitions() {
			return candidate
		}
	}
	if len(paths) > 0 {
		return paths[len(paths)-1]
	}
	return ""
}

func modifiedThreadPaths(path []event.Seqd) []string {
	completed := map[string]bool{}
	for _, item := range path {
		if done, ok := item.Event.(event.ToolCompleted); ok && done.OK {
			completed[done.CallID] = true
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, item := range path {
		started, ok := item.Event.(event.ToolStarted)
		if !ok || !completed[started.CallID] {
			continue
		}
		out = appendFileChangePaths(out, seen, started.Files)
	}
	return out
}

func appendFileChangePaths(out []string, seen map[string]bool, files []event.FileChange) []string {
	for _, fc := range files {
		if fc.Path != "" && !seen[fc.Path] {
			seen[fc.Path] = true
			out = append(out, fc.Path)
		}
	}
	return out
}

func flowCallersRPC(callers []syntax.FlowCaller) []rpc.FlowCaller {
	out := make([]rpc.FlowCaller, 0, len(callers))
	for _, caller := range callers {
		out = append(out, rpc.FlowCaller{
			Path:    caller.Path,
			Line:    caller.Line,
			Symbol:  caller.Symbol,
			Updated: caller.Updated,
			Snippet: caller.Snippet,
		})
	}
	return out
}

func (s *server) symbolSearch(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeSymbolSearchParams(params)
	if err != nil {
		return nil, err
	}
	if p.Limit < 0 {
		return nil, invalidParams("invalid limit " + strconv.Itoa(p.Limit))
	}
	limit := p.Limit
	if limit > maxSymbolSearchLimit {
		limit = maxSymbolSearchLimit
	}
	cwd, err := s.resolveAuthorizedCwd(p.Cwd)
	if err != nil {
		return nil, err
	}
	matches, err := syntax.SearchSymbols(ctx, syntax.SymbolQuery{
		Root:  cwd,
		Query: p.Query,
		Limit: limit,
	})
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	out := make([]rpc.SymbolMatch, 0, len(matches))
	for _, match := range matches {
		out = append(out, rpc.SymbolMatch{
			Name:    match.Name,
			Kind:    string(match.Kind),
			Path:    match.Path,
			Line:    match.Line,
			EndLine: match.EndLine,
		})
	}
	return rpc.Marshal(rpc.SymbolSearchResult{Symbols: out})
}

func decodeSymbolSearchParams(params jsontext.Value) (rpc.SymbolSearchParams, error) {
	var p rpc.SymbolSearchParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "cwd":
			p.Cwd, readErr = rpc.ReadString(d)
		case "query":
			p.Query, readErr = rpc.ReadString(d)
		case "limit":
			p.Limit, readErr = rpc.ReadInt(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	return p, err
}

func (s *server) resolveAuthorizedCwd(requested string) (string, error) {
	raw := cmp.Or(strings.TrimSpace(requested), s.host.Config().Cwd)
	if raw == "" {
		return "", invalidParams("cwd is required")
	}
	resolved, err := evalAbsPath(raw)
	if err != nil {
		return "", invalidParams("invalid cwd: " + err.Error())
	}
	if s.isAuthorizedWorkspace(resolved) {
		return resolved, nil
	}
	return "", invalidParams("cwd must be inside an authorized workspace")
}

func (s *server) isAuthorizedWorkspace(resolved string) bool {
	if hostCwd := s.host.Config().Cwd; hostCwd != "" {
		if root, err := evalAbsPath(hostCwd); err == nil && withinAuthorizedRoot(root, resolved) {
			return true
		}
	}
	for _, info := range s.host.AllThreads() {
		if info.Cwd == "" {
			continue
		}
		if root, err := evalAbsPath(info.Cwd); err == nil && withinAuthorizedRoot(root, resolved) {
			return true
		}
	}
	return false
}

func evalAbsPath(raw string) (string, error) {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func withinAuthorizedRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
