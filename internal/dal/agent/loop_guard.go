package agent

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const (
	loopRingCap        = 64
	loopGuardWarnLimit = 3
	loopDiceThreshold  = 85
	loopDiceMinValLen  = 8
	loopFinalMessage   = "loop guard wrap-up: repeated tool loops detected; tools disabled for final summary"
	loopFinalNotice    = "loop guard: repeated calls detected; disabling tools for wrap-up"
	loopFinalDirective = "Loop guard disabled tools for this response. Summarize your progress, explain what blocked you, and stop without calling tools."
)

var errLoopWrapupExhausted = errors.New("agent: loop guard wrap-up turn already completed")

type loopStage uint8

const (
	loopStageNone loopStage = iota
	loopStageWarn
	loopStageBlock
	loopStageWrapup
)

type loopVerdict struct {
	stage  loopStage
	rule   string
	reason string
}

type loopRingEntry struct {
	key        string
	tool       string
	valText    string
	class      string
	ok         bool
	bigrams    []uint16
	readPath   string
	readOffset int
	hasOffset  bool
}

type loopHistory struct {
	ring   []loopRingEntry
	blocks int
	wrapup bool
}

type rawLoader func(jsontext.Value, *event.BlobRef) (jsontext.Value, error)

func (w *worker) applyLoopGuard(ctx context.Context, name string, args jsontext.Value) (loopVerdict, error) {
	guard, err := w.checkLoopGuard(ctx, name, args)
	if err != nil {
		return loopVerdict{}, err
	}
	if guard.stage == loopStageWrapup {
		if err := w.recordLoopWrapup(ctx, guard); err != nil {
			return loopVerdict{}, err
		}
	}
	if guard.stage == loopStageWarn {
		w.warnLoopGuard(guard.reason)
	}
	return guard, nil
}

func (w *worker) checkLoopGuard(ctx context.Context, name string, args jsontext.Value) (loopVerdict, error) {
	v, err := w.t.view(ctx)
	if err != nil {
		return loopVerdict{}, err
	}
	path := event.ActivePath(v.records)
	history, err := rehydrateLoopHistory(path, w.t.host.loadRaw)
	if err != nil {
		return loopVerdict{}, err
	}
	aborted, err := w.sandboxDenialRetryAborted(path, name, args)
	if err != nil {
		return loopVerdict{}, err
	}
	if aborted {
		return history.escalate(loopVerdict{stage: loopStageBlock, rule: "sandbox-denial", reason: sandboxRetryAbortMessage}), nil
	}
	return history.evaluate(path, name, args), nil
}

func (w *worker) recordLoopWrapup(ctx context.Context, verdict loopVerdict) error {
	v, err := w.t.view(ctx)
	if err != nil {
		return err
	}
	if active, _ := loopWrapupStatus(event.ActivePath(v.records)); active {
		return nil
	}
	action := event.GuardAction{
		TurnID: w.turnID,
		Kind:   event.GuardActionLoopWrapup,
		Rule:   verdict.rule,
		Reason: event.CutText(verdict.reason, event.MaxInlineBytes),
	}
	if _, err := w.t.appendEvents(context.WithoutCancel(ctx), action); err != nil {
		return err
	}
	w.t.publish(Update{Kind: UpdateWarning, Thread: w.t.id, Warning: loopFinalNotice})
	return nil
}

func (w *worker) warnLoopGuard(reason string) {
	w.t.publish(Update{Kind: UpdateWarning, Thread: w.t.id, Warning: reason})
}

func loopWarnText(verdict loopVerdict) string {
	if verdict.stage == loopStageWarn {
		return verdict.reason
	}
	return ""
}

func appendLoopWarningOutput(completed *event.ToolCompleted, warning string) {
	if warning == "" || completed.Spill != nil {
		return
	}
	suffix := "\n\n[loop-guard warning] " + warning
	if len(completed.Output)+len(suffix) <= event.MaxInlineBytes {
		completed.Output += suffix
	}
}

func lastUserMessageIndex(path []event.Seqd) int {
	for i := len(path) - 1; i >= 0; i-- {
		if _, ok := path[i].Event.(event.UserMessage); ok {
			return i
		}
	}
	return -1
}

func loopWrapupStatus(path []event.Seqd) (bool, int) {
	start := lastUserMessageIndex(path) + 1
	active := false
	assistants := 0
	for _, item := range path[start:] {
		switch value := item.Event.(type) {
		case event.GuardAction:
			if value.Kind == event.GuardActionLoopWrapup {
				active = true
				assistants = 0
			}
		case event.AssistantMessage:
			if active && value.StopReason != ttsrStopReason {
				assistants++
			}
		}
	}
	return active, assistants
}

func rehydrateLoopHistory(path []event.Seqd, loadRaw rawLoader) (loopHistory, error) {
	start := lastUserMessageIndex(path) + 1
	window := path[start:]
	completedOK := collectCompletedOK(window)
	history := loopHistory{ring: make([]loopRingEntry, 0, min(len(window), loopRingCap))}
	for _, item := range window {
		if err := history.observe(item.Event, completedOK, loadRaw); err != nil {
			return loopHistory{}, err
		}
	}
	return history, nil
}

func collectCompletedOK(window []event.Seqd) map[string]bool {
	out := make(map[string]bool)
	for _, item := range window {
		if done, ok := item.Event.(event.ToolCompleted); ok && done.OK {
			out[done.CallID] = true
		}
	}
	return out
}

func (h *loopHistory) observe(item event.Event, completedOK map[string]bool, loadRaw rawLoader) error {
	switch value := item.(type) {
	case event.ToolStarted:
		return h.observeStarted(value, completedOK[value.CallID], loadRaw)
	case event.ApprovalResolved:
		if value.By == "rule:loop-guard" && value.Decision == "decline" {
			h.blocks++
		}
	case event.GuardAction:
		if value.Kind == event.GuardActionLoopWrapup {
			h.wrapup = true
		}
	}
	return nil
}

func (h *loopHistory) observeStarted(start event.ToolStarted, ok bool, loadRaw rawLoader) error {
	args, err := loadRaw(start.Args, start.ArgsBlob)
	if err != nil {
		return err
	}
	if isExecPoll(start.Tool, args) {
		return nil
	}
	h.push(makeLoopEntry(start.Tool, args, start.Class, ok))
	return nil
}

func (h *loopHistory) push(entry loopRingEntry) {
	if len(h.ring) < loopRingCap {
		h.ring = append(h.ring, entry)
		return
	}
	copy(h.ring, h.ring[1:])
	h.ring[loopRingCap-1] = entry
}

func (h loopHistory) evaluate(path []event.Seqd, name string, args jsontext.Value) loopVerdict {
	if h.wrapup {
		return loopVerdict{stage: loopStageWrapup, rule: "wrapup", reason: loopFinalMessage}
	}
	if isExecPoll(name, args) {
		return loopVerdict{}
	}
	cand := makeLoopEntry(name, args, "", false)
	verdict := strongestVerdict(
		checkIdentical(h.ring, cand),
		checkCycle(h.ring, cand),
		checkDice(h.ring, cand),
	)
	if verdict.stage < loopStageBlock && toolStagnated(path, name) {
		verdict = loopVerdict{stage: loopStageBlock, rule: "stagnation", reason: stagnationMessage}
	}
	return h.escalate(verdict)
}

func (h loopHistory) escalate(verdict loopVerdict) loopVerdict {
	if verdict.stage == loopStageBlock && (h.wrapup || h.blocks > 0) {
		verdict.stage = loopStageWrapup
		verdict.reason = loopFinalMessage
	}
	return verdict
}

func strongestVerdict(candidates ...loopVerdict) loopVerdict {
	best := loopVerdict{}
	for _, item := range candidates {
		if item.stage > best.stage {
			best = item
		}
	}
	return best
}

func isProgressResetClass(class string) bool {
	return class == classString(tool.ClassEdit) || class == classString(tool.ClassExec)
}

func checkIdentical(ring []loopRingEntry, cand loopRingEntry) loopVerdict {
	count := 0
	for i := len(ring) - 1; i >= 0 && count < loopGuardLimit; i-- {
		entry := ring[i]
		if entry.key == cand.key {
			count++
			continue
		}
		if isProgressResetClass(entry.class) && entry.ok {
			break
		}
	}
	if count >= loopGuardLimit {
		return loopVerdict{stage: loopStageBlock, rule: "identical", reason: loopGuardMessage}
	}
	if count >= loopGuardWarnLimit {
		return loopVerdict{stage: loopStageWarn, rule: "identical", reason: "loop guard warning: exact call repeated 3 times; change approach"}
	}
	return loopVerdict{}
}

func checkCycle(ring []loopRingEntry, cand loopRingEntry) loopVerdict {
	best := loopVerdict{}
	for period := 2; period <= 4; period++ {
		verdict := checkPeriodCycle(ring, cand, period)
		if verdict.stage > best.stage {
			best = verdict
		}
	}
	return best
}

func checkPeriodCycle(ring []loopRingEntry, cand loopRingEntry, period int) loopVerdict {
	n := len(ring)
	if n < period*loopGuardWarnLimit {
		return loopVerdict{}
	}
	tail := ring[n-period:]
	if blockAllSameKey(tail) || !cycleEntriesMatch(tail[0], cand) {
		return loopVerdict{}
	}
	repeats := cycleRepeatCount(ring, period)
	if repeats >= loopGuardLimit {
		return loopVerdict{
			stage:  loopStageBlock,
			rule:   "cycle",
			reason: fmt.Sprintf("loop detected: period-%d call cycle repeated %d times; change approach", period, repeats),
		}
	}
	if repeats >= loopGuardWarnLimit {
		return loopVerdict{
			stage:  loopStageWarn,
			rule:   "cycle",
			reason: fmt.Sprintf("loop guard warning: period-%d call cycle repeated %d times; change approach", period, repeats),
		}
	}
	return loopVerdict{}
}

func blockAllSameKey(block []loopRingEntry) bool {
	for i := 1; i < len(block); i++ {
		if block[i].key != block[0].key {
			return false
		}
	}
	return true
}

func cycleRepeatCount(ring []loopRingEntry, period int) int {
	n := len(ring)
	tail := ring[n-period:]
	repeats := 1
	for start := n - 2*period; start >= 0; start -= period {
		if !blocksMatch(ring[start:start+period], tail) {
			break
		}
		repeats++
	}
	return repeats
}

func blocksMatch(left, right []loopRingEntry) bool {
	for i := range left {
		if !cycleEntriesMatch(left[i], right[i]) {
			return false
		}
	}
	return true
}

func cycleEntriesMatch(prev, next loopRingEntry) bool {
	if isForwardReadPagination(next, prev) {
		return false
	}
	return entriesMatch(prev, next)
}

func entriesMatch(a, b loopRingEntry) bool {
	return a.key == b.key || diceSimilar(a, b)
}

func checkDice(ring []loopRingEntry, cand loopRingEntry) loopVerdict {
	if len(cand.valText) < loopDiceMinValLen {
		return loopVerdict{}
	}
	count := diceMatchCount(ring, cand)
	if count >= loopGuardLimit {
		return loopVerdict{stage: loopStageBlock, rule: "dice", reason: "loop detected: near-identical tool calls repeated 4 times; change approach"}
	}
	if count >= loopGuardWarnLimit {
		return loopVerdict{stage: loopStageWarn, rule: "dice", reason: "loop guard warning: near-identical tool calls repeated 3 times; change approach"}
	}
	return loopVerdict{}
}

func diceMatchCount(ring []loopRingEntry, cand loopRingEntry) int {
	count := 0
	for i := len(ring) - 1; i >= 0 && count < loopGuardLimit; i-- {
		entry := ring[i]
		if matchesDiceCandidate(entry, cand) {
			count++
			continue
		}
		if isProgressResetClass(entry.class) && entry.ok {
			break
		}
	}
	return count
}

func matchesDiceCandidate(entry, cand loopRingEntry) bool {
	return entry.tool == cand.tool && !isForwardReadPagination(cand, entry) && entriesMatch(entry, cand)
}

func isForwardReadPagination(cand, prev loopRingEntry) bool {
	if cand.tool != "read" || prev.tool != "read" {
		return false
	}
	return cand.hasOffset && prev.hasOffset && cand.readPath == prev.readPath && cand.readOffset > prev.readOffset
}

func makeLoopEntry(name string, args jsontext.Value, class string, ok bool) loopRingEntry {
	valText := extractValueText(args)
	entry := loopRingEntry{
		key:     callKey(name, args),
		tool:    name,
		valText: valText,
		class:   class,
		ok:      ok,
		bigrams: sortedBigrams(valText),
	}
	if name == "read" {
		entry.readPath, entry.readOffset, entry.hasOffset = parseReadPagination(args)
	}
	return entry
}

func parseReadPagination(args jsontext.Value) (string, int, bool) {
	var path string
	var offset int
	var hasOffset bool
	decoder := jsontext.NewDecoder(bytes.NewReader(args))
	err := model.ReadObjectFields(decoder, func(name string) error {
		switch name {
		case "path":
			var err error
			path, err = model.ReadString(decoder)
			return err
		case "offset", "start", "start_line":
			v, err := model.ReadInt(decoder)
			if err == nil {
				offset = v
				hasOffset = true
			}
			return err
		default:
			return decoder.SkipValue()
		}
	})
	if err != nil {
		return "", 0, false
	}
	return path, offset, hasOffset
}

func extractValueText(raw jsontext.Value) string {
	if len(raw) == 0 {
		return ""
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	var out strings.Builder
	appendJSONValues(decoder, &out)
	return out.String()
}

func appendJSONValues(decoder *jsontext.Decoder, out *strings.Builder) {
	switch decoder.PeekKind() {
	case '{':
		appendObjectValues(decoder, out)
	case '[':
		appendArrayValues(decoder, out)
	case '"', '0', 't', 'f', 'n':
		tok, err := decoder.ReadToken()
		if err != nil || tok.Kind() == 'n' {
			return
		}
		if out.Len() > 0 {
			out.WriteByte(0)
		}
		out.WriteString(tok.String())
	case jsontext.KindInvalid, jsontext.KindEndObject, jsontext.KindEndArray:
	}
}

func appendObjectValues(decoder *jsontext.Decoder, out *strings.Builder) {
	if _, err := decoder.ReadToken(); err != nil {
		return
	}
	for decoder.PeekKind() != '}' && decoder.PeekKind() != 0 {
		if _, err := decoder.ReadToken(); err != nil {
			return
		}
		appendJSONValues(decoder, out)
	}
	_, _ = decoder.ReadToken()
}

func appendArrayValues(decoder *jsontext.Decoder, out *strings.Builder) {
	if _, err := decoder.ReadToken(); err != nil {
		return
	}
	for decoder.PeekKind() != ']' && decoder.PeekKind() != 0 {
		appendJSONValues(decoder, out)
	}
	_, _ = decoder.ReadToken()
}

func sortedBigrams(s string) []uint16 {
	if len(s) < 2 {
		return nil
	}
	out := make([]uint16, len(s)-1)
	for i := range len(s) - 1 {
		out[i] = uint16(s[i])<<8 | uint16(s[i+1])
	}
	slices.Sort(out)
	return out
}

func diceSimilar(a, b loopRingEntry) bool {
	if a.tool != b.tool || a.readPath != b.readPath {
		return false
	}
	if len(a.valText) < loopDiceMinValLen || len(b.valText) < loopDiceMinValLen {
		return false
	}
	if len(a.bigrams) == 0 || len(b.bigrams) == 0 {
		return false
	}
	common := bigramIntersection(a.bigrams, b.bigrams)
	return 2*common*100 >= loopDiceThreshold*(len(a.bigrams)+len(b.bigrams))
}

func bigramIntersection(a, b []uint16) int {
	common := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case a[i] == b[j]:
			common++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return common
}
