package tui

import (
	"fmt"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

const (
	liveOnGlyph   = "\u25aa"
	liveOffGlyph  = "\u25ab"
	liveFrameRate = 500 * time.Millisecond
	motionTick    = time.Second
	hintWindow    = 2000 * time.Millisecond
)

func newSpinner(motion bool) spinner.Model {
	if !motion {
		return spinner.New(spinner.WithSpinner(spinner.Spinner{Frames: []string{liveOnGlyph}, FPS: motionTick}))
	}
	return spinner.New(spinner.WithSpinner(spinner.Spinner{Frames: []string{liveOnGlyph, liveOffGlyph}, FPS: liveFrameRate}))
}

func (m *model) applyMotion(msg tea.EnvMsg) {
	m.screen.motion = msg.Getenv("DAL_NO_MOTION") == ""
	m.screen.spin = newSpinner(m.screen.motion)
	m.screen.ticking = false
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
		if card := m.approvals[i].card; card != nil && card.deadline.After(now) {
			return true
		}
	}
	return false
}

func (m *model) scheduleTick() tea.Cmd {
	if m.screen.ticking || !m.needsTick() {
		return nil
	}
	m.screen.ticking = true
	return m.conn.link.scope(m.screen.spin.Tick)
}

func (m *model) updateTick(msg spinner.TickMsg) tea.Cmd {
	if msg.ID != 0 && msg.ID != m.screen.spin.ID() {
		return nil
	}
	spin, command := m.screen.spin.Update(msg)
	m.screen.spin = spin
	if command == nil || !m.needsTick() {
		m.screen.ticking = false
		return nil
	}
	return m.conn.link.scope(command)
}

func (m *model) clearActiveTimers() {
	m.live.retryUntil = time.Time{}
	m.thread.turnStartedAt = time.Time{}
	m.thread.turnSent = false
	m.thread.interruptPending = false
	if !m.needsTick() {
		m.screen.ticking = false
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
