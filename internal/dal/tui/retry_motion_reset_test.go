package tui

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
)

func activeRetryTurnModel(t *testing.T, clock *time.Time) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m.conn.clock = func() time.Time { return *clock }
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle"},"turns":[]}}`)))
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m.thread.turnSent = true
	m, _ = drive(t, m, newNotification("turn/plan/updated", []byte(`{"threadId":"t1","turnId":"turn-1","plan":[{"step":"work","status":"inProgress"}]}`)))
	m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":30000}`)))
	m, _ = drive(t, m, m.screen.spin.Tick())
	m.scheduleTick()
	return m
}

func assertTimersCleared(t *testing.T, label string, m model) {
	t.Helper()
	if !m.live.retryUntil.IsZero() {
		t.Fatalf("%s left retryUntil=%v, want zero", label, m.live.retryUntil)
	}
	if _, waiting := m.retryRemaining(); waiting {
		t.Fatalf("%s left retryRemaining active", label)
	}
	if !m.thread.turnStartedAt.IsZero() {
		t.Fatalf("%s left turnStartedAt=%v, want zero", label, m.thread.turnStartedAt)
	}
	if m.thread.turnSent {
		t.Fatalf("%s left turnSent true", label)
	}
	if m.screen.ticking || m.turnLive() {
		t.Fatalf("%s left ticking=%v live=%v, want both false", label, m.screen.ticking, m.turnLive())
	}
}

func TestApplyMotionResetsTickingAndIgnoresStaleSpinnerTicks(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := runningModel(nil)
		first := motionTickAfter(t, m.scheduleTick(), 500*time.Millisecond)
		old := m.updateTick(first)
		assertContains(t, stripANSI(m.liveRow()), "▫ Working")
		m.applyMotion(tea.EnvMsg{"NO_MOTION=1"})
		current := m.scheduleTick()
		if current == nil || m.scheduleTick() != nil {
			t.Fatal("motion override did not replace exactly one timer")
		}
		m.applyMotion(tea.EnvMsg{"DAL_NO_MOTION=1"})
		if m.scheduleTick() != nil {
			t.Fatal("equivalent override replaced the current timer")
		}
		stale := motionTickAfter(t, old, 500*time.Millisecond)
		if m.updateTick(stale) != nil || m.scheduleTick() != nil {
			t.Fatal("superseded timer restarted the clock")
		}
		next := m.updateTick(motionTickAfter(t, current, 500*time.Millisecond))
		assertContains(t, stripANSI(m.liveRow()), "▪ Working")
		valid := motionTickAfter(t, next, time.Second)
		next = m.updateTick(valid)
		if m.updateTick(valid) != nil || m.scheduleTick() != nil {
			t.Fatal("replayed frame restarted the clock")
		}
		motionTickAfter(t, next, time.Second)
	})
}

func TestBackgroundSessionIgnoresStaleSpinnerTickID(t *testing.T) {
	t.Parallel()
	staleTick := newSpinner(liveFrameRate, unicodeIcons.solid, unicodeIcons.hollow).Tick()
	first := Machine{ID: "m1", Label: "box1"}
	second := Machine{ID: "m2", Label: "box2"}
	mm, err := newMachineModel(testMachineCatalog{endpoints: []Machine{first, second}}, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	bg := mm.session(second)
	bg.model.screen.spin = newSpinner(liveFrameRate, unicodeIcons.solid, unicodeIcons.hollow)
	bg.model.screen.ticking = true
	mm.applyMachineMsg(machineMsg{link: bg.model.conn.link, body: staleTick})
	if !bg.model.screen.ticking {
		t.Fatal("background session cleared ticking on stale spinner ID")
	}
	mm.applyMachineMsg(machineMsg{link: bg.model.conn.link, body: bg.model.screen.spin.Tick()})
	if bg.model.screen.ticking {
		t.Fatal("background session kept ticking on matching spinner ID")
	}
}

func TestRetryAndTurnTimersClearAcrossEndedTransitions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		end  func(*testing.T, model) model
	}{
		{
			name: "terminal error",
			end: func(t *testing.T, m model) model {
				m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"fatal"}}`)))
				return m
			},
		},
		{
			name: "turn completed",
			end: func(t *testing.T, m model) model {
				m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
				return m
			},
		},
		{
			name: "turn interrupted",
			end: func(t *testing.T, m model) model {
				m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
				return m
			},
		},
		{
			name: "thread status idle",
			end: func(t *testing.T, m model) model {
				m, _ = drive(t, m, newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":true,"error":{"message":"busy"}}`)))
				if !m.noticeRetry || m.notice == "" {
					t.Fatal("missing retry notice before idle")
				}
				m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","seq":10,"status":{"type":"idle"}}`)))
				if m.noticeRetry || m.notice != "" {
					t.Errorf("idle retained retry notice %q", m.notice)
				}
				return m
			},
		},
		{
			name: "thread status systemError",
			end: func(t *testing.T, m model) model {
				m, _ = drive(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","seq":10,"status":{"type":"systemError"}}`)))
				return m
			},
		},
		{
			name: "disconnect",
			end: func(t *testing.T, m model) model {
				return loseLink(t, m, errors.New("EOF"))
			},
		},
		{
			name: "quit",
			end: func(t *testing.T, m model) model {
				m.quit()
				return m
			},
		},
		{
			name: "switch thread",
			end: func(t *testing.T, m model) model {
				m.setThread("t2")
				return m
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
			m := activeRetryTurnModel(t, &now)
			m = tc.end(t, m)
			assertTimersCleared(t, tc.name, m)
			m, _ = drive(t, m, newNotification("dalgona/retry/wait", []byte(`{"threadId":"t1","turnId":"turn-1","remainingMs":5000}`)))
			if _, waiting := m.retryRemaining(); waiting {
				t.Fatalf("%s allowed late dalgona/retry/wait to reopen timer", tc.name)
			}
		})
	}
}
