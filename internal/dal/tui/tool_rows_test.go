package tui

import (
	json "encoding/json/v2"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/cvt"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func toolCells(t *testing.T, text string, width, height int) string {
	t.Helper()
	em := cvt.NewEmulator(width, height)
	if _, err := em.Write([]byte(strings.ReplaceAll(text, "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(em.String())
}

func normalizedItemLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	return strings.Join(lines, "\n")
}

func TestUnknownItemCompletionLimitsOnlyScrollback(t *testing.T) {
	t.Parallel()
	head := countedLines("start", 3)
	tail := countedLines("detail", 9) + "\nfinal-diagnostic"
	full := head + "\n" + tail
	short := head + "\nlast"
	briefFailure := "first\n" + tail
	for _, tc := range []struct {
		name, level, status, icons, output, want string
	}{
		{"short success", verbosityMedium, rpc.StatusCompleted, "unicode", short, short},
		{"low success", verbosityLow, rpc.StatusCompleted, "ascii", head + "\nextra\nlast", head + "\n... 2 more lines : ctrl+o"},
		{"medium success", verbosityMedium, rpc.StatusCompleted, "unicode", full, head + "\n… 10 more lines · ctrl+o"},
		{"high success", verbosityHigh, rpc.StatusCompleted, "unicode", full, full},
		{"short failure", verbosityLow, rpc.StatusFailed, "unicode", briefFailure, briefFailure},
		{"low failure", verbosityLow, rpc.StatusFailed, "ascii", "first\nextra\n" + tail, "... 2 earlier lines : ctrl+o\n" + tail},
		{"medium failure", verbosityMedium, rpc.StatusFailed, "unicode", full, "… 3 earlier lines · ctrl+o\n" + tail},
		{"high failure", verbosityHigh, rpc.StatusFailed, "unicode", full, "… 3 earlier lines · ctrl+o\n" + tail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			encoded, err := json.Marshal(tc.output)
			if err != nil {
				t.Fatal(err)
			}
			m := verbosityModel(t, tc.level)
			m.screen.iconsSetting = tc.icons
			m = notifyItem(t, m, "item/completed", `{"type":"futureReport","id":"report","status":"`+tc.status+`","aggregatedOutput":`+string(encoded)+`}`)
			chunk, _ := m.nextChunk(24)
			title, body, _ := strings.Cut(toolCells(t, chunk, 80, 24), "\n")
			assertContains(t, title, "futureReport")
			if normalizedItemLines(body) != tc.want {
				t.Errorf("scrollback = %q, want %q", normalizedItemLines(body), tc.want)
			}
			m = rawUpdate(t, settleFrames(m), press('o', tea.ModCtrl, ""))
			view := m.View()
			review := normalizedItemLines(toolCells(t, view.Content, 80, 24))
			if !view.AltScreen || !strings.Contains(review, "\n"+tc.output+"\n") || strings.Contains(review, "ctrl+o") {
				t.Error("Ctrl+O did not reveal the complete, ordered output without an omission cue")
			}
		})
	}
}

func TestToolSummaryCellsKeepOneRowPerCallAtEveryLevel(t *testing.T) {
	t.Parallel()
	for _, level := range []string{verbosityLow, verbosityMedium, verbosityHigh} {
		m := holdPrints(rowModel(t, 40))
		m.screen.verbosity = level
		m = rawUpdate(t, m, commandOutput("echo hello", "stdout-witness"))
		m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"s","tool":"search","arguments":{"pattern":"needle"},"status":"completed","aggregatedOutput":"result-witness"}`)
		m = notifyItem(t, m, "item/completed", `{"type":"fileChange","id":"e","status":"completed","changes":[{"path":"one","kind":{"type":"add"},"diff":"+diff-witness"},{"path":"two","kind":{"type":"update"},"diff":"-before"}]}`)
		m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"u","tool":"unknown","arguments":{"path":"private-witness"},"status":"completed"}`)
		chunk, _ := m.nextChunk(24)
		got := toolCells(t, chunk, 40, 24)
		assertContains(t, got, "Shell echo hello", "Search needle", "2 files", "Unknown")
		if strings.Contains(got, "witness") || strings.Count(got, "Done") != 4 || len(strings.Split(got, "\n")) != 7 {
			t.Fatalf("%s: expected four closed rows separated by blank lines, got %q", level, got)
		}
		assertContains(t, entryText(t, m, fixtureItemKey("e")), "one", "two", "+diff-witness", "-before")
	}
}

func TestHeldToolFitsResizedScreenWithoutLosingExit(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 100))
	m = notifyItem(t, m, "item/completed", `{"type":"commandExecution","id":"c","command":"check","status":"failed","durationMs":8800,"exitCode":17,"aggregatedOutput":"broken\nprivate-tail"}`)
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	chunk, _ := m.nextChunk(10)
	cells := toolCells(t, chunk, 40, 12)
	assertContains(t, cells, "Failed", "Shell", "exit 17", "broken")
	if strings.Contains(cells, "\n") || strings.Contains(cells, "private-tail") {
		t.Fatalf("narrowed print must fit a single closed row: %q", cells)
	}
	assertContains(t, entryText(t, m, fixtureItemKey("c")), "private-tail", "8s")
}

func checkToolLinkRow(t *testing.T, m *model, state, want string) {
	t.Helper()
	m.screen.profile = colorprofile.TrueColor
	chunk, ok := m.nextChunk(10)
	cells := toolCells(t, chunk, m.screen.width, 12)
	if !ok || len(m.out.pending) != 0 || strings.Contains(cells, "\n") || !strings.HasSuffix(cells, ansi.Strip(want)) {
		t.Fatalf("expected one closed row ending in %q, got %q", ansi.Strip(want), cells)
	}
	assertContains(t, cells, state)
	if !strings.Contains(chunk, want) || strings.Count(chunk, "\x1b]8;") != strings.Count(want, "\x1b]8;") {
		t.Fatalf("expected only the links in %q, got %q", want, chunk)
	}
}

func TestToolSummaryClippedURLStaysPlain(t *testing.T) {
	t.Parallel()
	const source = "https://example.org/reports/final"
	m := holdPrints(rowModel(t, 48))
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"w","tool":"web_fetch","arguments":{"url":"`+source+`"},"status":"completed"}`)
	checkToolLinkRow(t, &m, "Done", "https://example.org/rep...")
	assertContains(t, entryText(t, m, fixtureItemKey("w")), source)
}

func TestHeldToolLinksOnlyWholeSubjectOrDiagnosticAfterResize(t *testing.T) {
	t.Parallel()
	const whole = "https://other.test/page"
	const source = "https://example.org/reports/final"
	const clipped = "https://example.org/rep..."
	link := ansi.SetHyperlink(whole) + whole + ansi.ResetHyperlink()
	for _, tc := range []struct {
		name, subject, diagnostic, want string
	}{
		{"cut subject", source, whole, clipped + " · " + link},
		{"cut diagnostic", whole, source, link + " · " + clipped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := holdPrints(rowModel(t, 100))
			m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"w","tool":"web_fetch","arguments":{"url":"`+tc.subject+`"},"status":"failed","aggregatedOutput":"`+tc.diagnostic+`\nreview-only"}`)
			assertContains(t, strings.Join(pendingText(m.out.pending), "\n"), tc.subject, tc.diagnostic)
			m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 74, Height: 12})
			checkToolLinkRow(t, &m, "Failed", tc.want)
			assertContains(t, entryText(t, m, fixtureItemKey("w")), tc.subject, tc.diagnostic, "review-only")
		})
	}
}

func TestToolSummaryLinksLiteralButNotSynthesizedFileName(t *testing.T) {
	t.Parallel()
	const literal = "./report..."
	const original = "./report-long.txt"
	const command = "cat " + literal + " " + original
	files := linkFixture(t, literal)
	m := holdPrints(rowModel(t, 45))
	m.thread.cwd, m.screen.env = files.thread.cwd, files.screen.env
	if err := os.WriteFile(filepath.Join(m.thread.cwd, original), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	target := url.URL{Scheme: "file", Host: host, Path: filepath.ToSlash(filepath.Join(m.thread.cwd, literal))}
	m = notifyItem(t, m, "item/completed", `{"type":"commandExecution","id":"c","command":"`+command+`","status":"completed"}`)
	want := "cat " + ansi.SetHyperlink(target.String()) + literal + ansi.ResetHyperlink() + " " + literal
	checkToolLinkRow(t, &m, "Done", want)
	assertContains(t, entryText(t, m, fixtureItemKey("c")), command)
}

func TestLocalShellRefitsPendingSummaryAndKeepsReviewOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label string
		exit  int
		state string
	}{
		{"!", 0, "Done"},
		{"!!", 17, "Failed"},
	} {
		m := rowModel(t, 100)
		m, _ = drive(t, m, commandOutput("prior", "already printed"))
		m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
		m = rawUpdate(t, m, shellResultMsg{
			n: 1, command: "check", excluded: tc.label == "!!",
			result: rpc.CommandExecResponse{ExitCode: tc.exit, Stdout: "first\nprivate-tail\n", Stderr: "last-line\n"},
		})
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
		m = rawUpdate(t, m, press(tea.KeyEscape, 0, ""))
		chunk, _ := m.nextChunk(10)
		cells := toolCells(t, chunk, 40, 12)
		assertContains(t, cells, tc.state, tc.label+" check")
		if tc.exit != 0 {
			assertContains(t, cells, "exit 17", "first")
		} else if strings.Contains(cells, "first") {
			t.Fatalf("successful shell printed its output: %q", cells)
		}
		if strings.Contains(cells, "\n") || strings.Contains(cells, "private-tail") || strings.Contains(cells, "last-line") {
			t.Fatalf("%s: narrowed shell output expanded in scrollback: %q", tc.label, cells)
		}
		assertContains(t, entryText(t, m, "shell:1"), "check", "first", "private-tail", "last-line")
	}
}

func resumedCommandReview(t *testing.T) model {
	t.Helper()
	command := rpc.Item{ID: "c", Type: rpc.KindCommand, Command: "check", Status: rpc.StatusInProgress}
	turn := rpc.Turn{ID: "turn-1", Status: rpc.StatusInProgress, Items: []rpc.Item{command}}
	thread := rpc.Thread{ID: "t1", Turns: []rpc.Turn{turn}}
	m, _ := drive(t, rowModel(t, 80), resultMsg{op: "resumed", value: &resumedThread{Thread: thread}})
	m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
	return m
}

func TestResumedCommandMarksGapUntilAuthoritativeCompletion(t *testing.T) {
	t.Parallel()
	m := resumedCommandReview(t)
	m = rawUpdate(t, m, toolOutputDelta(t, "suffix only"))
	assertContains(t, stripANSI(m.View().Content), "check", "Earlier output unavailable", "suffix only")
	m = notifyItem(t, m, "item/completed", `{"type":"commandExecution","id":"c","status":"completed","aggregatedOutput":"full prefix\ncomplete result"}`)
	view := stripANSI(m.View().Content)
	assertContains(t, view, "check", "full prefix", "complete result")
	if strings.Contains(view, "unavailable") || strings.Contains(view, "suffix only") {
		t.Fatalf("settled review kept an incomplete live fragment: %q", view)
	}
}

func TestResumedCommandFailureUsesRetainedDiagnostic(t *testing.T) {
	t.Parallel()
	const notice = "Earlier output unavailable"
	for _, first := range []string{"missing file", notice} {
		m := resumedCommandReview(t)
		m = rawUpdate(t, m, toolOutputDelta(t, " \n[file#ABCD]\n"+first+"\nlater line"))
		assertContains(t, stripANSI(m.View().Content), "check", notice, first, "later line")
		m = notifyItem(t, m, "item/completed", `{"type":"commandExecution","id":"c","status":"failed","exitCode":17}`)
		review := stripANSI(m.View().Content)
		assertContains(t, review, "Failed", "check", notice, first, "later line")
		if strings.Count(review, notice) != 1+strings.Count(first, notice) {
			t.Fatalf("gap and literal output not preserved separately in review: %q", review)
		}
		chunk, _ := m.nextChunk(24)
		cells := toolCells(t, chunk, 80, 24)
		assertContains(t, cells, "Failed", "check · "+first, "exit 17")
		if strings.Contains(cells, "later line") || strings.Count(cells, notice) != strings.Count(first, notice) {
			t.Fatalf("summary included review metadata or extra output: %q", cells)
		}
	}
}

func TestAskOfferCountSurvivesCompletionBeforeResolution(t *testing.T) {
	t.Parallel()
	m := streamingTurn(t, 80)
	m = notifyItem(t, m, "item/started", `{"type":"dynamicToolCall","id":"call-q","tool":"ask","status":"inProgress"}`)
	m = rawUpdate(t, m, questionRequest(make(chan requestAnswer, 1), questionParamsJSON))
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"call-q","tool":"ask","status":"completed","aggregatedOutput":"private-answer"}`)
	before := entryText(t, m, fixtureItemKey("call-q"))
	assertContains(t, before, "Ask", "2 questions")
	m = rawUpdate(t, m, requestResolved("t1", "req-1", "answered"))
	if after := entryText(t, m, fixtureItemKey("call-q")); after != before || strings.Contains(before, "answer") {
		t.Fatalf("printed Ask changed or inferred an outcome: %q → %q", before, after)
	}
}

func TestReviewKeepsScopedCallIDsAndProjectedArguments(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m = rawUpdate(t, m, newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1:a","item":{"type":"dynamicToolCall","id":"b","tool":"search","status":"completed","arguments":{"omitted":"Arguments unavailable"},"aggregatedOutput":"older"}}`)))
	m = notifyItem(t, m, "item/started", `{"type":"dynamicToolCall","id":"a:b","tool":"search","status":"inProgress","arguments":{"pattern":"[masked]","path":"target.go"}}`)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"a:b","tool":"search","status":"completed","aggregatedOutput":"newer"}`)
	assertContains(t, entryText(t, m, itemKey("t1", "turn-1:a", "b")), "older", "Arguments unavailable")
	current := entryText(t, m, fixtureItemKey("a:b"))
	assertContains(t, current, "newer", "target.go", "[masked]")
	if strings.Contains(current, "older") {
		t.Fatalf("historical call replaced newer invocation: %q", current)
	}
}

func TestToolWaitFlagsDoNotInventLocalDecisions(t *testing.T) {
	t.Parallel()
	for flag, reason := range map[string]string{"waitingOnApproval": "approval", "waitingOnUserInput": "answer"} {
		m := streamingTurn(t, 100)
		m = notifyItem(t, m, "item/started", `{"type":"commandExecution","id":"c","command":"check","status":"inProgress"}`)
		m = rawUpdate(t, m, newNotification("thread/status/changed", []byte(`{"threadId":"t1","seq":10,"status":{"type":"active","activeFlags":["`+flag+`"]}}`)))
		text := stripANSI(m.liveRow())
		if !strings.Contains(text, "Waiting") || !strings.Contains(text, reason) || strings.Contains(text, "your") || len(m.approvals) != 0 {
			t.Fatalf("flag %s suggested an actionable decision: %q", flag, text)
		}
	}
}

func TestToolReviewFollowsSelectedCallThroughSplitAndCompletion(t *testing.T) {
	t.Parallel()
	m := streamingTurn(t, 80)
	m = notifyItem(t, m, "item/started", `{"type":"commandExecution","id":"c","command":"check","cwd":"/work","status":"inProgress"}`)
	m = notifyItem(t, m, "item/started", `{"type":"dynamicToolCall","id":"s","tool":"search","arguments":{"pattern":"other"},"status":"inProgress"}`)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	m = rawUpdate(t, m, press('[', 0, "["))
	for _, fragment := range []string{"first\r", "\n\x1b]0;not-visible\x1b", "\\\x1b[3", "1m한界 `**raw**`\x1b[0m"} {
		m = rawUpdate(t, m, toolOutputDelta(t, fragment))
	}
	view := toolCells(t, m.View().Content, 80, 24)
	assertContains(t, view, "/work", "first", "한界 `**raw**`")
	if strings.Contains(view, "not-visible") || strings.Contains(view, "[31m") || strings.Contains(view, "<U+000D>") {
		t.Fatalf("split controls changed the visible output: %q", view)
	}
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"s","tool":"search","status":"completed","aggregatedOutput":"other-witness"}`)
	const failure = `{"type":"commandExecution","id":"c","command":"check","cwd":"/work","status":"failed","exitCode":17,"durationMs":2100,"aggregatedOutput":"broken\nfinal-witness"}`
	m = notifyItem(t, m, "item/completed", failure)
	m = notifyItem(t, m, "item/completed", failure)
	m = checkCompletedToolCells(t, m)
	m = rawUpdate(t, m, press('[', 0, "["))
	assertContains(t, stripANSI(m.View().Content), "other-witness")
	m = rawUpdate(t, m, press(']', 0, "]"))
	assertContains(t, stripANSI(m.View().Content), "final-witness")
	printed := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
	assertContains(t, printed, "Failed", "broken", "exit 17", "2s")
	if strings.Count(printed, "Failed") != 1 || strings.Contains(printed, "witness") {
		t.Fatalf("duplicate or expanded settlement: %q", printed)
	}
}

func checkCompletedToolCells(t *testing.T, m model) model {
	t.Helper()
	for _, width := range []int{32, 40, 36, 80} {
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: 12})
		view := toolCells(t, m.View().Content, width, 12)
		assertContains(t, view, "Failed", "exit 17", "final-witness")
		if strings.Contains(view, "other-witness") || strings.Contains(view, "first") || !m.View().AltScreen {
			t.Fatalf("%d: selected call changed or kept stale output: %q", width, view)
		}
	}
	return m
}

func toolOutputDelta(t *testing.T, fragment string) notificationMsg {
	t.Helper()
	encoded, err := json.Marshal(fragment)
	if err != nil {
		t.Fatal(err)
	}
	return newNotification("item/commandExecution/outputDelta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c","delta":`+string(encoded)+`}`))
}

func TestCommandTailMarksMissingBytesWithoutReplacingFinalOutput(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m = notifyItem(t, m, "item/started", `{"type":"commandExecution","id":"c","command":"check","status":"inProgress"}`)
	m = rawUpdate(t, m, toolOutputDelta(t, "gone\n"+strings.Repeat("한", streamTailBytes/3+1)+"\nend"))
	item := &m.live.items[0]
	if len(item.output) > streamTailBytes || !utf8.Valid(item.output) {
		t.Fatalf("unbounded or invalid live command tail: %d bytes", len(item.output))
	}
	live := stripANSI(m.liveEntry().text)
	assertContains(t, live, "unavailable", "end")
	if strings.Contains(live, "gone") {
		t.Fatal("discarded prefix returned to live review")
	}
	m = notifyItem(t, m, "item/completed", `{"type":"commandExecution","id":"c","command":"check","status":"completed","aggregatedOutput":"authoritative"}`)
	if text := entryText(t, m, fixtureItemKey("c")); !strings.Contains(text, "authoritative") || strings.Contains(text, "unavailable") || strings.Contains(text, "한") {
		t.Fatalf("final output shadowed by the live tail: %.160s", text)
	}
}

func TestAskToolReviewUsesOnlyMatchingOfferFacts(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 40)
	const started = `{"type":"dynamicToolCall","id":"call-q","tool":"ask","arguments":{"prompt":"private-prompt"},"text":"private-text","status":"inProgress"}`
	const done = `{"type":"dynamicToolCall","id":"call-q","tool":"ask","arguments":{"questions":["private-question"]},"status":"completed","aggregatedOutput":"private-answer","outputSpill":{"path":"private-spill","bytes":999,"sha256":"private-digest"}}`
	m = notifyItem(t, m, "item/started", started)
	if strings.Contains(m.activity()+m.liveEntry().text, "private-") {
		t.Fatal("generic live activity or review disclosed private Ask content")
	}
	m = rawUpdate(t, m, questionRequest(make(chan requestAnswer, 1), questionParamsJSON))
	m = rawUpdate(t, m, requestResolved("t1", "req-1", "answered"))
	m = notifyItem(t, holdPrints(m), "item/completed", done)
	m = notifyItem(t, m, "item/completed", done)
	text := entryText(t, m, fixtureItemKey("call-q"))
	assertContains(t, text, "Ask", "2 questions", "answered")
	printed, _ := m.nextChunk(24)
	cells := toolCells(t, printed, 40, 24)
	if strings.Count(cells, "Ask") != 1 || strings.Contains(text+cells, "private-") || strings.Contains(text+cells, "Database") {
		t.Fatalf("private or duplicate Ask settlement: %q / %q", cells, text)
	}
	m = rawUpdate(t, m, newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"next","item":`+done+`}`)))
	replayed := entryText(t, m, itemKey("t1", "next", "call-q"))
	assertContains(t, replayed, "Ask", "Done")
	if strings.Contains(replayed, "questions") || strings.Contains(replayed, "answered") || strings.Contains(replayed, "private-") {
		t.Fatalf("Ask invented facts or copied private details across turns: %q", replayed)
	}
	if len(itemCopyTargets(rpc.Item{Type: rpc.KindDynamic, Tool: "ask", Output: "private-answer"})) != 0 {
		t.Fatal("private answer became a copy target")
	}
}
