package agent

import (
	"crypto/tls"
	"errors"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model/cursor/wire"
	model "github.com/gosuda/dalgona/llm"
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

func installTrigger(t *testing.T, root, name, phrase string) {
	t.Helper()
	dir := filepath.Join(root, "rules")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte("---\ntrigger: "+phrase+"\n---\nUse structured logging."), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requireTriggerAnswer(t *testing.T, events []event.Seqd, want string, recoveries int) {
	t.Helper()
	msgs := assistantMessages(events)
	if len(msgs) == 0 || msgs[len(msgs)-1].Text != want || lastTurn(events).Status != statusCompleted {
		t.Fatalf("want completed %q, got %+v, end %+v", want, msgs, lastTurn(events))
	}
	if got := countGuardActions(events, event.GuardActionStreamRecovery); got != recoveries {
		t.Fatalf("recoveries = %d, want %d", got, recoveries)
	}
	var aborted int
	for _, msg := range msgs {
		if msg.StopReason == ttsrStopReason {
			aborted++
		}
	}
	if aborted != recoveries {
		t.Fatalf("aborted = %d, want %d", aborted, recoveries)
	}
}

func TestSecondTriggerAfterRecoveryKeepsAnswer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	installTrigger(t, h.home, "first", "println")
	installTrigger(t, h.home, "second", "debug")
	h.model.push(response{body: sseTextChunks("prefix ", "print", "ln")}, text("whole debug answer"))
	thread := h.start()
	h.submit(thread, "explain")
	h.waitIdle(thread)
	requireTriggerAnswer(t, h.events(thread.ID()), "whole debug answer", 1)
	correction := strings.Join(userTexts(h.model.request(1)), "\n")
	if !strings.Contains(correction, `Your previous answer contained "println", which rule first forbids.`) || !strings.Contains(correction, ">Use structured logging.</instructions>") {
		t.Fatalf("missing corrective reminder: %s", correction)
	}
}

func TestTriggerCorrectionMasksRuleInstructions(t *testing.T) {
	t.Parallel()
	const secret = `synthetic-violet"north\west`
	correctionFor := func(t *testing.T, phrase, body string) string {
		t.Helper()
		h := newHarness(t, withCatalog(t))
		if err := h.cfg.Auth.SetAPIKey("stub", secret); err != nil {
			t.Fatal(err)
		}
		h.write(".dalgona/rules/no-println.md", "---\ntrigger: "+phrase+"\n---\n"+body)
		h.model.push(text(phrase), text("clean"))
		thread := h.start()
		h.submit(thread, "explain")
		h.waitIdle(thread)
		requireTriggerAnswer(t, h.events(thread.ID()), "clean", 1)

		correction := strings.Join(userTexts(h.model.request(1)), "\n")
		if strings.Contains(correction, secret) || strings.Contains(correction, `synthetic-violet\"north\\west`) {
			t.Fatal("corrective request contains the raw or escaped rule secret")
		}
		return correction
	}

	t.Run("body", func(t *testing.T) {
		t.Parallel()
		correction := correctionFor(t, "println", "Use structured logging with "+secret+" and keep the request ID.")
		if !strings.Contains(correction, "Use structured logging with {{secret:auth:stub}} and keep the request ID.") {
			t.Fatal("corrective request did not preserve the rule instructions around the masked value")
		}
	})
	t.Run("phrase", func(t *testing.T) {
		t.Parallel()
		const body = "Use structured logging and keep the request ID."
		correction := correctionFor(t, secret, body)
		if !strings.Contains(correction, `contained "{{secret:auth:stub}}"`) || !strings.Contains(correction, body) {
			t.Fatal("corrective request did not quote the masked trigger phrase and preserve the rule instructions")
		}
	})
}

func TestUnrecoveredTripMasksTurnFailure(t *testing.T) {
	const secret = "synthetic-violet"
	h := newHarness(t, withCatalog(t))
	if err := h.cfg.Auth.SetAPIKey("stub", secret); err != nil {
		t.Fatal(err)
	}
	w := &worker{t: h.start(), attempt: &attemptGuard{}}
	w.attempt.sideEffects.Store(true)
	trip := &ttsrTripError{rule: "rule:no-token", detail: "omit " + secret}
	_, _, err := w.handleTTSRTrip(t.Context(), view{}, nil, trip)
	if err == nil || !strings.Contains(failedOutcome(t.Context(), err).failure, "omit {{secret:auth:stub}}") || strings.Contains(err.Error(), secret) {
		t.Fatal("unrecovered trip did not mask the turn failure")
	}
}

func TestTriggerRecoveryMasksJournalReason(t *testing.T) {
	t.Parallel()
	const secret = "synthetic-violet"
	const phrase = "omit " + secret + " here"
	h := newHarness(t, withCatalog(t))
	if err := h.cfg.Auth.SetAPIKey("stub", secret); err != nil {
		t.Fatal(err)
	}
	installTrigger(t, h.home, "no-token", phrase)
	h.model.push(text(phrase), text("clean"))
	thread := h.start()
	h.submit(thread, "explain")
	h.waitIdle(thread)

	events := h.events(thread.ID())
	requireTriggerAnswer(t, events, "clean", 1)
	for _, item := range events {
		action, ok := item.Event.(event.GuardAction)
		if !ok || action.Kind != event.GuardActionStreamRecovery {
			continue
		}
		if strings.Contains(action.Reason, secret) || !strings.Contains(action.Reason, "omit {{secret:auth:stub}} here") {
			t.Fatal("journaled recovery reason did not mask the secret and preserve the surrounding phrase")
		}
	}
}

func TestTriggerIgnoredAfterSideEffect(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	h := newHarness(t, withExtraTool(inBandSideEffectTool{runs: &runs}), withCursor(t, func(c *cursorConn) {
		c.send(&wire.AgentServerMessage{Exec: &wire.ExecServerMessage{
			ID: 1, ExecIDView: []byte("exec-1"),
			Mcp: &wire.McpArgs{NameView: []byte("side_effect"), ToolCallIDView: []byte("call-se")},
		}})
		c.awaitExecReply()
		c.endTurn("visible println")
	}, func(c *cursorConn) { c.endTurn("println") }, func(c *cursorConn) { c.endTurn("recovered") }))
	installTrigger(t, h.home, "no-println", "println")
	thread := h.start()
	h.submit(thread, "run")
	h.waitIdle(thread)
	if runs.Load() != 1 {
		t.Fatalf("edit runs = %d", runs.Load())
	}
	requireTriggerAnswer(t, h.events(thread.ID()), "visible println", 0)
	h.submit(thread, "again")
	h.waitIdle(thread)
	requireTriggerAnswer(t, h.events(thread.ID()), "recovered", 1)
}

func TestTriggerIgnoresReasoningAndToolArgs(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	h := newHarness(t, withApproval(config.ApprovalYolo), withExtraTool(inBandSideEffectTool{runs: &runs}))
	installTrigger(t, h.home, "no-println", "println")
	reasoning := sseEvent("response.reasoning_text.delta", `{"type":"response.reasoning_text.delta","delta":"println"}`)
	h.model.push(response{body: reasoning + sseCalls(call{id: "edit", name: "side_effect", args: `{"text":"println"}`})}, text("edited"), text("println"), text("recovered"))
	thread := h.start()
	h.submit(thread, "edit")
	h.waitIdle(thread)
	if runs.Load() != 1 {
		t.Fatalf("edit runs = %d", runs.Load())
	}
	requireTriggerAnswer(t, h.events(thread.ID()), "edited", 0)
	h.submit(thread, "again")
	h.waitIdle(thread)
	requireTriggerAnswer(t, h.events(thread.ID()), "recovered", 1)
}

func TestTriggerIdentityJournaledAndFiresOncePerThread(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	installTrigger(t, filepath.Join(h.cwd, ".dalgona"), "no-println", "println")
	h.model.push(text("println"), text("clean"), text("println again"))
	thread := h.start()
	h.submit(thread, "first")
	h.waitIdle(thread)
	requireTriggerAnswer(t, h.events(thread.ID()), "clean", 1)
	if err := h.host.Close(); err != nil {
		t.Fatal(err)
	}
	h.host = h.newHost()
	resumed, err := h.host.Resume(t.Context(), thread.ID())
	if err != nil {
		t.Fatal(err)
	}
	h.submit(resumed, "second")
	h.waitIdle(resumed)
	events := h.events(thread.ID())
	requireTriggerAnswer(t, events, "println again", 1)
	for _, item := range events {
		if action, ok := item.Event.(event.GuardAction); ok && action.Kind == event.GuardActionStreamRecovery && action.Rule != "rule:no-println" {
			t.Fatalf("wrong journal identity: %+v", action)
		}
	}
}

func TestUntrustedThreadLoadsHomeTriggersOnly(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	installTrigger(t, filepath.Join(h.cwd, ".dalgona"), "project", "workspace")
	installTrigger(t, h.home, "home", "personal")
	h.model.push(text("workspace"), text("personal"), text("clean"))
	thread, err := h.host.Start(t.Context(), ThreadSpec{UntrustedWorkspace: true})
	if err != nil {
		t.Fatal(err)
	}
	h.submit(thread, "first")
	h.waitIdle(thread)
	requireTriggerAnswer(t, h.events(thread.ID()), "workspace", 0)
	h.submit(thread, "second")
	h.waitIdle(thread)
	requireTriggerAnswer(t, h.events(thread.ID()), "clean", 1)
}

func TestTriggerPhraseChunkInvariant(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(47, 91))
	const phrase = "禁.*phrase"
	for trial := range 500 {
		text := make([]byte, rng.IntN(200)+1)
		for i := range text {
			text[i] = byte(rng.Uint32() & 0xff)
		}
		whole := string(text)
		if trial%2 == 0 {
			at := rng.IntN(len(text))
			whole = whole[:at] + phrase + whole[at:]
		}
		matcher := newPhraseMatcher([]prompt.TriggerRule{{Name: "literal", Phrase: phrase}})
		var trip *ttsrTripError
		for rest := whole; rest != "" && trip == nil; {
			n := min(len(rest), 1+rng.IntN(12))
			trip = matcher.feed(rest[:n])
			rest = rest[n:]
		}
		if (trip != nil) != strings.Contains(whole, phrase) {
			t.Fatalf("trial %d: whole=%q trip=%v", trial, whole, trip)
		}
	}
}
