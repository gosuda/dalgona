package agent

import (
	"crypto/tls"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestLayer1HTTPTransportTimeoutsAndTLSPreservation(t *testing.T) {
	saved := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = saved })
	customTLS := &tls.Config{MinVersion: tls.VersionTLS13}
	base := saved.(*http.Transport).Clone()
	base.TLSClientConfig = customTLS
	http.DefaultTransport = base

	client := model.NewHTTPClient(nil)
	if client.Timeout != 0 {
		t.Fatalf("client.Timeout = %v, want 0 for streaming", client.Timeout)
	}
	tr, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("client.Transport = %T, want *http.Transport", client.Transport)
	}
	assertLayer1TransportTimeouts(t, tr)
	if tr.TLSClientConfig == nil || tr.TLSClientConfig.MinVersion != tls.VersionTLS13 {
		t.Fatalf("NewHTTPClient dropped default TLSClientConfig: %+v", tr.TLSClientConfig)
	}
}

func assertLayer1TransportTimeouts(t *testing.T, tr *http.Transport) {
	t.Helper()
	checks := []struct {
		name string
		ok   bool
	}{
		{"DialContext", tr.DialContext != nil},
		{"TLSHandshakeTimeout", tr.TLSHandshakeTimeout > 0},
		{"ResponseHeaderTimeout", tr.ResponseHeaderTimeout > 0},
		{"IdleConnTimeout", tr.IdleConnTimeout > 0},
		{"ExpectContinueTimeout", tr.ExpectContinueTimeout > 0},
	}
	for _, c := range checks {
		if !c.ok {
			t.Fatalf("missing Layer-1 transport timeout %s", c.name)
		}
	}
}

func feedTextByByte(sample string) *ttsrTripError {
	guard := newTTSRGuard()
	for i := range len(sample) {
		if trip := guard.feedText(sample[i : i+1]); trip != nil {
			return trip
		}
	}
	return nil
}

func TestTTSRControlTokenLeakChunkBoundaryAndFenceAware(t *testing.T) {
	t.Parallel()
	samples := []string{
		"prefix text <|im_end|> trailing",
		"done<|endoftext|>",
		"leak <｜end▁of▁sentence｜> now",
		"inline ```<|im_end|>``` is not a fenced block",
		"```go\n<|im_end|>\n```\noutside <|eot_id|>",
	}
	for _, sample := range samples {
		tripped := feedTextByByte(sample)
		if tripped == nil || tripped.rule != ttsrRuleControlLeak {
			t.Fatalf("1-byte chunk sample %q did not trip control-token-leak: %v", sample, tripped)
		}
	}

	safeFenced := []string{
		"```text\n<|im_end|>\n<|endoftext|>\n<｜end▁of▁sentence｜>\n```\nnormal text",
		"~~~\n<|eot_id|>\n~~~\ndone",
		"````md\n```\n<|im_start|>\n```\n````\nafter",
	}
	for _, sample := range safeFenced {
		if trip := feedTextByByte(sample); trip != nil {
			t.Fatalf("fenced code block sample %q falsely tripped TTSR: %v", sample, trip)
		}
	}
}

func TestTTSRCollapseRepetitionChunkInvariantAndNoFalsePositives(t *testing.T) {
	t.Parallel()
	repetitive := []string{
		strings.Repeat("I will verify the file now. ", 20),
		strings.Repeat("ab", 160),
		strings.Repeat("The quick brown fox jumps over the lazy dog near the river bank. ", 10),
	}
	for _, sample := range repetitive {
		wholeTrip := newTTSRGuard().feedText(sample)
		if wholeTrip == nil || wholeTrip.rule != ttsrRuleCollapseRepeat {
			t.Fatalf("whole-chunk repetitive sample did not trip collapse-repetition: %v", wholeTrip)
		}
		byteTrip := feedTextByByte(sample)
		if byteTrip == nil || byteTrip.rule != ttsrRuleCollapseRepeat {
			t.Fatalf("1-byte chunk repetitive sample did not trip collapse-repetition: %v", byteTrip)
		}
	}

	benign := []string{
		strings.Repeat("-", 400) + "\n" + strings.Repeat("=", 400) + "\n" + strings.Repeat(" ", 400),
		strings.Repeat("The quick brown fox jumps over the lazy dog. ", 2),
	}
	for _, sample := range benign {
		if trip := newTTSRGuard().feedText(sample); trip != nil {
			t.Fatalf("benign sample falsely tripped collapse-repetition: %v", trip)
		}
	}
}

func TestTTSRZeroSideEffectRecoveryAndSingleContinuationCap(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(
		response{body: sseTextChunks("partial answer ", "<|im_", "end|>after")},
		text("clean recovered answer"),
	)
	thread := h.start()
	sub := thread.Subscribe()
	h.submit(thread, "explain it")
	h.waitIdle(thread)

	deltaItemID, warnings := collectTTSRUpdates(sub)
	events := h.events(thread.ID())
	assertRecoveredTTSRAssistants(t, assistantMessages(events), deltaItemID)
	if countGuardActions(events, event.GuardActionStreamRecovery) != 1 {
		t.Fatalf("stream_recovery guard.action count = %d, want 1", countGuardActions(events, event.GuardActionStreamRecovery))
	}
	if countType(events, event.TypeUserMessage) != 1 || countType(events, event.TypeToolStarted) != 0 {
		t.Fatalf("unexpected user or tool events: %v", h.types(thread.ID()))
	}
	if !hasWarningContaining(warnings, ttsrRuleControlLeak) {
		t.Fatalf("expected plain TTSR status notice, got %v", warnings)
	}
	if end := lastTurn(events); end.Status != statusCompleted {
		t.Fatalf("turn status = %+v, want completed", end)
	}
}

func assertRecoveredTTSRAssistants(t *testing.T, assistants []event.AssistantMessage, deltaItemID string) {
	t.Helper()
	if len(assistants) != 2 {
		t.Fatalf("assistant messages = %d, want 2 (aborted partial + clean continuation)", len(assistants))
	}
	if assistants[0].StopReason != ttsrStopReason || len(assistants[0].ToolCalls) != 0 {
		t.Fatalf("first assistant = %+v, want stop_reason=%q and 0 tool calls", assistants[0], ttsrStopReason)
	}
	if deltaItemID == "" || assistants[0].ItemID != deltaItemID {
		t.Fatalf("aborted partial ItemID=%q != streamed delta ItemID=%q", assistants[0].ItemID, deltaItemID)
	}
	if assistants[1].Text != "clean recovered answer" || assistants[1].ItemID == assistants[0].ItemID {
		t.Fatalf("second assistant = %+v, want fresh clean continuation", assistants[1])
	}
}

func TestTTSRCapsStreamRecoveryAtOnePerUserPrompt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(
		response{body: sseTextChunks("first ", "<|endoftext|>")},
		response{body: sseTextChunks("second ", "<|im_end|>")},
		text("must never run"),
	)
	thread := h.start()
	h.submit(thread, "double leak")
	h.waitIdle(thread)

	events := h.events(thread.ID())
	assistants := assistantMessages(events)
	if len(assistants) != 2 || assistants[0].StopReason != ttsrStopReason || assistants[1].StopReason != ttsrStopReason {
		t.Fatalf("assistants = %+v, want 2 aborted partials", assistants)
	}
	if countGuardActions(events, event.GuardActionStreamRecovery) != 1 {
		t.Fatalf("stream_recovery count = %d, want cap 1", countGuardActions(events, event.GuardActionStreamRecovery))
	}
	if h.model.count() != 2 {
		t.Fatalf("model calls = %d, want 2 (1 initial + 1 capped recovery)", h.model.count())
	}
	if end := lastTurn(events); end.Status != statusFailed {
		t.Fatalf("turn status = %+v, want failed after cap reached", end)
	}
}

func TestTTSRWithSideEffectsSkipsRecoveryAndExecutesZeroTools(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(
		response{body: sseCallThenLeakedText(call{id: "c1", name: "exec", args: `{"command":"echo should-not-run"}`}, "<|im_end|>")},
		text("must not continue"),
	)
	thread := h.start()
	h.submit(thread, "tool then leak")
	h.waitIdle(thread)

	events := h.events(thread.ID())
	if countType(events, event.TypeToolStarted) != 0 {
		t.Fatalf("tool executed after TTSR trip: events=%v", h.types(thread.ID()))
	}
	if countGuardActions(events, event.GuardActionStreamRecovery) != 0 {
		t.Fatalf("stream_recovery recorded despite side effects")
	}
	if h.model.count() != 1 {
		t.Fatalf("model calls = %d, want 1 (no continuation when hasSideEffects)", h.model.count())
	}
	assistants := assistantMessages(events)
	if len(assistants) != 1 || assistants[0].StopReason != ttsrStopReason || len(assistants[0].ToolCalls) != 0 {
		t.Fatalf("aborted assistant = %+v, want stop_reason=%q and 0 calls", assistants, ttsrStopReason)
	}
}

func TestLayer4SemanticProgressWatchdogCatchesKeepaliveStall(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		thread := h.start()
		w := &worker{t: thread, turnID: "turn-wd", attempt: &attemptGuard{}}
		stream := model.NewEventStream(t.Context(), 16)
		ctx := withSemanticProgressTimeout(t.Context(), 60*time.Millisecond)
		consumed := make(chan error, 1)
		go func() { consumed <- w.consume(ctx, stream, &reply{itemID: "item-wd"}) }()
		for range 5 {
			time.Sleep(10 * time.Millisecond)
			stream.Emit(model.Usage{Input: 1})
			stream.Emit(model.TextDelta{Text: ""})
		}
		time.Sleep(20 * time.Millisecond)
		stream.Finish(nil)
		if err := <-consumed; !errors.Is(err, errStreamSemanticStall) {
			t.Fatalf("consume err = %v, want errStreamSemanticStall", err)
		}
	})
}

func TestLayer4SemanticWatchdogResetsOnProgressAndPausesInBand(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		thread := h.start()
		inBand := newInBandCalls()
		inBand.enter()
		w := &worker{t: thread, turnID: "turn-ok", attempt: &attemptGuard{}, inBand: inBand}
		stream := model.NewEventStream(t.Context(), 16)
		ctx := withSemanticProgressTimeout(t.Context(), 50*time.Millisecond)
		res := &reply{itemID: "item-ok"}
		consumed := make(chan error, 1)
		go func() { consumed <- w.consume(ctx, stream, res) }()
		time.Sleep(90 * time.Millisecond)
		inBand.leave()
		time.Sleep(49 * time.Millisecond)
		stream.Emit(model.TextDelta{Text: "hello"})
		time.Sleep(30 * time.Millisecond)
		stream.Emit(model.TextDelta{Text: " world"})
		stream.Emit(model.Done{StopReason: "stop"})
		stream.Finish(nil)

		if err := <-consumed; err != nil {
			t.Fatalf("consume failed despite in-band pause and progress: %v", err)
		}
		if res.text.String() != "hello world" {
			t.Fatalf("text = %q, want %q", res.text.String(), "hello world")
		}
	})
}

func TestLayer4SemanticWatchdogResetsFullBudgetOnInBandLeave(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		thread := h.start()
		inBand := newInBandCalls()
		inBand.enter()
		w := &worker{t: thread, turnID: "turn-leave", attempt: &attemptGuard{}, inBand: inBand}
		stream := model.NewEventStream(t.Context(), 16)
		ctx := withSemanticProgressTimeout(t.Context(), 100*time.Millisecond)
		res := &reply{itemID: "item-leave"}
		consumed := make(chan error, 1)
		go func() { consumed <- w.consume(ctx, stream, res) }()
		time.Sleep(80 * time.Millisecond)
		inBand.leave()
		time.Sleep(99 * time.Millisecond)
		stream.Emit(model.TextDelta{Text: "post-tool reply"})
		stream.Emit(model.Done{StopReason: "stop"})
		stream.Finish(nil)

		if err := <-consumed; err != nil {
			t.Fatalf("consume aborted post-tool think time after inBand.leave(): %v", err)
		}
		if res.text.String() != "post-tool reply" {
			t.Fatalf("text = %q, want %q", res.text.String(), "post-tool reply")
		}
	})
}

func sseTextChunks(chunks ...string) string {
	var out strings.Builder
	for _, chunk := range chunks {
		delta := `{"type":"response.output_text.delta","output_index":0,"delta":` + string(jsonString(chunk)) + `}`
		out.WriteString(sseEvent("response.output_text.delta", delta))
	}
	out.WriteString(completed())
	return out.String()
}

func sseCallThenLeakedText(c call, leak string) string {
	var out strings.Builder
	head := `{"type":"function_call","call_id":"` + c.id + `","name":"` + c.name + `","arguments":`
	out.WriteString(sseEvent("response.output_item.added", `{"type":"response.output_item.added","output_index":1,"item":`+head+`""}}`))
	out.WriteString(sseEvent("response.output_item.done", `{"type":"response.output_item.done","output_index":1,"item":`+head+string(jsonString(c.args))+`}}`))
	delta := `{"type":"response.output_text.delta","output_index":2,"delta":` + string(jsonString(leak)) + `}`
	out.WriteString(sseEvent("response.output_text.delta", delta))
	out.WriteString(completed())
	return out.String()
}

func assistantMessages(events []event.Seqd) []event.AssistantMessage {
	var out []event.AssistantMessage
	for _, item := range events {
		if msg, ok := item.Event.(event.AssistantMessage); ok {
			out = append(out, msg)
		}
	}
	return out
}

func collectTTSRUpdates(sub <-chan Update) (string, []string) {
	var firstDeltaID string
	var warnings []string
	for {
		select {
		case item, ok := <-sub:
			if !ok {
				return firstDeltaID, warnings
			}
			if item.Kind == UpdateTextDelta && firstDeltaID == "" {
				firstDeltaID = item.ItemID
			}
			if item.Kind == UpdateWarning {
				warnings = append(warnings, item.Warning)
			}
		default:
			return firstDeltaID, warnings
		}
	}
}
