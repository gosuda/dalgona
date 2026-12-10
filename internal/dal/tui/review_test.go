package tui

import (
	"fmt"
	"strings"
	"testing"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	"github.com/charmbracelet/x/ansi"
)

func reviewThreadStarted() notificationMsg {
	return newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`))
}

func reviewModel(t *testing.T, width, lines int) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
	m = rawUpdate(t, m, reviewThreadStarted())
	m = rawUpdate(t, m, commandOutput("seq", numberedOutput(lines)))
	return settleFrames(m)
}

func TestReviewShowsFullTextAndCloses(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 80, 300)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil {
		t.Fatal("ctrl+o did not open the review")
	}
	m = rawUpdate(t, m, press('G', 0, "G"))
	view := m.View()
	if !view.AltScreen {
		t.Fatal("the open review does not use the alternate screen")
	}
	if !strings.Contains(view.Content, "out-300") {
		t.Fatalf("line 300 is not reachable with G:\n%s", view.Content)
	}
	m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
	if m.View().AltScreen {
		t.Fatal("esc did not close the review")
	}
}

func TestReviewFrameBounded(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 100} {
		m := reviewModel(t, width, 300)
		m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
		assertFrame(t, strings.Split(m.View().Content, "\n"), width, 24)
	}
}

const shortReviewWidth = 40

func shortReviewContent(t *testing.T, height int, resizeFirst bool) string {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: shortReviewWidth, Height: 24})
	m = rawUpdate(t, m, reviewThreadStarted())
	m = rawUpdate(t, m, commandOutput("seq", numberedOutput(30)))
	m = settleFrames(m)
	short := tea.WindowSizeMsg{Width: shortReviewWidth, Height: height}
	if resizeFirst {
		m = rawUpdate(t, m, short)
	}
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if !resizeFirst {
		m = rawUpdate(t, m, short)
	}
	if m.review == nil {
		t.Fatal("ctrl+o did not open the review")
	}
	return m.View().Content
}

func assertShortReview(t *testing.T, content string, height int) {
	t.Helper()
	if got := lineCount(content); got > height {
		t.Fatalf("review view has %d lines, want at most %d:\n%s", got, height, content)
	}
	if height >= 2 {
		assertFrame(t, strings.Split(content, "\n"), shortReviewWidth, height)
	}
	text := ansi.Strip(content)
	for _, part := range []struct {
		name, marker string
		minHeight    int
	}{{"entry text", "seq", 1}, {"header", "Review · ", 3}, {"footer", "Esc close", 4}} {
		if got, want := strings.Contains(text, part.marker), height >= part.minHeight; got != want {
			t.Fatalf("%s shown %t, want %t:\n%s", part.name, got, want, text)
		}
	}
}

func TestReviewViewFitsShortWindow(t *testing.T) {
	t.Parallel()
	for height := 1; height <= 6; height++ {
		for _, resizeFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("height %d resized before open %t", height, resizeFirst), func(t *testing.T) {
				t.Parallel()
				assertShortReview(t, shortReviewContent(t, height, resizeFirst), height)
			})
		}
	}
}

func TestReviewHoldsRowsUntilClose(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = rawUpdate(t, m, reviewThreadStarted())
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
	m = rawUpdate(t, m, commandOutput("one", "one"))
	m = rawUpdate(t, m, printedMsg{})
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	held := len(m.out.pending)
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
	m = rawUpdate(t, m, commandOutput("two", "two"))
	if len(m.out.pending) <= held || m.out.printing {
		t.Fatalf("a row finished while the review is open: pending %d, printing %t", len(m.out.pending), m.out.printing)
	}
	m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
	if !m.out.settling || m.out.printing {
		t.Fatalf("closing the review must wait for the frame to settle: settling %t, printing %t", m.out.settling, m.out.printing)
	}
	m = rawUpdate(t, m, settledMsg{n: m.out.settleN})
	if !m.out.printing || len(m.out.pending) != 0 {
		t.Fatalf("the held row did not print after close: printing %t, pending %d", m.out.printing, len(m.out.pending))
	}
}

func TestQuitKeysCloseTheReviewFirst(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 80, 3)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	m = rawUpdate(t, m, press('c', tea.ModCtrl, ""))
	if m.review != nil || m.View().AltScreen {
		t.Fatal("the first ctrl+c left the review open")
	}
	if m.hint.text != "Ctrl+C again to exit" || m.quitting {
		t.Fatalf("the first ctrl+c gave hint %q, quitting %v; want the exit hint and no quit", m.hint.text, m.quitting)
	}
	m = rawUpdate(t, m, press('c', tea.ModCtrl, ""))
	if m.review != nil || !m.quitting {
		t.Fatalf("the second ctrl+c gave review %v, quitting %v; want no review and a quit", m.review != nil, m.quitting)
	}
}

func TestSuspendKeyClosesTheReviewFirst(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 80, 3)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	updated, command := m.Update(press('z', tea.ModCtrl, ""))
	m = updated.(model)
	if m.review != nil || !hasMsg[tea.SuspendMsg](commandMsgs(command)) {
		t.Fatalf("ctrl+z gave review %v and no suspend; want no review and a suspend", m.review != nil)
	}
}

func TestReviewOpensAndClosesOnlyByKey(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 80, 3)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 30})
	m = rawUpdate(t, m, spinner.TickMsg{})
	if !m.View().AltScreen {
		t.Fatal("a size or tick message closed the review")
	}
	m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
	if m.View().AltScreen {
		t.Fatal("esc did not close the review")
	}
}

func TestReviewOfApprovalShowsCommandOnlyWhenPresent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, method, params, want, absent string
	}{
		{
			name:   "command approval",
			method: "item/commandExecution/requestApproval",
			params: `{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"make all"}`,
			want:   "$ make all",
		},
		{
			name:   "file change approval",
			method: "item/fileChange/requestApproval",
			params: `{"threadId":"t1","turnId":"turn-1","itemId":"fc1","startedAtMs":1,"reason":"edit a.go"}`,
			want:   "edit a.go",
			absent: "$ ",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := reviewModel(t, 80, 3)
			m = rawUpdate(t, m, serverRequestMsg{method: tc.method, answer: make(chan requestAnswer, 1), params: []byte(tc.params)})
			m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
			if m.review == nil || m.review.live == nil {
				t.Fatal("ctrl+o did not open the review on the open approval")
			}
			text := m.review.live.text
			if !strings.Contains(text, tc.want) {
				t.Fatalf("review of the approval lacks %q:\n%s", tc.want, text)
			}
			if tc.absent != "" && strings.Contains(text, tc.absent) {
				t.Fatalf("review of the approval has a bare command line %q:\n%s", tc.absent, text)
			}
		})
	}
}

func TestReviewRequestsFocusReports(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 80, 3)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if !m.View().ReportFocus {
		t.Fatal("the open review does not request focus reports")
	}
}

func TestReviewHeaderCountsHeldRows(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 80, 3)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	m.commit("held:1", []string{"one"})
	m.commit("held:2", []string{"two"})
	header, _, _ := strings.Cut(m.reviewView(), "\n")
	if !strings.Contains(header, "· 2 waiting") {
		t.Fatalf("the review header does not count the two held rows: %q", header)
	}
}

func judgedToolNotification(verdict, summary string) notificationMsg {
	return newNotification("dalgona/tool/judged", []byte(
		`{"threadId":"t1","turnId":"turn-1","itemId":"call_7","verdict":"`+verdict+`","summary":"`+summary+`","paths":["a.go"]}`))
}

func judgedToolNotificationIn(turn, item, verdict, summary string) notificationMsg {
	return newNotification("dalgona/tool/judged", []byte(
		`{"threadId":"t1","turnId":"`+turn+`","itemId":"`+item+`","verdict":"`+verdict+`","summary":"`+summary+`","paths":["a.go"]}`))
}

func judgedTurnNotification(verdict, summary string) notificationMsg {
	return newNotification("dalgona/turn/judged", []byte(
		`{"threadId":"t1","turnId":"turn-1","verdict":"`+verdict+`","summary":"`+summary+`","paths":["a.go"]}`))
}

func TestJudgedToolRowKeyIsTurnScoped(t *testing.T) {
	t.Parallel()
	m := schemaStartedModel(t)
	m, _ = drive(t, m, judgedToolNotification("flagged", "Flagged: removed code"))
	if len(m.out.entries) == 0 {
		t.Fatal("flagged tool review printed no row")
	}
	if key := m.out.entries[len(m.out.entries)-1].key; key != "review:t1:turn-1:call_7" {
		t.Fatalf("tool review row key %q, want review:t1:turn-1:call_7", key)
	}
	before := len(m.out.entries)
	m, _ = drive(t, m, judgedToolNotification("flagged", "Flagged: removed code"))
	if len(m.out.entries) != before {
		t.Fatalf("a repeated tool review added a row: %d entries, want %d", len(m.out.entries), before)
	}
}

func TestReviewRowsShareCallIDAcrossTurns(t *testing.T) {
	t.Parallel()
	m := schemaStartedModel(t)
	m, _ = drive(t, m, judgedToolNotificationIn("turn-1", "c1", "flagged", "Flagged: removed code"))
	m, _ = drive(t, m, judgedToolNotificationIn("turn-2", "c1", "flagged", "Flagged: removed code"))
	if len(m.out.entries) != 2 {
		t.Fatalf("one call id in two turns printed %d rows, want 2", len(m.out.entries))
	}
	want := []string{"review:t1:turn-1:c1", "review:t1:turn-2:c1"}
	for i, key := range want {
		if m.out.entries[i].key != key {
			t.Fatalf("row %d key %q, want %q", i, m.out.entries[i].key, key)
		}
	}
	before := len(m.out.entries)
	m, _ = drive(t, m, judgedToolNotificationIn("turn-1", "c1", "flagged", "Flagged: removed code"))
	if len(m.out.entries) != before {
		t.Fatalf("a repeated call id in one turn added a row: %d entries, want %d", len(m.out.entries), before)
	}
}

func TestToolJudgedPrintsFlaggedRow(t *testing.T) {
	t.Parallel()
	m := schemaStartedModel(t)
	m, command := drive(t, m, judgedToolNotification("flagged", "Flagged: removed code"))
	if command == nil {
		t.Fatal("flagged review did not print a row")
	}
	assertContains(t, lastEntry(t, m), "review", "Flagged: removed code", "a.go")
	m.screen.width = 120
	row := m.renderReviewRow("flagged", "Flagged: removed code", []string{"a.go"}, reviewAttribution{})
	text := strings.Join(row, "\n")
	first := strings.Index(text, "review")
	second := strings.Index(text, "Flagged: removed code")
	third := strings.Index(text, "a.go")
	if first < 0 || second < first || third < second {
		t.Fatalf("row %q does not read review, summary, path in order", text)
	}
}

func TestToolJudgedCleanPrintsNothing(t *testing.T) {
	t.Parallel()
	m := schemaStartedModel(t)
	before := len(m.out.entries)
	m, command := drive(t, m, judgedToolNotification("clean", "No problems found"))
	if command != nil || len(m.out.pending) != 0 || len(m.out.entries) != before {
		t.Fatalf("clean review printed: command %v, pending %q", command, m.out.pending)
	}
}

func TestReviewRowVerbosity(t *testing.T) {
	t.Parallel()
	cases := []struct {
		verdict, summary string
		level            string
		want             bool
	}{
		{"flagged", "Flagged: removed code", "low", true},
		{"flagged", "Flagged: removed code", "medium", true},
		{"flagged", "Flagged: removed code", "high", true},
		{"error", "Failed: boom", "low", true},
		{"error", "Failed: boom", "medium", true},
		{"error", "Failed: boom", "high", true},
		{"uncertain", "Uncertain: removed code", "low", false},
		{"uncertain", "Uncertain: removed code", "medium", false},
		{"uncertain", "Uncertain: removed code", "high", true},
		{"clean", "No problems found", "low", false},
		{"clean", "No problems found", "medium", false},
		{"clean", "No problems found", "high", false},
	}
	for _, tc := range cases {
		for _, method := range []string{"tool", "turn"} {
			m := schemaStartedModel(t)
			m.screen.verbosity = tc.level
			before := len(m.out.entries)
			note := judgedToolNotification(tc.verdict, tc.summary)
			if method == "turn" {
				note = judgedTurnNotification(tc.verdict, tc.summary)
			}
			m, _ = drive(t, m, note)
			if got := len(m.out.entries) > before; got != tc.want {
				t.Fatalf("%s %s at %s: printed %t, want %t", method, tc.verdict, tc.level, got, tc.want)
			}
		}
	}
}

func emulatedRowBold(t *testing.T, row string) bool {
	t.Helper()
	em := cvt.NewEmulator(120, 3)
	text := strings.ReplaceAll(row, "\n", "\r\n")
	if _, err := em.Write([]byte("\x1b[1mB\x1b[m\r\n" + text)); err != nil {
		t.Fatal(err)
	}
	bold := em.CellAt(0, 0).Style.Attrs
	if bold == 0 {
		t.Fatal("the bold reference cell carries no attributes")
	}
	for x := range 120 {
		cell := em.CellAt(x, 1)
		if cell == nil || strings.TrimSpace(cell.Content) == "" {
			continue
		}
		if cell.Style.Attrs&bold != 0 {
			return true
		}
	}
	return false
}

func TestReviewRowErrorIsBold(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m.screen.width = 120
	m.screen.theme = newTheme(themeNight, true)
	failed := strings.Join(m.renderReviewRow("error", "Failed: boom", []string{"a.go"}, reviewAttribution{}), "\n")
	if !strings.Contains(stripANSI(failed), "Failed: boom") {
		t.Fatalf("error row lost its text: %q", failed)
	}
	if !emulatedRowBold(t, failed) {
		t.Fatalf("no bold cell on the error row: %q", failed)
	}
	flagged := strings.Join(m.renderReviewRow("flagged", "Flagged: removed code", []string{"a.go"}, reviewAttribution{}), "\n")
	if !strings.Contains(stripANSI(flagged), "Flagged: removed code") {
		t.Fatalf("flagged row lost its text: %q", flagged)
	}
	if emulatedRowBold(t, flagged) {
		t.Fatalf("a bold cell is on the flagged row: %q", flagged)
	}
}

func TestReviewRowsFitTheScreenWidthMethod(t *testing.T) {
	t.Parallel()
	for _, row := range []string{
		"क्षत्रिय สวัสดีครับ مرحبا بالعالم",
		strings.Repeat("\U00002764\U0000FE0F ", 30),
	} {
		for _, method := range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
			m := newTestModel(new(fakeCaller), Options{})
			m.screen.method = method
			m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 40, Height: 8})
			m.commit("wide", []string{row})
			m = settleFrames(m)
			m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
			content := m.View().Content
			if got := lineCount(content); got > 7 {
				t.Fatalf("method %v: review has %d rows, want at most 7:\n%s", method, got, content)
			}
			for _, line := range strings.Split(content, "\n") {
				if cells := m.screen.cells(line); cells > 39 {
					t.Fatalf("method %v: review row has %d cells, want at most 39: %q", method, cells, line)
				}
			}
		}
	}
}

func TestReviewStaysPinnedByEntryKeyAcrossEvictions(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	for i := range maxReviewEntries {
		m.commit(fmt.Sprintf("item:%04d", i), []string{fmt.Sprintf("body-%04d", i)})
	}
	m = settleFrames(m)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	m.setReviewEntry(500)
	if m.review.entryKey != "item:0500" || !strings.Contains(m.reviewView(), "body-0500") {
		t.Fatalf("initial entryKey=%q view=%q", m.review.entryKey, m.reviewView())
	}
	for i := maxReviewEntries; i < maxReviewEntries+25; i++ {
		m.commit(fmt.Sprintf("item:%04d", i), []string{fmt.Sprintf("body-%04d", i)})
	}
	m.fitReview()
	if m.review.entryKey != "item:0500" || m.review.index != 475 {
		t.Fatalf("after eviction shift: entryKey=%q index=%d, want item:0500 at index 475", m.review.entryKey, m.review.index)
	}
	if !strings.Contains(m.reviewView(), "body-0500") {
		t.Fatalf("review drifted to another entry:\n%s", m.reviewView())
	}
}

func TestReviewWrapCacheEvictsFIFOWithoutClearingVisibleLines(t *testing.T) {
	t.Parallel()
	m := reviewModel(t, 40, reviewWrapLines+40)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	r := m.review
	for i := range reviewWrapLines + 5 {
		_ = r.rowsAt(&m.screen, i)
	}
	if len(r.wrapped) != reviewWrapLines || len(r.wrapOrder) != reviewWrapLines {
		t.Fatalf("wrap cache size = (%d, %d), want %d", len(r.wrapped), len(r.wrapOrder), reviewWrapLines)
	}
	for evicted := range 5 {
		if _, ok := r.wrapped[evicted]; ok {
			t.Fatalf("oldest line %d was not evicted by FIFO", evicted)
		}
	}
	for kept := 5; kept < reviewWrapLines+5; kept++ {
		if _, ok := r.wrapped[kept]; !ok {
			t.Fatalf("recent line %d was dropped from FIFO wrap cache", kept)
		}
	}
}
