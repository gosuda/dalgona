package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

const finishedCommandItem = `{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"commandExecution","id":"i2","command":"ls","commandActions":[],"cwd":"/w","status":"completed","aggregatedOutput":"a"}}`

func TestSlashExitFlushesLocallyWithoutSendingOrQueuing(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, state, id, row string
		mod                  tea.KeyMod
	}{
		{name: "before startup", state: stateIdle, row: "No thread was started"},
		{name: "offline", state: stateDisconnected, id: "t1", row: "dal --resume t1"},
		{name: "working", state: stateRunning, id: "t1", row: "dal --resume t1"},
		{name: "busy Alt+Enter", state: stateRunning, id: "t1", row: "dal --resume t1", mod: tea.ModAlt},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m := newTestModel(caller, Options{})
			m.conn.product = "dal"
			m.thread.id, m.thread.state = test.id, test.state
			if test.state == stateDisconnected {
				m.conn.link.Endpoint, m.conn.client = "offline", nil
			}
			m = typeKeys(t, m, "/exit")
			m, _ = updateWithCommand(t, m, press(tea.KeyEnter, test.mod, ""))
			assertContains(t, strings.Join(pendingText(m.out.pending), "\n"), test.row)
			m = rawUpdate(t, m, dockQueryTimeoutMsg{query: m.anchorState().query})
			m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
			m, cmd := updateWithCommand(t, m, printedMsg{})
			if !quitReturned(cmd) || len(caller.calls) != 0 || len(m.queue) != 0 || len(m.input.history.entries) != 0 {
				t.Fatalf("/exit: quitting %t, calls %#v, queue %q, history %#v", m.quitting, caller.calls, queuedTexts(m.queue), m.input.history.entries)
			}
		})
	}
}

func TestExitAndClearRequireExactCommandsWithoutArguments(t *testing.T) {
	t.Parallel()
	for _, draft := range []string{"/exi", "/exit now", "/clea", "/clear now"} {
		t.Run(draft, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m := typeKeys(t, panelModel(t, caller), draft)
			m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
			if m.quitting || m.confirm != nil || len(caller.calls) != 0 {
				t.Fatalf("%q acted: quitting %t, confirm %#v, calls %#v", draft, m.quitting, m.confirm, caller.calls)
			}
			if name, _, ok := strings.Cut(draft, " "); ok {
				assertShown(t, m, "usage: "+name)
				if got := m.input.composer.Value(); got != draft {
					t.Fatalf("rejected draft = %q, want %q", got, draft)
				}
			}
		})
	}
}

func TestQuitWaitsForExitRow(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
	m.thread.id = "t1"
	m.thread.title = "Plan"
	m, _ = updateWithCommand(t, m, press('c', tea.ModCtrl, ""))
	m, _ = updateWithCommand(t, m, press('c', tea.ModCtrl, ""))
	if !m.quitting {
		t.Fatal("second Ctrl+C did not start the quit")
	}
	if m.out.printing {
		t.Fatal("quit printed before the frame settled")
	}
	if !m.out.settling {
		t.Fatal("quit did not wait for the frame to settle")
	}
	m, _ = updateWithCommand(t, m, settledMsg{n: m.out.settleN})
	if !m.out.printing {
		t.Fatal("exit row did not start a print after the frame settled")
	}
	m, command := updateWithCommand(t, m, printedMsg{})
	if !hasMsg[tea.QuitMsg](commandMsgs(command)) {
		t.Fatal("quit did not return tea.Quit after the exit row printed")
	}
	if len(m.out.pending) != 0 {
		t.Fatalf("pending rows after the exit print = %v, want none", m.out.pending)
	}
}

func TestSuspendWaitsForPendingRows(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.thread.id = "t1"
	m = rawUpdate(t, m, newNotification("item/completed", []byte(finishedCommandItem)))
	m, _ = updateWithCommand(t, m, press('z', tea.ModCtrl, ""))
	if !m.suspending || !m.leaving {
		t.Fatal("ctrl+z did not start suspending")
	}
	if m.out.printing {
		t.Fatal("suspend printed the waiting row before the frame settled")
	}
	m, _ = updateWithCommand(t, m, settledMsg{n: m.out.settleN})
	if !m.out.printing {
		t.Fatal("waiting row did not print after the frame settled")
	}
	m, command := updateWithCommand(t, m, printedMsg{})
	if m.suspending {
		t.Fatal("suspend still waits after the waiting row printed")
	}
	if !hasMsg[tea.SuspendMsg](commandMsgs(command)) {
		t.Fatal("suspend did not return tea.Suspend after the waiting row printed")
	}
}

func TestQuitWithPendingRowsQuitsAfterPrint(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
	m.thread.id = "t1"
	m = rawUpdate(t, m, newNotification("item/completed", []byte(finishedCommandItem)))
	if !m.out.printing {
		t.Fatal("completed item did not start a print")
	}
	m = rawUpdate(t, m, press('c', tea.ModCtrl, ""))
	m, _ = updateWithCommand(t, m, press('c', tea.ModCtrl, ""))
	if !m.quitting {
		t.Fatal("second Ctrl+C did not start the quit")
	}
	m = rawUpdate(t, m, printedMsg{})
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
	m, command := updateWithCommand(t, m, printedMsg{})
	if !hasMsg[tea.QuitMsg](commandMsgs(command)) {
		t.Fatal("quit with pending rows did not return tea.Quit after the last print")
	}
	if len(m.out.pending) != 0 {
		t.Fatalf("pending rows after quit = %v, want none", m.out.pending)
	}
}
