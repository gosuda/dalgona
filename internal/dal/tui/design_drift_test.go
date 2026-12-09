package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestApprovalTitlePaintsWaitingDim(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m, _ = drive(t, m, serverRequestMsg{
		method: "item/commandExecution/requestApproval",
		params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","startedAtMs":1,"command":"ls"}`),
		answer: make(chan requestAnswer, 1),
	})
	title := m.approvalPanel().title
	if !strings.Contains(title, m.screen.theme.paint(roleDim, "Waiting")) {
		t.Fatalf("approval title %q does not paint Waiting dim", title)
	}
	if warn := m.screen.theme.paint(roleWarningText, "Waiting"); warn != "Waiting" && strings.Contains(title, warn) {
		t.Fatalf("approval title %q paints Waiting as a warning", title)
	}
}

func TestToolRowPaintsWorkingDim(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	lines := m.renderItem(rpc.Item{Type: "commandExecution", Command: "go test", Status: "inProgress"}, verbosityMedium)
	if !strings.Contains(lines[0], m.screen.theme.paint(roleDim, "Working")) {
		t.Fatalf("tool row %q does not paint Working dim", lines[0])
	}
}

func TestNerdQueueShowsGlyphThenCount(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.screen.width = 100
	m.screen.iconsSetting = "nerd"
	row := bandRowOf(m)
	if !strings.Contains(row, "\U000f051f   2") || strings.Contains(row, "+") {
		t.Fatalf("nerd queue field in %q, want the timer glyph, a space, and the count without +", row)
	}
}

func TestNerdFontNameBranches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		nerd bool
	}{
		{"JetBrainsMono Nerd Font Mono", true},
		{"Hack nerdfont", true},
		{"Hack NF", true},
		{"JetBrainsMono NFM", true},
		{"JetBrainsMono NFP", true},
		{"FiraCodeNF-Regular", true},
		{"FiraCode NFM-Bold", true},
		{"INFO Sans", false},
		{"NFL Mono", false},
		{"Menlo", false},
		{"Hack NFX", false},
	}
	for _, tc := range cases {
		m := newTestModel(nil, Options{})
		m.applyCapability(tea.CapabilityMsg{Content: kittyFontQuery + "=" + tc.name})
		if m.screen.kittyNerd != tc.nerd {
			t.Errorf("font %q: nerd %v, want %v", tc.name, m.screen.kittyNerd, tc.nerd)
		}
	}
}

func TestLiveDotAlternatesEveryHalfSecond(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	m := liveModel(t, &now)
	m, _ = drive(t, m, tea.EnvMsg([]string{"TERM=xterm-256color"}))
	if m.screen.spin.Spinner.FPS != 500*time.Millisecond {
		t.Fatalf("motion on ticks every %v, want 500ms", m.screen.spin.Spinner.FPS)
	}
	want := []rune{'\u25aa', '\u25ab', '\u25aa'}
	for i, glyph := range want {
		if i > 0 {
			m, _ = drive(t, m, m.screen.spin.Tick())
		}
		row := stripANSI(m.liveRow())
		first := strings.TrimLeft(row, " ")
		if r := []rune(first); len(r) == 0 || r[0] != glyph {
			t.Fatalf("frame %d: live row %q, want U+%04X first", i, row, glyph)
		}
	}
}

func TestRoundedCornersMeasureConsistentlyAcrossViewports(t *testing.T) {
	t.Parallel()
	for _, size := range [][2]int{{120, 36}, {80, 24}, {60, 24}, {40, 24}} {
		m := newTestModel(new(fakeCaller), Options{})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m, _ = drive(t, m, resultMsg{op: "models", value: &rpc.ModelListResponse{Data: []rpc.Model{{ID: "a"}, {ID: "b"}}}})
		if got := m.screen.cells("╭"); got != m.screen.cells("╰") {
			t.Fatalf("corner widths differ: ╭=%d ╰=%d", got, m.screen.cells("╰"))
		}
		for i, line := range m.dockLines() {
			if cells := m.screen.cells(line); cells > terminalWidth(size[0]) {
				t.Fatalf("%dx%d row %d has %d cells, over %d: %q", size[0], size[1], i, cells, terminalWidth(size[0]), stripANSI(line))
			}
		}
	}
}

func assertNoBackgroundSGR(t *testing.T, label, text string) {
	t.Helper()
	if strings.Contains(text, "\x1b[48;") || strings.Contains(text, ";48;") {
		t.Fatalf("%s painted a background fill: %q", label, text)
	}
}

func TestCodeDiffAndCommandVisualRhythm(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		theme theme
	}{
		{"night", newTheme(themeNight, true)},
		{"day", newTheme(themeDay, true)},
		{"no-color", newTheme(themeNight, false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m.screen.width = 100
			m.screen.theme = tc.theme
			assertCodeBlockRhythm(t, &m, tc.theme)
			assertDiffRhythm(t, &m, tc.theme)
			assertCommandAndFileRhythm(t, &m, tc.theme)
		})
	}
}

func assertCodeBlockRhythm(t *testing.T, m *model, th theme) {
	t.Helper()
	open := m.renderBlock(block{code: true, fence: fenceOpen, text: "```go"})[0]
	code := m.renderBlock(block{code: true, fence: fenceNone, text: "fmt.Println(1)"})[0]
	closeFence := m.renderBlock(block{code: true, fence: fenceClose, text: "```"})[0]
	for _, line := range []string{open, code, closeFence} {
		assertNoBackgroundSGR(t, "code block", line)
		if !th.color && colourSGR(t, line) {
			t.Fatalf("no-color code line emitted colour: %q", line)
		}
	}
	wantOpen := rowGutter + th.paintSubtle("```") + th.paint(roleDim, "go")
	if open != wantOpen {
		t.Fatalf("open fence = %q, want %q", open, wantOpen)
	}
	if code != rowGutter+"fmt.Println(1)" {
		t.Fatalf("code line = %q, want plain text after gutter", code)
	}
	if closeFence != rowGutter+th.paintSubtle("```") {
		t.Fatalf("close fence = %q, want %q", closeFence, rowGutter+th.paintSubtle("```"))
	}
}

func assertStyledLinesClean(t *testing.T, label string, th theme, lines []string) {
	t.Helper()
	for _, line := range lines {
		assertNoBackgroundSGR(t, label, line)
		if !th.color && colourSGR(t, line) {
			t.Fatalf("no-color %s line emitted colour: %q", label, line)
		}
	}
}

func assertDiffRhythm(t *testing.T, m *model, th theme) {
	t.Helper()
	diff := "@@ -1,2 +1,2 @@\n keep\n-old\n+new\n"
	lines := m.diffBody(diff, verbosityHigh)
	assertStyledLinesClean(t, "diff", th, lines)
	if lines[0] != th.paintBold(roleDim, "@@ -1,2 +1,2 @@") {
		t.Fatalf("hunk row = %q, want bold dim hunk", lines[0])
	}
	if !strings.HasPrefix(lines[1], th.paintSubtle("1 1 ")) || !strings.HasSuffix(lines[1], th.paint(roleDim, " keep")) {
		t.Fatalf("context row = %q, want subtle gutter and dim context", lines[1])
	}
	if !strings.HasSuffix(lines[2], th.paint(roleFailedText, "-old")) || strings.Contains(lines[2], "\x1b[1;") {
		t.Fatalf("removed row = %q, want normal-weight failed text", lines[2])
	}
	if !strings.HasSuffix(lines[3], th.paint(roleAddedText, "+new")) {
		t.Fatalf("added row = %q, want added text", lines[3])
	}
}

func assertCommandAndFileRhythm(t *testing.T, m *model, th theme) {
	t.Helper()
	exitOne := 1
	cmdLines := m.renderItem(rpc.Item{Type: "commandExecution", Command: "go test", Status: "failed", ExitCode: &exitOne, Output: numberedOutput(12)}, verbosityMedium)
	joined := strings.Join(cmdLines, "\n")
	assertNoBackgroundSGR(t, "command row", joined)
	if !th.color && colourSGR(t, joined) {
		t.Fatalf("no-color command row emitted colour: %q", joined)
	}
	if !strings.HasPrefix(cmdLines[0], th.paintBold(roleText, "$")) {
		t.Fatalf("command mark not bold text: %q", cmdLines[0])
	}
	if !strings.Contains(cmdLines[0], th.paintBold(roleFailedText, "exit 1")) {
		t.Fatalf("failed non-zero exit not bold failed-text: %q", cmdLines[0])
	}
	if !strings.Contains(cmdLines[1], th.paintSubtle("… 2 earlier lines")) {
		t.Fatalf("earlier lines summary not subtle: %q", cmdLines[1])
	}
	if !strings.Contains(cmdLines[2], th.paint(roleDim, "out-03")) {
		t.Fatalf("command body line not dim: %q", cmdLines[2])
	}
	fileLines := m.renderRow(m.changeRow(rpc.FileChange{Kind: "update", Path: "a.go", Additions: 3, Deletions: 2, Diff: "@@ -1 +1 @@\n-a\n+b\n"}, "Done", verbosityHigh))
	if !strings.Contains(fileLines[0], th.paintBold(roleAddedText, "+3")+" "+th.paint(roleFailedText, "−2")) {
		t.Fatalf("file counts = %q, want bold added +3 and normal failed −2", fileLines[0])
	}
}

func TestWrappedOpenCodeFenceKeepsInfoDim(t *testing.T) {
	t.Parallel()
	th := newTheme(themeNight, true)
	m := newTestModel(nil, Options{})
	m.screen.width = 14
	m.screen.theme = th
	lines := m.renderBlock(block{code: true, fence: fenceOpen, text: "```typescript-react"})
	if len(lines) < 2 {
		t.Fatalf("expected wrapped opening fence, got %q", lines)
	}
	if !strings.HasPrefix(lines[0], rowGutter+th.paintSubtle("```")) || !strings.Contains(lines[0], th.paint(roleDim, "typescri")) {
		t.Fatalf("first fence fragment = %q, want faint delimiter and dim info", lines[0])
	}
	for i, line := range lines[1:] {
		if want := rowGutter + th.paint(roleDim, stripANSI(strings.TrimPrefix(line, rowGutter))); line != want {
			t.Fatalf("wrapped fence fragment %d = %q, want dim %q", i+1, line, want)
		}
	}
}
