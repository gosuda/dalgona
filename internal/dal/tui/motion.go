package tui

import (
	"fmt"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

const (
	liveFrameRate = 500 * time.Millisecond
	motionTick    = time.Second
	hintWindow    = 2000 * time.Millisecond
)

func newSpinner(interval time.Duration, frames ...string) spinner.Model {
	return spinner.New(spinner.WithSpinner(spinner.Spinner{Frames: frames, FPS: interval}))
}

func (m *model) applyMotion(msg tea.EnvMsg) {
	m.screen.envNoMotion = msg.Getenv("DAL_NO_MOTION") != "" || msg.Getenv("NO_MOTION") != ""
	m.syncMotion()
}

func (m *model) syncMotion() {
	s := &m.screen
	s.motion = !s.envNoMotion && !s.reduceMotion
	animate := s.motion && m.thread.state == stateRunning && len(m.approvals) == 0 && !m.leaving
	icons := s.iconSet()
	frames := s.spin.Spinner.Frames
	if len(frames) > 0 && frames[0] == icons.solid && (len(frames) > 1) == animate {
		return
	}
	s.ticking = false
	if animate {
		s.spin = newSpinner(liveFrameRate, icons.solid, icons.hollow)
	} else {
		s.spin = newSpinner(motionTick, icons.solid)
	}
}

func (m *model) now() time.Time {
	if m.conn.clock == nil {
		return time.Now()
	}
	return m.conn.clock()
}

func (m *model) turnActiveState() bool {
	switch m.thread.state {
	case stateRunning, stateAwaitingApproval, stateAwaitingInput:
		return true
	}
	return false
}

func (m *model) turnLive() bool {
	if m.leaving {
		return false
	}
	return m.turnActiveState()
}

func (m *model) needsTick() bool {
	if m.turnLive() {
		return true
	}
	if m.leaving || len(m.approvals) == 0 {
		return false
	}
	now := m.now()
	for i := range m.approvals {
		if m.approvals[i].deadline.After(now) {
			return true
		}
	}
	return false
}

func (s *screenState) stopTick() {
	if s.ticking {
		s.spin, s.ticking = newSpinner(motionTick, s.iconSet().solid), false
	}
}

func (m *model) scheduleTick() tea.Cmd {
	m.syncMotion()
	if !m.needsTick() {
		m.screen.stopTick()
		return nil
	}
	if m.screen.ticking {
		return nil
	}
	m.screen.ticking = true
	tick := m.screen.spin.Tick().(spinner.TickMsg)
	return m.conn.link.scope(tea.Tick(m.screen.spin.Spinner.FPS, func(at time.Time) tea.Msg {
		tick.Time = at
		return tick
	}))
}

func (s *screenState) currentTick(msg spinner.TickMsg) bool {
	if !s.ticking {
		return false
	}
	expected := s.spin.Tick().(spinner.TickMsg)
	expected.Time = msg.Time
	return msg == expected
}

func (m *model) updateTick(msg spinner.TickMsg) tea.Cmd {
	if !m.screen.currentTick(msg) {
		return nil
	}
	if !m.needsTick() {
		m.screen.stopTick()
		return nil
	}
	spin, command := m.screen.spin.Update(msg)
	m.screen.spin = spin
	return m.conn.link.scope(command)
}

func (m *model) clearActiveTimers() {
	m.live.retryUntil = time.Time{}
	m.thread.turnStartedAt = time.Time{}
	m.thread.turnSent = false
	m.thread.interruptPending = false
	if !m.needsTick() {
		m.screen.stopTick()
	}
}

func (m *model) retryRemaining() (time.Duration, bool) {
	if m.live.retryUntil.IsZero() || m.leaving || !m.turnActiveState() {
		return 0, false
	}
	left := max(m.live.retryUntil.Sub(m.now()), 0)
	return left, true
}

func retryLine(left time.Duration) string {
	seconds := int((left + time.Second - 1) / time.Second)
	return fmt.Sprintf("rate limited · retrying in %dm %02ds · esc stops", seconds/60, seconds%60)
}

func (m *model) expireHint(msg hintExpiredMsg) {
	if msg.id == m.hint.id {
		m.hint.text, m.hint.pending = "", ""
	}
}
