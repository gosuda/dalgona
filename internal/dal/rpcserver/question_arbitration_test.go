package rpcserver

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"maps"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/tool/exec"
)

const structuredInit = `{"capabilities":{"structuredAsk":true}}`

func askSubscriber(t *testing.T, r *rig, thread *agent.Thread, initialize string) *rawWindow {
	t.Helper()
	serverEnd, clientEnd := memPipe()
	served := serveBubbleWindow(t, t.Context(), r, thread, serverEnd)
	served.watch.tracker.beginTurn(event.TurnStarted{TurnID: "turn"})
	t.Cleanup(func() { _ = served.conn.Close() })
	if _, err := served.server.negotiate(t.Context(), []byte(initialize)); err != nil {
		t.Fatal(err)
	}
	return openRawWindow(t, clientEnd)
}

func (w *rawWindow) offer() (jsontext.Value, rpc.ToolRequestUserInputParams) {
	w.t.Helper()
	synctest.Wait()
	if len(w.requests) != 1 {
		w.t.Fatalf("received %d offers, want one", len(w.requests))
	}
	request := <-w.requests
	params, err := rpc.DecodeInputOffer(request.Params)
	if err != nil {
		w.t.Fatal(err)
	}
	return request.ID, params
}

func (w *rawWindow) requireClosure(threadID string, id jsontext.Value, resolution string) {
	w.t.Helper()
	if len(w.resolved) != 1 || len(w.warnings) != 0 || len(w.requests) != 0 {
		w.t.Fatalf("resolutions: %d, extra warnings: %d, extra offers: %d", len(w.resolved), len(w.warnings), len(w.requests))
	}
	var got map[string]string
	if err := json.Unmarshal(<-w.resolved, &got); err != nil {
		w.t.Fatal(err)
	}
	want := map[string]string{"threadId": threadID, "requestId": strings.Trim(string(id), `"`), "resolution": resolution}
	if !maps.Equal(got, want) {
		w.t.Fatalf("public resolution = %v, want only %v", got, want)
	}
}

func requireToolDecision(t *testing.T, done <-chan toolOutcome, want modelDecisions) {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-done:
		if got.err != nil || !got.result.OK {
			t.Fatalf("ask failed: %+v", got)
		}
		checkModelDecisions(t, got.result.Output, want)
	default:
		t.Fatal("ask did not resolve")
	}
}

func TestStructuredAskMixedSubscribers(t *testing.T) {
	r := prepareDalgonaRig(t, exec.New())
	synctest.Test(t, func(t *testing.T) {
		r.t = t
		r.openHost()
		ctx, thread := startWindowThread(t, r)
		basic := askSubscriber(t, r, thread, "{}")
		typed := askSubscriber(t, r, thread, structuredInit)
		ordinary := startAskTool(ctx, thread, jsontext.Value(questionArgs))
		id, plain := basic.offer()
		peerID, structured := typed.offer()
		if !bytes.Equal(id, peerID) || plain.Questions[0].Default != nil || structured.Questions[0].Default == nil {
			t.Fatal("ordinary choice did not reach both windows in their negotiated formats")
		}
		basic.respond(id, `{"answers":{"q1":{"answers":["SQLite"]}}}`)
		requireToolDecision(t, ordinary, modelDecisions{Outcome: "answered", Answers: map[string]modelDecision{"q1": {Selected: []string{"SQLite"}}}})
		basic.requireClosure(thread.ID(), id, "answered")
		typed.requireClosure(thread.ID(), id, "answered")

		args := jsontext.Value(`{"questions":[{"header":"Theme","question":"Which theme?","options":[{"label":"Light","description":"Daylight"},{"label":"Dark","description":"Night","recommended":true}]}]}`)
		pending := startAskTool(ctx, thread, args)
		id, _ = typed.offer()
		basic.respond(id, `{"answers":{"q1":{"answers":["Dark"]}}}`)
		synctest.Wait()
		if len(basic.requests) != 0 || openQuestions(t, thread) != 1 {
			t.Fatal("basic subscriber received or answered a choice with a recommendation")
		}
		typed.respond(id, `{"answers":{"q1":{"picks":["o1"]}}}`)
		requireToolDecision(t, pending, modelDecisions{Outcome: "answered", Answers: map[string]modelDecision{"q1": {Selected: []string{"Light"}}}})
		basic.requireClosure(thread.ID(), id, "answered")
		typed.requireClosure(thread.ID(), id, "answered")
	})
}

type askRace struct {
	order, resolution string
	want              modelDecisions
}

func TestStructuredAskCorrectionArbitration(t *testing.T) {
	fixture, err := os.ReadFile("../tool/ask/testdata/transitions/correction.json")
	if err != nil {
		t.Fatal(err)
	}
	var inputs map[string]jsontext.Value
	if err := json.Unmarshal(fixture, &inputs); err != nil {
		t.Fatal(err)
	}
	corrected := modelDecisions{Outcome: "answered", Answers: map[string]modelDecision{"q1": {Text: "3.0", Note: "private-correction"}, "q2": {Status: "skipped"}}}
	peer := modelDecisions{Outcome: "answered", Answers: map[string]modelDecision{"q1": {Text: "4"}, "q2": {Selected: []string{"Memory"}, OptionNotes: []labelNote{{"Memory", "private-peer"}}}}}
	expired := modelDecisions{Outcome: "timed_out", Defaults: map[string]modelDecision{"q1": {Text: "7.0"}, "q2": {Status: "no answer"}}}
	for _, tc := range []askRace{
		{"correction peer expiry", "answered", corrected},
		{"correction expiry peer", "answered", corrected},
		{"peer correction expiry", "answered", peer},
		{"peer expiry correction", "answered", peer},
		{"expiry correction peer", "timedOut", expired},
		{"expiry peer correction", "timedOut", expired},
	} {
		t.Run(tc.order, func(t *testing.T) {
			r := prepareDalgonaRig(t, exec.New())
			synctest.Test(t, func(t *testing.T) { runAskRace(t, r, inputs, tc) })
		})
	}
}

func runAskRace(t *testing.T, r *rig, inputs map[string]jsontext.Value, tc askRace) {
	t.Helper()
	r.t = t
	r.openHost()
	ctx, thread := startWindowThread(t, r)
	first := askSubscriber(t, r, thread, structuredInit)
	second := askSubscriber(t, r, thread, structuredInit)
	before, _, err := thread.Records()
	if err != nil {
		t.Fatal(err)
	}
	done := startAskTool(ctx, thread, inputs["arguments"])
	id := rejectStructuredDraft(t, first, second, inputs["invalid"])
	for step := range strings.FieldsSeq(tc.order) {
		switch step {
		case "expiry":
			time.Sleep(time.Nanosecond)
		case "correction":
			first.respond(id, string(inputs[step]))
		case "peer":
			second.respond(id, string(inputs[step]))
		}
		synctest.Wait()
		if openQuestions(t, thread) != 0 {
			t.Fatalf("question still pending after %s", step)
		}
	}
	requireToolDecision(t, done, tc.want)
	first.requireClosure(thread.ID(), id, tc.resolution)
	second.requireClosure(thread.ID(), id, tc.resolution)
	after, _, err := thread.Records()
	if err != nil || len(after) != len(before) {
		t.Fatalf("private decision changed journal: %d to %d records, err %v", len(before), len(after), err)
	}
}

func rejectStructuredDraft(t *testing.T, first, second *rawWindow, invalid jsontext.Value) jsontext.Value {
	t.Helper()
	id, offer := first.offer()
	otherID, peer := second.offer()
	if !bytes.Equal(id, otherID) || offer.ExpiresAt != peer.ExpiresAt || offer.ExpiresAt != time.Now().Add(5*time.Minute).UnixMilli() {
		t.Fatal("windows did not share the original request and deadline")
	}
	synctest.Sleep(4 * time.Minute)
	first.respond(id, string(invalid))
	synctest.Wait()
	requirePrivateCorrection(t, first, second, id)
	synctest.Sleep(time.Minute - time.Nanosecond)
	if len(first.resolved) != 0 || len(second.resolved) != 0 {
		t.Fatal("rejected draft resolved before the original deadline")
	}
	return id
}

func requirePrivateCorrection(t *testing.T, first, second *rawWindow, id jsontext.Value) {
	t.Helper()
	if len(first.warnings) != 1 || len(second.warnings) != 0 {
		t.Fatal("correction did not reach only its sender")
	}
	warning := (<-first.warnings).Params
	if fieldOf(t, warning, "requestId") != strings.Trim(string(id), `"`) || fieldOf(t, warning, "field") != "answers.q1.text" || bytes.Contains(warning, []byte("private-")) {
		t.Fatalf("incorrect or disclosing warning: %s", warning)
	}
}
