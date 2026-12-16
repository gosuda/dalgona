package rpcserver

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	"github.com/gosuda/dalgona/internal/dal/tool/exec"
)

type rawWindow struct {
	t        *testing.T
	link     *memLink
	requests chan message
	warnings chan message
	resolved chan jsontext.Value
}

func openRawWindow(t *testing.T, link *memLink) *rawWindow {
	t.Helper()
	w := &rawWindow{t: t, link: link, requests: make(chan message, 4), warnings: make(chan message, 4), resolved: make(chan jsontext.Value, 4)}
	go w.read()
	return w
}

func (w *rawWindow) read() {
	scanner := bufio.NewScanner(w.link)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		var m message
		if err := json.Unmarshal(bytes.Clone(scanner.Bytes()), &m); err != nil {
			w.t.Errorf("undecodable line %s: %v", scanner.Bytes(), err)
			continue
		}
		switch m.Method {
		case methodRequestUserInput:
			w.requests <- m
		case "warning":
			w.warnings <- m
		case "serverRequest/resolved":
			w.resolved <- m.Params
		}
	}
	if err := scanner.Err(); err != nil {
		w.t.Errorf("read question stream: %v", err)
	}
}

func (w *rawWindow) respond(id jsontext.Value, result string) {
	w.t.Helper()
	if _, err := w.link.Write([]byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + result + "}\n")); err != nil {
		w.t.Fatal(err)
	}
}

type rejectedQuestion struct {
	window  *rawWindow
	request message
	results <-chan askOutcome
}

func rejectAnswerAtFourMinutes(t *testing.T, r *rig) rejectedQuestion {
	t.Helper()
	ctx, thread := startWindowThread(t, r)
	serverEnd, clientEnd := memPipe()
	served := serveBubbleWindow(t, ctx, r, thread, serverEnd)
	t.Cleanup(func() { _ = served.conn.Close() })
	window := openRawWindow(t, clientEnd)
	results := askInBackground(ctx, thread)
	request := <-window.requests
	time.Sleep(4 * time.Minute)
	window.respond(request.ID, overLimitAnswer())
	synctest.Wait()
	select {
	case warning := <-window.warnings:
		if got, want := fieldOf(t, warning.Params, "requestId"), strings.Trim(string(request.ID), `"`); got != want {
			t.Fatalf("correction warning names request %q, want %q", got, want)
		}
		if got := fieldOf(t, warning.Params, "reason"); got != "text_too_large" {
			t.Fatalf("correction warning reason = %q, want text_too_large", got)
		}
	default:
		t.Fatal("the over-limit answer gave no correction warning")
	}
	q := rejectedQuestion{window: window, request: request, results: results}
	requireStillOpen(t, q, "after the rejected answer")
	return q
}

func requireStillOpen(t *testing.T, q rejectedQuestion, when string) {
	t.Helper()
	synctest.Wait()
	select {
	case outcome := <-q.results:
		t.Fatalf("%s the question ended with %+v", when, outcome)
	case resolution := <-q.window.resolved:
		t.Fatalf("%s the window received resolution %q", when, resolution)
	default:
	}
}

func requireOutcome(t *testing.T, q rejectedQuestion, outcome asktool.Outcome, resolution string) asktool.Reply {
	t.Helper()
	synctest.Wait()
	select {
	case result := <-q.results:
		if result.err != nil || result.reply.Outcome != outcome {
			t.Fatalf("question ended with %+v, want outcome %v", result, outcome)
		}
		if got := fieldOf(t, <-q.window.resolved, "resolution"); got != resolution {
			t.Fatalf("resolution = %q, want %q", got, resolution)
		}
		return result.reply
	default:
		t.Fatalf("the question is still open, want outcome %v", outcome)
	}
	return asktool.Reply{}
}

func TestServeQuestionRejectedAnswerKeepsTheOriginalDeadline(t *testing.T) {
	t.Run("the question times out five minutes after its offer", func(t *testing.T) {
		r := prepareDalgonaRig(t, exec.New())
		synctest.Test(t, func(t *testing.T) {
			r.t = t
			r.openHost()
			q := rejectAnswerAtFourMinutes(t, r)
			time.Sleep(time.Minute - time.Nanosecond)
			requireStillOpen(t, q, "one tick before five minutes")
			time.Sleep(time.Nanosecond)
			requireOutcome(t, q, asktool.OutcomeTimedOut, "timedOut")
		})
	})
	t.Run("a correction at 4m59s answers the question", func(t *testing.T) {
		r := prepareDalgonaRig(t, exec.New())
		synctest.Test(t, func(t *testing.T) {
			r.t = t
			r.openHost()
			q := rejectAnswerAtFourMinutes(t, r)
			time.Sleep(59 * time.Second)
			q.window.respond(q.request.ID, `{"answers":{"q1":{"answers":["Postgres"]}}}`)
			reply := requireOutcome(t, q, asktool.OutcomeAnswered, "answered")
			if len(reply.Answers) != 1 || len(reply.Answers[0]) != 1 || reply.Answers[0][0] != "Postgres" {
				t.Fatalf("reply = %+v, want the corrected answer Postgres", reply)
			}
			time.Sleep(time.Minute)
			requireNoSecondResolution(t, q)
		})
	})
}

func requireNoSecondResolution(t *testing.T, q rejectedQuestion) {
	t.Helper()
	synctest.Wait()
	select {
	case resolution := <-q.window.resolved:
		t.Fatalf("the answered question resolved again with %q at the old deadline", resolution)
	default:
	}
}
