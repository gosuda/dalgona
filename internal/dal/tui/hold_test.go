package tui

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestQueueFollowupHoldsQueueAfterInterruptedTurn(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m.thread.state = stateInterrupted
	m.queue = queued("held")
	m.input.composer.SetValue("new text")
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if len(caller.calls) != 0 {
		t.Fatalf("alt+enter released held queue after interrupt: %#v", caller.calls)
	}
	if len(m.queue) != 2 || m.queue[0].text != "held" {
		t.Fatalf("followups = %q, want held first", queuedTexts(m.queue))
	}
	if m.thread.state != stateInterrupted {
		t.Fatalf("alt+enter changed state to %q", m.thread.state)
	}
}

func TestUnknownTurnHoldsFollowupsUntilEmptyEnter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, params string }{
		{"missing", `{"threadId":"t1","turn":{"id":"turn-1","items":[]}}`},
		{"unrecognized", `{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"future"}}`},
		{"thread idle", `{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"idle"}}`},
		{"nonterminal", `{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := new(deliveryCaller)
				m := finishWithQueuedDrafts(t, client, tc.params)
				assertContains(t, m.View().WindowTitle, "Unknown")
				m = deliverEvent(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":3}`)))
				assertContains(t, m.View().WindowTitle, "Unknown")
				m = deliverEvent(t, typeText(t, m, "third"), press(tea.KeyEnter, tea.ModAlt, ""))
				requireHeldDrafts(t, client, m)
				m = deliverEvent(t, m, press(tea.KeyEnter, 0, ""))
				requireFirstDelivery(t, client, m, []string{"second", "third"})
			})
		})
	}
}

func TestCompletedTurnStartsOneFollowup(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := new(deliveryCaller)
		m := finishWithQueuedDrafts(t, client, `{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)
		requireFirstDelivery(t, client, m, []string{"second"})
	})
}

func finishWithQueuedDrafts(t *testing.T, client *deliveryCaller, params string) model {
	t.Helper()
	m := panelPicker(t, client)
	m, start := drive(t, typeText(t, m, "active"), press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, start, "missing initial turn")
	for _, draft := range []string{"first", "second"} {
		m = deliverEvent(t, typeText(t, m, draft), press(tea.KeyEnter, tea.ModAlt, ""))
	}
	return deliverEvent(t, m, newNotification("turn/completed", []byte(params)))
}

func deliverEvent(t *testing.T, m model, msg tea.Msg) model {
	t.Helper()
	m, cmd := drive(t, m, msg)
	return runResults(t, m, cmd)
}

func requireHeldDrafts(t *testing.T, client *deliveryCaller, m model) {
	t.Helper()
	if got := startedDrafts(t, client); !slices.Equal(got, []string{"t1:active"}) {
		t.Fatalf("deliveries before empty Enter = %q, want only active", got)
	}
	if got := queuedTexts(m.queue); !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Fatalf("held drafts = %q, want first, second, third", got)
	}
}

func requireFirstDelivery(t *testing.T, client *deliveryCaller, m model, wantQueue []string) {
	t.Helper()
	if got := startedDrafts(t, client); !slices.Equal(got, []string{"t1:active", "t1:first"}) {
		t.Fatalf("deliveries = %q, want active then first", got)
	}
	if got := queuedTexts(m.queue); !slices.Equal(got, wantQueue) {
		t.Fatalf("remaining drafts = %q, want %q", got, wantQueue)
	}
}

func TestThreadStatusDistinguishesMissingFromNotLoaded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ params, word string }{
		{`{"threadId":"t1"}`, "Unknown"},
		{`{"threadId":"t1","status":{"type":"notLoaded"}}`, "Ready"},
		{`{"threadId":"t1","status":{"type":"future"}}`, "Unknown"},
		{`{"threadId":"t1","status":{"type":"idle"}}`, "Ready"},
	} {
		m := panelPicker(t, new(fakeCaller))
		m, _ = drive(t, m, newNotification("thread/status/changed", []byte(tc.params)))
		assertContains(t, m.View().WindowTitle, tc.word)
		m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":2}`)))
		assertContains(t, m.View().WindowTitle, "Ready")
	}
}

func TestResumingAnIdleThreadDoesNotCertifyAnUnknownTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ status, word string }{
		{"", "Unknown"}, {"idle", "Unknown"}, {"future", "Unknown"}, {"completed", "Done"},
	} {
		m := panelPicker(t, new(fakeCaller))
		thread := rpc.Thread{
			ID: "restored", Status: rpc.ThreadStatus{Type: "idle"},
			Turns: []rpc.Turn{{ID: "prior", Status: tc.status}},
		}
		snapshot := &resumedThread{ThreadReadResponse: rpc.ThreadReadResponse{Thread: thread}}
		m, _ = drive(t, m, resultMsg{op: "resumed", value: snapshot})
		assertContains(t, m.View().WindowTitle, tc.word)
	}
}

func TestThreadHintsCannotReleaseAQueueDuringAnOpenTurn(t *testing.T) {
	t.Parallel()
	active := rpc.Turn{ID: "active", Status: rpc.StatusInProgress}
	for _, origin := range []struct {
		name  string
		turns []rpc.Turn
	}{
		{"started", nil},
		{"resumed", []rpc.Turn{active}},
		{"resumed before a completed sibling", []rpc.Turn{active, {ID: "sibling", Status: rpc.StatusCompleted}}},
		{"resumed after a completed sibling", []rpc.Turn{{ID: "sibling", Status: rpc.StatusCompleted}, active}},
		{"resumed after an unnamed sibling", []rpc.Turn{{Status: rpc.StatusCompleted}, active}},
	} {
		t.Run(origin.name, func(t *testing.T) {
			t.Parallel()
			client := new(deliveryCaller)
			m := panelPicker(t, client)
			if origin.turns == nil {
				m = deliverEvent(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"active","items":[],"status":"inProgress"}}`)))
			} else {
				thread := rpc.Thread{ID: "t1", Status: rpc.ThreadStatus{Type: "idle"}, Turns: origin.turns}
				snapshot := &resumedThread{ThreadReadResponse: rpc.ThreadReadResponse{Thread: thread}}
				m = deliverEvent(t, m, resultMsg{op: "resumed", value: snapshot})
			}
			checkIdleWithoutCompletion(t, m, client)
		})
	}
}

func checkIdleWithoutCompletion(t *testing.T, m model, client *deliveryCaller) {
	t.Helper()
	assertContains(t, m.View().WindowTitle, "Working")
	m = deliverEvent(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"","items":[],"status":"completed"}}`)))
	assertContains(t, m.notice, "protocol error in turn/completed", "turn ID")
	m = deliverEvent(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"","items":[],"status":"inProgress"}}`)))
	assertContains(t, m.notice, "protocol error in turn/started", "turn ID")
	for _, status := range []string{"", "future"} {
		m = deliverEvent(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"`+status+`"}}`)))
		assertContains(t, m.View().WindowTitle, "Working")
	}
	m = deliverEvent(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"}}`)))
	assertContains(t, m.View().WindowTitle, "Unknown")
	requireElapsed(t, m, "", "idle without a turn outcome")
	m = deliverEvent(t, typeText(t, m, "later"), press(tea.KeyEnter, tea.ModAlt, ""))
	if got := startedDrafts(t, client); len(got) != 0 || !slices.Equal(queuedTexts(m.queue), []string{"later"}) {
		t.Fatalf("open turn allowed premature delivery: sent %v, remaining %v", got, queuedTexts(m.queue))
	}
	m = deliverEvent(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"active","items":[],"status":"completed"}}`)))
	if got := startedDrafts(t, client); !slices.Equal(got, []string{"t1:later"}) || len(m.queue) != 0 {
		t.Fatalf("confirmed outcome did not release just the held draft: %v", got)
	}
}

func TestUnidentifiedCompletionCannotReleaseAPendingSend(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := new(deliveryCaller)
		m := panelPicker(t, client)
		clock := &elapsedClock{now: time.Now()}
		m.conn.clock = func() time.Time { return clock.now }
		m, start := drive(t, typeText(t, m, "active"), press(tea.KeyEnter, 0, ""))
		clock.advance(40 * time.Millisecond)
		m = deliverEvent(t, typeText(t, m, "first"), press(tea.KeyEnter, tea.ModAlt, ""))
		for _, params := range []string{
			`{"threadId":"t1","turn":{"items":[],"status":"completed"}}`,
			`{"threadId":"t1","turn":{"id":"","items":[],"status":"completed"}}`,
		} {
			m = deliverEvent(t, m, newNotification("turn/completed", []byte(params)))
			if sent := startedDrafts(t, client); len(sent) != 0 {
				t.Fatalf("unidentified completion released queued work: %q", sent)
			}
			assertContains(t, m.notice, "protocol error in turn/completed", "turn ID")
			assertContains(t, m.View().WindowTitle, "Working")
		}
		m = deliverEvent(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"items":[],"status":"inProgress"}}`)))
		assertContains(t, m.notice, "protocol error in turn/started", "turn ID")
		m = deliverEvent(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"}}`)))
		assertContains(t, m.View().WindowTitle, "Working")
		requireElapsed(t, m, "40 ms", "the previous turn's idle before the start reply")
		m = runResults(t, m, start)
		completed := newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`))
		m = deliverEvent(t, m, completed)
		m = deliverEvent(t, m, completed)
		requireFirstDelivery(t, client, m, nil)
	})
}
