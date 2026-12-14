package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	model "github.com/gosuda/dalgona/llm"
)

const (
	ttsrStopReason          = "ttsr_aborted"
	ttsrRuleControlLeak     = "control-token-leak"
	ttsrRuleCollapseRepeat  = "collapse-repetition"
	defaultSemanticTimeout  = 2 * time.Minute
	collapseWindowSize      = 2048
	collapseWindowMask      = collapseWindowSize - 1
	collapseHashTableSize   = 1024
	collapseHashTableMask   = collapseHashTableSize - 1
	collapseKmerLen         = 16
	collapseMaxPeriod       = 512
	collapseMinBytes        = 256
	collapseMinRepeats      = 6
	collapseHashBase        = uint64(16777619)
	maxControlTokenTailKeep = 48
)

var (
	errStreamSemanticStall = errors.New("agent: stream stalled with no semantic progress")
	collapseHashPowK       = uintPow64(collapseHashBase, collapseKmerLen)
)

var controlTokens = [...][]byte{
	[]byte("<|endoftext|>"),
	[]byte("<|startoftext|>"),
	[]byte("<|im_start|>"),
	[]byte("<|im_end|>"),
	[]byte("<|eot_id|>"),
	[]byte("<|start_header_id|>"),
	[]byte("<|end_header_id|>"),
	[]byte("<|begin_of_text|>"),
	[]byte("<|end_of_text|>"),
	[]byte("<|assistant|>"),
	[]byte("<|user|>"),
	[]byte("<|system|>"),
	[]byte("<|tool_call|>"),
	[]byte("<|tool_calls_section_begin|>"),
	[]byte("<|tool_calls_section_end|>"),
	[]byte("<|end|>"),
	[]byte("<|return|>"),
	[]byte("<|call|>"),
	[]byte("<|channel|>"),
	[]byte("<|message|>"),
	[]byte("<|constrain|>"),
	[]byte("<|fim_prefix|>"),
	[]byte("<|fim_middle|>"),
	[]byte("<|fim_suffix|>"),
	[]byte("<|file_sep|>"),
	[]byte("<|pad|>"),
	[]byte("<|eos|>"),
	[]byte("<｜begin▁of▁sentence｜>"),
	[]byte("<｜end▁of▁sentence｜>"),
	[]byte("<｜User｜>"),
	[]byte("<｜Assistant｜>"),
	[]byte("<｜tool▁calls▁begin｜>"),
	[]byte("<｜tool▁calls▁end｜>"),
}

func uintPow64(base uint64, exp int) uint64 {
	result := uint64(1)
	for range exp {
		result *= base
	}
	return result
}

type ttsrTripError struct {
	rule   string
	detail string
	body   string
}

func (e *ttsrTripError) Error() string {
	if e.detail == "" {
		return "agent: stream aborted by TTSR (" + e.rule + ")"
	}
	return "agent: stream aborted by TTSR (" + e.rule + "): " + e.detail
}

type phraseMatcher struct {
	rules []prompt.TriggerRule
	tail  string
	keep  int
}

func newPhraseMatcher(rules []prompt.TriggerRule) phraseMatcher {
	m := phraseMatcher{rules: rules}
	for _, rule := range rules {
		m.keep = max(m.keep, len(rule.Phrase)-1)
	}
	return m
}

func (m *phraseMatcher) feed(delta string) *ttsrTripError {
	if len(m.rules) == 0 {
		return nil
	}
	text := m.tail + delta
	first := len(text) + 1
	var match prompt.TriggerRule
	for _, rule := range m.rules {
		at := strings.Index(text, rule.Phrase)
		if at >= 0 && at+len(rule.Phrase) < first {
			first = at + len(rule.Phrase)
			match = rule
		}
	}
	if match.Phrase != "" {
		return &ttsrTripError{rule: "rule:" + match.Name, detail: match.Phrase, body: match.Body}
	}
	m.tail = text[max(0, len(text)-m.keep):]
	return nil
}

type ttsrGuard struct {
	text      ttsrChannel
	reasoning ttsrChannel
	triggers  phraseMatcher
}

func newTTSRGuard() *ttsrGuard {
	return &ttsrGuard{
		text:      newTTSRChannel(),
		reasoning: newTTSRChannel(),
	}
}

func (g *ttsrGuard) feedText(delta string) *ttsrTripError {
	return g.text.feed(delta)
}

func (g *ttsrGuard) feedReasoning(delta string) *ttsrTripError {
	return g.reasoning.feed(delta)
}

type ttsrChannel struct {
	control  controlTokenDetector
	collapse collapseDetector
}

func newTTSRChannel() ttsrChannel {
	return ttsrChannel{
		control: controlTokenDetector{tail: make([]byte, 0, maxControlTokenTailKeep*2)},
	}
}

func (c *ttsrChannel) feed(delta string) *ttsrTripError {
	if delta == "" {
		return nil
	}
	if token, hit := c.control.feed(delta); hit {
		return &ttsrTripError{rule: ttsrRuleControlLeak, detail: "leaked control token " + token}
	}
	if detail, hit := c.collapse.feed(delta); hit {
		return &ttsrTripError{rule: ttsrRuleCollapseRepeat, detail: detail}
	}
	return nil
}

type fenceLineState uint8

const (
	fenceLineStart fenceLineState = iota
	fenceLineRun
	fenceLineAfterRun
	fenceLineBody
)

type fenceTracker struct {
	inFence     bool
	fenceChar   byte
	fenceLen    int
	state       fenceLineState
	spaces      int
	runChar     byte
	runLen      int
	nonSpaceEnd bool
	invalidOpen bool
}

func (f *fenceTracker) step(b byte) bool {
	if b == '\n' {
		wasInFence := f.inFence
		f.finishLine()
		return wasInFence || f.inFence
	}
	f.advanceLine(b)
	return f.inFence
}

func (f *fenceTracker) finishLine() {
	if f.state == fenceLineRun || f.state == fenceLineAfterRun {
		f.applyFenceLine()
	}
	f.state = fenceLineStart
	f.spaces = 0
	f.runChar = 0
	f.runLen = 0
	f.nonSpaceEnd = false
	f.invalidOpen = false
}

func (f *fenceTracker) applyFenceLine() {
	if !f.inFence {
		if f.runLen >= 3 && !f.invalidOpen {
			f.inFence = true
			f.fenceChar = f.runChar
			f.fenceLen = f.runLen
		}
		return
	}
	if f.runChar == f.fenceChar && f.runLen >= f.fenceLen && !f.nonSpaceEnd {
		f.inFence = false
		f.fenceChar = 0
		f.fenceLen = 0
	}
}

func (f *fenceTracker) advanceLine(b byte) {
	switch f.state {
	case fenceLineStart:
		f.advanceStart(b)
	case fenceLineRun:
		f.advanceRun(b)
	case fenceLineAfterRun:
		f.advanceAfterRun(b)
	case fenceLineBody:
	}
}

func (f *fenceTracker) advanceStart(b byte) {
	if b == ' ' && f.spaces < 3 {
		f.spaces++
		return
	}
	if b == '`' || b == '~' {
		f.state = fenceLineRun
		f.runChar = b
		f.runLen = 1
		return
	}
	f.state = fenceLineBody
}

func (f *fenceTracker) advanceRun(b byte) {
	if b == f.runChar {
		f.runLen++
		return
	}
	f.state = fenceLineAfterRun
	f.advanceAfterRun(b)
}

func (f *fenceTracker) advanceAfterRun(b byte) {
	if b != ' ' && b != '\t' && b != '\r' {
		f.nonSpaceEnd = true
	}
	if f.runChar == '`' && b == '`' {
		f.invalidOpen = true
	}
}

type controlTokenDetector struct {
	fence fenceTracker
	tail  []byte
}

func (d *controlTokenDetector) feed(delta string) (string, bool) {
	for i := range len(delta) {
		b := delta[i]
		if d.fence.step(b) {
			d.tail = d.tail[:0]
			continue
		}
		d.appendTail(b)
		if b != '>' {
			continue
		}
		if token, hit := matchControlTokenSuffix(d.tail); hit {
			return token, true
		}
	}
	return "", false
}

func (d *controlTokenDetector) appendTail(b byte) {
	if len(d.tail) >= cap(d.tail) && cap(d.tail) >= maxControlTokenTailKeep {
		keep := maxControlTokenTailKeep
		copy(d.tail[:keep], d.tail[len(d.tail)-keep:])
		d.tail = d.tail[:keep]
	}
	d.tail = append(d.tail, b)
}

func matchControlTokenSuffix(tail []byte) (string, bool) {
	for _, token := range controlTokens {
		if bytes.HasSuffix(tail, token) {
			return string(token), true
		}
	}
	return "", false
}

type collapseDetector struct {
	window      [collapseWindowSize]byte
	lastPos     [collapseHashTableSize]uint64
	pos         uint64
	hash        uint64
	matchPeriod uint64
	matchStreak uint64
}

func (d *collapseDetector) feed(delta string) (string, bool) {
	for i := range len(delta) {
		if detail, hit := d.step(delta[i]); hit {
			return detail, true
		}
	}
	return "", false
}

func (d *collapseDetector) step(b byte) (string, bool) {
	var out byte
	if d.pos >= collapseKmerLen {
		out = d.window[(d.pos-collapseKmerLen)&collapseWindowMask]
	}
	d.window[d.pos&collapseWindowMask] = b
	d.hash = d.hash*collapseHashBase + uint64(b) - uint64(out)*collapseHashPowK
	d.pos++
	if d.pos < collapseKmerLen {
		return "", false
	}
	if d.advanceMatch() {
		if d.tripped() {
			return fmt.Sprintf("period-%d repetition across %d bytes", d.matchPeriod, d.matchStreak), true
		}
		return "", false
	}
	d.probePeriod()
	return "", false
}

func (d *collapseDetector) advanceMatch() bool {
	if d.matchPeriod == 0 {
		return false
	}
	cur := d.window[(d.pos-1)&collapseWindowMask]
	prev := d.window[(d.pos-1-d.matchPeriod)&collapseWindowMask]
	if cur != prev {
		d.matchPeriod = 0
		d.matchStreak = 0
		return false
	}
	d.matchStreak++
	d.lastPos[d.hash&collapseHashTableMask] = d.pos
	return true
}

func (d *collapseDetector) probePeriod() {
	slot := d.hash & collapseHashTableMask
	prev := d.lastPos[slot]
	d.lastPos[slot] = d.pos
	if prev < collapseKmerLen || d.pos <= prev {
		return
	}
	period := d.pos - prev
	if period < 1 || period > collapseMaxPeriod || !d.kmerMatches(d.pos, prev) {
		return
	}
	d.matchPeriod = period
	d.matchStreak = collapseKmerLen
}

func (d *collapseDetector) kmerMatches(curPos, prevPos uint64) bool {
	for offset := uint64(1); offset <= collapseKmerLen; offset++ {
		if d.window[(curPos-offset)&collapseWindowMask] != d.window[(prevPos-offset)&collapseWindowMask] {
			return false
		}
	}
	return true
}

func (d *collapseDetector) tripped() bool {
	need := max(uint64(collapseMinBytes), uint64(collapseMinRepeats)*d.matchPeriod)
	return d.matchStreak >= need && d.hasSubstantivePeriod()
}

func (d *collapseDetector) hasSubstantivePeriod() bool {
	for offset := uint64(1); offset <= d.matchPeriod; offset++ {
		if !isTrivialCollapseByte(d.window[(d.pos-offset)&collapseWindowMask]) {
			return true
		}
	}
	return false
}

func isTrivialCollapseByte(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '-', '=', '_', '*', '#', '/', '.':
		return true
	default:
		return false
	}
}

type semanticTimeoutKey struct{}

func withSemanticProgressTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, semanticTimeoutKey{}, timeout)
}

func semanticProgressTimeout(ctx context.Context) time.Duration {
	if value, ok := ctx.Value(semanticTimeoutKey{}).(time.Duration); ok && value > 0 {
		return value
	}
	return defaultSemanticTimeout
}

func isSemanticProgress(ev model.Event) bool {
	switch value := ev.(type) {
	case model.TextDelta:
		return value.Text != ""
	case model.ReasoningDelta:
		return value.Text != ""
	case model.ToolCall, model.Done, model.Error:
		return true
	case model.Usage, model.Handoff:
		return false
	default:
		return false
	}
}

type semanticWatchdog struct {
	timeout  time.Duration
	inBand   *inBandCalls
	cancel   context.CancelCauseFunc
	progress chan struct{}
	stopCh   chan struct{}
	done     chan struct{}
}

func startSemanticWatchdog(timeout time.Duration, inBand *inBandCalls, cancel context.CancelCauseFunc) *semanticWatchdog {
	wd := &semanticWatchdog{
		timeout:  timeout,
		inBand:   inBand,
		cancel:   cancel,
		progress: make(chan struct{}, 1),
		stopCh:   make(chan struct{}),
		done:     make(chan struct{}),
	}
	inBand.setOnLeave(wd.markProgress)
	go wd.run()
	return wd
}

func (wd *semanticWatchdog) run() {
	defer close(wd.done)
	timer := time.NewTimer(wd.timeout)
	defer timer.Stop()
	for {
		select {
		case <-wd.progress:
			resetWatchdogTimer(timer, wd.timeout)
		case <-timer.C:
			if wd.inBand != nil && wd.inBand.active() {
				timer.Reset(wd.timeout)
				continue
			}
			wd.cancel(errStreamSemanticStall)
			return
		case <-wd.stopCh:
			return
		}
	}
}

func resetWatchdogTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

func (wd *semanticWatchdog) markProgress() {
	select {
	case wd.progress <- struct{}{}:
	default:
	}
}

func (wd *semanticWatchdog) stop() {
	wd.inBand.setOnLeave(nil)
	close(wd.stopCh)
	<-wd.done
}

func streamRecoveryCount(path []event.Seqd) int {
	start := lastUserMessageIndex(path) + 1
	count := 0
	for _, item := range path[start:] {
		if action, ok := item.Event.(event.GuardAction); ok && action.Kind == event.GuardActionStreamRecovery {
			count++
		}
	}
	return count
}

func ttsrStatusNotice(trip *ttsrTripError, recovering bool) string {
	if recovering {
		return "stream aborted (" + trip.rule + "); retrying once"
	}
	return "stream aborted (" + trip.rule + ")"
}

func (h *Host) ttsrCorrectivePrompt(trip *ttsrTripError) (string, error) {
	if trip.body == "" {
		return h.mask("Your previous response stream was aborted due to " + trip.rule + ". Continue cleanly from the user request without control tokens or repetition.")
	}
	detail, err := h.mask(trip.detail)
	if err != nil {
		return "", err
	}
	return h.mask(fmt.Sprintf("Your previous answer contained %q, which rule %s forbids. Follow this rule and answer the user request again.\n%s", detail, strings.TrimPrefix(trip.rule, "rule:"), trip.body))
}
