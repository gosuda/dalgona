package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func assertDisarmedDecision(t *testing.T, view string) {
	t.Helper()
	plain := stripANSI(view)
	assertContains(t, plain, "Please wait")
	for _, key := range []string{"y accept", "a accept", "n decline", "Esc cancel", "Enter revert", "Esc keep"} {
		if strings.Contains(plain, key) {
			t.Fatalf("disarmed card offers %q:\n%s", key, plain)
		}
	}
}

func TestDecisionCommandEvidenceSurvivesProfileAndScroll(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 120} {
		for _, profile := range []string{"ascii", "unicode", "nerd"} {
			t.Run(fmt.Sprintf("%s/%d", profile, width), func(t *testing.T) {
				t.Parallel()
				checkDecisionCommand(t, profile, width)
			})
		}
	}
}

func checkDecisionCommand(t *testing.T, profile string, width int) {
	t.Helper()
	m := newTestModel(nil, Options{Sandbox: "read-only"})
	m.screen.iconsSetting = profile
	m.thread.id, m.thread.title, m.conn.machine = "t1", "Parser", "build-box"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 12})
	request := commandApprovalRequest(make(chan requestAnswer, 1))
	request.params = []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"cwd":"/work/very-long-directory-with-a-stable-tail/project-tail","command":"printf '한 · ↓'\nnext\u001b","reason":"Check → output"}`)
	m, _ = drive(t, m, request)
	assertDisarmedDecision(t, m.View().Content)
	m = armModel(m)
	frame := stripANSI(m.View().Content)
	assertFrame(t, strings.Split(frame, "\n"), width, 12)
	assertContains(t, frame, "$ printf '한 · ↓'", "next<U+001B>", "project-tail", "reason: Check → output")
	if profile == "ascii" {
		assertContains(t, frame, "+- Approval : Run command", "v ", "y accept : a accept for thread", "n decline : Esc cancel")
	} else {
		assertContains(t, frame, "╭─ Approval · Run command", "↓ ", "y accept · a accept for thread", "n decline · Esc cancel")
	}
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	full := stripANSI(m.review.live.text)
	assertContains(t, full, "$ printf '한 · ↓'\nnext<U+001B>", "/work/very-long-directory-with-a-stable-tail/project-tail", "reason: Check → output", "Target build-box", "Parser (t1)", "Sandbox read-only", "executable prefix", "escalation", "Compound commands", "this thread", "restart", "interrupt", "Timeout never grants approval.")
	m, _ = drive(t, m, press(tea.KeyEnd, 0, ""))
	assertContains(t, stripANSI(m.View().Content), "Timeout never grants approval.")
	if profile == "ascii" {
		assertContains(t, stripANSI(m.View().Content), "Review : ", "Up/Down")
	}
}

func TestDecisionMissingReasonAndEscalationAreNotInferred(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{Sandbox: "workspace-write"})
	m.thread.id = "t1"
	request := commandApprovalRequest(make(chan requestAnswer, 1))
	request.params = []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c1","startedAtMs":1,"command":"first && second","escalated":true}`)
	m, _ = drive(t, m, request)
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	text := stripANSI(m.review.live.text)
	assertContains(t, text, "$ first && second", "Reason not supplied", "outside the harness sandbox", "Compound commands do not create grants.")
	for _, invented := range []string{"Sandbox workspace-write", "Matching first", "0:00", "5:00"} {
		if strings.Contains(text, invented) {
			t.Fatalf("invented approval evidence %q in %q", invented, text)
		}
	}
}

func decisionPatch(path, addition string) notificationMsg {
	return newNotification("item/fileChange/patchUpdated", []byte(fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","itemId":"fc1","changes":[{"path":%q,"kind":{"type":"update"},"diff":"--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+%s\n","additions":1,"deletions":1}]}`, path, addition)))
}

func TestDecisionFileEvidenceKeepsPathAndNamedToolScope(t *testing.T) {
	t.Parallel()
	const path = "src/very/long/tree/with/many/folders/parser-tail.go"
	m := newTestModel(nil, Options{Sandbox: "workspace-write"})
	m.thread.id, m.thread.cwd, m.screen.iconsSetting = "t1", "/repo", "ascii"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	m, _ = drive(t, m, decisionPatch(path, "new · →"))
	m, _ = drive(t, m, fileApprovalRequest(make(chan requestAnswer, 1)))
	frame := stripANSI(m.View().Content)
	assertContains(t, frame, "parser-tail.go +1 -1", "-old", "+new · →")
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	text := stripANSI(m.review.live.text)
	assertContains(t, text, path+" +1 -1", "-old", "+new · →", "1 file", "cwd /repo", "Sandbox workspace-write", "reason: edit a.go", "named tool", "restart")
	if strings.Contains(text, "executable prefix") || strings.Contains(text, "$ ") {
		t.Fatalf("file approval offered a command grant: %q", text)
	}
}

func TestDecisionOverflowCountsWrappedRowsAndKeepsActions(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 120} {
		m := armModel(shortApprovalModel(t, width, 12, commandApprovalRequest))
		m.approvals[0].command = strings.Repeat("1", 73) + "\n2\n3\n4\n5"
		frames := 0
		first := stripANSI(m.View().Content)
		var last string
		for range 80 {
			frame := stripANSI(m.View().Content)
			assertFrame(t, strings.Split(frame, "\n"), width, 12)
			if frame == last {
				break
			}
			last = frame
			frames++
			m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
		}
		assertContains(t, first, fmt.Sprintf("↓ %d more lines", frames), "y accept · a accept for thread")
		if width == 40 {
			assertContains(t, first, "n decline · Esc cancel · Ctrl+O view")
		}
		if strings.Contains(last, "more lines") || !strings.Contains(last, "Timeout never grants approval.") {
			t.Fatalf("invalid final evidence window: %q", last)
		}
	}
}

func decisionQuestion(id string, expires, server int64, defaults string) serverRequestMsg {
	data := fmt.Sprintf(`{"threadId":"t1","turnId":"turn-1","itemId":%q,"isBlocking":true,"expiresAt":%d,"serverTime":%d,"questions":[{"id":"q1","header":"Pick","question":"Which?","isOther":true,"isSecret":false,"multiSelect":false,"options":[{"id":"o1","label":"First","description":"One"},{"id":"o2","label":"Second","description":"Two"}],"default":%s}]}`, id, expires, server, defaults)
	request := questionRequest(make(chan requestAnswer, 1), data)
	request.requestID = id
	return request
}

func TestDecisionQueueUsesEarliestHostDeadlineAcrossReplayAndPromotion(t *testing.T) {
	t.Parallel()
	m := shortApprovalModel(t, 40, 12, commandApprovalRequest)
	now := m.approvals[0].armedAt
	m.conn.clock = func() time.Time { return now }
	m.input.composer.SetValue("keep draft")
	armedAt := m.approvals[0].armedAt
	first := decisionQuestion("later", 72_001, 10_000, `{}`)
	m, _ = drive(t, m, first)
	now = now.Add(time.Second)
	m, _ = drive(t, m, questionRequest(make(chan requestAnswer, 1), questionParamsJSON))
	m, _ = drive(t, m, decisionQuestion("soon", 90_001, 80_000, `{"picks":["o1"]}`))
	assertContains(t, stripANSI(m.View().Content), "+3 0:11")
	now = now.Add(time.Millisecond)
	m, _ = drive(t, m, first)
	assertContains(t, stripANSI(m.View().Content), "+3 0:10")
	if !m.approvals[0].armedAt.Equal(armedAt) || m.approvals[0].steer || m.input.composer.Value() != "keep draft" {
		t.Fatal("arrival or replay changed the pinned request's guard or draft")
	}
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	assertContains(t, m.review.live.text, "Queued question", "Recommendations apply at timeout")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	now = now.Add(10 * time.Second)
	assertContains(t, stripANSI(m.View().Content), "+3 0:00")
	m, _ = drive(t, m, newNotification("serverRequest/resolved", []byte(`{"threadId":"t1","requestId":"soon","resolution":"timedOut"}`)))
	assertContains(t, stripANSI(m.View().Content), "+2 0:51")
	m, _ = drive(t, m, press('n', 0, "n"))
	if m.approvals[0].requestID != "later" || m.approvals[0].deadline.Sub(now) != 51*time.Second || !m.approvals[0].armedAt.Equal(now) {
		t.Fatal("promotion reset the original deadline or failed to restart the key guard")
	}
	if got := m.queuedSuffix(24); got != "+1" {
		t.Fatalf("undated question inherited a clock: %q", got)
	}
}

func TestDecisionQueueRejectsMissingHostTime(t *testing.T) {
	t.Parallel()
	m := shortApprovalModel(t, 40, 12, commandApprovalRequest)
	if got := m.queuedSuffix(40); got != "" {
		t.Fatalf("empty queue got %q", got)
	}
	invalid := decisionQuestion("missing-host-time", 3_900, 0, `{}`)
	m, _ = drive(t, m, invalid)
	select {
	case response := <-invalid.answer:
		if response.err == nil || m.queuedSuffix(40) != "" {
			t.Fatal("invalid host time was accepted or queued")
		}
	default:
		t.Fatal("invalid host time did not produce an error reply")
	}
}

func TestDecisionTitleProtectsCountAndForegroundClock(t *testing.T) {
	t.Parallel()
	m := shortApprovalModel(t, 40, 12, commandApprovalRequest)
	now := time.Unix(100, 0)
	m.conn.clock = func() time.Time { return now }
	m, _ = drive(t, m, questionRequest(make(chan requestAnswer, 1), questionParamsJSON))
	if got := m.queuedSuffix(40); got != "+1" {
		t.Fatalf("undated question got %q", got)
	}
	m, _ = drive(t, m, decisionQuestion("due", 61_000, 1_000, `{}`))
	for width, want := range map[int]string{9: "0:15 +2", 25: "0:15 +2 1:00"} {
		title := m.decisionTitle("A long question title", "0:15", width)
		if !strings.HasSuffix(title, want) || m.screen.cells(title) > width {
			t.Fatalf("%d-cell title %q lost %s", width, title, want)
		}
	}
}

func reviewToEnd(t *testing.T, m model) model {
	t.Helper()
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	m, _ = drive(t, m, press(tea.KeyEnd, 0, ""))
	m, _ = drive(t, m, press('y', 0, "y"))
	if m.review == nil || len(m.approvals[0].answer) != 0 {
		t.Fatal("review answered the approval")
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	return m
}

func TestDecisionShortPositiveRequiresCompleteReviewAndVisibleAction(t *testing.T) {
	t.Parallel()
	for _, width := range []int{32, 40, 120} {
		for _, height := range []int{4, 5} {
			for _, key := range []rune{'y', 'a'} {
				checkShortPositive(t, width, height, key)
			}
		}
	}
}

func checkShortPositive(t *testing.T, width, height int, key rune) {
	t.Helper()
	m := armModel(shortApprovalModel(t, width, height, longCommandApproval))
	answer := m.approvals[0].answer
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, _ = drive(t, armModel(m), press(key, 0, string(key)))
	if len(answer) != 0 || strings.Contains(stripANSI(m.View().Content), "y accept") {
		t.Fatal("opening without inspecting the end unlocked an approval")
	}
	m = armModel(reviewToEnd(t, m))
	if height == 4 {
		m, _ = drive(t, m, press(key, 0, string(key)))
		if len(answer) != 0 {
			t.Fatal("hidden positive action worked after Review")
		}
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 5})
	}
	grant := "a accept for thread"
	if width == 32 {
		grant = "a for thread"
	}
	assertContains(t, stripANSI(m.View().Content), "y accept", grant)
	m, _ = drive(t, m, press(key, 0, string(key)))
	if len(answer) != 1 || len(m.approvals) != 0 {
		t.Fatalf("reviewed visible action %q did not answer exactly once", key)
	}
}

func scrollBackFromDecisionEnd(t *testing.T, m model, down, up tea.Msg) model {
	t.Helper()
	const tail = "Timeout never grants approval."
	for steps := 0; !strings.Contains(stripANSI(m.View().Content), tail); steps++ {
		if steps == 64 {
			t.Fatal("the end of Review was not reachable")
		}
		m, _ = drive(t, m, down)
	}
	m, _ = drive(t, m, up)
	if strings.Contains(stripANSI(m.View().Content), tail) {
		t.Fatal("scrolling back did not move the end off screen")
	}
	return m
}

func TestDecisionReviewKeepsEndAfterScrollingBack(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		down, up tea.Msg
	}{
		{"End", press(tea.KeyEnd, 0, ""), press(tea.KeyUp, 0, "")},
		{"PageDown", press(tea.KeyPgDown, 0, ""), press(tea.KeyPgUp, 0, "")},
		{"Wheel", tea.MouseWheelMsg{Button: tea.MouseWheelDown}, tea.MouseWheelMsg{Button: tea.MouseWheelUp}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := armModel(shortApprovalModel(t, 40, 5, longCommandApproval))
			m.mouseEnabled = true
			first := m.approvals[0].answer
			m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
			assertContains(t, stripANSI(m.View().Content), "$ go test")
			m = scrollBackFromDecisionEnd(t, m, tc.down, tc.up)
			m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
			assertContains(t, stripANSI(m.View().Content), "y accept")
			replay := longCommandApproval(make(chan requestAnswer, 1))
			m, _ = drive(t, m, replay)
			drive(t, m, press('y', 0, "y"))
			if len(first) != 0 || len(replay.answer) != 1 {
				t.Fatal("completed Review did not authorize only the unchanged replay")
			}
			assertApprovalDecision(t, replay.answer, "accept")
		})
	}
}

func TestDecisionReviewRequiresVisibleApprovalEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		steps []tea.Msg
	}{
		{"partial", []tea.Msg{press(tea.KeyDown, 0, "")}},
		{"other entry", []tea.Msg{press('[', 0, "["), press(tea.KeyEnd, 0, ""), press(']', 0, "]")}},
		{"resize only", []tea.Msg{tea.WindowSizeMsg{Width: 120, Height: 100}}},
		{"hidden", []tea.Msg{tea.WindowSizeMsg{}, press(tea.KeyEnd, 0, "")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := armModel(shortApprovalModel(t, 40, 5, longCommandApproval))
			answer := m.approvals[0].answer
			m.commit("item:earlier", []string{"Earlier result"})
			m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
			assertContains(t, stripANSI(m.View().Content), "$ go test")
			for _, step := range tc.steps {
				m, _ = drive(t, m, step)
			}
			m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 5})
			assertContains(t, stripANSI(m.View().Content), "Review to end")
			m, _ = drive(t, m, press('y', 0, "y"))
			if len(answer) != 0 || len(m.approvals) != 1 {
				t.Fatal("unseen approval end enabled acceptance")
			}
		})
	}
}

func TestDecisionReviewCannotCreditPromotedRequestWithSameItem(t *testing.T) {
	t.Parallel()
	m := armModel(shortApprovalModel(t, 40, 5, longCommandApproval))
	next := longCommandApproval(make(chan requestAnswer, 1))
	next.requestID = "next"
	m, _ = drive(t, m, next)
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	m, _ = drive(t, m, newNotification("serverRequest/resolved", []byte(`{"threadId":"t1","requestId":"r2","resolution":"answered"}`)))
	m, _ = drive(t, m, press(tea.KeyEnd, 0, ""))
	assertContains(t, stripANSI(m.View().Content), "Timeout never grants approval.")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m = armModel(m)
	assertContains(t, stripANSI(m.View().Content), "Review to end")
	m, _ = drive(t, m, press('a', 0, "a"))
	if len(next.answer) != 0 || len(m.approvals) != 1 {
		t.Fatal("a promoted request inherited the previous request's Review")
	}
}

func TestDecisionReplayKeepsOnlyUnchangedCommandCredit(t *testing.T) {
	t.Parallel()
	m := armModel(shortApprovalModel(t, 40, 5, commandApprovalRequest))
	first := m.approvals[0].answer
	m = armModel(reviewToEnd(t, m))
	next := commandApprovalRequest(make(chan requestAnswer, 1))
	m, _ = drive(t, m, next)
	assertContains(t, stripANSI(m.View().Content), "y accept")
	changed := commandApprovalRequest(make(chan requestAnswer, 1))
	changed.params = []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":2,"command":"go test ./changed"}`)
	m, _ = drive(t, m, changed)
	assertDisarmedDecision(t, m.View().Content)
	m, _ = drive(t, armModel(m), press('y', 0, "y"))
	if len(first)+len(next.answer)+len(changed.answer) != 0 {
		t.Fatal("changed command reused another request's review")
	}
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	assertContains(t, stripANSI(m.View().Content), "$ go test ./changed")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, _ = drive(t, m, press('n', 0, "n"))
	if len(m.approvals) != 0 || len(changed.answer) != 1 {
		t.Fatal("decline did not go to the replayed channel")
	}
	assertApprovalDecision(t, changed.answer, "decline")
}

func TestDecisionPatchInvalidatesReviewAndStagedClick(t *testing.T) {
	t.Parallel()
	for _, height := range []int{5, 12} {
		m := newTestModel(nil, Options{})
		m.mouseEnabled, m.thread.id = true, "t1"
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: height})
		m, _ = drive(t, m, decisionPatch("a.go", "first"))
		answer := make(chan requestAnswer, 1)
		m, _ = drive(t, m, fileApprovalRequest(answer))
		m = armModel(reviewToEnd(t, m))
		click := clickText(t, m, "y accept")
		m, _ = drive(t, m, click)
		m, _ = drive(t, m, decisionPatch("a.go", "second"))
		m, _ = drive(t, armModel(m), click)
		if height == 5 {
			m, _ = drive(t, m, press('a', 0, "a"))
		}
		if len(answer) != 0 {
			t.Fatalf("height %d: different diff inherited review or first click", height)
		}
		m, _ = drive(t, m, press('n', 0, "n"))
		if len(answer) != 1 || len(m.approvals) != 0 {
			t.Fatal("changed evidence blocked refusal")
		}
		assertApprovalDecision(t, answer, "decline")
	}
}

func TestDecisionReviewScrollbackSurvivesOnlyUnchangedPatches(t *testing.T) {
	t.Parallel()
	for _, addition := range []string{"one", "two"} {
		m := newTestModel(nil, Options{})
		m.thread.id = "t1"
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 5})
		m, _ = drive(t, m, decisionPatch("a.go", "one"))
		answer := make(chan requestAnswer, 1)
		m, _ = drive(t, m, fileApprovalRequest(answer))
		m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
		m = scrollBackFromDecisionEnd(t, m, press(tea.KeyEnd, 0, ""), press(tea.KeyUp, 0, ""))
		m, _ = drive(t, m, decisionPatch("a.go", addition))
		m, _ = drive(t, m, decisionPatch("a.go", "one"))
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		drive(t, armModel(m), press('a', 0, "a"))
		if accepted := len(answer) == 1; accepted != (addition == "one") {
			t.Fatalf("patch sequence one → %s → one: accepted = %t", addition, accepted)
		}
	}
}

func TestDecisionReviewDuringPatchCannotAuthorizeAnotherDiff(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.thread.id = "t1"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 5})
	m, _ = drive(t, m, decisionPatch("a.go", "one"))
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, fileApprovalRequest(answer))
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	m, _ = drive(t, m, decisionPatch("a.go", "two"))
	m, _ = drive(t, m, press(tea.KeyEnd, 0, ""))
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, _ = drive(t, armModel(m), press('a', 0, "a"))
	if len(answer) != 0 || len(m.approvals) != 1 {
		t.Fatal("reviewing a stale diff authorized its replacement")
	}
	m = armModel(reviewToEnd(t, m))
	m, _ = drive(t, m, decisionPatch("a.go", "three"))
	m, _ = drive(t, m, decisionPatch("a.go", "two"))
	drive(t, m, press('y', 0, "y"))
	if len(answer) != 0 {
		t.Fatal("returning to an earlier diff revived invalidated review credit")
	}
}

func TestDecisionShortRefusalNeedsNoReviewButTwoPointerClicks(t *testing.T) {
	t.Parallel()
	for _, height := range []int{4, 5} {
		m := shortApprovalModel(t, 40, height, longCommandApproval)
		m.mouseEnabled, m.screen.iconsSetting = true, "ascii"
		answer := m.approvals[0].answer
		assertDisarmedDecision(t, m.View().Content)
		m = armModel(m)
		click := clickText(t, m, "n decline")
		m, _ = drive(t, m, click)
		if len(answer) != 0 {
			t.Fatal("one pointer click answered the decision")
		}
		m, _ = drive(t, m, click)
		if len(answer) != 1 || len(m.approvals) != 0 {
			t.Fatal("refusal required positive review credit")
		}
		assertApprovalDecision(t, answer, "decline")
	}
}
