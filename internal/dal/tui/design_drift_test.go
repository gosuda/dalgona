package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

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
	_, count, found := strings.Cut(row, "\U000f051f ")
	field, _, labeled := strings.Cut(count, " queued")
	if !found || !labeled || field != "  2" || strings.Contains(row, "+") {
		t.Fatalf("nerd queue field in %q, want the timer glyph followed by the padded count without +", row)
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
		m := probingKittyModel(t)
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
		if !th.hasTextColour() && colourSGR(t, line) {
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
		if !th.hasTextColour() && colourSGR(t, line) {
			t.Fatalf("no-color %s line emitted colour: %q", label, line)
		}
	}
}

func assertDiffRhythm(t *testing.T, m *model, th theme) {
	t.Helper()
	diff := "@@ -1,2 +1,2 @@\n keep\n-old\n+new\n"
	lines := m.diffBody(diff)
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
	if !th.hasTextColour() && colourSGR(t, joined) {
		t.Fatalf("no-color command row emitted colour: %q", joined)
	}
	if !strings.HasPrefix(cmdLines[0], th.paintBold(roleText, "$")) {
		t.Fatalf("command mark not bold text: %q", cmdLines[0])
	}
	if !strings.Contains(cmdLines[0], th.paintBold(roleFailedText, "exit 1")) {
		t.Fatalf("failed non-zero exit not bold failed-text: %q", cmdLines[0])
	}
	if len(cmdLines) != 2 || !strings.Contains(cmdLines[0], "out-01") {
		t.Fatalf("failed command lost its first diagnostic or opened its body: %q", cmdLines)
	}
	full := m.renderItem(rpc.Item{Type: "commandExecution", Command: "go test", Status: "failed", ExitCode: &exitOne, Output: numberedOutput(12)}, verbosityFull)
	if !strings.Contains(full[3], th.paint(roleDim, "out-03")) {
		t.Fatalf("command review body line not dim: %q", full[3])
	}
	fileLines := m.renderRow(m.changeRow(rpc.FileChange{Kind: "update", Path: "a.go", Additions: 3, Deletions: 2, Diff: "@@ -1 +1 @@\n-a\n+b\n"}, rpc.StatusCompleted))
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
		t.Fatalf("first fence fragment = %q, want dim delimiter and dim info", lines[0])
	}
	for i, line := range lines[1:] {
		if want := rowGutter + th.paint(roleDim, stripANSI(strings.TrimPrefix(line, rowGutter))); line != want {
			t.Fatalf("wrapped fence fragment %d = %q, want dim %q", i+1, line, want)
		}
	}
}

func TestDockStatePosition(t *testing.T) {
	t.Parallel()
	for _, width := range []int{80, 120, 200} {
		for _, name := range []string{"mini", strings.Repeat("long-model-", 12)} {
			m := bandModel("/work/ws")
			m.screen.width = width
			m.thread.modelName = name
			m.queue = nil
			checkDockState(t, m, "Ready", "")
			m.thread.state = stateRunning
			checkDockState(t, m, "Working", "")
			m.thread.candyFails = 3
			checkDockState(t, m, "Working", "Stuck · 3 fails")
			m.thread.usage.Last.InputTokens = 170000
			checkDockState(t, m, "Working", "High context · 85%+")
			m.thread.state = stateIdle
			checkDockState(t, m, "High context · 85%+", "")
			m.thread.usage.Last.InputTokens = 0
			checkDockState(t, m, "Stuck · 3 fails", "")
			m.thread.candyFails = 0
			m.thread.candy = candyStampedClean
			checkDockState(t, m, "Verified", "")
		}
	}
}

func checkDockState(t *testing.T, m model, primary, secondary string) {
	t.Helper()
	lines := m.dockLines()
	screen := stripANSI(strings.Join(lines, "\n"))
	live := stripANSI(lines[len(lines)-2])
	band := stripANSI(lines[len(lines)-1])
	before, _, found := strings.Cut(live, primary)
	if !found || m.screen.cells(before) != 2 {
		t.Errorf("state %q moved at width %d:\n%s", primary, m.screen.width, screen)
	}
	if secondary != "" && !strings.HasPrefix(live, "▪ Working  "+secondary) {
		t.Errorf("missing second field %q:\n%s", secondary, screen)
	}
	checkDockWords(t, screen, band, primary, secondary)
}

func checkDockWords(t *testing.T, screen, band string, wantWords ...string) {
	t.Helper()
	for _, word := range []string{"Ready", "Working", "Verified", "Stuck · 3 fails", "High context · 85%+"} {
		want := 0
		if slices.Contains(wantWords, word) {
			want = 1
		}
		if strings.Count(screen, word) != want || strings.Contains(band, word) {
			t.Errorf("want %d copies of %q outside band:\n%s", want, word, screen)
		}
	}
}

func TestShortDockStatePrefix(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.screen.width, m.screen.height = 80, 2
	m = typeKeys(t, m, "draft")
	m.thread.candyFails = 3
	for _, word := range []string{"Stuck · 3 fails", "High context · 85%+"} {
		checkShortDockInput(t, m, word)
		m.screen.height = 3
		m.screen.width = 20
		m.hint.text = narrowHint
		if live := stripANSI(m.liveRow()); !strings.Contains(live, word) {
			t.Errorf("hint covered %q at 20 columns: %q", word, live)
		}
		m.screen.width, m.screen.height = 80, 2
		m.thread.usage.Last.InputTokens = 170000
	}
}

func checkShortDockInput(t *testing.T, m model, word string) {
	t.Helper()
	lines, row, col := m.dock()
	line := stripANSI(strings.Join(lines, "\n"))
	if len(lines) != 1 || !strings.HasPrefix(line, word+" ") || !strings.HasSuffix(line, "draft") || row != 0 || col != m.screen.cells(line) {
		t.Errorf("short dock lost %q or draft cursor: %q (%d,%d)", word, line, row, col)
	}
}
