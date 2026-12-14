package agent

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

const (
	recallBlockToolName  = "recall_block"
	recallDefaultLimit   = 32768
	recallMaxLimit       = 65536
	stubFirstLineLimit   = 120
	errorSignatureLimit  = 160
	recallBlockToolDesc  = "Retrieve exact lossless bytes for a pruned or spilled tool output by its 64-hex SHA-256 hash."
	recallBlockToolInput = `{"type":"object","properties":{"sha256":{"type":"string"},"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":65536}},"required":["sha256"],"additionalProperties":false}`
)

type CommandOutcome struct {
	CallID         string
	Tool           string
	Command        string
	ExitCode       int
	OK             bool
	ErrorSignature string
}

type LedgerBlobRef struct {
	CallID    string
	Tool      string
	SHA256    string
	Bytes     int64
	Lines     int
	FirstLine string
}

type BlockLedger struct {
	ReadFiles       []string
	ModifiedFiles   []string
	Commands        []CommandOutcome
	ErrorSignatures []string
	Todos           []event.TodoItem
	BlobRefs        []LedgerBlobRef
}

type ledgerBuilder struct {
	readSet  map[string]struct{}
	modSet   map[string]struct{}
	errSet   map[string]struct{}
	blobSet  map[string]struct{}
	started  map[string]event.ToolStarted
	pruned   map[string]bool
	commands []CommandOutcome
	blobs    []LedgerBlobRef
}

func BuildBlockLedger(path []event.Seqd, todos []event.TodoItem) BlockLedger {
	b := &ledgerBuilder{
		readSet: make(map[string]struct{}),
		modSet:  make(map[string]struct{}),
		errSet:  make(map[string]struct{}),
		blobSet: make(map[string]struct{}),
		started: make(map[string]event.ToolStarted),
		pruned:  prunedCalls(path),
	}
	for _, item := range path {
		b.observe(item.Event)
	}
	return BlockLedger{
		ReadFiles:       slices.Sorted(maps.Keys(b.readSet)),
		ModifiedFiles:   slices.Sorted(maps.Keys(b.modSet)),
		Commands:        b.commands,
		ErrorSignatures: slices.Sorted(maps.Keys(b.errSet)),
		Todos:           slices.Clone(todos),
		BlobRefs:        b.blobs,
	}
}

func (b *ledgerBuilder) observe(item event.Event) {
	switch value := item.(type) {
	case event.ToolStarted:
		b.observeStarted(value)
	case event.ToolCompleted:
		b.observeCompleted(value)
	}
}

func (b *ledgerBuilder) observeStarted(started event.ToolStarted) {
	b.started[started.CallID] = started
	for _, file := range started.Files {
		if file.Path != "" {
			b.modSet[file.Path] = struct{}{}
		}
	}
	if started.Class == "read" {
		if fields, err := readArgFields(started.Args); err == nil && fields.path != "" {
			b.readSet[fields.path] = struct{}{}
		}
	}
}

func (b *ledgerBuilder) observeCompleted(completed event.ToolCompleted) {
	started := b.started[completed.CallID]
	sig := ""
	if !completed.OK {
		sig = normalizeErrorSignature(completed.Output)
		if sig != "" {
			b.errSet[sig] = struct{}{}
		}
	}
	if started.Class == "exec" {
		b.commands = append(b.commands, CommandOutcome{
			CallID:         completed.CallID,
			Tool:           cmp.Or(started.Tool, "exec"),
			Command:        started.Command,
			ExitCode:       exitCodeValue(completed.ExitCode, completed.OK),
			OK:             completed.OK,
			ErrorSignature: sig,
		})
	}
	b.observeBlobRef(started, completed)
}

func exitCodeValue(code *int, ok bool) int {
	if code != nil {
		return *code
	}
	if ok {
		return 0
	}
	return 1
}

func (b *ledgerBuilder) observeBlobRef(started event.ToolStarted, completed event.ToolCompleted) {
	var sha string
	var byteCount int64
	switch {
	case completed.Spill != nil && completed.Spill.SHA256 != "":
		sha = completed.Spill.SHA256
		byteCount = completed.Spill.Bytes
	case b.pruned[completed.CallID] && completed.Output != "":
		sha = snapshot.Digest([]byte(completed.Output))
		byteCount = int64(len(completed.Output))
	default:
		return
	}
	if _, seen := b.blobSet[sha]; seen {
		return
	}
	b.blobSet[sha] = struct{}{}
	b.blobs = append(b.blobs, LedgerBlobRef{
		CallID:    completed.CallID,
		Tool:      cmp.Or(started.Tool, "tool"),
		SHA256:    sha,
		Bytes:     byteCount,
		Lines:     countOutputLines(completed.Output),
		FirstLine: firstOutputLine(completed.Output),
	})
}

func MergeBlockLedgers(left, right BlockLedger) BlockLedger {
	todos := slices.Clone(left.Todos)
	if len(right.Todos) > 0 {
		todos = slices.Clone(right.Todos)
	}
	return BlockLedger{
		ReadFiles:       mergeSortedUnique(left.ReadFiles, right.ReadFiles),
		ModifiedFiles:   mergeSortedUnique(left.ModifiedFiles, right.ModifiedFiles),
		Commands:        mergeCommandOutcomes(left.Commands, right.Commands),
		ErrorSignatures: mergeSortedUnique(left.ErrorSignatures, right.ErrorSignatures),
		Todos:           todos,
		BlobRefs:        mergeLedgerBlobs(left.BlobRefs, right.BlobRefs),
	}
}

func (l BlockLedger) Empty() bool {
	return len(l.ReadFiles) == 0 &&
		len(l.ModifiedFiles) == 0 &&
		len(l.Commands) == 0 &&
		len(l.ErrorSignatures) == 0 &&
		len(l.Todos) == 0 &&
		len(l.BlobRefs) == 0
}

func (l BlockLedger) Render() string {
	if l.Empty() {
		return ""
	}
	var out strings.Builder
	out.WriteString("<ledger>\n")
	writeLedgerTagList(&out, "read-files", l.ReadFiles)
	writeLedgerTagList(&out, "modified-files", l.ModifiedFiles)
	writeLedgerCommands(&out, l.Commands)
	writeLedgerTagList(&out, "error-signatures", l.ErrorSignatures)
	writeLedgerBlobs(&out, l.BlobRefs)
	writeLedgerTodos(&out, l.Todos)
	out.WriteString("</ledger>")
	return out.String()
}

func (t *Thread) Ledger(ctx context.Context) (BlockLedger, error) {
	v, err := t.view(ctx)
	if err != nil {
		return BlockLedger{}, err
	}
	return BuildBlockLedger(v.contextPath(), v.state.Todos), nil
}

func writeLedgerTagList(out *strings.Builder, tag string, items []string) {
	if len(items) == 0 {
		return
	}
	out.WriteString("<" + tag + ">\n" + strings.Join(items, "\n") + "\n</" + tag + ">\n")
}

func writeLedgerCommands(out *strings.Builder, commands []CommandOutcome) {
	if len(commands) == 0 {
		return
	}
	out.WriteString("<commands>\n")
	for _, cmd := range commands {
		status := "fail"
		if cmd.OK {
			status = "ok"
		}
		fmt.Fprintf(out, "- exit=%d %s %s\n", cmd.ExitCode, status, singleLinePreview(cmd.Command, stubFirstLineLimit))
	}
	out.WriteString("</commands>\n")
}

func writeLedgerBlobs(out *strings.Builder, blobs []LedgerBlobRef) {
	if len(blobs) == 0 {
		return
	}
	out.WriteString("<blob-refs>\n")
	for _, ref := range blobs {
		fmt.Fprintf(out, "- sha256=%s bytes=%d lines=%d tool=%s\n", ref.SHA256, ref.Bytes, ref.Lines, ref.Tool)
	}
	out.WriteString("</blob-refs>\n")
}

func writeLedgerTodos(out *strings.Builder, todos []event.TodoItem) {
	if len(todos) == 0 {
		return
	}
	out.WriteString("<todo>\n")
	for _, item := range todos {
		out.WriteString("- [" + item.Status + "] " + item.Text + "\n")
	}
	out.WriteString("</todo>\n")
}

func mergeSortedUnique(left, right []string) []string {
	set := make(map[string]struct{}, len(left)+len(right))
	for _, item := range left {
		set[item] = struct{}{}
	}
	for _, item := range right {
		set[item] = struct{}{}
	}
	return slices.Sorted(maps.Keys(set))
}

func mergeCommandOutcomes(left, right []CommandOutcome) []CommandOutcome {
	if len(left) == 0 && len(right) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(left)+len(right))
	out := make([]CommandOutcome, 0, len(left)+len(right))
	for _, list := range [][]CommandOutcome{left, right} {
		for _, item := range list {
			key := item.CallID
			if key != "" {
				if _, ok := seen[key]; ok {
					continue
				}
				seen[key] = struct{}{}
			}
			out = append(out, item)
		}
	}
	return out
}

func mergeLedgerBlobs(left, right []LedgerBlobRef) []LedgerBlobRef {
	if len(left) == 0 && len(right) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(left)+len(right))
	out := make([]LedgerBlobRef, 0, len(left)+len(right))
	for _, list := range [][]LedgerBlobRef{left, right} {
		for _, item := range list {
			if _, ok := seen[item.SHA256]; ok {
				continue
			}
			seen[item.SHA256] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}

func normalizeErrorSignature(output string) string {
	for line := range strings.Lines(output) {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			return truncate(trimmed, errorSignatureLimit)
		}
	}
	return ""
}

func countOutputLines(text string) int {
	if text == "" {
		return 0
	}
	count := strings.Count(text, "\n")
	if text[len(text)-1] != '\n' {
		count++
	}
	return count
}

func firstOutputLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return singleLinePreview(line, stubFirstLineLimit)
}

func singleLinePreview(text string, limit int) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(strings.TrimRight(text, "\r")), "\n", " ")
	if cleaned == "" {
		return "(empty)"
	}
	return truncate(cleaned, limit)
}

func formatPrunedStub(toolName, sha string, byteCount int64, lineCount int, firstLine string) string {
	name := cmp.Or(toolName, "tool")
	preview := singleLinePreview(firstLine, stubFirstLineLimit)
	return fmt.Sprintf(
		"[pruned tool output: %s sha256=%s]\nbytes=%d lines=%d recall=%s\nfirst_line: %s",
		name, sha, byteCount, lineCount, recallBlockToolName, preview,
	)
}

func eventsBeforeSeq(path []event.Seqd, cutoff uint64) []event.Seqd {
	out := make([]event.Seqd, 0, len(path))
	for _, item := range path {
		if item.Seq < cutoff {
			out = append(out, item)
		}
	}
	return out
}

type recallBlockTool struct {
	thread *Thread
}

type recallBlockArgs struct {
	SHA256 string `json:"sha256"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (recallBlockTool) Spec() tool.Spec {
	return tool.Spec{
		Name:        recallBlockToolName,
		Description: recallBlockToolDesc,
		Schema:      jsontext.Value(recallBlockToolInput),
		Keep:        tool.KeepHead,
	}
}

func (recallBlockTool) Class() tool.Class { return tool.ClassRead }

func (r recallBlockTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	var args recallBlockArgs
	if err := json.Unmarshal(call.Args, &args, json.RejectUnknownMembers(true)); err != nil {
		return tool.Result{}, fmt.Errorf("recall_block: invalid arguments: %w", err)
	}
	sha, err := validateRecallSHA(args.SHA256)
	if err != nil {
		return tool.Result{}, err
	}
	data, err := r.loadVerifiedBlob(ctx, sha)
	if err != nil {
		return tool.Result{}, err
	}
	return sliceRecallResult(data, args.Offset, args.Limit)
}

func validateRecallSHA(raw string) (string, error) {
	sha := strings.ToLower(strings.TrimSpace(raw))
	if len(sha) != 64 {
		return "", errors.New("recall_block: sha256 must be 64 lowercase hex characters")
	}
	if _, err := hex.DecodeString(sha); err != nil {
		return "", errors.New("recall_block: sha256 must be valid hex")
	}
	return sha, nil
}

func (r recallBlockTool) loadVerifiedBlob(ctx context.Context, sha string) ([]byte, error) {
	child := r.thread.created.Parent != ""
	if child {
		output, err := r.thread.readableOutput(ctx, sha)
		if err != nil {
			return nil, err
		}
		if output.Spill == nil {
			return []byte(output.Output), nil
		}
	}
	data, err := r.thread.host.journal.Blob(sha)
	if err != nil && !child {
		if fallback, ok := r.thread.findInlineOutputBySHA(ctx, sha); ok {
			return fallback, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("recall_block: blob %s not found: %w", sha, err)
	}
	if got := snapshot.Digest(data); got != sha {
		return nil, fmt.Errorf("recall_block: blob digest mismatch for %s", sha)
	}
	return data, nil
}

func (t *Thread) readableOutput(ctx context.Context, sha string) (event.ToolCompleted, error) {
	v, err := t.view(ctx)
	if err != nil {
		return event.ToolCompleted{}, err
	}
	path := v.contextPath()
	if output, ok := matchingOutput(path, sha); ok {
		return output, nil
	}
	seen := map[string]bool{t.id: true}
	pending := spawnedChildIDs(path)
	for len(pending) > 0 {
		if err := ctx.Err(); err != nil {
			return event.ToolCompleted{}, err
		}
		id := pending[0]
		pending = pending[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		path, err := t.readablePath(id)
		if err != nil {
			continue
		}
		if output, ok := matchingOutput(path, sha); ok {
			return output, nil
		}
		pending = append(pending, spawnedChildIDs(path)...)
	}
	return event.ToolCompleted{}, errors.New("recall_block: no matching tool output in this thread or its subagents")
}

func matchingOutput(path []event.Seqd, sha string) (event.ToolCompleted, bool) {
	for _, item := range slices.Backward(path) {
		if output, ok := item.Event.(event.ToolCompleted); ok && toolOutputDigest(output) == sha {
			return output, true
		}
	}
	return event.ToolCompleted{}, false
}

func (t *Thread) findInlineOutputBySHA(ctx context.Context, sha string) ([]byte, bool) {
	v, err := t.view(ctx)
	if err != nil {
		return nil, false
	}
	for _, item := range slices.Backward(event.ActivePath(v.records)) {
		completed, ok := item.Event.(event.ToolCompleted)
		if !ok || completed.Output == "" {
			continue
		}
		raw := []byte(completed.Output)
		if snapshot.Digest(raw) == sha {
			return raw, true
		}
	}
	return nil, false
}

func sliceRecallResult(data []byte, offset, limit int) (tool.Result, error) {
	if offset < 0 {
		return tool.Result{}, errors.New("recall_block: offset must be non-negative")
	}
	if limit <= 0 {
		limit = recallDefaultLimit
	}
	if limit > recallMaxLimit {
		limit = recallMaxLimit
	}
	if offset > len(data) {
		return tool.Result{}, errors.New("recall_block: offset " + strconv.Itoa(offset) + " exceeds blob size " + strconv.Itoa(len(data)))
	}
	end := min(offset+limit, len(data))
	return tool.Result{Output: slices.Clone(data[offset:end]), OK: true}, nil
}
