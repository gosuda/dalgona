package rpcserver

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const btwAskDeadline = 60 * time.Second

func ledgerTopologyMethods() map[string]method {
	return map[string]method{
		rpc.MethodBtwAsk:       deadline(btwAskDeadline, (*server).btwAsk),
		rpc.MethodUndoFiles:    deadline(PageDeadline, (*server).undoFiles),
		rpc.MethodHandoff:      deadline(PageDeadline, (*server).handoff),
		rpc.MethodTopologyRead: deadline(MetadataDeadline, (*server).topologyRead),
		rpc.MethodThreadExport: deadline(PageDeadline, (*server).threadExport),
		rpc.MethodBugBundle:    deadline(PageDeadline, (*server).bugBundle),
		rpc.MethodLSPQuery:     deadline(MetadataDeadline, (*server).lspQuery),
	}
}

func (s *server) btwAsk(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.BtwAskParams
	err := decodeParams(params, stringMembers(map[string]*string{
		"threadId": &p.ThreadID,
		"question": &p.Question,
	}))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Question) == "" {
		return nil, invalidParams("question is required")
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	answer, err := thread.AskSideQuestion(ctx, p.Question)
	if err != nil {
		return nil, hostError(err, p.ThreadID, "")
	}
	return rpc.Marshal(rpc.BtwAskResult{Answer: answer.Answer, Model: answer.Model})
}

func (s *server) undoFiles(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeUndoFilesParams(params)
	if err != nil {
		return nil, err
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	res, err := thread.UndoFiles(ctx, p.DryRun)
	if err != nil {
		return nil, undoFilesError(err, p.ThreadID)
	}
	entries := make([]rpc.UndoFileEntry, 0, len(res.Files))
	for _, entry := range res.Files {
		entries = append(entries, rpc.UndoFileEntry{Path: entry.Path, RestoredSHA: entry.RestoredSHA})
	}
	return rpc.Marshal(rpc.UndoFilesResult{TurnID: res.TurnID, Files: entries})
}

func decodeUndoFilesParams(params jsontext.Value) (rpc.UndoFilesParams, error) {
	var p rpc.UndoFilesParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "threadId":
			p.ThreadID, readErr = rpc.ReadString(d)
		case "dryRun":
			p.DryRun, readErr = rpc.ReadBool(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	return p, err
}

func undoFilesError(err error, threadID string) error {
	switch {
	case errors.Is(err, agent.ErrUndoNothing),
		errors.Is(err, agent.ErrUndoExecRan),
		errors.Is(err, agent.ErrUndoFileDrift),
		errors.Is(err, agent.ErrUndoMissingPreImage),
		errors.Is(err, agent.ErrUndoUnsafePath):
		return invalidRequest(err.Error())
	}
	return hostError(err, threadID, "")
}

func (s *server) handoff(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.HandoffParams
	err := decodeParams(params, stringMembers(map[string]*string{
		"threadId": &p.ThreadID,
		"goal":     &p.Goal,
	}))
	if err != nil {
		return nil, err
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	res, err := thread.Handoff(ctx, p.Goal)
	if err != nil {
		return nil, hostError(err, p.ThreadID, "")
	}
	return rpc.Marshal(rpc.HandoffResult{NewThreadID: res.NewThreadID, Brief: res.Brief})
}

func (s *server) topologyRead(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.TopologyReadParams
	if err := decodeParams(params, rpc.ThreadIDMember(&p.ThreadID)); err != nil {
		return nil, err
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	snap, err := thread.Topology(ctx)
	if err != nil {
		return nil, hostError(err, p.ThreadID, "")
	}
	result := topologyResultOf(snap)
	if s.opts.TopologyHook != nil {
		extra, ok, hookErr := s.opts.TopologyHook(ctx, p.ThreadID)
		if hookErr != nil {
			return nil, internalError(hookErr)
		}
		if ok {
			result = mergeTopology(result, extra)
		}
	}
	return rpc.Marshal(result)
}

func topologyResultOf(snap agent.TopologySnapshot) rpc.TopologyReadResult {
	nodes := make([]rpc.TopologyNode, 0, len(snap.Nodes))
	for _, node := range snap.Nodes {
		nodes = append(nodes, rpc.TopologyNode{
			ID:         node.ID,
			Label:      node.Label,
			Role:       node.Role,
			Model:      node.Model,
			State:      node.State,
			Needs:      slices.Clone(node.Needs),
			Writes:     slices.Clone(node.Writes),
			Summary:    node.Summary,
			DurationMs: node.DurationMs,
		})
	}
	edges := make([]rpc.TopologyEdge, 0, len(snap.Edges))
	for _, edge := range snap.Edges {
		edges = append(edges, rpc.TopologyEdge{From: edge.From, To: edge.To, Kind: edge.Kind})
	}
	return rpc.TopologyReadResult{
		Recipe:      snap.Recipe,
		ActiveCount: snap.ActiveCount,
		DoneCount:   snap.DoneCount,
		FailedCount: snap.FailedCount,
		D2Source:    snap.D2Source,
		Nodes:       nodes,
		Edges:       edges,
	}
}

func mergeTopology(base, extra rpc.TopologyReadResult) rpc.TopologyReadResult {
	nodes := mergeTopologyNodes(base.Nodes, extra.Nodes)
	edges := mergeTopologyEdges(base.Edges, extra.Edges)
	active, done, failed := countTopologyNodes(nodes)
	return rpc.TopologyReadResult{
		Recipe:      cmp.Or(extra.Recipe, base.Recipe),
		ActiveCount: active,
		DoneCount:   done,
		FailedCount: failed,
		D2Source:    renderMergedTopologyD2(nodes, edges),
		Nodes:       nodes,
		Edges:       edges,
	}
}

func mergeTopologyNodes(base, extra []rpc.TopologyNode) []rpc.TopologyNode {
	out := slices.Clone(base)
	index := make(map[string]int, len(out))
	for i, node := range out {
		index[node.ID] = i
	}
	for _, node := range extra {
		if pos, exists := index[node.ID]; exists {
			out[pos] = overlayTopologyNode(out[pos], node)
			continue
		}
		index[node.ID] = len(out)
		out = append(out, cloneTopologyNode(node))
	}
	return out
}

func cloneTopologyNode(node rpc.TopologyNode) rpc.TopologyNode {
	node.Needs = slices.Clone(node.Needs)
	node.Writes = slices.Clone(node.Writes)
	return node
}

func overlayTopologyNode(base, extra rpc.TopologyNode) rpc.TopologyNode {
	merged := cloneTopologyNode(base)
	merged.Label = cmp.Or(extra.Label, merged.Label)
	merged.Role = cmp.Or(extra.Role, merged.Role)
	merged.Model = cmp.Or(extra.Model, merged.Model)
	merged.State = cmp.Or(extra.State, merged.State)
	merged.Summary = cmp.Or(extra.Summary, merged.Summary)
	if len(extra.Needs) > 0 {
		merged.Needs = slices.Clone(extra.Needs)
	}
	if len(extra.Writes) > 0 {
		merged.Writes = slices.Clone(extra.Writes)
	}
	if extra.DurationMs > 0 {
		merged.DurationMs = extra.DurationMs
	}
	return merged
}

func mergeTopologyEdges(base, extra []rpc.TopologyEdge) []rpc.TopologyEdge {
	out := slices.Clone(base)
	seen := make(map[rpc.TopologyEdge]bool, len(out)+len(extra))
	for _, edge := range out {
		seen[edge] = true
	}
	for _, edge := range extra {
		if !seen[edge] {
			seen[edge] = true
			out = append(out, edge)
		}
	}
	return out
}

func countTopologyNodes(nodes []rpc.TopologyNode) (active, done, failed int) {
	for _, node := range nodes {
		if node.Role == "root" {
			continue
		}
		switch node.State {
		case "running", "pending":
			active++
		case "failed":
			failed++
		default:
			done++
		}
	}
	return active, done, failed
}

func renderMergedTopologyD2(nodes []rpc.TopologyNode, edges []rpc.TopologyEdge) string {
	var out strings.Builder
	out.WriteString("direction: right\n")
	for _, node := range nodes {
		label := fmt.Sprintf("%s (%s)", cmp.Or(node.Label, node.ID), cmp.Or(node.State, "pending"))
		fmt.Fprintf(&out, "%q: %q\n", node.ID, label)
	}
	sortedEdges := slices.Clone(edges)
	slices.SortFunc(sortedEdges, func(a, b rpc.TopologyEdge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Kind, b.Kind))
	})
	for _, edge := range sortedEdges {
		fmt.Fprintf(&out, "%q -> %q: %q\n", edge.From, edge.To, edge.Kind)
	}
	return out.String()
}

func (s *server) threadExport(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	var p rpc.ThreadExportParams
	err := decodeParams(params, stringMembers(map[string]*string{
		"threadId": &p.ThreadID,
		"format":   &p.Format,
	}))
	if err != nil {
		return nil, err
	}
	format := cmp.Or(strings.ToLower(strings.TrimSpace(p.Format)), "markdown")
	if format != "markdown" && format != "json" {
		return nil, invalidParams("format must be markdown or json")
	}
	thread, err := s.open(ctx, p.ThreadID)
	if err != nil {
		return nil, err
	}
	info, ok := s.info(p.ThreadID)
	if !ok {
		return nil, unknownThread(p.ThreadID)
	}
	snap, err := s.snapshot(thread, (*tracker).replayAll)
	if err != nil {
		return nil, err
	}
	wireThread := s.threadObject(info, threadStatus(thread), snap.turns)
	content, ext, err := renderThreadExport(wireThread, format)
	if err != nil {
		return nil, internalError(err)
	}
	return rpc.Marshal(rpc.ThreadExportResult{
		Content:  content,
		Filename: safeExportName(p.ThreadID) + ext,
	})
}

func renderThreadExport(thread rpc.Thread, format string) (string, string, error) {
	if format == "json" {
		raw, err := rpc.Marshal(thread)
		if err != nil {
			return "", "", err
		}
		return string(raw) + "\n", ".json", nil
	}
	return formatMarkdownTranscript(thread), ".md", nil
}

func formatMarkdownTranscript(thread rpc.Thread) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Thread %s\n", thread.ID)
	writeExportMeta(&b, "Name", thread.Name)
	writeExportMeta(&b, "Model", thread.Model)
	writeExportMeta(&b, "Cwd", thread.Cwd)
	for _, turn := range thread.Turns {
		fmt.Fprintf(&b, "\n## Turn %s (%s)\n", turn.ID, cmp.Or(turn.Status, "unknown"))
		for _, item := range turn.Items {
			writeExportItem(&b, item)
		}
		if turn.Error != nil && turn.Error.Message != "" {
			fmt.Fprintf(&b, "\n> Error: %s\n", turn.Error.Message)
		}
	}
	return b.String()
}

func writeExportMeta(b *strings.Builder, label, value string) {
	if value != "" {
		fmt.Fprintf(b, "- %s: %s\n", label, value)
	}
}

func writeExportItem(b *strings.Builder, item rpc.Item) {
	switch item.Type {
	case rpc.KindUser:
		fmt.Fprintf(b, "\n### User\n\n%s\n", item.Text)
	case rpc.KindAgent:
		fmt.Fprintf(b, "\n### Assistant\n\n%s\n", item.Text)
	case rpc.KindReasoning:
		fmt.Fprintf(b, "\n### Reasoning\n\n%s\n", item.Text)
	case rpc.KindCommand:
		fmt.Fprintf(b, "\n### Command: `%s`\n\n```text\n%s\n```\n", item.Command, strings.TrimRight(item.Output, "\n"))
	case rpc.KindFileChange:
		fmt.Fprintf(b, "\n### File Changes\n")
		for _, ch := range item.Changes {
			fmt.Fprintf(b, "- %s (%s +%d -%d)\n", ch.Path, ch.Kind, ch.Additions, ch.Deletions)
		}
	case rpc.KindMCP, rpc.KindDynamic:
		fmt.Fprintf(b, "\n### Tool: `%s`\n\n%s\n", item.Tool, item.Output)
	}
}

func safeExportName(threadID string) string {
	cleaned := strings.Map(func(r rune) rune {
		if isSafeExportRune(r) {
			return r
		}
		return '_'
	}, threadID)
	return cmp.Or(cleaned, "thread")
}

func isSafeExportRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
}

func (s *server) lspQuery(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeLSPQueryParams(params)
	if err != nil {
		return nil, err
	}
	if err = validateLSPQuery(p); err != nil {
		return nil, err
	}
	cwd, err := s.resolveAuthorizedCwd(p.Cwd)
	if err != nil {
		return nil, err
	}
	p.Cwd = cwd
	if s.opts.LSPQuery == nil {
		return rpc.Marshal(rpc.LSPQueryResult{Available: false})
	}
	res, err := s.opts.LSPQuery(ctx, p)
	if err != nil {
		return nil, internalError(err)
	}
	return rpc.Marshal(res)
}

func decodeLSPQueryParams(params jsontext.Value) (rpc.LSPQueryParams, error) {
	var p rpc.LSPQueryParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "cwd":
			p.Cwd, readErr = rpc.ReadString(d)
		case "op":
			p.Op, readErr = rpc.ReadString(d)
		case "path":
			p.Path, readErr = rpc.ReadString(d)
		case "line":
			p.Line, readErr = rpc.ReadInt(d)
		case "col":
			p.Col, readErr = rpc.ReadInt(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	return p, err
}

func validateLSPQuery(p rpc.LSPQueryParams) error {
	switch p.Op {
	case "hover", "definition", "references", "diagnostics":
	default:
		return invalidParams("op must be hover, definition, references, or diagnostics")
	}
	if strings.TrimSpace(p.Path) == "" {
		return invalidParams("path is required")
	}
	if p.Line < 0 || p.Col < 0 {
		return invalidParams("line and col must be non-negative")
	}
	return nil
}
