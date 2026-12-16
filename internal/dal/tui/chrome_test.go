package tui

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func labelColumn(t *testing.T, lines []string, label string) int {
	t.Helper()
	for _, line := range lines {
		plain := stripANSI(line)
		if before, _, ok := strings.Cut(plain, label); ok {
			return len([]rune(before))
		}
	}
	t.Fatalf("no row holds %q:\n%s", label, stripANSI(strings.Join(lines, "\n")))
	return -1
}

func TestQuestionOptionsKeepOneLabelColumn(t *testing.T) {
	t.Parallel()
	m, _ := openQuestion(t, lettersQuestion(3, "Pick one.", "image: a"))
	for range 2 {
		lines := m.questionLines(80, 13)
		want := labelColumn(t, lines, "Pick one.")
		for _, label := range []string{"1. La", "2. Lb", "3. Lc", "image: a"} {
			if got := labelColumn(t, lines, label); got-len("( ) ") != want && got != want {
				t.Fatalf("%q starts at column %d, want the body column %d:\n%s", label, got, want, stripANSI(strings.Join(lines, "\n")))
			}
		}
		m, _ = drive(t, m, press('j', 0, "j"))
	}
}

func TestListDetailsShareOneColumn(t *testing.T) {
	t.Parallel()
	tree := &rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{
		{TurnID: "turn-1", Preview: "a", Active: true},
		{TurnID: "turn-2", Preview: "a much longer preview", Active: true},
	}}
	m := openTreeList(t, "forkTree", tree)
	lines := strings.Split(m.View().Content, "\n")
	if first, second := labelColumn(t, lines, "turn-1"), labelColumn(t, lines, "turn-2"); first != second {
		t.Fatalf("turn ids start at columns %d and %d, want one column:\n%s", first, second, stripANSI(m.View().Content))
	}
	if strings.Contains(stripANSI(m.View().Content), " — ") {
		t.Fatalf("a list row joins its detail with a dash, want a column:\n%s", stripANSI(m.View().Content))
	}
}

func TestModelRowDoesNotRepeatItsName(t *testing.T) {
	t.Parallel()
	list := newModelList([]rpc.Model{{ID: "local/qwen", DisplayName: "local/qwen"}, {ID: "openai/gpt", DisplayName: "GPT"}}, "local/qwen", "")
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m.list = list
	content := stripANSI(strings.Join(m.dockLines(), "\n"))
	if strings.Count(content, "local/qwen") != 1 {
		t.Fatalf("the model row repeats a display name equal to its id:\n%s", content)
	}
	assertContains(t, content, "GPT")
}

func TestLoginProviderColumnsAlign(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, new(fakeCaller), "")
	lines := strings.Split(m.View().Content, "\n")
	if cursor, chatgpt := labelColumn(t, lines, "cursor"), labelColumn(t, lines, "chatgpt"); cursor != chatgpt {
		t.Fatalf("provider names start at %d and %d", cursor, chatgpt)
	}
	openaiRow := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(stripANSI(l), "openai") })
	if openaiRow < 0 {
		t.Fatalf("no row holds openai:\n%s", stripANSI(m.View().Content))
	}
	signedIn := labelColumn(t, []string{lines[openaiRow]}, "Signed in")
	notSignedIn := labelColumn(t, lines, "Not signed in")
	signIn, apiKey := labelColumn(t, lines, "Sign in"), labelColumn(t, lines, "API key")
	if signedIn != notSignedIn || signIn != apiKey {
		t.Fatalf("the sign-in state or the method moves between rows:\n%s", stripANSI(m.View().Content))
	}
}

func TestLoginKeyRowHoldsOnlyKeys(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m.executeSlash("login", "cursor")
	m, _ = drive(t, m, resultMsg{op: "providers", value: &rpc.AuthProvidersResponse{Targets: []rpc.AuthDescriptor{{
		Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"}, DisplayName: "Cursor", SignedIn: true, Flows: []string{},
	}}}})
	lines := strings.Split(stripANSI(m.View().Content), "\n")
	at := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "╰─ ") })
	if at < 0 {
		t.Fatalf("no key row:\n%s", strings.Join(lines, "\n"))
	}
	if strings.Contains(lines[at], "login cursor") {
		t.Fatalf("the key row holds the shell command: %q", lines[at])
	}
	body := strings.Join(strings.Fields(strings.ReplaceAll(strings.Join(lines[:at], " "), "│", " ")), " ")
	assertContains(t, body, "Run `dalgona login cursor` in a shell to sign in.")
}

var lowerKeyName = regexp.MustCompile(`(^|[\s/])(esc|enter|tab|space|pgup|pgdown|ctrl\+\w)\b|↑↓|\[[a-z]+\]`)

func TestKeyHintsUseOneFormat(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	hints := []string{listHint, modelHint, queueHint, historyHint, helpHint, settingsHint, loginProvidersHint, loginMethodsHint, loginKeyHint, loginWaitingHint, loginManualHint}
	m.executeSlash("new", "")
	hints = append(hints, m.confirmPanel().actions...)
	m.confirm = nil
	m.executeSlash("compact", "")
	hints = append(hints, m.confirmPanel().actions...)
	m.openRewind("turn-1")
	hints = append(hints, m.confirmPanel().actions...)
	m.openRevert("turn-1", "x")
	hints = append(hints, m.confirmPanel().actions...)
	_, shown := unicodeIcons.bodyWindow(panelView{body: make([]string, 20), cursor: -1}, 4)
	hints = append(hints, shown[len(shown)-1], reviewFooter)
	for _, hint := range hints {
		if lowerKeyName.MatchString(hint) {
			t.Errorf("hint %q does not name its keys as the Keys list does", hint)
		}
	}
}

func TestHelpSeparatesInterruptAndExitContexts(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 60, Height: 30})
	m.openHelp()
	text := strings.Join(strings.Fields(stripANSI(strings.Join(m.helpBody(), "\n"))), " ")
	for _, entry := range []string{"Esc one press in a rate-limit wait interrupts", "/exit In a text field", "Ctrl+C At a decision prompt"} {
		if !strings.Contains(text, entry) {
			t.Errorf("missing separate key row %q", entry)
		}
	}
}

func TestHelpPanelShowsWholeActions(t *testing.T) {
	t.Parallel()
	for _, width := range []int{100, 60, 40} {
		m := newTestModel(nil, Options{})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 30})
		m.openHelp()
		assertHelpFits(t, m, width)
		flat := strings.Join(strings.Fields(stripANSI(strings.Join(m.helpBody(), "\n"))), "")
		for _, row := range keyTable {
			if !strings.Contains(flat, strings.Join(strings.Fields(row.action), "")) {
				t.Fatalf("width %d: the help panel does not show %q", width, row.action)
			}
		}
	}
}

func assertHelpFits(t *testing.T, m model, width int) {
	t.Helper()
	room := panelRowWidth(&m.screen) - panelRailCells - panelMarkerCells
	for _, line := range m.helpBody() {
		if cells := m.screen.cells(line); cells > room {
			t.Fatalf("width %d: help line %q has %d cells, over the body width %d", width, stripANSI(line), cells, room)
		}
	}
	for _, line := range m.dockLines() {
		if cells := m.screen.cells(line); cells > width-1 {
			t.Fatalf("width %d: a help row has %d cells", width, cells)
		}
	}
}

func TestCommandPaletteWithoutMatchSaysSo(t *testing.T) {
	t.Parallel()
	m := typeKeys(t, paletteModel(t), "/m")
	rows := len(m.dockLines())
	m = typeKeys(t, m, "zzq")
	if got := len(m.dockLines()); got != rows {
		t.Fatalf("the palette changed from %d to %d rows when no command matched", rows, got)
	}
	lines := strings.Split(dockText(m), "\n")
	if !strings.HasPrefix(lines[2], "│   "+noCommand) {
		t.Fatalf("a palette with no match does not say so:\n%s", dockText(m))
	}
}

func TestPanelTitlesUseSentenceCase(t *testing.T) {
	t.Parallel()
	titles := []string{newModelList(nil, "", "").title}
	for _, op := range []string{"tree", "revertTree", "forkTree", "rewindTree"} {
		_, title := treeKind(op)
		titles = append(titles, title)
	}
	m := newTestModel(nil, Options{})
	m.openAdvisorList(nil)
	titles = append(titles, m.list.title)
	m.openThreadList(&rpc.ThreadListResponse{})
	titles = append(titles, m.list.title)
	m.openHistorySearch()
	titles = append(titles, m.list.title)
	titles = append(titles, copyTitle)
	for _, title := range titles {
		if first := []rune(title)[0]; first < 'A' || first > 'Z' {
			t.Errorf("panel title %q does not start with a capital letter", title)
		}
	}
}

func assertRoundedPanelRows(t *testing.T, m model, width, height int) []string {
	t.Helper()
	lines := m.dockLines()
	assertFrame(t, lines, width, height)
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = stripANSI(line)
	}
	top := slices.IndexFunc(plain, func(line string) bool { return strings.HasPrefix(line, "╭─ ") })
	bottom := slices.IndexFunc(plain, func(line string) bool { return strings.HasPrefix(line, "╰─ ") })
	if top < 0 || bottom <= top {
		t.Fatalf("missing rounded panel frame at %dx%d:\n%s", width, height, strings.Join(plain, "\n"))
	}
	for _, line := range plain {
		if strings.HasPrefix(line, "┌ ") || strings.HasPrefix(line, "└─ ") {
			t.Fatalf("legacy square rail at %dx%d: %q", width, height, line)
		}
	}
	if cells := m.screen.cells(plain[top]); cells > panelRowWidth(&m.screen) {
		t.Fatalf("panel header has %d cells at %dx%d, want at most %d", cells, width, height, panelRowWidth(&m.screen))
	}
	return plain
}

func checkListCounterAtSize(t *testing.T, width, height int, models []rpc.Model) {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	m, _ = drive(t, m, resultMsg{op: "models", value: &rpc.ModelListResponse{Data: models}})
	before := len(m.dockLines())
	plain := assertRoundedPanelRows(t, m, width, height)
	head := plain[2]
	if !strings.HasSuffix(head, " 1/3") || m.screen.cells(head) != panelRowWidth(&m.screen) {
		t.Fatalf("%dx%d: header %q lacks full-width right-aligned 1/3 counter", width, height, head)
	}
	m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	if got := stripANSI(m.dockLines()[2]); len(m.dockLines()) != before || !strings.HasSuffix(got, " 2/3") {
		t.Fatalf("%dx%d: header after Down = %q (rows %d, want %d)", width, height, got, len(m.dockLines()), before)
	}
	m = typeText(t, m, "gpt")
	if got := stripANSI(m.dockLines()[2]); !strings.HasSuffix(got, " 1/2") {
		t.Fatalf("%dx%d: header after filter = %q, want 1/2", width, height, got)
	}
	m = typeText(t, m, "zzz")
	if got := stripANSI(m.dockLines()[2]); len(m.dockLines()) != before || strings.Contains(got, "/") {
		t.Fatalf("%dx%d: empty filtered list header = %q (rows %d, want %d)", width, height, got, len(m.dockLines()), before)
	}
}

func TestRoundedPanelChromeAndScrollCounterAcrossViewports(t *testing.T) {
	t.Parallel()
	models := []rpc.Model{{ID: "openai/gpt-one"}, {ID: "openai/gpt-two"}, {ID: "anthropic/claude-three"}}
	for _, size := range [][2]int{{120, 36}, {80, 24}, {60, 24}} {
		checkListCounterAtSize(t, size[0], size[1], models)
	}
}

func TestReviewFooterShowsScrollCounterAcrossViewports(t *testing.T) {
	t.Parallel()
	const lineTotal = 50
	total := strconv.Itoa(lineTotal)
	open := func(width, height int) model {
		m := newTestModel(new(fakeCaller), Options{})
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: height})
		m.commit("review-lines", strings.Split(numberedOutput(lineTotal), "\n"))
		return rawUpdate(t, settleFrames(m), press('o', tea.ModCtrl, ""))
	}
	checkPosition := func(lines []string, position int) {
		t.Helper()
		footer := lines[len(lines)-1]
		want := strconv.Itoa(position) + "/" + total
		if !strings.HasSuffix(footer, " "+want) || !strings.Contains(footer, "Esc close") || !strings.Contains(lines[1], "out-0"+strconv.Itoa(position)) {
			t.Fatalf("review footer = %q, want Esc close at scroll position %s with out-0%d visible, first body line = %q", footer, want, position, lines[1])
		}
	}
	for _, size := range [][2]int{{120, 36}, {80, 24}, {60, 24}} {
		m := open(size[0], size[1])
		lines := strings.Split(stripANSI(m.View().Content), "\n")
		checkPosition(lines, 1)
		m = rawUpdate(t, m, press(tea.KeyDown, 0, ""))
		linesAfter := strings.Split(stripANSI(m.View().Content), "\n")
		if len(linesAfter) != len(lines) {
			t.Fatalf("%dx%d: review height changed from %d to %d on scroll", size[0], size[1], len(lines), len(linesAfter))
		}
		checkPosition(linesAfter, 2)
	}
	narrow := open(40, 24)
	lines := strings.Split(stripANSI(narrow.View().Content), "\n")
	footer := lines[len(lines)-1]
	if !strings.Contains(footer, "Esc close") || strings.Contains(footer, "1/") {
		t.Fatalf("40-col review footer = %q, want Esc close without crowding counter", footer)
	}
}

func TestScrollingLoginAndSettingsPanelsShowCounter(t *testing.T) {
	t.Parallel()
	settings := newTestModel(new(fakeCaller), Options{})
	settings, _ = drive(t, settings, tea.WindowSizeMsg{Width: 80, Height: 12})
	settings.executeSlash("settings", "")
	before := len(settings.dockLines())
	counter := " 1/" + strconv.Itoa(len(settings.settings.rows))
	if head := panelHeadRow(settings); !strings.HasSuffix(head, counter) {
		t.Fatalf("scrolling settings header = %q, want %q counter", head, counter)
	}
	if len(settings.dockLines()) != before {
		t.Fatalf("settings counter changed dock height")
	}

	url := loginURLWithHyphens(465)
	login := waitingLoginPanel(t, 60, 10, authChallengeStatus("tx-1", rpc.AuthFlowBrowserCallback, url, "", ""))
	loginBefore := len(login.dockLines())
	firstHead := panelHeadRow(login)
	if !strings.Contains(firstHead, " 1/") {
		t.Fatalf("scrolling login header = %q, want 1/N counter", firstHead)
	}
	login, _ = drive(t, login, press(tea.KeyDown, 0, ""))
	if nextHead := panelHeadRow(login); len(login.dockLines()) != loginBefore || !strings.Contains(nextHead, " 2/") {
		t.Fatalf("scrolling login header after Down = %q (rows %d, want %d)", nextHead, len(login.dockLines()), loginBefore)
	}
}
