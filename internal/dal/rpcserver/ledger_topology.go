package rpcserver

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/fsutil"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

const btwAskDeadline = 60 * time.Second

func ledgerTopologyMethods() map[string]method {
	return map[string]method{
		rpc.MethodBtwAsk:       deadline(btwAskDeadline, (*server).btwAsk),
		rpc.MethodUndoFiles:    deadline(PageDeadline, (*server).undoFiles),
		rpc.MethodHandoff:      deadline(PageDeadline, (*server).handoff),
		rpc.MethodTopologyRead: deadline(MetadataDeadline, (*server).topologyRead),
		rpc.MethodRecipeRun:    deadline(PageDeadline, (*server).recipeRun),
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
	if s.opts.TopologyHook != nil {
		extra, ok, hookErr := s.opts.TopologyHook(ctx, p.ThreadID)
		if hookErr != nil {
			return nil, internalError(hookErr)
		}
		if ok {
			snap = agent.MergeTopology(snap, topologySnapshotOf(extra))
		}
	}
	return rpc.Marshal(topologyResultOf(snap))
}

func topologyResultOf(snap agent.TopologySnapshot) rpc.TopologyReadResult {
	return rpc.TopologyReadResult{
		Recipe:      snap.Recipe,
		ActiveCount: snap.ActiveCount,
		DoneCount:   snap.DoneCount,
		FailedCount: snap.FailedCount,
		D2Source:    snap.D2Source,
		Nodes:       mapSlice(snap.Nodes, rpcTopologyNodeOf),
		Edges:       mapSlice(snap.Edges, rpcTopologyEdgeOf),
	}
}

func topologySnapshotOf(res rpc.TopologyReadResult) agent.TopologySnapshot {
	return agent.TopologySnapshot{
		Recipe:      res.Recipe,
		ActiveCount: res.ActiveCount,
		DoneCount:   res.DoneCount,
		FailedCount: res.FailedCount,
		D2Source:    res.D2Source,
		Nodes:       mapSlice(res.Nodes, agentTopologyNodeOf),
		Edges:       mapSlice(res.Edges, agentTopologyEdgeOf),
	}
}

func mapSlice[In, Out any](items []In, fn func(In) Out) []Out {
	out := make([]Out, 0, len(items))
	for _, item := range items {
		out = append(out, fn(item))
	}
	return out
}

func rpcTopologyNodeOf(node agent.TopologyNode) rpc.TopologyNode {
	return rpc.TopologyNode{
		ID:         node.ID,
		Label:      node.Label,
		Role:       node.Role,
		Model:      node.Model,
		State:      node.State,
		Needs:      slices.Clone(node.Needs),
		Writes:     slices.Clone(node.Writes),
		Summary:    node.Summary,
		DurationMs: node.DurationMs,
	}
}

func agentTopologyNodeOf(node rpc.TopologyNode) agent.TopologyNode {
	return agent.TopologyNode{
		ID:         node.ID,
		Label:      node.Label,
		Role:       node.Role,
		Model:      node.Model,
		State:      node.State,
		Needs:      slices.Clone(node.Needs),
		Writes:     slices.Clone(node.Writes),
		Summary:    node.Summary,
		DurationMs: node.DurationMs,
	}
}

func rpcTopologyEdgeOf(edge agent.TopologyEdge) rpc.TopologyEdge {
	return rpc.TopologyEdge{From: edge.From, To: edge.To, Kind: edge.Kind}
}

func agentTopologyEdgeOf(edge rpc.TopologyEdge) agent.TopologyEdge {
	return agent.TopologyEdge{From: edge.From, To: edge.To, Kind: edge.Kind}
}

func topologyNotificationOf(threadID string, snap agent.TopologySnapshot) rpc.TopologyUpdatedNotification {
	res := topologyResultOf(snap)
	return rpc.TopologyUpdatedNotification{
		ThreadID:    threadID,
		Recipe:      res.Recipe,
		ActiveCount: res.ActiveCount,
		DoneCount:   res.DoneCount,
		FailedCount: res.FailedCount,
		D2Source:    res.D2Source,
		Nodes:       res.Nodes,
		Edges:       res.Edges,
	}
}

func (s *server) subscribeTopology(ctx context.Context, threadID string, sink liveSink) func() {
	if s.opts.TopologySubscribe == nil {
		return nil
	}
	return s.opts.TopologySubscribe(threadID, func(note rpc.TopologyUpdatedNotification) {
		if ctx.Err() != nil {
			return
		}
		note.ThreadID = cmp.Or(note.ThreadID, threadID)
		sink.notify(rpc.MethodTopologyUpdated, func() rpc.Encoder { return note })
	})
}

func (s *server) emitRecipeTopology(threadID string, snap agent.TopologySnapshot) {
	s.mu.Lock()
	closing := s.closing
	w := s.watches[threadID]
	s.mu.Unlock()
	if closing {
		return
	}
	note := topologyNotificationOf(threadID, snap)
	sink := liveSink{s: s, thread: threadID, w: w}
	sink.notify(rpc.MethodTopologyUpdated, func() rpc.Encoder { return note })
}

type recipeStandaloneReq struct {
	thread    *agent.Thread
	params    rpc.RecipeRunParams
	extraArgs map[string]any
	isBuiltin bool
	relPath   string
}

func (s *server) recipeRun(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, extraArgs, err := decodeRecipeRunParams(params)
	if err != nil {
		return nil, err
	}
	thread, p, err := s.resolveRecipeContext(ctx, p)
	if err != nil {
		return nil, err
	}
	isBuiltin, relPath, err := validateRecipeTarget(p.Cwd, p.Target)
	if err != nil {
		return nil, err
	}
	if s.opts.RecipeRunHook != nil {
		return s.runRecipeHook(ctx, p)
	}
	return s.runRecipeStandalone(ctx, recipeStandaloneReq{
		thread:    thread,
		params:    p,
		extraArgs: extraArgs,
		isBuiltin: isBuiltin,
		relPath:   relPath,
	})
}

func decodeRecipeRunParams(params jsontext.Value) (rpc.RecipeRunParams, map[string]any, error) {
	var p rpc.RecipeRunParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		return readRecipeRunMember(name, d, &p)
	})
	if err != nil {
		return rpc.RecipeRunParams{}, nil, err
	}
	p.Target = strings.TrimSpace(p.Target)
	if p.Target == "" {
		return rpc.RecipeRunParams{}, nil, invalidParams("target is required")
	}
	extra, err := decodeRecipeExtraArgs(&p)
	if err != nil {
		return rpc.RecipeRunParams{}, nil, err
	}
	return p, extra, nil
}

func readRecipeRunMember(name string, d *jsontext.Decoder, p *rpc.RecipeRunParams) error {
	var err error
	switch name {
	case "threadId":
		p.ThreadID, err = rpc.ReadString(d)
	case "target":
		p.Target, err = rpc.ReadString(d)
	case "prompt":
		p.Prompt, err = rpc.ReadString(d)
	case "cwd":
		p.Cwd, err = rpc.ReadString(d)
	case "operationId":
		p.OperationID, err = rpc.ReadString(d)
	case "args":
		val, readErr := d.ReadValue()
		if readErr != nil {
			return readErr
		}
		p.Args = bytes.Clone(bytes.TrimSpace(val))
		return nil
	default:
		err = d.SkipValue()
	}
	return err
}

func decodeRecipeExtraArgs(p *rpc.RecipeRunParams) (map[string]any, error) {
	if len(p.Args) == 0 || p.Args.Kind() == 'n' {
		p.Args = nil
		return nil, nil
	}
	if p.Args.Kind() != '{' {
		return nil, invalidParams("args must be a JSON object")
	}
	var extra map[string]any
	if err := json.Unmarshal(p.Args, &extra); err != nil {
		return nil, invalidParams("invalid args: " + err.Error())
	}
	return extra, nil
}

func (s *server) resolveRecipeContext(ctx context.Context, p rpc.RecipeRunParams) (*agent.Thread, rpc.RecipeRunParams, error) {
	if p.ThreadID == "" {
		cwd, err := s.resolveAuthorizedCwd(p.Cwd)
		if err != nil {
			return nil, rpc.RecipeRunParams{}, err
		}
		p.Cwd = cwd
		return nil, p, nil
	}
	thread, err := s.watched(ctx, p.ThreadID)
	if err != nil {
		return nil, rpc.RecipeRunParams{}, err
	}
	cwd, err := s.resolveThreadRecipeCwd(p.ThreadID, p.Cwd)
	if err != nil {
		return nil, rpc.RecipeRunParams{}, err
	}
	p.Cwd = cwd
	return thread, p, nil
}

func (s *server) resolveThreadRecipeCwd(threadID, requested string) (string, error) {
	info, _ := s.info(threadID)
	base := cmp.Or(info.Cwd, s.host.Config().Cwd)
	if strings.TrimSpace(requested) == "" {
		return s.resolveAuthorizedCwd(base)
	}
	resolved, err := s.resolveAuthorizedCwd(requested)
	if err != nil {
		return "", err
	}
	if base != "" {
		baseRoot, baseErr := evalAbsPath(base)
		if baseErr != nil || !withinAuthorizedRoot(baseRoot, resolved) {
			return "", invalidParams("cwd must stay inside thread workspace")
		}
	}
	return resolved, nil
}

func validateRecipeTarget(cwd, target string) (bool, string, error) {
	if slices.Contains(scripthost.BuiltinRecipes(), target) {
		return true, "", nil
	}
	if !strings.HasSuffix(target, ".star") {
		return false, "", invalidParams("target must be a built-in recipe or workspace .star file")
	}
	rel, _, err := confineWorkspacePath(cwd, target)
	if err != nil {
		return false, "", invalidParams("target " + err.Error())
	}
	return false, rel, nil
}

func (s *server) runRecipeHook(ctx context.Context, p rpc.RecipeRunParams) (jsontext.Value, error) {
	res, err := s.opts.RecipeRunHook(ctx, p)
	if err != nil {
		return nil, internalError(err)
	}
	if p.ThreadID == "" && res.ThreadID != "" {
		if _, ok := s.info(res.ThreadID); ok {
			if th, openErr := s.open(ctx, res.ThreadID); openErr == nil {
				_, _, _ = s.watch(ctx, th, (*tracker).replayLive)
			}
		}
	}
	return rpc.Marshal(res)
}

func (s *server) runRecipeStandalone(ctx context.Context, req recipeStandaloneReq) (jsontext.Value, error) {
	plan, err := compileStandaloneRecipe(req)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	thread, err := s.ensureRecipeThread(ctx, req.thread, req.params.Cwd)
	if err != nil {
		return nil, err
	}
	runID := nextRecipeRunID(thread.ID(), req.params)
	s.emitRecipeTopology(thread.ID(), plan.TopologySnapshot())
	if !s.spawnTask(func() { s.executeStandaloneRecipe(thread, plan, req.params.Args, runID) }) {
		return nil, invalidRequest("server is closing")
	}
	return rpc.Marshal(rpc.RecipeRunResult{
		RunID:    runID,
		ThreadID: thread.ID(),
		Target:   req.params.Target,
		Status:   rpc.RecipeRunStatusStarted,
	})
}

func compileStandaloneRecipe(req recipeStandaloneReq) (scripthost.CompiledPlan, error) {
	input := scripthost.CompileInput{
		Goal:      strings.TrimSpace(req.params.Prompt),
		ExtraArgs: req.extraArgs,
	}
	if req.isBuiltin {
		input.Recipe = req.params.Target
		return scripthost.Compile(input)
	}
	src, name, err := readConfinedStarFile(req.params.Cwd, req.relPath)
	if err != nil {
		return scripthost.CompiledPlan{}, err
	}
	input.Recipe = name
	input.Source = src
	return scripthost.Compile(input)
}

func (s *server) ensureRecipeThread(ctx context.Context, thread *agent.Thread, cwd string) (*agent.Thread, error) {
	if thread != nil {
		return thread, nil
	}
	cfg := s.host.Config()
	started, err := s.host.Start(ctx, agent.ThreadSpec{
		Cwd:      cwd,
		Model:    cfg.Model,
		Approval: cfg.Approval,
		Sandbox:  cfg.Sandbox,
		Effort:   cfg.Reasoning,
	})
	if err != nil {
		return nil, invalidRequest(err.Error())
	}
	if _, _, watchErr := s.watch(ctx, started, (*tracker).replayLive); watchErr != nil {
		return nil, watchErr
	}
	return started, nil
}

func (s *server) executeStandaloneRecipe(thread *agent.Thread, plan scripthost.CompiledPlan, args jsontext.Value, runID string) {
	spec := scripthost.RunSpec{
		RunID: runID,
		Args:  args,
		OnSnapshot: func(snap agent.TopologySnapshot) {
			s.emitRecipeTopology(thread.ID(), snap)
		},
	}
	res, err := scripthost.Run(s.ctx, thread, scripthost.Config{Logger: s.log}, plan, spec)
	if len(res.Snapshot.Nodes) > 0 {
		s.emitRecipeTopology(thread.ID(), res.Snapshot)
	}
	if err != nil {
		s.log.Warn("rpc: recipe run failed", "thread", thread.ID(), "run", runID, "recipe", plan.Recipe, "error", err)
	}
}

func (s *server) spawnTask(fn func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	s.tasks.Go(fn)
	return true
}

func nextRecipeRunID(threadID string, p rpc.RecipeRunParams) string {
	if p.OperationID != "" {
		h := sha256.New()
		_, _ = h.Write([]byte(threadID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(p.Target))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(p.OperationID))
		return "recipe-" + hex.EncodeToString(h.Sum(nil)[:8])
	}
	return "recipe-" + newHandle()
}

func (s *server) checkScriptRunConfinement(params jsontext.Value) error {
	var entry, rawCwd string
	err := decodeParams(params, stringMembers(map[string]*string{
		"entry": &entry,
		"cwd":   &rawCwd,
	}))
	if err != nil {
		return err
	}
	cwd, err := s.resolveAuthorizedCwd(rawCwd)
	if err != nil {
		return err
	}
	switch strings.TrimSpace(entry) {
	case "boost", "teamwork", "swarm":
		return nil
	}
	if _, _, err := confineWorkspacePath(cwd, entry); err != nil {
		return invalidParams("entry " + err.Error())
	}
	return nil
}

func confineWorkspacePath(cwdReal, rawPath string) (string, string, error) {
	trimmed, err := validateWorkspacePathInput(rawPath)
	if err != nil {
		return "", "", err
	}
	candidate, err := workspaceCandidatePath(cwdReal, trimmed)
	if err != nil {
		return "", "", err
	}
	resolved, err := resolveWithExistingAncestors(candidate)
	if err != nil {
		return "", "", err
	}
	return relativeConfinedPath(cwdReal, resolved)
}

func validateWorkspacePathInput(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || trimmed == "." {
		return "", errors.New("path is required")
	}
	if strings.IndexByte(trimmed, 0) >= 0 {
		return "", errors.New("path must not contain NUL")
	}
	if slices.Contains(strings.Split(filepath.ToSlash(trimmed), "/"), "..") {
		return "", errors.New("path must not contain parent traversal")
	}
	return trimmed, nil
}

func relativeConfinedPath(cwdReal, resolved string) (string, string, error) {
	if !withinAuthorizedRoot(cwdReal, resolved) || resolved == cwdReal {
		return "", "", errors.New("path escapes workspace")
	}
	rel, err := filepath.Rel(cwdReal, resolved)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", "", errors.New("path escapes workspace")
	}
	return rel, resolved, nil
}

func workspaceCandidatePath(cwdReal, trimmed string) (string, error) {
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed), nil
	}
	clean, err := fsutil.CleanRelative(trimmed)
	if err != nil {
		return "", err
	}
	if clean == "." {
		return "", errors.New("path is required")
	}
	return filepath.Join(cwdReal, clean), nil
}

func resolveWithExistingAncestors(path string) (string, error) {
	cur := filepath.Clean(path)
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return joinReversed(resolved, missing), nil
		}
		if !errors.Is(err, os.ErrNotExist) || isSymlinkPath(cur) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
}

func isSymlinkPath(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func joinReversed(base string, parts []string) string {
	out := base
	for _, part := range slices.Backward(parts) {
		out = filepath.Join(out, part)
	}
	return out
}

func readConfinedStarFile(cwd, relPath string) ([]byte, string, error) {
	file, err := fsutil.OpenPinned(cwd, relPath)
	if err != nil {
		return nil, "", fmt.Errorf("open recipe %s: %w", relPath, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, "", fmt.Errorf("stat recipe %s: %w", relPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("recipe %s is not a regular file", relPath)
	}
	src, err := io.ReadAll(file)
	if err != nil {
		return nil, "", fmt.Errorf("read recipe %s: %w", relPath, err)
	}
	name := strings.TrimSuffix(filepath.Base(relPath), ".star")
	return src, cmp.Or(name, "recipe"), nil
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
