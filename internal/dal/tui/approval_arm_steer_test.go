package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func armModel(m model) model {
	now := m.now().Add(decisionArmWindow)
	m.conn.clock = func() time.Time { return now }
	return m
}

func TestApprovalArmingBoundary(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(answer))

	now = now.Add(decisionArmWindow - time.Millisecond)
	var cmd tea.Cmd
	for _, k := range []tea.KeyPressMsg{press('y', 0, "y"), press('a', 0, "a"), press('n', 0, "n"), press(tea.KeyEscape, 0, "")} {
		m, cmd = drive(t, m, k)
		if cmd != nil {
			t.Fatalf("guarded approval key %q scheduled command/animation", k.String())
		}
	}
	if len(answer) != 0 || len(m.approvals) != 1 {
		t.Fatalf("approval fired at 499ms: answers=%d open=%d", len(answer), len(m.approvals))
	}

	now = now.Add(time.Millisecond)
	_, _ = drive(t, m, press('y', 0, "y"))
	select {
	case got := <-answer:
		resp, ok := got.value.(rpc.CommandExecutionRequestApprovalResponse)
		if !ok || resp.Decision != "accept" {
			t.Fatalf("answer = %#v, want accept at 500ms", got)
		}
	default:
		t.Fatal("approval did not fire at 500ms")
	}
}

func TestApprovalQueuePromotionRearmsGuard(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	first, second := make(chan requestAnswer, 1), make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(first))
	m, _ = drive(t, m, serverRequestMsg{
		method:    "item/fileChange/requestApproval",
		requestID: "r2",
		params:    []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"fc2","startedAtMs":2,"reason":"edit"}`),
		answer:    second,
	})
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, press('y', 0, "y"))
	<-first
	m, _ = drive(t, m, press('n', 0, "n"))
	if len(second) != 0 || len(m.approvals) != 1 {
		t.Fatal("promoted second approval was not re-armed for 500ms")
	}
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, press('n', 0, "n"))
	if len(second) != 1 || len(m.approvals) != 0 {
		t.Fatal("promoted second approval failed to fire at 500ms")
	}
}

func TestConfirmArmingBoundary(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m.conn.clock = func() time.Time { return now }
	m.executeSlash("new", "")
	now = now.Add(decisionArmWindow - time.Millisecond)
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd != nil || m.confirm == nil {
		t.Fatalf("confirm acted at 499ms: cmd=%v confirm=%v", cmd, m.confirm)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.confirm == nil {
		t.Fatal("confirm dismissed by Esc at 499ms")
	}
	now = now.Add(time.Millisecond)
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	if cmd == nil || m.confirm != nil {
		t.Fatalf("confirm failed at 500ms: cmd=%v confirm=%v", cmd, m.confirm)
	}
}

func TestQuestionArmingBoundary(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, choiceQuestion("q1")))
	now = now.Add(decisionArmWindow - time.Millisecond)
	m, cmd := drive(t, m, press('1', 0, "1"))
	if cmd != nil || len(answer) != 0 || m.approvals[0].card.isReview() {
		t.Fatal("question option picked at 499ms")
	}
	now = now.Add(time.Millisecond)
	m, _ = drive(t, m, press('1', 0, "1"))
	if !m.approvals[0].card.isReview() {
		t.Fatal("question option failed at 500ms")
	}
}

func openSteerableApproval(t *testing.T, clock func() time.Time) (*fakeCaller, model, chan requestAnswer) {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.conn.clock = clock
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle"},"turns":[]}}`)))
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(answer))
	return caller, m, answer
}

func assertSteerSent(t *testing.T, caller *fakeCaller, wantText, wantTurn string) {
	t.Helper()
	if len(caller.calls) == 0 || caller.calls[len(caller.calls)-1].method != "turn/steer" {
		t.Fatalf("calls = %#v, want turn/steer", caller.calls)
	}
	steer := caller.calls[len(caller.calls)-1].params.(rpc.TurnSteerParams)
	if steer.Input[0].Text != wantText || steer.ExpectedTurnID != wantTurn {
		t.Fatalf("steer = %#v, want %q on %q", steer, wantText, wantTurn)
	}
}

func TestSafeSteerWhileApproving(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	caller, m, answer := openSteerableApproval(t, func() time.Time { return now })

	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	m = typeText(t, m, "yes and no")
	if len(answer) != 0 {
		t.Fatalf("typing while steering fired approval: answers=%d", len(answer))
	}
	if got := m.input.composer.Value(); got != "yes and no" {
		t.Fatalf("draft = %q, want 'yes and no'", got)
	}

	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "Enter while steering sent no turn/steer")
	assertSteerSent(t, caller, "yes and no", "turn-1")
	if len(m.approvals) != 1 || m.thread.state != stateAwaitingApproval {
		t.Fatalf("steer closed approval or changed state: open=%d state=%q", len(m.approvals), m.thread.state)
	}
	_, _ = drive(t, m, press('y', 0, "y"))
	if len(answer) != 0 {
		t.Fatal("approval was not re-armed after steering submit")
	}
}

func TestSteerPasteAndEscRearmApproval(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	_, m, answer := openSteerableApproval(t, func() time.Time { return now })
	now = now.Add(decisionArmWindow)

	m, _ = drive(t, m, tea.PasteMsg{Content: "also run lint"})
	if !m.approvals[0].steer || m.input.composer.Value() != "also run lint" || len(answer) != 0 {
		t.Fatalf("paste did not enter safe steer mode: steer=%v draft=%q", m.approvals[0].steer, m.input.composer.Value())
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if len(answer) != 0 || m.approvals[0].steer {
		t.Fatal("Esc in steer mode cancelled approval instead of returning to card")
	}
	m, _ = drive(t, m, press('y', 0, "y"))
	if len(answer) != 0 {
		t.Fatal("returning to card via Esc did not re-arm 500ms guard")
	}
	now = now.Add(decisionArmWindow)
	_, _ = drive(t, m, press('y', 0, "y"))
	if len(answer) != 1 {
		t.Fatal("approval did not fire 500ms after returning to card")
	}
}

func TestFailedSteerRestoresSteerFocus(t *testing.T) {
	t.Parallel()
	caller := &refusedSteers{}
	m := newTestModel(caller, Options{})
	m.thread.id, m.thread.turnID = "t1", "turn-1"
	m.thread.state = stateRunning
	m, _ = drive(t, m, commandApprovalRequest(make(chan requestAnswer, 1)))
	m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
	m = typeText(t, m, "keep draft")
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "steer command missing")
	if m.input.composer.Value() != "keep draft" || !m.approvals[0].steer {
		t.Fatalf("failed steer lost draft=%q or steer=%v", m.input.composer.Value(), m.approvals[0].steer)
	}
}

func TestModalPasteIsolation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	m.openConfirm(confirmation{kind: confirmNew, title: "Start a new thread?", action: "Enter start"})
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, tea.PasteMsg{Content: "leaked"})
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("paste wrote %q into composer behind confirm panel", got)
	}
	if m.decisionArmed(m.confirm.armedAt) {
		t.Fatal("paste behind confirm panel did not re-arm guard")
	}

	m.confirm = nil
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, choiceQuestion("q1")))
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, tea.PasteMsg{Content: "leaked"})
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("paste wrote %q into composer behind choice question", got)
	}
	if m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatal("paste behind choice question did not re-arm guard")
	}
}

func TestOversizedAndRefusedPasteRearmsOpenDecisions(t *testing.T) {
	t.Parallel()
	oversized := tea.PasteMsg{Content: strings.Repeat("x", pasteLimit+1)}
	for _, tc := range []struct {
		name string
		msg  tea.Msg
	}{
		{name: "oversized paste msg", msg: oversized},
		{name: "terminal paste refused", msg: terminalPasteRefused{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertPasteRearmsApproval(t, tc.msg)
			assertPasteRearmsConfirmAndQuestion(t, tc.msg)
		})
	}
}

func assertPasteRearmsApproval(t *testing.T, pasteMsg tea.Msg) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, commandApprovalRequest(answer))
	now = now.Add(decisionArmWindow)

	m, _ = drive(t, m, pasteMsg)
	if m.input.composer.Value() != "" {
		t.Fatalf("refused paste mutated composer: %q", m.input.composer.Value())
	}
	if m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatalf("%T left approval armed", pasteMsg)
	}
	m, _ = drive(t, m, press('y', 0, "y"))
	if len(answer) != 0 {
		t.Fatalf("%T allowed immediate y acceptance", pasteMsg)
	}
	now = now.Add(decisionArmWindow)
	_, _ = drive(t, m, press('y', 0, "y"))
	if len(answer) != 1 {
		t.Fatalf("%T failed to accept after 500ms re-arm window", pasteMsg)
	}
}

func assertPasteRearmsConfirmAndQuestion(t *testing.T, pasteMsg tea.Msg) {
	t.Helper()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := newTestModel(new(fakeCaller), Options{})
	m.thread.id = "t1"
	m.conn.clock = func() time.Time { return now }
	m.openConfirm(confirmation{kind: confirmNew, title: "Start a new thread?", action: "Enter start"})
	now = now.Add(decisionArmWindow)

	m, _ = drive(t, m, pasteMsg)
	if m.decisionArmed(m.confirm.armedAt) {
		t.Fatalf("%T left confirm armed", pasteMsg)
	}
	m.confirm = nil

	m, _ = drive(t, m, questionRequest(make(chan requestAnswer, 1), choiceQuestion("q1")))
	now = now.Add(decisionArmWindow)
	m, _ = drive(t, m, pasteMsg)
	if m.decisionArmed(m.approvals[0].armedAt) {
		t.Fatalf("%T left choice question armed", pasteMsg)
	}
}

func TestTerminalPasteReaderResetsAwaitedOnPasteEnd(t *testing.T) {
	t.Parallel()
	r := &terminalPasteReader{}
	r.restore(nil, tea.PasteStartMsg{})
	if !r.awaited {
		t.Fatal("PasteStartMsg did not arm awaited")
	}
	r.restore(nil, tea.PasteEndMsg{})
	if r.awaited {
		t.Fatal("PasteEndMsg left awaited=true")
	}
}

func TestApprovalArmingCueTransitionsAt500ms(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{120, 36}, {80, 24}, {60, 24}} {
		now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
		m := newTestModel(nil, Options{})
		m.conn.clock = func() time.Time { return now }
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`)))
		first, second := make(chan requestAnswer, 1), make(chan requestAnswer, 1)
		m, _ = drive(t, m, commandApprovalRequest(first))
		m, _ = drive(t, m, serverRequestMsg{
			method: "item/fileChange/requestApproval", requestID: "r2",
			params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"fc2","startedAtMs":2,"reason":"edit"}`),
			answer: second,
		})
		openHeight := len(m.dockLines())
		now = now.Add(decisionArmWindow - time.Millisecond)
		unarmed := m.View().Content
		assertContains(t, unarmed, m.screen.dockTheme().paint(roleDim, "y accept · arming… · a accept for thread"))
		assertNoBackgroundSGR(t, "unarmed approval", unarmed)

		now = now.Add(time.Millisecond)
		armed := m.View().Content
		if strings.Contains(stripANSI(armed), "arming…") {
			t.Fatalf("%dx%d: arming cue remained after 500ms:\n%s", size[0], size[1], stripANSI(armed))
		}
		if len(m.dockLines()) != openHeight {
			t.Fatalf("%dx%d: arming transition changed dock height from %d to %d", size[0], size[1], openHeight, len(m.dockLines()))
		}
		assertPoint(t, armed, "y accept", nightFill, nightInk)

		m, _ = drive(t, m, press('y', 0, "y"))
		<-first
		promoted := m.View().Content
		assertContains(t, stripANSI(promoted), "y accept · arming…")
		assertNoBackgroundSGR(t, "promoted approval", promoted)
		now = now.Add(decisionArmWindow)
		assertPoint(t, m.View().Content, "y accept", nightFill, nightInk)

		m, _ = drive(t, m, press(tea.KeyTab, 0, ""))
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		assertContains(t, stripANSI(m.View().Content), "y accept · arming…")
		assertNoBackgroundSGR(t, "rearmed approval after steer esc", m.View().Content)
	}
}

func assertArmTickCmd(t *testing.T, cmd tea.Cmd, label string) {
	t.Helper()
	if cmd == nil {
		t.Fatalf("%s scheduled no repaint command", label)
	}
	start := time.Now()
	msgs := commandMsgs(cmd)
	elapsed := time.Since(start)
	if !hasMsg[approvalArmedMsg](msgs) {
		t.Fatalf("%s commands %T lack approvalArmedMsg", label, msgs)
	}
	if elapsed < decisionArmWindow {
		t.Fatalf("%s repaint fired after %v, want at least %v", label, elapsed, decisionArmWindow)
	}
}

func TestApprovalArmingSchedulesRepaintCommand(t *testing.T) {
	t.Parallel()
	t.Run("idle other-thread approval", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m := newTestModel(nil, Options{})
			m.thread.id, m.thread.state = "focused", stateIdle
			m, cmd := updateWithCommand(t, m, commandApprovalRequest(make(chan requestAnswer, 1)))
			if m.turnLive() {
				t.Fatal("other-thread approval made focused idle thread live")
			}
			m, _ = updateWithCommand(t, m, settledMsg{n: m.out.settleN})
			m, guarded := updateWithCommand(t, m, press('y', 0, "y"))
			if guarded != nil {
				t.Fatal("guarded key scheduled another timer")
			}
			assertContains(t, stripANSI(m.View().Content), "y accept · arming…")
			assertArmTickCmd(t, cmd, "other-thread approval")
			m, _ = updateWithCommand(t, m, approvalArmedMsg{})
			if strings.Contains(stripANSI(m.View().Content), "arming…") {
				t.Fatalf("arming cue stayed after approvalArmedMsg:\n%s", stripANSI(m.View().Content))
			}
		})
	})
	t.Run("DAL_NO_MOTION and steer esc rearm", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m := newTestModel(nil, Options{})
			m, _ = updateWithCommand(t, m, tea.EnvMsg([]string{"DAL_NO_MOTION=1", "TERM=xterm-256color"}))
			m.thread.id, m.thread.state = "t1", stateRunning
			m.screen.ticking = true
			m, cmd := updateWithCommand(t, m, commandApprovalRequest(make(chan requestAnswer, 1)))
			assertArmTickCmd(t, cmd, "DAL_NO_MOTION approval open")
			m, _ = updateWithCommand(t, m, press(tea.KeyTab, 0, ""))
			m, rearmCmd := updateWithCommand(t, m, press(tea.KeyEscape, 0, ""))
			assertArmTickCmd(t, rearmCmd, "steer esc rearm")
			m, _ = updateWithCommand(t, m, approvalArmedMsg{})
			if strings.Contains(stripANSI(m.View().Content), "arming…") {
				t.Fatalf("arming cue stayed after steer esc approvalArmedMsg:\n%s", stripANSI(m.View().Content))
			}
		})
	})
}
