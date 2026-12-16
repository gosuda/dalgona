package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"html"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
	model "github.com/gosuda/dalgona/llm"
)

func (w *worker) evidenceFor(ctx context.Context, callID string) (snapshot.Evidence, error) {
	v, err := w.t.view(ctx)
	if err != nil {
		return snapshot.Evidence{}, err
	}
	return snapshot.Evidence{Consumer: snapshot.ConsumerModel, Cutoff: cutoffOf(v, callID)}, nil
}

func cutoffOf(v view, callID string) uint64 {
	for _, item := range slices.Backward(v.records) {
		switch value := item.Event.(type) {
		case event.AssistantMessage:
			if slices.ContainsFunc(value.ToolCalls, func(c event.ToolCall) bool { return c.ID == callID }) {
				return value.ContextSeq
			}
		case event.ToolCompleted:
			if value.CallID == callID {
				return v.head()
			}
		case event.TurnStarted:
			return v.head()
		}
	}
	return v.head()
}

func (w *worker) deliver(completed event.ToolCompleted, seq uint64) {
	for _, ref := range deliveredRefs(completed.Output) {
		if _, restored := w.t.restoredRefs[ref]; !restored {
			w.t.snapshots.Bind(ref, snapshot.ConsumerModel, seq)
		}
	}
}

func (w *worker) deliverAll(results []event.ToolCompleted, head uint64) {
	first := head - uint64(len(results)) + 1
	for i, completed := range results {
		w.deliver(completed, first+uint64(i))
	}
}

func deliveredRefs(output string) []string {
	var refs []string
	for line := range strings.Lines(output) {
		if ref, ok := headerRef(strings.TrimRight(line, "\r\n")); ok {
			refs = append(refs, ref)
		}
	}
	return refs
}

func headerRef(line string) (string, bool) {
	body, ok := strings.CutPrefix(line, "[")
	if !ok {
		return "", false
	}
	body, ok = strings.CutSuffix(body, "]")
	if !ok {
		return "", false
	}
	_, ref, found := strings.CutLast(body, "@")
	return ref, found && snapshot.ValidRef(ref)
}

func (w *worker) completion(ctx context.Context, p *prepared, result tool.Result, runErr error) (event.ToolCompleted, error) {
	ok := result.OK && runErr == nil
	text, spill, err := w.completionOutput(ctx, p, result, runErr)
	if err != nil {
		return event.ToolCompleted{}, err
	}
	if err = w.storeSnapshots(result.Meta); err != nil {
		return event.ToolCompleted{}, err
	}
	meta, err := w.maskToolMeta(result.Meta)
	if err != nil {
		return event.ToolCompleted{}, err
	}
	if p.execOutput != nil && result.Path != "" && spill == nil {
		p.execOutput.deliverMaskedCompletion(text)
	}
	return event.ToolCompleted{
		CallID: p.call.ID, OK: ok, Output: text, Spill: spill, ExitCode: result.ExitCode, Recovered: "none", Meta: meta,
		Failure: string(result.Failure),
	}, nil
}

func (w *worker) completionOutput(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	if p.class == tool.ClassExec {
		return w.completeExecOutput(ctx, p, result, runErr)
	}
	return w.projectResult(ctx, p, result, runErr)
}

func (w *worker) completeExecOutput(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	if result.Path == "" {
		return w.completeUnstoredExecOutput(ctx, p, result, runErr)
	}
	run := runOutput{id: p.processID(), path: result.Path, observed: result.ObservedOutputBytes}
	source, err := w.execOutputPages(ctx, run)
	if err != nil {
		return "", nil, err
	}
	return w.completeStoredExecOutput(ctx, p, result, source, runErr)
}

func (w *worker) completeUnstoredExecOutput(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	if result.OutputTruncated || result.ObservedOutputBytes > event.MaxInlineBytes {
		return "", nil, fmt.Errorf("agent: incomplete exec output: observed %d bytes: %w", result.ObservedOutputBytes, io.ErrUnexpectedEOF)
	}
	return w.projectResult(ctx, p, result, runErr)
}

func (w *worker) completeStoredExecOutput(ctx context.Context, p *prepared, result tool.Result, source spillPages, runErr error) (string, *event.Spill, error) {
	hint := sandboxDenialHint(result.Meta)
	if source.size > event.MaxInlineBytes {
		return w.publishRunSpill(ctx, source, result.Path, runErr, hint)
	}
	if !result.OutputTruncated && source.size == result.ObservedOutputBytes && int64(len(result.Output)) == result.ObservedOutputBytes {
		return w.projectResult(ctx, p, result, runErr)
	}
	inline, err := source.inline(ctx, result.Path)
	if err != nil {
		return "", nil, err
	}
	result.Output = appendDenialHint(inline, hint)
	return w.projectResult(ctx, p, result, runErr)
}

func (w *worker) projectResult(ctx context.Context, p *prepared, result tool.Result, runErr error) (string, *event.Spill, error) {
	output := string(result.Output)
	if result.OK && runErr == nil && p.call.Name == "read" {
		output += w.nestedInstructions(ctx, p.args)
	}
	if runErr != nil {
		output = joinError(output, runErr.Error())
	}
	masked, err := w.t.host.mask(output)
	if err != nil {
		return "", nil, err
	}
	if p.call.Name == "ask" {
		if len(masked) > event.MaxInlineBytes {
			return "The private answer exceeded 64 KiB. Ask for a shorter answer.", nil, nil
		}
		return masked, nil, nil
	}
	return w.project(p.tool.Spec().Keep, masked)
}

func joinError(output, message string) string {
	if output == "" {
		return message
	}
	return output + "\n" + message
}

func (w *worker) project(keep tool.Keep, masked string) (string, *event.Spill, error) {
	if len(masked) <= event.MaxInlineBytes {
		return masked, nil, nil
	}
	spill, err := w.spillBlob(masked)
	if err != nil {
		return "", nil, err
	}
	text, _ := tool.Project([]byte(masked), keep, spill.Path)
	return fitTail(text, event.MaxProjectionBytes), spill, nil
}

func (w *worker) spillBlob(masked string) (*event.Spill, error) {
	sha, err := w.t.host.journal.PutBlob([]byte(masked))
	if err != nil {
		return nil, fmt.Errorf("agent: spill tool output: %w", err)
	}
	return &event.Spill{Path: "blobs/" + sha, Bytes: int64(len(masked)), SHA256: sha}, nil
}

func fitTail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	tail := text[len(text)-limit:]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return tail
}

func (w *worker) storeSnapshots(meta jsontext.Value) error {
	refs, err := metaRefs(meta)
	if err != nil {
		return fmt.Errorf("agent: tool metadata: %w", err)
	}
	mapping := make(map[string]string)
	for _, ref := range refs {
		entry, err := w.t.snapshots.Get(ref)
		if err != nil {
			w.t.host.log.Warn("agent: tool metadata names an unknown snapshot", "thread", w.t.id, "ref", ref, "error", err)
			continue
		}
		masked := entry.Data
		if w.t.host.cfg.Auth != nil {
			text, maskErr := w.t.host.cfg.Auth.MaskWithError(string(entry.Data))
			if maskErr != nil {
				return fmt.Errorf("agent: secret masking failed: %w", maskErr)
			}
			masked = []byte(text)
		}
		sha, err := w.t.host.journal.PutBlob(masked)
		if err != nil {
			return fmt.Errorf("agent: store read snapshot %s: %w", ref, err)
		}
		if sha != entry.Blob {
			mapping[entry.Blob] = sha
		}
	}
	if len(mapping) == 0 {
		return nil
	}
	rewritten := rewriteSnapshotBlobs(meta, mapping)
	copy(meta, rewritten)
	return nil
}

func rewriteSnapshotBlobs(meta jsontext.Value, mapping map[string]string) jsontext.Value {
	out := []byte(meta)
	for old, updated := range mapping {
		oldNeedle := []byte(`"blob":"` + old + `"`)
		newRepl := []byte(`"blob":"` + updated + `"`)
		out = bytes.ReplaceAll(out, oldNeedle, newRepl)
	}
	return jsontext.Value(out)
}

func metaRefs(meta jsontext.Value) ([]string, error) {
	trimmed := bytes.TrimSpace(meta)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, nil
	}
	var refs []string
	decoder := jsontext.NewDecoder(bytes.NewReader(trimmed))
	err := model.ReadObjectFields(decoder, func(name string) error {
		switch name {
		case "ref":
			ref, err := model.ReadString(decoder)
			refs = append(refs, ref)
			return err
		case "captures":
			return model.ReadArrayItems(decoder, func(int) error {
				return readCaptureRef(decoder, &refs)
			})
		default:
			return decoder.SkipValue()
		}
	})
	return refs, err
}

func readCaptureRef(decoder *jsontext.Decoder, refs *[]string) error {
	return model.ReadObjectFields(decoder, func(name string) error {
		if name != "ref" {
			return decoder.SkipValue()
		}
		ref, err := model.ReadString(decoder)
		*refs = append(*refs, ref)
		return err
	})
}

func (w *worker) nestedInstructions(ctx context.Context, args jsontext.Value) string {
	if w.t.created.UntrustedWorkspace {
		return ""
	}
	fields, err := readArgFields(args)
	if err != nil || fields.path == "" {
		return ""
	}
	seen, err := w.seenInstructions(ctx)
	if err != nil {
		w.t.host.log.Warn("agent: nested instructions", "thread", w.t.id, "error", err)
		return ""
	}
	text, _ := prompt.Nested(w.t.created.Cwd, fields.path, seen)
	if text == "" {
		return ""
	}
	return "\n\n" + text
}

func (w *worker) seenInstructions(ctx context.Context) (map[string]bool, error) {
	v, err := w.t.view(ctx)
	if err != nil {
		return nil, err
	}
	kept, _ := afterCompaction(v.contextPath())
	seen := make(map[string]bool)
	for _, item := range kept {
		completed, ok := item.Event.(event.ToolCompleted)
		if !ok {
			continue
		}
		for _, match := range instructionsPath.FindAllStringSubmatch(completed.Output, -1) {
			seen[html.UnescapeString(match[1])] = true
		}
	}
	return seen, nil
}
