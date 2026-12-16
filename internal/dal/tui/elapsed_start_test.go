package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

type elapsedClock struct {
	now time.Time
}

func (c *elapsedClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func elapsedField(m model) string {
	return strings.TrimSpace(stripANSI(m.liveElapsed()))
}

func requireElapsed(t *testing.T, m model, want, step string) {
	t.Helper()
	if got := elapsedField(m); got != want {
		t.Fatalf("%s: elapsed field = %q, want %q", step, got, want)
	}
}

func turnStartedAt(turn string, at time.Time) notificationMsg {
	return newNotification("turn/started", fmt.Appendf(nil, `{"threadId":"t1","turn":{"id":%q,"items":[],"status":"inProgress","startedAt":%d}}`, turn, at.Unix()))
}

func turnCompletedMsg() notificationMsg {
	return newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`))
}

func elapsedModel(t *testing.T) (model, *elapsedClock) {
	t.Helper()
	clock := &elapsedClock{now: time.Date(2026, 11, 12, 10, 0, 0, 700*int(time.Millisecond), time.UTC)}
	m := newTestModel(new(numberedTurns), Options{})
	m.conn.clock = func() time.Time { return clock.now }
	m.thread.id = "t1"
	m.screen.width = 80
	m.input.composer.SetWidth(80)
	return m, clock
}

func sendTyped(t *testing.T, m model, text string) model {
	t.Helper()
	m = typeText(t, m, text)
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if command == nil {
		t.Fatalf("Enter on %q sent nothing", text)
	}
	m, _ = drive(t, m, command())
	return m
}

func TestElapsedOfSentTurnStartsAtZeroDespiteWholeSecondStart(t *testing.T) {
	t.Parallel()
	m, clock := elapsedModel(t)
	m = sendTyped(t, m, "a")
	requireElapsed(t, m, "0 ms", "after Enter")
	clock.advance(30 * time.Millisecond)
	m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
	requireElapsed(t, m, "30 ms", "after a turn/started with a whole-second startedAt")
	clock.advance(970 * time.Millisecond)
	requireElapsed(t, m, "1s", "one second after Enter")
}

func TestElapsedOfNextTurnDropsPreviousTurnStart(t *testing.T) {
	t.Parallel()
	m, clock := elapsedModel(t)
	m = sendTyped(t, m, "a")
	m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
	clock.advance(5 * time.Second)
	requireElapsed(t, m, "5s", "first turn")
	m, _ = drive(t, m, turnCompletedMsg())
	requireElapsed(t, m, "", "after completing the first turn")
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "Done") {
		t.Fatalf("after completing the first turn: live row = %q, want it to contain %q", got, "Done")
	}
	clock.advance(time.Second)
	m = sendTyped(t, m, "b")
	requireElapsed(t, m, "0 ms", "first frame of the second turn")
	clock.advance(79 * time.Millisecond)
	m, _ = drive(t, m, turnStartedAt("turn-2", clock.now))
	requireElapsed(t, m, "79 ms", "second turn after its turn/started")
}

func TestZeroDurationCompletionKeepsDone(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		started bool
	}{
		{name: "with an observed start", started: true},
		{name: "without an observed start", started: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, clock := elapsedModel(t)
			m = playTerminal(m)
			if tc.started {
				m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
			}
			m, _ = drive(t, m, turnCompletedMsg())
			m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"},"seq":3}`)))
			requireIdleOutcome(t, &m, "Done")
			m.setThread("t2")
			requireIdleOutcome(t, &m, "Ready")
		})
	}
}

func requireIdleOutcome(t *testing.T, m *model, word string) {
	t.Helper()
	label := strings.TrimSpace(stripANSI(m.liveTag()))
	title := m.View().WindowTitle
	pair := map[string]string{"Done": "+ Done", "Ready": ": Ready"}[word]
	if label != pair || !strings.HasSuffix(title, " · "+word) || !strings.Contains(stripANSI(m.liveRow()), pair) {
		t.Fatalf("live state %q and title %q, want %q", label, title, pair)
	}
}

func TestElapsedOfQueuedFollowupStartsAtZero(t *testing.T) {
	t.Parallel()
	m, clock := elapsedModel(t)
	m = sendTyped(t, m, "a")
	m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
	m = typeText(t, m, "b")
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if len(m.queue) != 1 {
		t.Fatalf("queue holds %d follow-ups, want 1", len(m.queue))
	}
	clock.advance(5 * time.Second)
	m, command := drive(t, m, turnCompletedMsg())
	if !m.turnLive() {
		t.Fatal("the queued follow-up did not start a turn")
	}
	requireElapsed(t, m, "0 ms", "first frame of the queued follow-up")
	if command != nil {
		m, _ = drive(t, m, command())
	}
	clock.advance(40 * time.Millisecond)
	m, _ = drive(t, m, turnStartedAt("turn-2", clock.now))
	requireElapsed(t, m, "40 ms", "queued follow-up after its turn/started")
}

func TestElapsedAfterFailedSendStartsAtTurnStarted(t *testing.T) {
	t.Parallel()
	m, clock := elapsedModel(t)
	m = typeText(t, m, "a")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, resultMsg{op: "send", text: "a", err: errors.New("broken pipe")})
	clock.advance(3 * time.Second)
	m, _ = drive(t, m, turnStartedAt("turn-9", clock.now))
	requireElapsed(t, m, "0 ms", "turn/started after a failed send")
}

func TestElapsedOfUnsentTurnDropsPreviousTurnStart(t *testing.T) {
	t.Parallel()
	m, clock := elapsedModel(t)
	m = sendTyped(t, m, "a")
	m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
	clock.advance(5 * time.Second)
	m, _ = drive(t, m, turnCompletedMsg())
	clock.advance(4 * time.Second)
	m, _ = drive(t, m, turnStartedAt("turn-2", clock.now))
	requireElapsed(t, m, "0 ms", "turn/started of a turn this client did not send")
}

func TestElapsedOfUnsentTurnStartsAtZeroAfterTurnEndsWithoutCompletion(t *testing.T) {
	t.Parallel()
	ends := map[string]notificationMsg{
		"idle status":        newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"idle"}}`)),
		"systemError status": newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"systemError"}}`)),
		"error":              newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"boom"}}`)),
		"completion of a turn that never started": turnCompletedMsg(),
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, clock := elapsedModel(t)
			m = sendTyped(t, m, "a")
			if name != "completion of a turn that never started" {
				m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
			}
			clock.advance(5 * time.Second)
			m, _ = drive(t, m, end)
			if m.turnLive() {
				t.Fatalf("the turn is still live after %s", name)
			}
			clock.advance(4 * time.Second)
			m, _ = drive(t, m, turnStartedAt("turn-2", clock.now))
			requireElapsed(t, m, "0 ms", "turn/started of a turn this client did not send after "+name)
		})
	}
}

func TestElapsedKeepsCountingOnARepeatedTurnStarted(t *testing.T) {
	t.Parallel()
	m, clock := elapsedModel(t)
	m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
	clock.advance(3 * time.Second)
	m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
	requireElapsed(t, m, "3s", "a repeated turn/started of the running turn")
}

func TestElapsedOfSentTurnCountsFromEnterWhenTurnStartedPrecedesTheReply(t *testing.T) {
	t.Parallel()
	m, clock := elapsedModel(t)
	m = typeText(t, m, "a")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if command == nil {
		t.Fatal("Enter sent nothing")
	}
	clock.advance(30 * time.Millisecond)
	m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
	requireElapsed(t, m, "30 ms", "turn/started before the turn/start reply")
}

func TestElapsedHidesPreviousTurnAgeWhenAThreadStatusMakesTheTurnLive(t *testing.T) {
	t.Parallel()
	active := newNotification("thread/status/changed", []byte(`{"threadId":"t1","status":{"type":"active","activeFlags":[]}}`))
	ends := map[string]func(t *testing.T, m model, clock *elapsedClock) model{
		"a completed turn": func(t *testing.T, m model, clock *elapsedClock) model {
			m = sendTyped(t, m, "a")
			m, _ = drive(t, m, turnStartedAt("turn-1", clock.now))
			clock.advance(5 * time.Second)
			m, _ = drive(t, m, turnCompletedMsg())
			return m
		},
		"a failed send": func(t *testing.T, m model, clock *elapsedClock) model {
			m = typeText(t, m, "a")
			m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
			clock.advance(5 * time.Second)
			m, _ = drive(t, m, resultMsg{op: "send", text: "a", err: errors.New("broken pipe")})
			return m
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, clock := elapsedModel(t)
			m = end(t, m, clock)
			clock.advance(4 * time.Second)
			m, _ = drive(t, m, active)
			if !m.turnLive() {
				t.Fatalf("an active thread status after %s left the turn not live", name)
			}
			requireElapsed(t, m, "", "an active thread status after "+name)
		})
	}
}
