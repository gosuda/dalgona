package rpcserver

import (
	json "encoding/json/v2"
	"path/filepath"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func raceWindows(left, right func()) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(2)
	for _, run := range []func(){left, right} {
		done.Go(func() {
			ready.Done()
			<-start
			run()
		})
	}
	ready.Wait()
	close(start)
	done.Wait()
}

func TestTwoClientsSameRevisionCommitsOnlyWinner(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	setDefaultSettings(t, r)
	clients := [2]*wireClient{r.connect(), r.connect()}
	for i := range 32 {
		var base [2]settingsReadResult
		for j, c := range clients {
			c.ok("dalgona/settings/read", struct{}{}, &base[j])
		}
		if base[0].Version == "" || base[0].Version != base[1].Version {
			t.Fatalf("different starting revisions: %q, %q", base[0].Version, base[1].Version)
		}
		values := [2]int{11 + i, 60 + i}
		var replies [2]message
		save := func(j int) {
			replies[j] = clients[j].call("config/batchWrite", map[string]any{
				"expectedVersion": base[j].Version, "edits": []any{batchEdit("usage_reserve_pct", values[j])},
			})
		}
		raceWindows(func() { save(0) }, func() { save(1) })
		winner := 0
		if replies[0].Error != nil {
			winner = 1
		}
		loser := replies[1-winner].Error
		if replies[winner].Error != nil || loser == nil || loser.Code != rpc.CodeInvalidRequest {
			t.Fatalf("want one commit and one stale revision, got errors %v, %v", replies[0].Error, replies[1].Error)
		}
		checkWinningSave(t, clients, filepath.Join(r.home, "settings.toml"), replies[winner], values[winner])
	}
}

func checkWinningSave(t *testing.T, clients [2]*wireClient, path string, reply message, value int) {
	t.Helper()
	var saved batchWriteResult
	if err := json.Unmarshal(reply.Result, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Status != "ok" || saved.Version != fileVersion(t, path) {
		t.Fatalf("commit %v does not match file %s", saved, fileVersion(t, path))
	}
	for _, c := range clients {
		var current settingsReadResult
		c.ok("dalgona/settings/read", struct{}{}, &current)
		if current.Version != saved.Version || readSettings(t, c)["usage_reserve_pct"] != float64(value) {
			t.Fatalf("want winning revision %s value %d, got %+v", saved.Version, value, current)
		}
	}
}

func raceJournal(t *testing.T, r *rig, id string) []event.Seqd {
	t.Helper()
	thread, err := r.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	read, err := thread.ReadAfter(0)
	if err != nil {
		t.Fatal(err)
	}
	return read.Events
}

func checkSingleTurn(t *testing.T, c *wireClient, id, turn, status string) {
	t.Helper()
	var read rpc.ThreadReadResponse
	c.ok("thread/read", map[string]any{"threadId": id, "includeTurns": true}, &read)
	turns := read.Thread.Turns
	if read.Thread.ID != id || len(turns) != 1 || turns[0].ID != turn || turns[0].Status != status {
		t.Fatalf("want %s with only %s (%s), got %+v", id, turn, status, read.Thread)
	}
}

func TestTwoClientsOpposingApprovalAnswersSettleOnce(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	a, b := r.connect(), r.connect()
	for range 12 {
		id := startThread(t, r, a, nil)
		b.ok("thread/resume", map[string]string{"threadId": id}, nil)
		r.llm.push(llmReply{body: sseCall("race-call", "exec", `{"command":"echo accepted"}`)})
		turn := startTurn(t, a, id, "run")
		left, right := awaitServerRequest(t, a), awaitServerRequest(t, b)
		if approvalRequestID(t, left) != approvalRequestID(t, right) {
			t.Fatalf("clients saw different approval requests: %s, %s", approvalRequestID(t, left), approvalRequestID(t, right))
		}
		raceWindows(func() { a.respond(left.ID, `{"decision":"accept"}`) }, func() { b.respond(right.ID, `{"decision":"decline"}`) })
		checkRaceDecision(t, r, [2]*wireClient{a, b}, raceApproval{id, turn, approvalRequestID(t, left), "decline"})
	}
}

func TestTwoClientsInterruptAndApprovalSettleOnce(t *testing.T) {
	for range 12 {
		t.Run("interrupt", func(t *testing.T) {
			r := newRig(t, config.ApprovalAsk)
			a, b, id := openApprovalInTwoWindows(t, r)
			gate := make(chan struct{})
			defer close(gate)
			r.llm.push(llmReply{body: sseCall("race-call", "exec", `{"command":"echo accepted"}`)}, llmReply{gate: gate, body: sseText("held")})
			turn := startTurn(t, a, id, "run")
			left, right := awaitServerRequest(t, a), awaitServerRequest(t, b)
			var interrupted message
			raceWindows(func() { a.respond(left.ID, `{"decision":"accept"}`) }, func() {
				interrupted = b.call("turn/interrupt", map[string]string{"threadId": id, "turnId": turn})
			})
			if interrupted.Error != nil || approvalRequestID(t, right) != approvalRequestID(t, left) {
				t.Fatalf("interrupt failed or clients saw different requests: %v, %s, %s", interrupted.Error, left.ID, right.ID)
			}
			checkRaceDecision(t, r, [2]*wireClient{a, b}, raceApproval{id, turn, approvalRequestID(t, left), "cancel"})
		})
	}
}

type raceApproval struct{ thread, turn, request, alternative string }

func checkRaceDecision(t *testing.T, r *rig, clients [2]*wireClient, race raceApproval) {
	t.Helper()
	streams := [2][]message{clients[0].collect(), clients[1].collect()}
	var decisions []string
	for _, record := range raceJournal(t, r, race.thread) {
		if resolved, ok := record.Event.(event.ApprovalResolved); ok && resolved.RequestID == race.request {
			decisions = append(decisions, resolved.Decision)
		}
	}
	if len(decisions) != 1 || (decisions[0] != "accept" && decisions[0] != race.alternative) {
		t.Fatalf("want one accept or %s for %s, journal has %v", race.alternative, race.request, decisions)
	}
	want := map[string]string{"accept": "answered", "decline": "declined", "cancel": "interrupted"}[decisions[0]]
	status := rpc.StatusCompleted
	if race.alternative == "cancel" {
		status = "interrupted"
	}
	for i, stream := range streams {
		checkRaceStream(t, stream, race, want)
		checkSingleTurn(t, clients[i], race.thread, race.turn, status)
	}
}

func checkRaceStream(t *testing.T, stream []message, race raceApproval, want string) {
	t.Helper()
	var got []string
	for _, note := range stream {
		if note.Method == "serverRequest/resolved" && fieldOf(t, note.Params, "requestId") == race.request {
			got = append(got, fieldOf(t, note.Params, "resolution"))
		}
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("request %s: want one %s, got %v", race.request, want, got)
	}
	if race.alternative == "decline" {
		log := readTurn(t, stream)
		item := findItem(log.completed, "race-call")
		if item.Status != map[string]string{"answered": rpc.StatusCompleted, "declined": rpc.StatusDeclined}[want] {
			t.Fatalf("%s resolution but command status %q", want, item.Status)
		}
	}
}

func TestTwoClientsStartAndClearSerializeAtIdleBoundary(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	a, b := r.connect(), r.connect()
	for range 16 {
		id := startThread(t, r, a, nil)
		b.ok("thread/resume", map[string]string{"threadId": id}, nil)
		gate := make(chan struct{})
		r.llm.push(llmReply{body: sseText("held"), gate: gate})
		var sent, reset message
		raceWindows(func() { sent = a.call("turn/start", prompt(id, "new")) }, func() {
			reset = b.call("thread/clear", map[string]string{"threadId": id})
		})
		held := b.call("thread/clear", map[string]string{"threadId": id})
		close(gate)
		if held.Error == nil || held.Error.Code != rpc.CodeInvalidRequest {
			t.Fatalf("clear while turn is running: want invalid request, got %v", held.Error)
		}
		if sent.Error != nil || reset.Error != nil && reset.Error.Code != rpc.CodeInvalidRequest {
			t.Fatalf("start %v, clear %v", sent.Error, reset.Error)
		}
		turn := fieldOf(t, sent.Result, "turn", "id")
		for _, c := range []*wireClient{a, b} {
			c.collect()
			checkSingleTurn(t, c, id, turn, rpc.StatusCompleted)
		}
		checkClearOrder(t, raceJournal(t, r, id), reset.Error == nil)
	}
}

func checkClearOrder(t *testing.T, records []event.Seqd, accepted bool) {
	t.Helper()
	starts, clears := 0, 0
	for _, record := range records {
		switch e := record.Event.(type) {
		case event.TurnStarted:
			starts++
		case event.Compaction:
			if starts != 0 || e.Method != event.CompactionClear {
				t.Fatalf("unexpected reset after %d starts: %+v", starts, e)
			}
			clears++
		}
	}
	if starts != 1 || clears > 1 || (clears == 1) != accepted {
		t.Fatalf("accepted clear = %v, journal has %d clears and %d starts", accepted, clears, starts)
	}
}

func TestTwoClientsClosingOnePreservesOtherHistory(t *testing.T) {
	for range 12 {
		t.Run("disconnect", func(t *testing.T) {
			r := newRig(t, config.ApprovalAuto)
			a, b, id := openApprovalInTwoWindows(t, r)
			turn := startTurn(t, a, id, "preserve")
			a.collect()
			b.collect()
			var closeErr error
			var result message
			raceWindows(func() { closeErr = a.conn.Close() }, func() {
				result = b.call("thread/read", map[string]any{"threadId": id, "includeTurns": true})
			})
			if closeErr != nil || result.Error != nil || fieldOf(t, result.Result, "thread", "id") != id {
				t.Fatalf("close %v, concurrent read %v %s", closeErr, result.Error, result.Result)
			}
			var read rpc.ThreadReadResponse
			if err := json.Unmarshal(result.Result, &read); err != nil || len(read.Thread.Turns) != 1 || read.Thread.Turns[0].ID != turn {
				t.Fatalf("concurrent read lost turn %s: %v %s", turn, err, result.Result)
			}
			checkSingleTurn(t, b, id, turn, rpc.StatusCompleted)
			checkSingleTurn(t, r.connect(), id, turn, rpc.StatusCompleted)
			checkClearOrder(t, raceJournal(t, r, id), false)
		})
	}
}
