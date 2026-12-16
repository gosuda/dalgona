package tui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func pendingText(pending []pendingRow) []string {
	rows := make([]string, len(pending))
	for i, row := range pending {
		rows[i] = row.text
	}
	return rows
}

func pendingRows(m model) []string {
	rows := pendingText(m.out.pending)
	for i, row := range rows {
		rows[i] = ansi.Strip(row)
	}
	return rows
}

func plainRows(text string) string {
	lines := textLines(stripANSI(text))
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, rowGutter)
	}
	return strings.Join(lines, "\n")
}

func requireGutter(t *testing.T, what string, rows []string) {
	t.Helper()
	for _, row := range rows {
		if row != "" && !strings.HasPrefix(row, "  ") {
			t.Fatalf("%s row %q does not start after the two-cell gutter:\n%s", what, row, strings.Join(rows, "\n"))
		}
	}
}

func TestMarkdownRowsEndInText(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	for _, th := range []theme{newTheme(themeNight, true), newTheme(themeDay, true), newTheme(themeNight, false)} {
		m.screen.theme = th
		for _, row := range textLines(m.renderMarkdown("one\n\n- two\n- three\n\n| a | b |\n|---|---|\n| 1 | 2 |")) {
			if plain := ansi.Strip(row); strings.TrimRight(plain, " ") != plain {
				t.Fatalf("theme %+v: markdown row %q ends with padding", th, plain)
			}
		}
	}
}

func paletteTriples(name themeName) map[string]bool {
	allowed := map[string]bool{}
	for _, value := range palettes[name] {
		allowed[fmt.Sprintf("%d;%d;%d", value>>16, value>>8&255, value&255)] = true
	}
	return allowed
}

func TestMarkdownPaintsPaletteColoursOnly(t *testing.T) {
	t.Parallel()
	const text = "# Title\n\nSee `code`, [a link](https://example.com), ![an image](https://example.com/i.png) and <b>html</b>.\n\n---\n\n    indented code\n\n> quoted\n\n~~gone~~ *em* **strong**"
	m := rowModel(t, 80)
	for name := range palettes {
		m.screen.theme = newTheme(name, true)
		allowed := paletteTriples(name)
		for _, match := range sgrPattern.FindAllStringSubmatch(m.renderMarkdown(text), -1) {
			if !paletteSGR(strings.Split(match[1], ";"), allowed) {
				t.Fatalf("%s: markdown paints %q, outside the palette", name, match[0])
			}
		}
	}
}

func paletteSGR(params []string, allowed map[string]bool) bool {
	for i := 0; i < len(params); i++ {
		code, _ := strconv.Atoi(params[i])
		switch {
		case code == 38 && i+4 < len(params) && params[i+1] == "2":
			if !allowed[strings.Join(params[i+2:i+5], ";")] {
				return false
			}
			i += 4
		case isColourCode(code):
			return false
		}
	}
	return true
}

func TestCodeBlockRowsKeepGutter(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	m = notifyItem(t, m, "item/completed", `{"type":"agentMessage","id":"a1","text":"Intro\n\n`+"```go\\nfunc main() {}\\n```"+`\nAfter"}`)
	rows := pendingRows(m)
	requireGutter(t, "code block", rows)
	closing := slices.Index(rows, "  ```")
	if closing < 0 || closing+1 >= len(rows) || rows[closing+1] != "" {
		t.Fatalf("closing fence is not followed by one blank row:\n%s", strings.Join(rows, "\n"))
	}
	if !slices.Contains(rows, "  func main() {}") {
		t.Fatalf("code line is not in the gutter:\n%s", strings.Join(rows, "\n"))
	}
}

func TestCodeBlockRowsKeepSignificantTrailingSpaces(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	m = notifyItem(t, m, "item/completed", `{"type":"agentMessage","id":"a1","text":"Intro\n\n`+"```sh\\necho hi \\\\ \\nsecond\\n```"+`\nAfter"}`)
	rows := pendingRows(m)
	requireGutter(t, "code block", rows)
	if !slices.Contains(rows, `  echo hi \ `) {
		t.Fatalf("code row lost its significant trailing space:\n%q", rows)
	}
}

func TestPlanRowAlignsStepsAndEndsWithBlankRow(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 80))
	m = rawUpdate(t, m, newNotification("turn/plan/updated", []byte(`{"threadId":"t1","turnId":"turn-1","plan":[{"step":"Read the code","status":"completed"},{"step":"Write the fix","status":"inProgress"},{"step":"Run the tests","status":"pending"}]}`)))
	want := []string{"  Plan", "+ Done     Read the code", "▪ Working  Write the fix", "  Pending  Run the tests", ""}
	if got := pendingRows(m); !slices.Equal(got, want) {
		t.Fatalf("plan row = %q, want %q", got, want)
	}
}

func planParams(steps []string) []byte {
	quoted := make([]string, len(steps))
	for i, step := range steps {
		quoted[i] = `{"step":` + strconv.Quote(step) + `,"status":"inProgress"}`
	}
	return []byte(`{"threadId":"t1","turnId":"turn-1","plan":[` + strings.Join(quoted, ",") + `]}`)
}

func TestPlanReviewEntryHoldsEveryStepInFull(t *testing.T) {
	t.Parallel()
	steps := []string{"Read the code\nthen the tests"}
	for i := 2; i <= 7; i++ {
		steps = append(steps, "Step "+strconv.Itoa(i))
	}
	m := holdPrints(rowModel(t, 80))
	m = rawUpdate(t, m, newNotification("turn/plan/updated", planParams(steps)))
	printed := strings.Join(pendingRows(m), "\n")
	assertContains(t, printed, "+2 more")
	if strings.Contains(printed, "then the tests") || strings.Contains(printed, "Step 7") {
		t.Fatalf("the printed plan is not capped:\n%s", printed)
	}
	entry := entryText(t, m, "plan:turn-1:0")
	assertContains(t, entry, "then the tests", "Step 6", "Step 7")
	if strings.Contains(entry, "more") {
		t.Fatalf("the plan review entry is capped:\n%s", entry)
	}
}

func TestPlanStepWrapsAtTheBodyColumnWithCJK(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 60))
	m = rawUpdate(t, m, newNotification("turn/plan/updated", planParams([]string{strings.Repeat("게임을 하나 만들어봐 ", 8)})))
	rows := pendingRows(m)
	if len(rows) < 4 {
		t.Fatalf("the long step did not wrap: %q", rows)
	}
	if !strings.HasPrefix(rows[1], "▪ Working  게임을") {
		t.Fatalf("step row = %q, want the text at cell 11", rows[1])
	}
	for _, row := range rows[2 : len(rows)-1] {
		if !strings.HasPrefix(row, strings.Repeat(" ", 11)) || strings.HasPrefix(row, strings.Repeat(" ", 12)) {
			t.Fatalf("wrapped step row %q does not start at cell 11", row)
		}
	}
	for _, row := range rows {
		if cells := m.screen.cells(row); cells > 59 {
			t.Fatalf("plan row holds %d cells at 60 columns: %q", cells, row)
		}
	}
}

func TestSingleLineRowsKeepGutter(t *testing.T) {
	t.Parallel()
	for _, profile := range []string{"ascii", "unicode", "nerd"} {
		m := rowModel(t, 80)
		m.screen.iconsSetting = profile
		for _, tc := range []struct {
			name string
			rows []string
		}{
			{"thinking", m.renderItem(rpc.Item{Type: "reasoning", Text: "a\nb"}, verbosityMedium)},
			{"advisor", m.renderAdvisorCard("advisor", "warn", "check the tests")},
			{"review", m.renderReviewRow("flagged", "lost code", []string{"a.go"}, reviewAttribution{by: "judge:m1"})},
		} {
			lines := plainLines(tc.rows)
			if leadingSpaces(lines[0]) != 2 {
				t.Errorf("%s %s: expected a two-cell gutter: %q", profile, tc.name, lines)
			}
			requireGutter(t, tc.name, lines)
		}
		for _, level := range []string{verbosityLow, verbosityMedium, verbosityHigh} {
			m.screen.verbosity = level
			requireToolGutters(t, &m)
		}
	}
}

func requireToolGutters(t *testing.T, m *model) {
	t.Helper()
	for _, tc := range []struct {
		name, pair  string
		reviewMarks int
		item        rpc.Item
	}{
		{"command", "$ Done ", 1, rpc.Item{Type: "commandExecution", Command: "check", Status: "completed", Output: "result"}},
		{"eval", "x Failed ", 1, rpc.Item{Type: "dynamicToolCall", Tool: "eval", Status: "failed", Arguments: []byte(`{"code":"x"}`), Output: "boom"}},
		{"files", "+ Done ", 2, rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "a", Kind: "add"}, {Path: "b", Kind: "add"}}}},
	} {
		key := m.screen.iconsSetting + ":" + m.screen.verbosity + ":" + tc.name
		start := len(m.out.pending)
		m.settleItem(key, tc.item, nil)
		closed := m.out.pending[start:]
		if len(closed) != 2 || !strings.HasPrefix(ansi.Strip(closed[0].text), tc.pair) || closed[1].text != "" {
			t.Errorf("%s: want one closed row with %q and a blank row, got %q", key, tc.pair, pendingText(closed))
		}
		review := entryText(t, *m, key)
		marked := countReviewGutters(t, review, tc.pair)
		if marked != tc.reviewMarks {
			t.Errorf("%s: got %d review gutters, want %d:\n%s", key, marked, tc.reviewMarks, review)
		}
	}
}

func countReviewGutters(t *testing.T, review, prefix string) int {
	t.Helper()
	marked := 0
	for line := range strings.SplitSeq(review, "\n") {
		if strings.HasPrefix(line, prefix) {
			marked++
		} else if line != "" && !strings.HasPrefix(line, "  ") {
			t.Errorf("%s: unexpected review gutter in %q", prefix, line)
		}
	}
	return marked
}

func TestOverflowNoticeRowKeepsGutterAndErrorRole(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 40))
	m.screen.theme = newTheme(themeNight, true)
	m.errorf("error: %s; retry the turn", strings.Repeat("long cause ", 8))
	m.commitOverflowNotice()
	if len(m.out.pending) == 0 {
		t.Fatal("cut error notice printed no row")
	}
	requireGutter(t, "notice", pendingRows(m))
	for _, row := range pendingText(m.out.pending) {
		if row == "" {
			continue
		}
		if !strings.HasPrefix(strings.TrimLeft(row, " "), "\x1b[1;38;2;232;112;95m") {
			t.Fatalf("error notice row %q is not bold failed-text", row)
		}
	}
}

func TestQuestionOptionLabelsShareOneColumn(t *testing.T) {
	t.Parallel()
	m, _ := openQuestion(t, questionParamsJSON)
	lines := m.questionLines(80, 12)
	column := -1
	for _, line := range lines {
		plain := ansi.Strip(line)
		start := strings.Index(plain, ". ")
		if start < 1 || !strings.ContainsAny(plain[start-1:start], "0123456789") {
			continue
		}
		digit := ansi.StringWidth(plain[:start-1])
		if column >= 0 && digit != column {
			t.Fatalf("option numbers start at cells %d and %d:\n%s", column, digit, ansi.Strip(strings.Join(lines, "\n")))
		}
		column = digit
	}
	if column < 0 {
		t.Fatal("no option row found")
	}
}
