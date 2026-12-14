package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	model "github.com/gosuda/dalgona/llm"
)

const (
	compactAuto            = "auto"
	compactManual          = "manual"
	compactOverflow        = "overflow"
	defaultThreshold       = 0.8
	defaultKeepTokens      = 20000
	pruneProtectTokens     = 40000
	pruneMinBytes          = 2000
	pruneMaxCount          = 20
	pruneTargetTokens      = 20000
	renderedOutputLimit    = 2000
	nothingToSummarizeText = "compaction: nothing to summarize"
)

var ErrNothingToSummarize = errors.New(nothingToSummarizeText)

const notSmallerText = "compaction: the summary is not smaller than the context it replaces"

var ErrCompactionNotSmaller = errors.New(notSmallerText)

var ErrCompactionSummaryTooLarge = errors.New("compaction: the summary exceeds 64 KiB")

type compactionView struct {
	path       []event.Seqd
	entries    []compactEntry
	events     []event.Event
	prevIdx    int
	summary    string
	lastMarker uint64
}

func (t *Thread) compactionView(v view) compactionView {
	path := v.contextPath()
	out := compactionView{path: path, lastMarker: v.state.ClearedAt}
	var firstKept uint64
	for _, item := range path {
		if value, ok := item.Event.(event.Compaction); ok {
			firstKept, out.summary, out.lastMarker = value.FirstKeptSeq, value.Summary, item.Seq
		}
	}
	pruned := prunedCalls(path)
	for _, item := range path {
		if _, ok := item.Event.(event.Compaction); ok {
			continue
		}
		summarized := firstKept != 0 && item.Seq < firstKept
		if summarized {
			out.prevIdx = len(out.entries) + 1
		}
		entry := entryFor(item, v.sizes[item.Seq-1])
		if summarized || pruned[entry.CallID] {
			entry.OutputBytes = 0
		}
		out.entries = append(out.entries, entry)
		out.events = append(out.events, item.Event)
	}
	return out
}

func entryFor(item event.Seqd, size int) compactEntry {
	entry := compactEntry{Seq: item.Seq, Kind: compactOther, Bytes: size}
	switch value := item.Event.(type) {
	case event.UserMessage:
		entry.Kind = compactUserMessage
	case event.AssistantMessage:
		entry.Kind = compactAssistantMessage
		for _, call := range value.ToolCalls {
			entry.CallIDs = append(entry.CallIDs, call.ID)
		}
	case event.ToolStarted:
		entry.Kind, entry.CallID = compactToolStarted, value.CallID
	case event.ToolCompleted:
		entry.Kind, entry.CallID, entry.OutputBytes = compactToolCompleted, value.CallID, len(value.Output)
	default:
		entry.CallID, entry.RunID = scopeIDs(item.Event)
	}
	return entry
}

func scopeIDs(item event.Event) (string, string) {
	switch value := item.(type) {
	case event.ScriptStarted:
		return "", value.RunID
	case event.ScriptEffect:
		return "", value.RunID
	case event.ScriptCompleted:
		return "", value.RunID
	case event.ChildSpawned:
		return value.CallID, ""
	}
	return "", ""
}

func usedTokens(cv compactionView) int {
	tail := 0
	for i := len(cv.entries) - 1; i >= cv.prevIdx; i-- {
		message, ok := cv.events[i].(event.AssistantMessage)
		prompt := message.Usage.Input + message.Usage.CacheRead + message.Usage.CacheWrite
		if ok && cv.entries[i].Seq > cv.lastMarker && prompt > 0 {
			return prompt + tail/4
		}
		tail += cv.entries[i].Bytes
	}
	return (len(cv.summary) + tail) / 4
}

type skippedCompaction struct {
	marker uint64
}

func (s *skippedCompaction) matches(cv compactionView) bool {
	return s != nil && s.marker == cv.lastMarker
}

func (w *worker) autoCompact(ctx context.Context, v view) (bool, error) {
	caps := w.t.host.capabilities(ctx, w.registry, w.settings.Model)
	cv := w.t.compactionView(v)
	threshold := cmp.Or(w.t.host.Config().CompactionThreshold, defaultThreshold)
	if !shouldCompact(caps.Context, usedTokens(cv), threshold) || w.t.skipped.matches(cv) {
		return false, nil
	}
	err := w.compact(ctx, compactAuto)
	switch {
	case errors.Is(err, ErrCompactionNotSmaller):
		w.t.skipped = &skippedCompaction{marker: cv.lastMarker}
		return false, nil
	case errors.Is(err, ErrNothingToSummarize):
		return false, nil
	}
	return err == nil, err
}

func (w *worker) recoverOverflow(ctx context.Context) error {
	v, err := w.t.view(ctx)
	if err != nil {
		return err
	}
	cv := w.t.compactionView(v)
	ids := pruneSelect(cv.entries, pruneProtectTokens, pruneMinBytes, pruneMaxCount, pruneTargetTokens)
	if len(ids) > 0 {
		if err = w.persistPrunedOutputs(cv, ids); err != nil {
			return err
		}
		if _, err = w.t.appendEvents(ctx, event.ContextPruned{TurnID: w.turnID, CallIDs: ids}); err != nil {
			return err
		}
	}
	err = w.compact(ctx, compactOverflow)
	if errors.Is(err, ErrNothingToSummarize) {
		return nil
	}
	return err
}

func (w *worker) persistPrunedOutputs(cv compactionView, ids []string) error {
	selected := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		selected[id] = struct{}{}
	}
	for _, item := range cv.events {
		completed, ok := item.(event.ToolCompleted)
		if !ok || completed.Output == "" || completed.Spill != nil {
			continue
		}
		if _, wanted := selected[completed.CallID]; !wanted {
			continue
		}
		if _, err := w.t.host.journal.PutBlob([]byte(completed.Output)); err != nil {
			return fmt.Errorf("compaction: store pruned output %s: %w", completed.CallID, err)
		}
	}
	return nil
}

func (w *worker) compact(ctx context.Context, method string) error {
	v, err := w.t.view(ctx)
	if err != nil {
		return err
	}
	if err = w.use(ctx, v); err != nil {
		return err
	}
	cv := w.t.compactionView(v)
	keep := cmp.Or(w.t.host.Config().CompactionKeepTokens, defaultKeepTokens)
	cut, ok := compactCut(cv.entries, keep, cv.prevIdx)
	if !ok {
		w.t.host.logOnce(fmt.Sprintf("%s\x00%s\x00%d", nothingToSummarizeText, w.t.id, cv.lastMarker), nothingToSummarizeText, "thread", w.t.id)
		return ErrNothingToSummarize
	}
	before := usedTokens(cv)
	summary, err := w.summarize(ctx, cv, cut, v.state)
	if err != nil {
		return fmt.Errorf("compaction failed: %w", err)
	}
	summaryBytes := len(summary) + pointerReserve
	if summaryBytes > event.MaxInlineBytes {
		return fmt.Errorf("%w (%d bytes)", ErrCompactionSummaryTooLarge, len(summary))
	}
	after := summaryBytes / 4
	for _, entry := range cv.entries[cut:] {
		after += entry.Bytes / 4
	}
	if after >= before {
		w.t.host.logOnce(fmt.Sprintf("%s\x00%s\x00%d", notSmallerText, w.t.id, cv.lastMarker), notSmallerText, "thread", w.t.id, "tokens_before", before, "tokens_after", after)
		return fmt.Errorf("%w (%d tokens before, %d after)", ErrCompactionNotSmaller, before, after)
	}
	marker := event.Compaction{FirstKeptSeq: cv.entries[cut].Seq, Summary: summary, Method: method, TokensBefore: before, TokensAfter: after, Operation: operationOf(ctx)}
	_, err = w.t.appendEvents(ctx, marker)
	return err
}

func (w *worker) summarize(ctx context.Context, cv compactionView, cut int, state event.State) (string, error) {
	resolved, err := w.t.host.ResolveRoleSpecForThread(ctx, w.t.id, "smol", w.settings.Model)
	if err != nil {
		return "", err
	}
	provider, modelID, err := model.ParseModelID(resolved.Model)
	if err != nil {
		return "", err
	}
	input := w.renderSpan(cv, cut)
	caps := w.t.host.capabilities(ctx, w.registry, resolved.Model)
	reasoning := model.ClampEffort(resolved.Effort, caps.Efforts)
	req := model.Request{Model: modelID, System: prompt.Compaction, Messages: []model.Message{{Role: "user", Text: input}}, Reasoning: reasoning}
	sumCtx := WithFallbackContext(ctx, FallbackContext{
		SessionID: w.conversationID,
		Role:      "smol",
		Preset:    w.t.effectivePreset(ctx),
		OnNotice: func(msg string) {
			w.t.emitFallbackNotice("smol", msg)
		},
	})
	stream, err := w.registry.Stream(sumCtx, provider, req)
	if err != nil {
		return "", err
	}
	text, err := collectText(ctx, stream)
	if closeErr := stream.Close(); closeErr != nil {
		w.t.host.log.Debug("agent: close summarizer stream", "thread", w.t.id, "error", closeErr)
	}
	if err != nil {
		return "", err
	}
	prose := strings.TrimSpace(text)
	if prose == "" {
		return "", errEmptyResponse
	}
	ledger := BuildBlockLedger(eventsBeforeSeq(cv.path, cv.entries[cut].Seq), state.Todos).Render()
	if ledger == "" {
		return prose, nil
	}
	return prose + "\n\n" + ledger, nil
}

func collectText(ctx context.Context, stream model.Stream) (string, error) {
	var text strings.Builder
	for {
		next, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			return text.String(), nil
		}
		if err != nil {
			return "", err
		}
		switch value := next.(type) {
		case model.TextDelta:
			text.WriteString(value.Text)
		case model.Error:
			return "", modelFailure{failure: value}
		}
	}
}

func stripSummaryLedger(summary string) string {
	trimmed := strings.TrimSpace(summary)
	start := strings.LastIndex(trimmed, "<ledger>\n")
	if start < 0 {
		return trimmed
	}
	end := strings.Index(trimmed[start:], "</ledger>")
	if end < 0 {
		return trimmed
	}
	tail := strings.TrimSpace(trimmed[start+end+len("</ledger>"):])
	if tail != "" && tail != "</handoff>" {
		return trimmed
	}
	before := strings.TrimRight(trimmed[:start], "\r\n")
	if before == "" {
		return tail
	}
	if tail == "" {
		return before
	}
	return before + "\n" + tail
}

func (w *worker) renderSpan(cv compactionView, cut int) string {
	var out strings.Builder
	if prior := stripSummaryLedger(cv.summary); prior != "" {
		out.WriteString("<prior-summary>\n")
		out.WriteString(prior)
		out.WriteString("\n</prior-summary>\n")
	}
	out.WriteString("<conversation>\n")
	span := make([]event.Seqd, 0, cut-cv.prevIdx)
	for i := cv.prevIdx; i < cut; i++ {
		w.logLoad(renderEvent(&out, cv.events[i], w.t.host.loadText))
		span = append(span, event.Seqd{Seq: cv.entries[i].Seq, Event: cv.events[i]})
	}
	out.WriteString("</conversation>\n")
	ledger := BuildBlockLedger(span, nil)
	writeLedgerTagList(&out, "read-files", ledger.ReadFiles)
	writeLedgerTagList(&out, "modified-files", ledger.ModifiedFiles)
	return out.String()
}

func renderEvent(out *strings.Builder, item event.Event, load func(string, *event.BlobRef) (string, error)) error {
	var err error
	switch value := item.(type) {
	case event.UserMessage:
		var text string
		text, err = load(value.Text, value.TextBlob)
		out.WriteString("[user] " + text + "\n")
	case event.AssistantMessage:
		var text string
		text, err = load(value.Text, value.TextBlob)
		out.WriteString("[assistant] " + text + "\n")
		for _, call := range value.ToolCalls {
			out.WriteString("[tool call " + call.Name + "] " + truncate(string(call.Args), renderedOutputLimit) + "\n")
		}
	case event.ToolCompleted:
		out.WriteString("[tool result] " + truncate(value.Output, renderedOutputLimit) + "\n")
	case event.AdvisorNote:
		out.WriteString("[advisor " + value.Severity + "] " + value.Note + "\n")
	}
	return err
}

func (w *worker) logLoad(err error) {
	if err != nil {
		w.t.host.log.Warn("agent: load text for compaction", "thread", w.t.id, "error", err)
	}
}
