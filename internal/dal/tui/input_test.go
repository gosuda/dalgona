package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestEditorNewlineKeys(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.input.composer.SetValue("a")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	m, _ = drive(t, m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	if got := m.input.composer.Value(); got != "a\n\n" {
		t.Fatalf("shift+enter and ctrl+j inserted %q, want two newlines after a", got)
	}
	m.input.composer.SetValue(`b\`)
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := m.input.composer.Value(); got != "b\n" {
		t.Fatalf("enter after a backslash left %q, want the backslash replaced by a newline", got)
	}
	if m.notice != "" {
		t.Fatalf("enter after a backslash submitted the prompt: notice %q", m.notice)
	}
}

func TestEditorCursorPosition(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 8})
	m.input.composer.SetValue("ab")
	m.input.composer.cursor = 1
	view := m.View()
	if view.Cursor == nil {
		t.Fatal("the editor left the terminal cursor unset")
	}
	if view.Cursor.X != 3 || view.Cursor.Y != 1 {
		t.Fatalf("cursor at (%d, %d), want (3, 1) after the hairline, prompt mark and one letter", view.Cursor.X, view.Cursor.Y)
	}
}

func TestEditorWrapsAtWidthMinusOne(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	m.input.composer.SetValue(strings.Repeat("a", 100))
	for line := range strings.SplitSeq(stripANSI(m.View().Content), "\n") {
		if got := m.screen.cells(line); got > 39 {
			t.Fatalf("editor row is %d cells at 40 columns: %q", got, line)
		}
	}
}

func TestEditorScrollsInsideBeyondCap(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 8})
	var lines []string
	var heights []int
	for i := 1; i <= 10; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
		m.input.composer.SetValue(strings.Join(lines, "\n"))
		heights = append(heights, len(m.dockLines()))
	}
	if heights[9] != heights[5] {
		t.Fatalf("dock height grew past the editor cap: %d lines after six, %d after ten", heights[5], heights[9])
	}
	view := m.View()
	top := dockTopOffset(m)
	editorRows := heights[9] - top - 2
	if view.Cursor == nil || view.Cursor.Y < top || view.Cursor.Y >= top+editorRows {
		t.Fatalf("cursor row %v is outside the %d editor rows", view.Cursor, editorRows)
	}
	if !strings.Contains(stripANSI(view.Content), "line 10") {
		t.Fatalf("the editor does not show the caret line:\n%s", stripANSI(view.Content))
	}
}

func TestEditorLineKeys(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		text   string
		cursor int
		key    tea.KeyPressMsg
		want   string
		at     int
	}{
		{name: "ctrl+w deletes the word before the caret", text: "one two\nthree", cursor: 13, key: tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl}, want: "one two\n", at: 8},
		{name: "ctrl+u kills to the start of the line", text: "one\ntwo", cursor: 6, key: tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}, want: "one\no", at: 4},
		{name: "ctrl+k kills to the end of the line", text: "one\ntwo", cursor: 5, key: tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}, want: "one\nt", at: 5},
		{name: "ctrl+k at the end of a line deletes nothing", text: "one\ntwo", cursor: 3, key: tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}, want: "one\ntwo", at: 3},
		{name: "home goes to the start of the line", text: "one\ntwo", cursor: 6, key: tea.KeyPressMsg{Code: tea.KeyHome}, want: "one\ntwo", at: 4},
		{name: "end goes to the end of the line", text: "one\ntwo", cursor: 4, key: tea.KeyPressMsg{Code: tea.KeyEnd}, want: "one\ntwo", at: 7},
		{name: "alt+left moves to the previous word", text: "one two", cursor: 7, key: tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt}, want: "one two", at: 4},
		{name: "alt+right moves past the next word", text: "one two", cursor: 0, key: tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModAlt}, want: "one two", at: 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m.input.composer.SetValue(test.text)
			m.input.composer.cursor = test.cursor
			m, _ = drive(t, m, test.key)
			if got := m.input.composer.Value(); got != test.want {
				t.Fatalf("text %q, want %q", got, test.want)
			}
			if m.input.composer.cursor != test.at {
				t.Fatalf("caret at %d, want %d", m.input.composer.cursor, test.at)
			}
		})
	}
}

func TestEditorUpAndDownMoveBetweenWrappedRows(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	m.input.composer.SetValue(strings.Repeat("a", 100))
	m.input.composer.cursor = 40
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyUp})
	if m.input.composer.cursor != 3 {
		t.Fatalf("up from row 1 column 3 left the caret at %d, want 3", m.input.composer.cursor)
	}
	m.input.composer.cursor = 40
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.input.composer.cursor != 77 {
		t.Fatalf("down from row 1 column 3 left the caret at %d, want 77", m.input.composer.cursor)
	}
}

func TestEditorPaintsDecomposedTextDecomposed(t *testing.T) {
	t.Parallel()
	const unit = "ae\u0301"
	rows := "› " + strings.Repeat(unit, 18) + "a\n  e\u0301" + strings.Repeat(unit, 11) + "\n"
	tests := []struct {
		name  string
		caret int
		x, y  int
	}{
		{name: "caret at the end", caret: 90, x: 25, y: 1},
		{name: "caret after the 20th cluster pair", caret: 60, x: 5, y: 1},
		{name: "caret before the cluster that opens the second row", caret: 55, x: 39, y: 0},
		{name: "caret after the cluster that opens the second row", caret: 57, x: 3, y: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
			m.input.composer.SetValue(strings.Repeat(unit, 30))
			m.input.composer.cursor = test.caret
			view := m.View()
			body := strings.SplitN(stripANSI(view.Content), "\n", 2)[1]
			if !strings.HasPrefix(body, rows) {
				t.Fatalf("composer paints %q, want the decomposed rows %q", body, rows)
			}
			if strings.Contains(view.Content, "é") {
				t.Fatalf("composer painted a precomposed character: %q", view.Content)
			}
			if view.Cursor == nil || view.Cursor.X != test.x || view.Cursor.Y != test.y+1 {
				t.Fatalf("caret at %v, want (%d, %d)", view.Cursor, test.x, test.y+1)
			}
			if got := m.input.composer.Value(); got != strings.Repeat(unit, 30) {
				t.Fatalf("draft = %q, want the decomposed source", got)
			}
		})
	}
}

func TestEditorFollowsRendererWidthMode(t *testing.T) {
	t.Parallel()
	const family = "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	m.input.composer.SetValue(family)
	before := m.View().Cursor
	m, _ = drive(t, m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeSet})
	after := m.View().Cursor
	if before == nil || after == nil {
		t.Fatalf("cursor unset: before %v, after %v", before, after)
	}
	if before.X != 2+6 || after.X != 2+2 {
		t.Fatalf("caret after the family emoji at X %d before the mode report and %d after, want 8 and 4", before.X, after.X)
	}
}

func pasteLines(n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d", i+1)
	}
	return strings.Join(lines, "\n")
}

func TestLargePasteBecomesChipAndExpandsOnSend(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tea.PasteMsg{Content: pasteLines(12)})
	if !strings.Contains(dockText(m), "[Paste #1 +12 lines]") {
		t.Fatalf("composer does not show the paste chip:\n%s", dockText(m))
	}
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	runCommand(t, m, command, "Enter did not send the prompt")
	if len(caller.calls) == 0 || caller.calls[0].method != "turn/start" {
		t.Fatalf("calls = %#v, want turn/start", caller.calls)
	}
	input := caller.calls[0].params.(rpc.TurnStartParams).Input
	if len(input) != 1 || input[0].Text != pasteLines(12) {
		t.Fatalf("sent %q, want the twelve pasted lines", input)
	}
}

func joinLineBreaks(n int, breaks ...string) string {
	var out strings.Builder
	for i := range n {
		if i > 0 {
			out.WriteString(breaks[(i-1)%len(breaks)])
		}
		fmt.Fprintf(&out, "line %02d", i+1)
	}
	return out.String()
}

func TestPasteWithCarriageReturnsMakesChip(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		breaks []string
	}{
		{"cr", []string{"\r"}},
		{"crlf", []string{"\r\n"}},
		{"lf", []string{"\n"}},
		{"mixed", []string{"\r", "\r\n", "\n"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
			m = typeText(t, m, "S7MARK ")
			m, _ = drive(t, m, tea.PasteMsg{Content: joinLineBreaks(30, tt.breaks...)})
			if got := len(m.input.composer.chips); got != 1 {
				t.Fatalf("a 30-line paste made %d chips, want 1: %q", got, m.input.composer.Value())
			}
			assertContains(t, dockText(m), "[Paste #1 +30 lines]")
			if got, want := m.input.composer.Expanded(), "S7MARK "+pasteLines(30); got != want {
				t.Fatalf("expanded = %q, want %q", got, want)
			}
		})
	}
}

func TestShortPasteWithCRKeepsLineBreaks(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		in   string
		want string
	}{
		{"cr", "TABMARK abc\r\tindented\rlast col", "TABMARK abc\n\tindented\nlast col"},
		{"crlf", "a\r\nb\r\nc", "a\nb\nc"},
		{"mixed", "a\rb\r\nc\nd", "a\nb\nc\nd"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
			m, _ = drive(t, m, tea.PasteMsg{Content: tt.in})
			if got := len(m.input.composer.chips); got != 0 {
				t.Fatalf("a short paste made %d chips, want none", got)
			}
			if got := m.input.composer.Value(); got != tt.want {
				t.Fatalf("composer holds %q, want %q", got, tt.want)
			}
			if got, want := len(m.input.composer.rows(&m.screen, 80)), strings.Count(tt.want, "\n")+1; got != want {
				t.Fatalf("composer is %d rows, want %d", got, want)
			}
		})
	}
}

func TestChipPromptIsSentUnchangedWhenSlashLike(t *testing.T) {
	for _, first := range []string{"// x", "/model foo"} {
		caller := new(fakeCaller)
		m := newModel(caller, Options{}, nil)
		m.thread.id = "t1"
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		content := first + "\n" + pasteLines(11)
		m, _ = drive(t, m, tea.PasteMsg{Content: content})
		m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
		runCommand(t, m, command, "Enter did not send the prompt for "+first)
		if len(caller.calls) == 0 || caller.calls[0].method != "turn/start" {
			t.Fatalf("%q: calls = %#v, want turn/start only", first, caller.calls)
		}
		input := caller.calls[0].params.(rpc.TurnStartParams).Input
		if len(input) != 1 || input[0].Text != content {
			t.Fatalf("%q: sent %#v, want the paste unchanged", first, input)
		}
	}
}

func TestChipDeletesAsUnit(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tea.PasteMsg{Content: pasteLines(12)})
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("backspace left %q, want the whole chip removed", got)
	}
	if strings.Contains(dockText(m), "[Paste #") {
		t.Fatalf("chip label survived backspace:\n%s", dockText(m))
	}
}

func TestOversizePasteRefused(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tea.PasteMsg{Content: strings.Repeat("a", 1<<20+1)})
	want := "Paste is 1048577 bytes, over the 1 MiB limit; save it to a file and mention it with @path"
	if m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("refused paste reached the composer: %d bytes", len(got))
	}
}

func TestOneLineFieldsRefuseAWholePasteWithALineBreak(t *testing.T) {
	t.Parallel()
	free := `{"threadId":"t1","turnId":"turn-1","itemId":"call-q","isBlocking":true,"questions":[` +
		`{"id":"q1","header":"Name","question":"Name?","isOther":false,"isSecret":false,"multiSelect":false,"options":null}]}`
	tests := []struct {
		name  string
		field string
		model func(*testing.T) model
	}{
		{"filter", "Filter", func(t *testing.T) model { return openModelPicker(t, new(fakeCaller)) }},
		{"target", "Review target", func(t *testing.T) model {
			m := openModelPicker(t, new(fakeCaller))
			m.list.pending = "baseBranch"
			return m
		}},
		{"api key", "API key", func(t *testing.T) model {
			m := openLoginPanel(t, new(fakeCaller), "openai")
			m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
			return m
		}},
		{"answer line", "Answer", func(t *testing.T) model {
			m, _ := openQuestion(t, free)
			return m
		}},
	}
	refusals := map[string]string{
		"one\rtwo": "takes one line", "one\r\ntwo": "takes one line", "one\ntwo": "takes one line",
		"one\vtwo": "takes one line", "one\ftwo": "takes one line", "one\u0085two": "takes one line",
		"one\u2028two": "takes one line", "one\u2029two": "takes one line", "one\x00two": "cannot hold NUL",
		"one\xfftwo": "needs valid UTF-8",
	}
	for _, tt := range tests {
		for in, reason := range refusals {
			m := typeKeys(t, tt.model(t), "ke")
			m, _ = drive(t, m, tea.PasteMsg{Content: in})
			if got := m.input.field.value(); got != "ke" {
				t.Fatalf("%s: paste %q left %q, want the earlier text only", tt.name, in, got)
			}
			if m.input.field.cursor != 2 {
				t.Fatalf("%s: paste %q left the caret at %d, want 2", tt.name, in, m.input.field.cursor)
			}
			if want := tt.field + " " + reason + "; nothing was inserted"; m.notice != want {
				t.Fatalf("%s: paste %q gave notice %q, want %q", tt.name, in, m.notice, want)
			}
		}
		m := typeKeys(t, tt.model(t), "ke")
		m, _ = drive(t, m, tea.PasteMsg{Content: " y\u00a0\u200d\ue000 "})
		if got, want := m.input.field.value(), "ke y\u00a0\u200d\ue000 "; got != want {
			t.Fatalf("%s: one-line paste left %q, want %q", tt.name, got, want)
		}
	}
}

func TestChipRowDoesNotGrowComposer(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	before := len(m.dockLines())
	m, _ = drive(t, m, tea.PasteMsg{Content: pasteLines(40)})
	if got := len(m.dockLines()); got != before || got != 4 {
		t.Fatalf("dock is %d rows after a 40-line paste, want %d (hairline, composer, live row, status band)", got, before)
	}
}

func TestEditorCursorAfterTab(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	m.input.composer.SetValue("a\tb")
	cases := []struct {
		name  string
		caret int
		x     int
	}{
		{"after the letter", 1, promptCells + 1},
		{"after the tab", 2, promptCells + 8},
		{"after the second letter", 3, promptCells + 9},
	}
	for _, tc := range cases {
		m.input.composer.cursor = tc.caret
		view := m.View()
		assertFrame(t, strings.Split(view.Content, "\n"), 40, 12)
		row := strings.Split(stripANSI(view.Content), "\n")[1]
		if want := promptText + "a       b"; !strings.HasPrefix(row, want) {
			t.Fatalf("%s: composer row = %q, want %q", tc.name, row, want)
		}
		if view.Cursor == nil || view.Cursor.X != tc.x || view.Cursor.Y != 1 {
			t.Fatalf("%s: cursor = %v, want (%d, 1)", tc.name, view.Cursor, tc.x)
		}
	}
	if got := m.input.composer.Value(); got != "a\tb" {
		t.Fatalf("draft = %q, want the tab kept so a sent prompt keeps its tabs", got)
	}
}

func TestEditorRowAfterTabKeepsEveryLetter(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	letters := strings.Repeat("x", 28)
	m.input.composer.SetValue("abcdefg\t" + letters)
	view := m.View()
	assertFrame(t, strings.Split(view.Content, "\n"), 40, 12)
	row := strings.Split(stripANSI(view.Content), "\n")[1]
	if want := promptText + "abcdefg " + letters; row != want {
		t.Fatalf("composer row = %q, want %q", row, want)
	}
	if view.Cursor == nil || view.Cursor.X != promptCells+8+28 {
		t.Fatalf("cursor = %v, want X %d", view.Cursor, promptCells+8+28)
	}
}

func TestDraftLineUnderApprovalExpandsTabs(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 60, Height: 24})
	m, _ = drive(t, m, approvalRequest("make test"))
	m.input.composer.SetValue("a\tb")
	view := m.View()
	assertFrame(t, strings.Split(view.Content, "\n"), 60, 24)
	row := strings.Split(stripANSI(view.Content), "\n")[1]
	if want := promptText + "a       b"; !strings.HasPrefix(row, want) {
		t.Fatalf("draft row under an approval = %q, want %q", row, want)
	}
	if view.Cursor == nil || view.Cursor.X != promptCells+9 {
		t.Fatalf("cursor = %v, want X %d", view.Cursor, promptCells+9)
	}
}

func TestFieldWindowCaretFollowsTabStops(t *testing.T) {
	t.Parallel()
	screen := screenState{method: ansi.GraphemeWidth}
	window, caret := fieldWindow(&screen, []rune("a\tb"), 3, 20)
	if window != "a       b" || caret != 9 {
		t.Fatalf("fieldWindow = (%q, %d), want (%q, 9)", window, caret, "a       b")
	}
	text := []rune("ab\tcdefghijklmnopqrstuvwxyz")
	window, caret = fieldWindow(&screen, text, 5, 20)
	if window != "ab      cdefghijk..." || caret != 10 {
		t.Fatalf("fieldWindow(%q, 5, 20) = (%q, %d), want (%q, 10)", string(text), window, caret, "ab      cdefghijk...")
	}
}

func TestFieldWindowStartingWithAnEllipsisKeepsItsRoomAndCaret(t *testing.T) {
	t.Parallel()
	for _, method := range []ansi.Method{ansi.WcWidth, ansi.GraphemeWidth} {
		screen := screenState{method: method}
		text := []rune(strings.Repeat("x", 30) + "\tb")
		window, caret := fieldWindow(&screen, text, len(text), 12)
		if window != "...xxxx b" || caret != 9 {
			t.Fatalf("method %v: fieldWindow = (%q, %d), want (%q, 9)", method, window, caret, "...xxxx b")
		}
		for _, text := range tabbedFieldTexts() {
			requireFieldWindowsFit(t, screen, []rune(text))
		}
	}
}

func tabbedFieldTexts() []string {
	return []string{
		strings.Repeat("x", 30) + "\tb",
		strings.Repeat("\t", 5) + "abcdefghijklmnopqrstuvwxyz",
		strings.Repeat("abc", 10) + "\t\tdef",
		strings.Repeat("한글", 10) + "\tx",
		"ab\t" + strings.Repeat("c", 25) + "\td\te",
	}
}

func requireFieldWindowsFit(t *testing.T, screen screenState, text []rune) {
	t.Helper()
	for room := 8; room <= 30; room++ {
		for cursor := 0; cursor <= len(text); cursor++ {
			window, caret := fieldWindow(&screen, text, cursor, room)
			if got := screen.cells(window); got > room || caret > got {
				t.Fatalf("method %v: fieldWindow(%q, %d, %d) = (%q, %d) holds %d cells in %d", screen.method, string(text), cursor, room, window, caret, got, room)
			}
		}
	}
}

func TestFieldLineWithATabKeepsTheCaretInTheWindow(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 40
	m.input.field.text = []rune(strings.Repeat("a", 50) + "\t123456789")
	m.input.field.cursor = len(m.input.field.text)
	line, caret := m.fieldLine(inputFilter, 40)
	if got := m.screen.cells(line); got > 39 || caret > got {
		t.Fatalf("fieldLine = (%q, %d) holds %d cells, want the caret inside at most 39", stripANSI(line), caret, got)
	}
	if !strings.HasSuffix(stripANSI(line), "123456789") {
		t.Fatalf("fieldLine = %q, want the typed digits before the caret", stripANSI(line))
	}
}

func TestApprovalCommandPrintsTabsAsSpaces(t *testing.T) {
	t.Parallel()
	for _, width := range []int{20, 40, 100} {
		m := newTestModel(nil, Options{})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
		m, _ = drive(t, m, approvalRequest("make\ttest\t\t--flag\n\tindented\tline"))
		view := m.View()
		assertFrame(t, strings.Split(view.Content, "\n"), width, 24)
		if !strings.Contains(stripANSI(view.Content), "make") {
			t.Fatalf("width %d: the approval card does not show the command:\n%s", width, stripANSI(view.Content))
		}
	}
}

func TestChipAnchorsHoldNoText(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = typeText(t, m, "ab")
	m, _ = drive(t, m, tea.PasteMsg{Content: pasteLines(12)})
	m = typeText(t, m, "cd")
	if got := m.input.composer.Value(); got != "abcd" {
		t.Fatalf("composer holds %q, want only the typed text", got)
	}
	if len(m.input.composer.chips) != 1 {
		t.Fatalf("composer holds %d chips, want 1", len(m.input.composer.chips))
	}
	if at := m.input.composer.chips[0].at; at != 2 {
		t.Fatalf("chip anchored at %d, want 2", at)
	}
	want := "ab" + pasteLines(12) + "cd"
	if got := m.input.composer.Expanded(); got != want {
		t.Fatalf("expanded = %q, want %q", got, want)
	}
}

const (
	firstPasteChip  = "[Paste #1 +12 lines]"
	secondPasteChip = "[Paste #2 +13 lines]"
)

func caretShown(t *testing.T, m model) string {
	t.Helper()
	return draftShown(typeText(t, m, "|"))
}

func TestChipKeysActOnTheChipBesideTheCaret(t *testing.T) {
	t.Parallel()
	left, right := tea.KeyPressMsg{Code: tea.KeyLeft}, tea.KeyPressMsg{Code: tea.KeyRight}
	backspace, del := tea.KeyPressMsg{Code: tea.KeyBackspace}, tea.KeyPressMsg{Code: tea.KeyDelete}
	ctrlW, ctrlU, ctrlK := press('w', tea.ModCtrl, ""), press('u', tea.ModCtrl, ""), press('k', tea.ModCtrl, "")
	cases := []struct {
		name string
		keys []tea.KeyPressMsg
		want string
	}{
		{"the caret follows both chips", nil, "ab" + firstPasteChip + secondPasteChip + "|"},
		{"left crosses one chip", []tea.KeyPressMsg{left}, "ab" + firstPasteChip + "|" + secondPasteChip},
		{"left crosses the other chip", []tea.KeyPressMsg{left, left}, "ab|" + firstPasteChip + secondPasteChip},
		{"left then crosses text", []tea.KeyPressMsg{left, left, left}, "a|b" + firstPasteChip + secondPasteChip},
		{"right crosses one chip", []tea.KeyPressMsg{left, left, right}, "ab" + firstPasteChip + "|" + secondPasteChip},
		{"backspace removes the chip before the caret", []tea.KeyPressMsg{backspace}, "ab" + firstPasteChip + "|"},
		{"backspace before the chips removes text", []tea.KeyPressMsg{left, left, backspace}, "a|" + firstPasteChip + secondPasteChip},
		{"delete removes the chip after the caret", []tea.KeyPressMsg{left, del}, "ab" + firstPasteChip + "|"},
		{"delete before both chips removes the first", []tea.KeyPressMsg{left, left, del}, "ab|[Paste #1 +13 lines]"},
		{"ctrl+w removes the chip before the caret", []tea.KeyPressMsg{ctrlW}, "ab" + firstPasteChip + "|"},
		{"ctrl+u removes the line before the caret", []tea.KeyPressMsg{left, ctrlU}, "|[Paste #1 +13 lines]"},
		{"ctrl+k removes the line after the caret", []tea.KeyPressMsg{left, left, ctrlK}, "ab|"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := typeText(t, paletteModel(t), "ab")
			m, _ = drive(t, m, tea.PasteMsg{Content: pasteLines(12)})
			m, _ = drive(t, m, tea.PasteMsg{Content: pasteLines(13)})
			m = pressKeys(t, m, tc.keys...)
			if got := caretShown(t, m); got != tc.want {
				t.Fatalf("draft with the caret typed as | = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUpAndDownStepThroughAChipRow(t *testing.T) {
	t.Parallel()
	up, down, home := tea.KeyPressMsg{Code: tea.KeyUp}, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyHome}
	cases := []struct {
		name string
		keys []tea.KeyPressMsg
		want string
	}{
		{"up from the text after the chip", []tea.KeyPressMsg{up}, "ab\n" + firstPasteChip + "|cd"},
		{"up past the chip row", []tea.KeyPressMsg{up, up}, "ab|\n" + firstPasteChip + "cd"},
		{"down from the line start onto the chip row", []tea.KeyPressMsg{up, up, home, down}, "ab\n|" + firstPasteChip + "cd"},
		{"down past the chip row", []tea.KeyPressMsg{up, up, home, down, down}, "ab\n" + firstPasteChip + "|cd"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := typeText(t, paletteModel(t), "ab")
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
			m, _ = drive(t, m, tea.PasteMsg{Content: pasteLines(12)})
			m = pressKeys(t, typeText(t, m, "cd"), tc.keys...)
			if got := caretShown(t, m); got != tc.want {
				t.Fatalf("draft with the caret typed as | = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChipsExpandInOrder(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	first, second := pasteLines(12), pasteLines(13)
	m = typeText(t, m, "a ")
	m, _ = drive(t, m, tea.PasteMsg{Content: first})
	m = typeText(t, m, " b ")
	m, _ = drive(t, m, tea.PasteMsg{Content: second})
	want := "a " + first + " b " + second
	if got := m.input.composer.Expanded(); got != want {
		t.Fatalf("expanded = %q, want %q", got, want)
	}
}

func TestPromptKeepsItsSurroundingWhitespaceWhenSentOrQueued(t *testing.T) {
	t.Parallel()
	cases := []struct{ typed, sent string }{
		{"  hello \u3000", "  hello \u3000"},
		{"//ab \u3000", "/ab \u3000"},
	}
	for _, tc := range cases {
		for _, key := range []tea.KeyPressMsg{{Code: tea.KeyEnter}, {Code: tea.KeyEnter, Mod: tea.ModAlt}} {
			t.Run(tc.typed+key.String(), func(t *testing.T) {
				t.Parallel()
				caller := new(fakeCaller)
				m := newTestModel(caller, Options{})
				m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
				m.thread.id = "t1"
				m = typeText(t, m, tc.typed)
				m, command := drive(t, m, key)
				runCommand(t, m, command, key.String()+" did not send the prompt")
				requireLastPrompt(t, caller.calls, 1, "turn/start", tc.sent)
			})
		}
	}
}

func TestTextFieldStepMovesMidClusterCaretAcrossTheWholeCluster(t *testing.T) {
	t.Parallel()
	right := textField{text: []rune("é"), cursor: 1}
	right.edit("right")
	if right.cursor != 2 {
		t.Fatalf("right from inside the cluster left the caret at %d, want 2", right.cursor)
	}
	left := textField{text: []rune("1é"), cursor: 2}
	left.edit("left")
	if left.cursor != 1 {
		t.Fatalf("left from inside the cluster left the caret at %d, want 1", left.cursor)
	}
}

func TestEditorPasteKeepsCaretAfterPastedCluster(t *testing.T) {
	t.Parallel()
	mark := string(rune(0x301))
	c := newEditor()
	c.SetValue("xy")
	c.cursor = 1
	c.paste("a" + mark)
	if got, want := c.Value(), "xa"+mark+"y"; got != want {
		t.Fatalf("pasted text = %q, want %q", got, want)
	}
	if c.cursor != 3 {
		t.Fatalf("caret after the paste sits at %d, want 3", c.cursor)
	}
}

func TestShortPasteThatStartsWithSlashIsSentUnchanged(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ typed, pasted string }{
		{"", "/new"}, {"", "/model foo"}, {"", "// x"}, {"", "/nosuch"}, {"", "/new\nsecond line"}, {"  ", "/new"},
	} {
		caller := new(fakeCaller)
		m := newModel(caller, Options{}, nil)
		m.thread.id = "t1"
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		m = typeText(t, m, tt.typed)
		m, _ = drive(t, m, tea.PasteMsg{Content: tt.pasted})
		if m.input.popup != nil {
			t.Fatalf("%q: the command palette opened for a pasted line", tt.pasted)
		}
		m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
		m = runCommand(t, m, command, "Enter did not send the pasted line "+tt.pasted)
		if len(caller.calls) != 1 || caller.calls[0].method != "turn/start" {
			t.Fatalf("%q: calls = %#v, want turn/start only", tt.pasted, caller.calls)
		}
		input := caller.calls[0].params.(rpc.TurnStartParams).Input
		if want := tt.typed + tt.pasted; len(input) != 1 || input[0].Text != want {
			t.Fatalf("%q: sent %#v, want %q unchanged", tt.pasted, input, want)
		}
		if m.list != nil {
			t.Fatalf("%q: the pasted line opened a panel", tt.pasted)
		}
	}
}

func TestEditedSlashPasteIsReadByTheSlashRule(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tea.PasteMsg{Content: "/nosuch"})
	m = typeText(t, m, "x")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if want := "unknown command /nosuchx; start with // to send it as a prompt"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	if len(caller.calls) != 0 {
		t.Fatalf("calls = %#v, want none for an edited slash line", caller.calls)
	}
	if got := m.input.composer.Value(); got != "/nosuchx" {
		t.Fatalf("draft = %q, want the unknown command kept", got)
	}
}

func TestSlashPasteAfterTypedTextStaysAPrompt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = typeText(t, m, "/nosuch ")
	m, _ = drive(t, m, tea.PasteMsg{Content: "/new"})
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if want := "unknown command /nosuch; start with // to send it as a prompt"; m.notice != want {
		t.Fatalf("notice = %q, want %q: a paste after a typed slash line leaves the typed line to the slash rule", m.notice, want)
	}
	if len(caller.calls) != 0 {
		t.Fatalf("calls = %#v, want none", caller.calls)
	}
}

func TestCommittedTextWithMalformedUTF8OrNULLeavesTheDraft(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		text, notice string
	}{
		{text: "x\xffy", notice: "Prompt needs valid UTF-8; nothing was inserted"},
		{text: "\xc0", notice: "Prompt needs valid UTF-8; nothing was inserted"},
		{text: "x\x00y", notice: "Prompt cannot hold NUL; nothing was inserted"},
	} {
		m, _ := corpusModel(t)
		m = typeText(t, m, "ab")
		m, _ = drive(t, m, press(tea.KeyLeft, 0, ""))
		m, _ = drive(t, m, press('x', 0, test.text))
		if got, cursor := m.input.composer.Value(), m.input.composer.cursor; got != "ab" || cursor != 1 {
			t.Fatalf("committed %q left %q with the caret at %d, want ab with the caret at 1", test.text, got, cursor)
		}
		if m.notice != test.notice {
			t.Fatalf("committed %q showed %q, want %q", test.text, m.notice, test.notice)
		}
	}
}
