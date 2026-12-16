package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func verbosityModel(t *testing.T, level string) model {
	t.Helper()
	m := rowModel(t, 80)
	m.screen.verbosity = level
	return holdPrints(notifyTurn(t, m, "turn/started", "inProgress"))
}

func holdPrints(m model) model {
	m.out.printing = true
	return m
}

func notifyTurn(t *testing.T, m model, method, status string) model {
	t.Helper()
	params := []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"` + status + `"}}`)
	return rawUpdate(t, m, newNotification(method, params))
}

func numberedLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func commandItem(id, status string, lines int) string {
	return fmt.Sprintf(`{"type":"commandExecution","id":%q,"command":"seq %d","cwd":"/work","status":%q,"aggregatedOutput":%s,"exitCode":0}`, id, lines, status, strconv.Quote(numberedLines(lines)))
}

func entryKeys(m model) []string {
	keys := make([]string, 0, len(m.out.entries))
	for _, entry := range m.out.entries {
		keys = append(keys, entry.key)
	}
	return keys
}

func TestVerbosityLevels(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"high", "medium", "low"} {
		m := verbosityModel(t, level)
		m = notifyItem(t, m, "item/completed", commandItem("c1", "completed", 30))
		if level == "medium" {
			m = thinkingRow(t, m)
		}
		assertLevelRows(t, level, strings.Join(pendingText(m.out.pending), "\n"))
	}
}

func assertLevelRows(t *testing.T, level, text string) {
	t.Helper()
	if strings.Contains(text, "line ") || strings.Count(text, "seq 30") != 1 {
		t.Fatalf("%s: expected one closed command, got %q", level, text)
	}
}

func thinkingRow(t *testing.T, m model) model {
	t.Helper()
	for _, delta := range []string{"a\n", "b\n", "c\n"} {
		params := []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"r1","delta":` + strconv.Quote(delta) + `}`)
		m = rawUpdate(t, m, newNotification("item/reasoning/textDelta", params))
	}
	m = notifyItem(t, m, "item/completed", `{"type":"reasoning","id":"r1","status":"completed"}`)
	assertContains(t, stripANSI(strings.Join(pendingText(m.out.pending), "\n")), "Thinking · 3 lines · ctrl+o")
	return m
}

func TestVerbosityLowPrintsOneRowPerCallBeforeTurnEnd(t *testing.T) {
	t.Parallel()
	m := verbosityModel(t, "low")
	m = notifyItem(t, m, "item/completed", commandItem("c1", "completed", 3))
	m = notifyItem(t, m, "item/completed", commandItem("e1/1", "completed", 3))
	m = notifyItem(t, m, "item/completed", `{"type":"fileChange","id":"f1","status":"completed","changes":[{"path":"a.go","kind":{"type":"update"},"diff":"","additions":1,"deletions":1},{"path":"b.go","kind":{"type":"add"},"diff":"","additions":2,"deletions":0}]}`)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"d1","tool":"read","arguments":{"path":"a.go"},"status":"completed"}`)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"e1","tool":"eval","arguments":{"code":"1"},"status":"completed"}`)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"x1","tool":"todo","arguments":{"items":[]},"status":"completed"}`)
	before := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
	if strings.Count(before, "Done") != 5 || strings.Count(before, "seq 3") != 2 || strings.Contains(before, "Todo") {
		t.Fatalf("low lost individual call rows or duplicated the plan: %q", before)
	}
	assertContains(t, before, "2 files", "Read", "Eval")
	m = notifyTurn(t, m, "turn/completed", "completed")
	if after := stripANSI(strings.Join(pendingText(m.out.pending), "\n")); after != before {
		t.Fatalf("turn close repeated calls: %q", after)
	}
}

func TestLowReviewKeepsSubagentResult(t *testing.T) {
	t.Parallel()
	m := verbosityModel(t, "low")
	m = notifyItem(t, m, "item/started", subagentItem("task-1", "inProgress", ""))
	m = notifyItem(t, m, "item/completed", subagentItem("task-1", "completed", `{"data":"5 files"}`))
	m = notifyTurn(t, m, "turn/completed", "completed")
	printed := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
	if !strings.Contains(printed, "Subagent") || strings.Contains(printed, "5 files") {
		t.Fatalf("low did not keep the subagent closed: %q", printed)
	}
	assertContains(t, entryText(t, m, fixtureItemKey("task-1")), "5 files")
}

func TestLowCallsRemainOrderedAcrossFailureAnswerAndThreadSwitch(t *testing.T) {
	t.Parallel()
	m := verbosityModel(t, "low")
	m = notifyItem(t, m, "item/completed", commandItem("c1", "completed", 3))
	m = notifyItem(t, m, "item/completed", commandItem("c2", "failed", 30))
	m = notifyItem(t, m, "item/completed", `{"type":"agentMessage","id":"a1","text":"Answer."}`)
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t2", Name: "other"}}})
	keys := entryKeys(m)
	want := []string{fixtureItemKey("c1"), fixtureItemKey("c2"), "block:t1:turn-1:a1:0"}
	if len(keys) < 4 || !slices.Equal(keys[:3], want) || !strings.HasPrefix(keys[3], "thread:t2:") {
		t.Fatalf("lost call, answer or thread order: %q", keys)
	}
	assertContains(t, entryText(t, m, fixtureItemKey("c2")), "Failed", "line 1", "line 30")
}

func TestReasoningTailThenOneRow(t *testing.T) {
	t.Parallel()
	m := verbosityModel(t, "medium")
	for _, delta := range []string{"a\n", "b\n", "c\n"} {
		params := []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"r1","delta":` + strconv.Quote(delta) + `}`)
		m = rawUpdate(t, m, newNotification("item/reasoning/textDelta", params))
		if len(m.out.pending) != 0 || len(m.out.entries) != 0 {
			t.Fatalf("a delta printed before the item completed: pending %v, entries %d", m.out.pending, len(m.out.entries))
		}
	}
	if got := m.activity(); got != "c" {
		t.Fatalf("live row = %q, want c", got)
	}
	m = notifyItem(t, m, "item/completed", `{"type":"reasoning","id":"r1","status":"completed"}`)
	assertContains(t, stripANSI(strings.Join(pendingText(m.out.pending), "\n")), "Thinking · 3 lines · ctrl+o")
}

func TestSettledDiffKeepsAllLinesInReviewOnly(t *testing.T) {
	t.Parallel()
	var diff strings.Builder
	for i := 1; i <= 70; i++ {
		fmt.Fprintf(&diff, "+line %d\n", i)
	}
	item := fmt.Sprintf(`{"type":"fileChange","id":"f1","status":"completed","changes":[{"path":"a.go","kind":{"type":"update"},"diff":%s,"additions":70,"deletions":0}]}`, strconv.Quote(diff.String()))
	medium := notifyItem(t, holdPrints(rowModel(t, 80)), "item/completed", item)
	printed := stripANSI(strings.Join(pendingText(medium.out.pending), "\n"))
	assertContains(t, printed, "Edited a.go", "+70 −0")
	if strings.Contains(printed, "+line ") {
		t.Fatalf("closed edit disclosed a diff: %q", printed)
	}
	if entry := entryText(t, medium, fixtureItemKey("f1")); strings.Contains(entry, "more lines") || !strings.Contains(entry, "+line 70") {
		t.Fatalf("the medium review entry cut the diff:\n%s", entry)
	}
	high := rowModel(t, 80)
	high.screen.verbosity = "high"
	full := notifyItem(t, high, "item/completed", item)
	if strings.Contains(entryText(t, full, fixtureItemKey("f1")), "more lines") {
		t.Fatalf("high verbosity cut the diff")
	}
}

func TestEvalRowAtHighShowsCodeLine(t *testing.T) {
	t.Parallel()
	item := `{"type":"dynamicToolCall","id":"e1","tool":"eval","arguments":{"code":"tools.read(path = 'a')\nprint(1)"},"status":"completed","aggregatedOutput":"ok"}`
	high := rowModel(t, 100)
	high.screen.verbosity = "high"
	assertContains(t, entryText(t, notifyItem(t, high, "item/completed", item), fixtureItemKey("e1")), "Eval", "tools.read(path = 'a')", "ok")
	medium := notifyItem(t, holdPrints(rowModel(t, 100)), "item/completed", item)
	assertContains(t, stripANSI(strings.Join(pendingText(medium.out.pending), "\n")), "Eval 2 lines of code")
}

func TestVerbositySettingIsApplied(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	m.applySetting(settingValue{Key: "verbosity", Value: "high"})
	if m.screen.verbosity != "high" {
		t.Fatalf("verbosity = %q, want high", m.screen.verbosity)
	}
}

func TestFailedFileChangeKeepsFullDiffInReview(t *testing.T) {
	t.Parallel()
	var diff strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&diff, "+line %d\n", i)
	}
	item := fmt.Sprintf(`{"type":"fileChange","id":"f1","status":"failed","changes":[{"path":"a.go","kind":{"type":"update"},"diff":%s,"additions":100,"deletions":0}]}`, strconv.Quote(diff.String()))
	m := notifyItem(t, holdPrints(rowModel(t, 80)), "item/completed", item)
	text := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
	assertContains(t, text, "Failed", "a.go")
	if strings.Contains(text, "+line ") {
		t.Fatalf("failed diff auto-expanded: %q", text)
	}
	assertContains(t, entryText(t, m, fixtureItemKey("f1")), "+line 1", "+line 20", "+line 100")
}

func TestDeclinedCommandAtLowPrintsOwnRow(t *testing.T) {
	t.Parallel()
	m := verbosityModel(t, "low")
	m = notifyItem(t, m, "item/completed", commandItem("c1", "completed", 3))
	m = notifyItem(t, m, "item/completed", commandItem("c2", "declined", 3))
	text := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
	assertContains(t, text, "Done", "seq 3", "Declined")
	if strings.Count(text, "seq 3") != 2 {
		t.Fatalf("expected one row per call, got %q", text)
	}
	assertContains(t, entryText(t, m, fixtureItemKey("c2")), "Declined")
}

func TestReviewEntryKeepsFullTextAtEveryLevel(t *testing.T) {
	t.Parallel()
	medium := notifyItem(t, verbosityModel(t, "medium"), "item/completed", commandItem("c1", "completed", 30))
	assertContains(t, entryText(t, medium, fixtureItemKey("c1")), "line 15", "line 30")
	if strings.Contains(strings.Join(pendingText(medium.out.pending), "\n"), "line 15") {
		t.Fatalf("medium printed the full output instead of its last 10 lines")
	}
	low := notifyItem(t, verbosityModel(t, "low"), "item/completed", commandItem("c1", "completed", 30))
	assertContains(t, entryText(t, low, fixtureItemKey("c1")), "line 15", "line 30")
	evalItem := `{"type":"dynamicToolCall","id":"e1","tool":"eval","arguments":{"code":"tools.read(path = 'a')\nprint(1)"},"status":"completed","aggregatedOutput":` + strconv.Quote(numberedLines(15)) + `}`
	evalMedium := notifyItem(t, verbosityModel(t, "medium"), "item/completed", evalItem)
	assertContains(t, entryText(t, evalMedium, fixtureItemKey("e1")), "tools.read(path = 'a')", "line 15")
}

func TestFailedItemShowsDiagnosticAndKeepsReviewAtEveryLevel(t *testing.T) {
	t.Parallel()
	for _, level := range []string{verbosityLow, verbosityMedium, verbosityHigh} {
		m := notifyItem(t, verbosityModel(t, level), "item/completed", commandItem("c1", "failed", 30))
		text := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
		assertContains(t, text, "Failed", "line 1")
		if strings.Count(text, "line ") != 1 {
			t.Fatalf("%s opened failed output: %q", level, text)
		}
		assertContains(t, entryText(t, m, fixtureItemKey("c1")), "line 1", "line 15", "line 30")
	}
}
