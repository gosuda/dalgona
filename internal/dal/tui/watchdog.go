package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	uiStallTimeout         = time.Second
	uiUpdateStallThreshold = 2 * time.Second
)

type uiStallKind uint8

const (
	stallNone uiStallKind = iota
	stallPrint
	stallSettle
	stallUpdate
)

type uiStallCheckMsg struct {
	kind uiStallKind
	gen  uint64
}

type uiWatchdog struct {
	printArmed      bool
	printGen        uint64
	printStartedAt  time.Time
	settleArmed     bool
	settleSeq       int
	settleGen       uint64
	settleStartedAt time.Time
	stalls          int
	lastKind        uiStallKind
	lastStall       time.Duration
	lastStallAt     time.Time
}

func (w *uiWatchdog) clearPrint() {
	if w.printArmed {
		w.printGen++
		w.printArmed = false
		w.printStartedAt = time.Time{}
	}
}

func (w *uiWatchdog) clearSettle() {
	if w.settleArmed {
		w.settleGen++
		w.settleArmed = false
		w.settleStartedAt = time.Time{}
	}
}

func (w *uiWatchdog) syncSettleFrom(from uiWatchdog) {
	w.settleArmed = from.settleArmed
	w.settleSeq = from.settleSeq
	w.settleGen = from.settleGen
	w.settleStartedAt = from.settleStartedAt
}

func (w *uiWatchdog) recordStall(kind uiStallKind, elapsed time.Duration, at time.Time) {
	w.stalls++
	w.lastKind = kind
	w.lastStall = elapsed
	w.lastStallAt = at
}

func (m *model) armPrintWatch() tea.Cmd {
	if !m.out.printing {
		m.watchdog.clearPrint()
		return nil
	}
	if m.watchdog.printArmed {
		return nil
	}
	m.watchdog.printArmed = true
	m.watchdog.printGen++
	m.watchdog.printStartedAt = m.now()
	gen := m.watchdog.printGen
	return tea.Tick(uiStallTimeout, func(time.Time) tea.Msg {
		return uiStallCheckMsg{kind: stallPrint, gen: gen}
	})
}

func (m *model) armSettleWatch() tea.Cmd {
	if !m.out.settling {
		m.watchdog.clearSettle()
		return nil
	}
	if m.watchdog.settleArmed && m.watchdog.settleSeq == m.out.settleN {
		return nil
	}
	m.watchdog.settleArmed = true
	m.watchdog.settleSeq = m.out.settleN
	m.watchdog.settleGen++
	m.watchdog.settleStartedAt = m.now()
	gen := m.watchdog.settleGen
	return tea.Tick(uiStallTimeout, func(time.Time) tea.Msg {
		return uiStallCheckMsg{kind: stallSettle, gen: gen}
	})
}

func (m *model) watchOutputProgress() tea.Cmd {
	printCmd := m.armPrintWatch()
	settleCmd := m.armSettleWatch()
	switch {
	case printCmd == nil:
		return settleCmd
	case settleCmd == nil:
		return printCmd
	default:
		return tea.Batch(printCmd, settleCmd)
	}
}

func (m *model) handleStallCheck(msg uiStallCheckMsg) {
	switch msg.kind {
	case stallPrint:
		m.recoverPrintStall(msg.gen)
	case stallSettle:
		m.recoverSettleStall(msg.gen)
	case stallNone, stallUpdate:
	}
}

func (m *model) recoverPrintStall(gen uint64) {
	if !m.out.printing || !m.watchdog.printArmed || gen != m.watchdog.printGen {
		return
	}
	elapsed := max(m.now().Sub(m.watchdog.printStartedAt), uiStallTimeout)
	m.out.printing = false
	m.out.frozen = tea.View{}
	m.out.started = true
	m.watchdog.clearPrint()
	m.watchdog.recordStall(stallPrint, elapsed, m.now())
}

func (m *model) recoverSettleStall(gen uint64) {
	if !m.out.settling || !m.watchdog.settleArmed || gen != m.watchdog.settleGen {
		return
	}
	elapsed := max(m.now().Sub(m.watchdog.settleStartedAt), uiStallTimeout)
	m.out.settling = false
	m.watchdog.clearSettle()
	m.watchdog.recordStall(stallSettle, elapsed, m.now())
}

func (m *model) recordUpdateTiming(entered time.Time) {
	if entered.IsZero() {
		return
	}
	elapsed := m.now().Sub(entered)
	if elapsed < uiUpdateStallThreshold {
		return
	}
	m.watchdog.recordStall(stallUpdate, elapsed, m.now())
}
