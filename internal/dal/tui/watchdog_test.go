package tui

import (
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
)

func collectStallTicks(cmd tea.Cmd, out chan<- tea.Msg) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				collectStallTicks(sub, out)
			}
			return
		}
		if check, ok := msg.(uiStallCheckMsg); ok {
			out <- check
		}
	}()
}

func TestWatchdogSchedulesZeroTimersWhenIdle(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	var cmd tea.Cmd
	m, cmd = updateWithCommand(t, m, noopMsg{})
	if cmd != nil || m.watchOutputProgress() != nil {
		t.Fatalf("idle model scheduled commands=%v watch=%v", cmd, m.watchOutputProgress())
	}
	if m.watchdog.printArmed || m.watchdog.settleArmed || m.watchdog.stalls != 0 {
		t.Fatalf("idle watchdog not clean: %#v", m.watchdog)
	}
}

func TestWatchdogPrintStallRecoveryAndStaleGeneration(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})

	m.out.frozen = m.View()
	m.out.printing = true
	m.out.pending = []string{"next row"}
	if m.watchOutputProgress() == nil || !m.watchdog.printArmed {
		t.Fatal("active printing did not arm print watchdog")
	}
	staleGen := m.watchdog.printGen + 1
	m, _ = updateWithCommand(t, m, uiStallCheckMsg{kind: stallPrint, gen: staleGen})
	if !m.out.printing || m.watchdog.stalls != 0 {
		t.Fatalf("stale print stall check mutated state: printing=%v stalls=%d", m.out.printing, m.watchdog.stalls)
	}

	now = now.Add(uiStallTimeout + 50*time.Millisecond)
	activeGen := m.watchdog.printGen
	m, _ = updateWithCommand(t, m, uiStallCheckMsg{kind: stallPrint, gen: activeGen})
	if m.watchdog.stalls != 1 || m.watchdog.lastKind != stallPrint {
		t.Fatalf("watchdog stalls=%d kind=%v, want 1/stallPrint", m.watchdog.stalls, m.watchdog.lastKind)
	}
	if len(m.out.pending) != 0 || m.watchdog.printGen <= activeGen {
		t.Fatalf("pending rows stayed blocked or gen stayed %d: pending=%v newGen=%d", activeGen, m.out.pending, m.watchdog.printGen)
	}
}

func TestWatchdogPrintStallUnblocksQuit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	m = rawUpdate(t, m, press('c', tea.ModCtrl, ""))
	m = rawUpdate(t, m, press('c', tea.ModCtrl, ""))
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
	if !m.quitting || !m.out.printing {
		t.Fatalf("quit setup failed: quitting=%v printing=%v", m.quitting, m.out.printing)
	}
	if !m.watchdog.printArmed {
		t.Fatal("quit printing state did not arm print watchdog")
	}
	now = now.Add(uiStallTimeout)
	var cmd tea.Cmd
	m, cmd = updateWithCommand(t, m, uiStallCheckMsg{kind: stallPrint, gen: m.watchdog.printGen})
	msgs := commandMsgs(cmd)
	if m.out.printing || !hasMsg[tea.QuitMsg](msgs) {
		t.Fatalf("quit stayed blocked after print stall recovery: printing=%v msgs=%#v", m.out.printing, msgs)
	}
}

func TestWatchdogSettleStallRecoveryAndStaleGeneration(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	if !m.out.settling || !m.watchdog.settleArmed {
		t.Fatalf("resize did not arm settle watchdog: settling=%v armed=%v", m.out.settling, m.watchdog.settleArmed)
	}

	m, _ = updateWithCommand(t, m, uiStallCheckMsg{kind: stallSettle, gen: m.watchdog.settleGen + 1})
	if !m.out.settling || m.watchdog.stalls != 0 {
		t.Fatalf("stale settle check mutated state: settling=%v stalls=%d", m.out.settling, m.watchdog.stalls)
	}

	m.quitting = true
	m.leaving = true
	m.out.geometry = m.currentGeometry()
	now = now.Add(uiStallTimeout)
	var cmd tea.Cmd
	m, cmd = updateWithCommand(t, m, uiStallCheckMsg{kind: stallSettle, gen: m.watchdog.settleGen})
	msgs := commandMsgs(cmd)
	if m.out.settling || m.watchdog.stalls != 1 || m.watchdog.lastKind != stallSettle {
		t.Fatalf("settle stall did not recover cleanly: settling=%v watchdog=%#v", m.out.settling, m.watchdog)
	}
	if !hasMsg[tea.QuitMsg](msgs) {
		t.Fatalf("quit stayed blocked after settle stall recovery: msgs=%#v", msgs)
	}
}

func TestWatchdogRealTickBoundaryInSynctest(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newTestModel(nil, Options{})
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
		m = rawUpdate(t, m, settledMsg{n: m.out.settleN})

		m.out.printing = true
		m.out.frozen = tea.NewView("stuck")
		ticks := make(chan tea.Msg, 4)
		collectStallTicks(m.watchOutputProgress(), ticks)

		time.Sleep(uiStallTimeout - time.Millisecond)
		synctest.Wait()
		select {
		case early := <-ticks:
			t.Fatalf("watchdog fired at N-1 (999ms): %#v", early)
		default:
		}

		time.Sleep(time.Millisecond)
		synctest.Wait()
		select {
		case msg := <-ticks:
			m, _ = updateWithCommand(t, m, msg)
		default:
			t.Fatal("watchdog did not fire at N (1000ms)")
		}
		if m.out.printing || m.watchdog.stalls != 1 || m.watchdog.lastKind != stallPrint {
			t.Fatalf("watchdog did not recover at deadline: printing=%v watchdog=%#v", m.out.printing, m.watchdog)
		}
		time.Sleep(dockQueryTimeout)
		synctest.Wait()
	})
}

func TestWatchdogUpdateDurationStallBoundary(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	var step time.Duration
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time {
		cur := base
		base = base.Add(step)
		return cur
	}

	step = 0
	base = base.Add(10 * time.Second)
	m, _ = updateWithCommand(t, m, noopMsg{})
	if m.watchdog.stalls != 0 {
		t.Fatalf("gap between updates triggered stall: %#v", m.watchdog)
	}

	step = uiUpdateStallThreshold - time.Millisecond
	m, _ = updateWithCommand(t, m, noopMsg{})
	if m.watchdog.stalls != 0 {
		t.Fatalf("update below threshold recorded stall: %#v", m.watchdog)
	}

	step = uiUpdateStallThreshold
	m, _ = updateWithCommand(t, m, noopMsg{})
	if m.watchdog.stalls != 1 || m.watchdog.lastKind != stallUpdate || m.watchdog.lastStall != uiUpdateStallThreshold {
		t.Fatalf("update at threshold recorded wrong stall: %#v", m.watchdog)
	}
}
