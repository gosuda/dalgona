package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func promptEcho(text string) notificationMsg {
	return newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"userMessage","id":"u1","clientId":null,"content":[{"type":"text","text":"`+text+`","text_elements":[]}]}}`))
}

func turnStartedMsg() notificationMsg {
	return newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`))
}

func transcriptRows(run *emulatedRun) []string {
	rows := strings.Split(ansi.Strip(run.history()+run.screen()), "\n")
	for i, row := range rows {
		rows[i] = strings.TrimRight(row, " ")
	}
	return rows
}

func rowsBetween(t *testing.T, rows []string, first, last string) []string {
	t.Helper()
	start := -1
	for i, row := range rows {
		if strings.Contains(row, first) {
			start = i
		}
	}
	if start < 0 {
		t.Fatalf("no row holds %q:\n%s", first, strings.Join(rows, "\n"))
	}
	for i := start + 1; i < len(rows); i++ {
		if strings.Contains(rows[i], last) {
			return rows[start+1 : i]
		}
	}
	t.Fatalf("no row after %q holds %q:\n%s", first, last, strings.Join(rows, "\n"))
	return nil
}

func TestResizeWithDockReserveKeepsEveryPrintedRowOnce(t *testing.T) {
	t.Parallel()
	for name, size := range map[string]tea.WindowSizeMsg{
		"one row shorter": {Width: 100, Height: 23},
		"one row taller":  {Width: 100, Height: 25},
		"grow by 26 rows": {Width: 100, Height: 50},
		"clipped caret":   {Width: 100, Height: 21},
		"past reserve":    {Width: 100, Height: 5},
		"below dock":      {Width: 100, Height: 2},
		"reflow composer": {Width: 36, Height: 24},
	} {
		for _, state := range []string{stateIdle, stateRunning} {
			t.Run(name+"/"+state, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) { resizeReservedDock(t, state, size) })
			})
		}
	}
}

func resizeReservedDock(t *testing.T, state string, size tea.WindowSizeMsg) {
	t.Helper()
	em, run := startInitialized(100, 24)
	defer run.stop()
	run.send(resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t1"}}})
	bandAtBottom(t, run, em, 24, "thread started")
	if state == stateRunning {
		run.send(turnStartedMsg())
	}
	if size.Width < 100 {
		run.send(func(m *model) { m.input.composer.SetValue(strings.Repeat("x", 70)) })
	}
	time.Sleep(time.Second)
	synctest.Wait()
	if got := run.read(func(m model) any { return m.thread.state }); got != state {
		t.Fatalf("resize in state %v, want %v", got, state)
	}
	for _, next := range []tea.WindowSizeMsg{size, {Width: 100, Height: 24}} {
		run.mu.Lock()
		em.Resize(next.Width, next.Height)
		run.width = next.Width
		run.mu.Unlock()
		run.send(next)
		time.Sleep(time.Second)
		synctest.Wait()
		assertReservedTranscript(t, run, next)
	}
	assertNoScreenReset(t, run)
}

func assertReservedTranscript(t *testing.T, run *emulatedRun, size tea.WindowSizeMsg) {
	t.Helper()
	history, screen := run.history(), run.screen()
	for _, row := range []string{"dalgona test", "started t1"} {
		if count := rowCount(history, screen, row); count != 1 {
			t.Fatalf("%dx%d: %q occurs %d times, want once:\n%s%s", size.Width, size.Height, row, count, history, screen)
		}
	}
	dock := run.dock()
	if size.Width == 36 && len(dock) <= 4 {
		t.Fatalf("composer did not wrap in the narrow dock: %q", dock)
	}
	if !strings.Contains(run.physicalRow(size.Height-1), strings.TrimSpace(ansi.Strip(dock[len(dock)-1]))) {
		t.Fatalf("%dx%d: last dock row missing from the bottom:\n%s", size.Width, size.Height, screen)
	}
}

func TestIdleDockDoesNotStrandBlankHistoryBetweenThreadAndLoginRows(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const height = 40
		em, run := startInitialized(100, height)
		defer run.stop()
		start := func(id string) {
			run.send(resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: id}}})
			run.waitFor(t, id, func(h, s string) bool { return rowCount(h, s, "started "+id) == 1 })
			bandAtBottom(t, run, em, height, id)
		}
		start("idle-one")
		for _, id := range []string{"link-one", "link-two"} {
			idleLoginLink(t, run, id)
			bandAtBottom(t, run, em, height, "login closed")
		}
		start("idle-two")
		run.send(commitRows("after-login", height+1))
		run.waitFor(t, "history flushed", func(h, s string) bool {
			return strings.Contains(h, "started idle-two") && rowCount(h, s, "after-login-41") == 1
		})
		rows := transcriptRows(run)
		labels := []string{"started idle-one", "link-one", "link-two", "started idle-two", "after-login-01"}
		for i, label := range labels[1:] {
			between := rowsBetween(t, rows, labels[i], label)
			if len(between) > 1 || len(between) == 1 && between[0] != "" {
				t.Errorf("rows between %q and %q = %q, want at most one blank separator", labels[i], label, between)
			}
		}
		assertNoScreenReset(t, run)
	})
}

func idleLoginLink(t *testing.T, run *emulatedRun, id string) {
	t.Helper()
	run.send(func(m *model) { m.login = &loginPanel{phase: loginWaiting, flow: rpc.AuthFlowBrowserCallback} })
	run.waitFor(t, "login open", func(_, s string) bool { return strings.Contains(s, "Starting sign-in") })
	url := "https://example.test/" + id
	run.send(resultMsg{op: "login", value: authChallengeStatus(id, rpc.AuthFlowBrowserCallback, url, "", "")})
	run.waitFor(t, "link printed", func(h, s string) bool { return rowCount(h, s, "Sign-in URL: "+url) == 1 })
	run.send(func(m *model) { m.closeWaitingLogin() })
}

func TestAcceptedExecApprovalLeavesNoBlankRowsBeforeTheExecRow(t *testing.T) {
	t.Parallel()
	for _, think := range []time.Duration{0, time.Second} {
		t.Run(think.String(), func(t *testing.T) {
			t.Parallel()
			acceptedExecApproval(t, think)
		})
	}
}

func acceptedExecApproval(t *testing.T, think time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		const height = 24
		em := cvt.NewEmulator(100, height)
		tmuxMode(em)
		run := startEmulatedProgram(em, em, nil)
		defer run.stop()
		run.send(resultMsg{op: "initialize", value: &rpc.InitializeResult{UserAgent: "dalgona/test", PlatformFamily: "unix"}})
		bandAtBottom(t, run, em, height, "startup")
		run.send(startupModels())
		run.send(turnStartedMsg())
		run.send(promptEcho("run the counter"))
		run.waitFor(t, "prompt echo printed", func(h, s string) bool { return rowCount(h, s, "run the counter") == 1 })
		request := approvalRequest("seq 1 40")
		run.send(request)
		run.waitFor(t, "approval card open", func(_, s string) bool { return strings.Contains(s, "Approval · Run command") })
		time.Sleep(max(think, decisionArmWindow))
		synctest.Wait()
		run.send(press('y', 0, "y"))
		run.waitFor(t, "approval card closed", func(_, s string) bool { return !strings.Contains(s, "Approval · Run command") })
		time.Sleep(time.Second)
		synctest.Wait()
		run.send(commandOutput("seq 1 40", numberedOutput(40)))
		run.waitFor(t, "exec row printed", func(h, s string) bool { return rowCount(h, s, "seq 1 40") == 1 && rowCount(h, s, "out-40") == 0 })
		between := rowsBetween(t, transcriptRows(run), "run the counter", "seq 1 40")
		if len(between) != 1 || between[0] != "" {
			t.Fatalf("rows between the prompt echo and the exec row = %q, want one blank separator row", between)
		}
		run.send(turnCompleted("completed"))
		bandAtBottom(t, run, em, height, "turn end")
	})
}

func yieldModel(t *testing.T) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, turnStartedMsg())
	m, _ = drive(t, m, approvalRequest("make all"))
	m.anchorState().needed = false
	return armModel(m)
}

func TestDockShrunkInALiveTurnStaysUntilTheTurnEnds(t *testing.T) {
	t.Parallel()
	m := yieldModel(t)
	m, _ = drive(t, m, press('n', 0, "n"))
	if m.thread.state != stateRunning {
		t.Fatalf("state after the decline = %q, want running", m.thread.state)
	}
	if anchor := m.anchorState(); anchor.needed || !anchor.yielded {
		t.Fatalf("after the card closed in a live turn: needed %t, yielded %t, want a dock that stays", anchor.needed, anchor.yielded)
	}
	m, _ = drive(t, m, turnCompleted("completed"))
	if anchor := m.anchorState(); !anchor.needed || anchor.yielded {
		t.Fatalf("after the turn ended: needed %t, yielded %t, want the dock to move to the bottom", anchor.needed, anchor.yielded)
	}
}

func TestDockShrunkWithNoLiveTurnMovesAtOnce(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, resultMsg{op: "new", value: &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t1"}}})
	m, _ = drive(t, m, press('?', 0, "?"))
	if m.help == nil {
		t.Fatal("? did not open the help panel")
	}
	m.anchorState().needed = false
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.help != nil {
		t.Fatal("Esc did not close the help panel")
	}
	if anchor := m.anchorState(); !anchor.needed || anchor.yielded {
		t.Fatalf("after the panel closed at rest: needed %t, yielded %t, want the dock to move at once", anchor.needed, anchor.yielded)
	}
}

func TestResizeInALiveTurnMovesTheDock(t *testing.T) {
	t.Parallel()
	m := yieldModel(t)
	m, _ = drive(t, m, press('n', 0, "n"))
	m.anchorState().needed = false
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 90, Height: 24})
	if anchor := m.anchorState(); !anchor.needed || anchor.yielded {
		t.Fatalf("after a resize in a live turn: needed %t, yielded %t, want the dock to move", anchor.needed, anchor.yielded)
	}
}

func TestDockGrowthKeepsAYieldedDockInPlace(t *testing.T) {
	t.Parallel()
	m := yieldModel(t)
	m, _ = drive(t, m, press('n', 0, "n"))
	if !m.anchorState().yielded {
		t.Fatal("the dock did not stay after the card closed")
	}
	m, _ = drive(t, m, approvalRequest("make test"))
	if anchor := m.anchorState(); anchor.needed || !anchor.yielded {
		t.Fatalf("after a card opened over a yielded dock: needed %t, yielded %t, want the dock to stay", anchor.needed, anchor.yielded)
	}
}
