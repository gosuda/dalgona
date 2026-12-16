package tui

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func clickText(t *testing.T, m model, text string) tea.MouseClickMsg {
	t.Helper()
	lines := strings.Split(ansi.Strip(m.View().Content), "\n")
	for i, line := range lines {
		if before, _, ok := strings.Cut(line, text); ok {
			return tea.MouseClickMsg{Button: tea.MouseLeft, X: m.screen.cells(before), Y: m.screen.height - len(lines) + i}
		}
	}
	t.Fatalf("cannot find %q in %q", text, lines)
	return tea.MouseClickMsg{}
}

func TestMouseRenderedCells(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(17, 31))
	for range 120 {
		m := paletteModel(t)
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 25 + rng.IntN(95), Height: 5 + rng.IntN(38)})
		m.input.composer.SetValue(strings.Repeat("a\n", rng.IntN(10)))
		list := longList(30)
		m.openList(list)
		list.cursor = rng.IntN(30)
		list.scroll = rng.IntN(30)
		h := m.mouseLayout()
		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		for range 40 {
			x, y := rng.IntN(m.screen.width), rng.IntN(m.screen.height)
			got := h.hit(tea.Mouse{Button: tea.MouseLeft, X: x, Y: y})
			want := renderedItem(lines, m.screen.height-y, x, min(78, m.screen.width-1))
			if (got.kind == "item") != (want >= 0) || (want >= 0 && got.index != want) {
				t.Fatalf("cell %d,%d got %+v want item %d in %q", x, y, got, want, lines)
			}
		}
	}
}

func renderedItem(lines []string, fromBottom, x, width int) int {
	if fromBottom > len(lines) || x >= width {
		return -1
	}
	_, tail, ok := strings.Cut(lines[len(lines)-fromBottom], "item ")
	if !ok {
		return -1
	}
	var index int
	if _, err := fmt.Sscanf(tail, "%d", &index); err != nil {
		return -1
	}
	return index
}

func TestMouseCaretClusters(t *testing.T) {
	t.Parallel()
	m := paletteModel(t)
	m.mouseEnabled = true
	m.screen.method = ansi.GraphemeWidth
	m.input.composer.SetValue(strings.Repeat("x", 77) + "한👩‍💻界z")
	click := clickText(t, m, "한")
	for _, tc := range []struct{ offset, want int }{{1, 77}, {3, 78}, {5, 81}, {6, 82}} {
		click.X = promptCells + tc.offset
		m, _ = drive(t, m, click)
		if got := m.input.composer.cursor; got != tc.want {
			t.Fatalf("offset %d: got %d want %d", tc.offset, got, tc.want)
		}
	}
}

func TestMouseCaretOnWrappedDiagnosticRow(t *testing.T) {
	t.Parallel()
	draft := strings.Repeat("x", 24) + "界山e\u0301z"
	for _, target := range []string{"界", "z"} {
		m, _ := drive(t, paletteModel(t), tea.WindowSizeMsg{Width: 24, Height: 2})
		m.mouseEnabled = true
		m.screen.method = ansi.GraphemeWidth
		m.thread.candy = candyStampedClean
		m.input.composer.SetValue(draft)
		click := clickText(t, m, target)
		if click.Y != clickText(t, m, "Verified").Y {
			t.Fatal("expected the diagnostic on the wrapped input row")
		}
		m, _ = drive(t, m, click)
		if caret := m.View().Cursor; caret == nil || caret.X != click.X {
			t.Fatalf("clicked %q at column %d, got caret %v", target, click.X, caret)
		}
		m = typeKeys(t, m, "Q")
		if got, want := m.input.composer.Value(), strings.Replace(draft, target, "Q"+target, 1); got != want {
			t.Fatalf("clicked %q: got %q, want %q", target, got, want)
		}
	}
}

func TestMouseCaretAboveDiagnosticRow(t *testing.T) {
	t.Parallel()
	m, _ := drive(t, paletteModel(t), tea.WindowSizeMsg{Width: 24, Height: 6})
	m.mouseEnabled = true
	m.thread.candy = candyStampedClean
	m.input.composer.SetValue("abcdefghijkl界山z\nnext\n")
	m = typeKeys(t, m, "@")
	click := clickText(t, m, "山")
	if click.Y >= clickText(t, m, "Verified").Y {
		t.Fatal("expected an unprefixed continuation above the diagnostic")
	}
	m, _ = drive(t, m, click)
	m = typeKeys(t, m, "Q")
	if got, want := m.input.composer.Value(), "abcdefghijkl界Q山z\nnext\n@"; got != want {
		t.Fatalf("clicked above the diagnostic: got %q, want %q", got, want)
	}
}

func TestMousePopup(t *testing.T) {
	t.Parallel()
	m := typeKeys(t, paletteModel(t), "/")
	m.mouseEnabled = true
	popup := m.input.popup
	click := clickText(t, m, popup.items[2].label)
	m, _ = drive(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelDown, Y: click.Y})
	if popup.cursor != 1 {
		t.Fatal("wheel did not advance completion")
	}
	m, _ = drive(t, m, click)
	if popup.cursor != 2 || m.input.composer.Value() != "/" {
		t.Fatal("first click did not just select")
	}
	want := "/" + popup.selected()
	m, _ = drive(t, m, click)
	if strings.TrimSpace(m.input.composer.Value()) != want {
		t.Fatalf("got %q want %q", m.input.composer.Value(), want)
	}
}

func TestMousePickerAndConfirm(t *testing.T) {
	t.Parallel()
	m := paletteModel(t)
	m.mouseEnabled = true
	list := longList(20)
	list.kind = "revert"
	m.openList(list)
	m, _ = drive(t, m, clickText(t, m, "item 003"))
	if m.confirm == nil || m.confirm.id != "3" {
		t.Fatal("picker did not open confirmation for row 3")
	}
	m = armModel(m)
	click := clickText(t, m, "Esc keep")
	m, _ = drive(t, m, click)
	if m.confirm == nil {
		t.Fatal("one click confirmed")
	}
	m, _ = drive(t, m, click)
	if m.confirm != nil {
		t.Fatal("second click did not cancel")
	}
}

func TestMouseCompressedConfirmUsesVisibleAction(t *testing.T) {
	t.Parallel()
	for _, profile := range []string{"ascii", "unicode"} {
		for width := 9; width <= 11; width++ {
			t.Run(fmt.Sprintf("%s/%d", profile, width), func(t *testing.T) {
				t.Parallel()
				checkCompressedConfirm(t, profile, width)
			})
		}
	}
}

func checkCompressedConfirm(t *testing.T, profile string, width int) {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m.screen.iconsSetting = profile
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	now := time.Unix(100, 0)
	m.conn.clock = func() time.Time { return now }
	m.openNewConfirm()
	now = now.Add(499 * time.Millisecond)
	click := clickText(t, armModel(m), "Esc keep")
	m, _ = drive(t, m, click)
	if m.confirm == nil || m.mousePending.key != 0 {
		t.Fatal("click at 499 ms staged or dismissed the confirmation")
	}
	now = now.Add(time.Millisecond)
	click = clickText(t, m, "Esc keep")
	checkKeepCells(t, m, click)
	m, _ = drive(t, m, click)
	if m.confirm == nil || m.mousePending.key != tea.KeyEscape {
		t.Fatal("first armed click did not stage Esc keep")
	}
	click.X += len("Esc keep") - 1
	m, _ = drive(t, m, click)
	if m.confirm != nil || m.mousePending.key != 0 {
		t.Fatal("second click on the same action did not keep the thread")
	}
}

func checkKeepCells(t *testing.T, m model, click tea.MouseClickMsg) {
	t.Helper()
	if m.screen.iconsSetting == "ascii" && click.X != m.screen.width-1-len("Esc keep") {
		t.Fatalf("wrong compressed rail width: %d", click.X)
	}
	h := m.mouseLayout()
	for x := range m.screen.width {
		hit := h.hit(tea.Mouse{Button: tea.MouseLeft, X: x, Y: click.Y})
		want := rune(0)
		if x >= click.X && x < click.X+len("Esc keep") {
			want = tea.KeyEscape
		}
		if hit.key != want {
			t.Fatalf("footer cell %d: got %+v, want key %d", x, hit, want)
		}
	}
}

func TestMouseApproval(t *testing.T) {
	t.Parallel()
	for label, want := range map[string]string{"y accept": "accept", "a accept for thread": "acceptForSession", "n decline": "decline", "Esc cancel": "cancel"} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			checkMouseApproval(t, label, want)
		})
	}
}

func checkMouseApproval(t *testing.T, label, want string) {
	t.Helper()
	answer := make(chan requestAnswer, 1)
	m := newTestModel(&fakeCaller{}, Options{})
	m.mouseEnabled = true
	now := time.Unix(100, 0)
	m.conn.clock = func() time.Time { return now }
	m, _ = drive(t, m, commandApprovalRequest(answer))
	now = now.Add(499 * time.Millisecond)
	assertDisarmedDecision(t, m.View().Content)
	m = checkDisarmedClick(t, m, label)
	now = m.approvals[0].armedAt.Add(500 * time.Millisecond)
	click := clickText(t, m, label)
	m, _ = drive(t, m, click)
	if len(answer) != 0 || m.mousePending.key == 0 {
		t.Fatal("first armed click did not stage the decision")
	}
	now = now.Add(hintWindow)
	m, _ = drive(t, m, click)
	if len(answer) != 0 {
		t.Fatal("expired click confirmed the decision")
	}
	_, _ = drive(t, m, click)
	if got := answerJSON(t, answer); got != `{"decision":"`+want+`"}` {
		t.Fatalf("got %s want %s", got, want)
	}
}

func checkDisarmedClick(t *testing.T, m model, label string) model {
	t.Helper()
	answer := m.approvals[0].answer
	m, _ = drive(t, m, clickText(t, armModel(m), label))
	if len(answer) != 0 || len(m.approvals) != 1 || m.mousePending.key != 0 {
		t.Fatal("click at 499ms staged or answered the approval")
	}
	if m.review != nil || m.approvals[0].steer {
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	}
	return m
}

func TestMouseCompactApprovalCells(t *testing.T) {
	t.Parallel()
	const footer = "n decline Ctrl+O"
	for _, width := range []int{17, 18, 19, 20, 22} {
		t.Run(fmt.Sprintf("%dx4", width), func(t *testing.T) {
			t.Parallel()
			for cell := range len(footer) {
				checkCompactApprovalCell(t, footer, width, cell)
			}
		})
	}
}

func checkCompactApprovalCell(t *testing.T, footer string, width, cell int) {
	t.Helper()
	m := shortApprovalModel(t, width, 4, longCommandApproval)
	now := m.approvals[0].armedAt.Add(500 * time.Millisecond)
	m.conn.clock = func() time.Time { return now }
	m.mouseEnabled = true
	answer := m.approvals[0].answer
	click := clickText(t, m, footer)
	click.X += cell
	m, _ = drive(t, m, click)
	review := cell >= len("n decline ")
	if (m.review != nil) != review || len(answer) != 0 {
		t.Errorf("first click at cell %d: review=%t answers=%d", cell, m.review != nil, len(answer))
	}
	if review {
		m = checkReadOnlyReview(t, m, cell)
	}
	drive(t, m, click)
	if cell < len("n decline") {
		if len(answer) != 1 || answerJSON(t, answer) != `{"decision":"decline"}` {
			t.Errorf("cell %d did not confirm decline", cell)
		}
		return
	}
	if len(answer) != 0 {
		t.Errorf("cell %d answered the approval", cell)
	}
}

func TestMouseCompactApprovalOnlyReview(t *testing.T) {
	t.Parallel()
	for _, profile := range []string{"unicode", "ascii"} {
		for _, tc := range []struct {
			width int
			age   time.Duration
		}{{16, 500 * time.Millisecond}, {19, 499 * time.Millisecond}, {22, 499 * time.Millisecond}} {
			t.Run(fmt.Sprintf("%s/%dx4", profile, tc.width), func(t *testing.T) {
				t.Parallel()
				m := shortApprovalModel(t, tc.width, 4, commandApprovalRequest)
				m.mouseEnabled, m.screen.iconsSetting = true, profile
				now := m.approvals[0].armedAt.Add(tc.age)
				m.conn.clock = func() time.Time { return now }
				if tc.age < 500*time.Millisecond {
					assertDisarmedDecision(t, m.View().Content)
				}
				checkOnlyReviewTarget(t, m)
			})
		}
	}
}

func checkOnlyReviewTarget(t *testing.T, m model) {
	t.Helper()
	answer := m.approvals[0].answer
	review := clickText(t, m, "Ctrl+O")
	for x := range m.screen.width {
		if x >= review.X && x < review.X+len("Ctrl+O") {
			continue
		}
		click := review
		click.X = x
		m, _ = drive(t, m, click)
		if m.review != nil || m.mousePending.key != 0 || len(answer) != 0 {
			t.Fatalf("cell %d outside Review activated an action", x)
		}
	}
	m, _ = drive(t, m, review)
	if m.review == nil || len(answer) != 0 {
		t.Fatal("clicking Ctrl+O did not open a read-only Review")
	}
}

func checkReadOnlyReview(t *testing.T, m model, cell int) model {
	t.Helper()
	answer := m.approvals[0].answer
	m, _ = drive(t, m, press('n', 0, "n"))
	if m.review == nil || len(answer) != 0 {
		t.Fatalf("reading Review at cell %d answered or closed the approval", cell)
	}
	return m
}

func TestMouseQuestionOptions(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, questionParamsJSON)
	m.mouseEnabled = true
	m, _ = drive(t, m, clickText(t, m, "Postgres"))
	m, _ = drive(t, m, clickText(t, m, "Export"))
	card := m.approvals[0].card
	if !card.picked[0][1] || !card.picked[1][1] || card.index != 1 || len(answer) != 0 {
		t.Fatal("wrong single or multiple selection")
	}
}

func TestReviewCommandKeepsMouseActionsWithTheirVisibleOwner(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, questionParamsJSON)
	m, _ = drive(t, m, press(tea.KeyF6, 0, ""))
	m = askKeys(t, m, "down")
	sqlite := clickText(t, m, "SQLite")

	m = typeKeys(t, askKeys(t, m, "review"), "/exit")
	m, _ = drive(t, m, sqlite)
	if m.quitting {
		t.Fatal("clicking SQLite ran /exit without Enter")
	}
	assertComposerValue(t, m.input.composer, "/exit")
	assertQuestionUnsent(t, answer)

	m = askKeys(t, m, "esc")
	m = askKeys(t, armModel(m), "enter")
	m, _ = drive(t, m, clickText(t, m, "Export"))
	askKeys(t, m, "s")
	if got := sentAnswer(t, answer); got != `{"answers":{"q1":{"answers":["Postgres"]},"q2":{"answers":["Export"]}}}` {
		t.Fatalf("resumed selection and click sent %s, want Postgres and Export", got)
	}
}

func TestMouseBandAndSettings(t *testing.T) {
	t.Parallel()
	m := newTestModel(&fakeCaller{}, Options{Model: "sample", Approval: "ask"})
	m.mouseEnabled = true
	m.input.composer.SetValue("draft")
	m.thread.levels = map[string][]string{"sample": {"low", "high"}}
	m.thread.effort = "high"
	for _, label := range []string{"sample", "⣿"} {
		next, _ := drive(t, m, clickText(t, m, label))
		if next.listSeq != m.listSeq+1 {
			t.Fatalf("%q did not request models", label)
		}
	}
	m, _ = drive(t, m, clickText(t, m, "?"))
	if m.settings == nil {
		t.Fatal("approval did not open settings")
	}
	m, _ = drive(t, m, clickText(t, m, m.settings.rows[1].label))
	if m.settings == nil || m.settings.focus != 1 {
		t.Fatal("settings row did not take focus")
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m.conn.client = nil
	m, _ = drive(t, m, clickText(t, m, "⊡"))
	assertContains(t, lastEntry(t, m), "sandbox mode:")
}

func TestMouseScrollOnlyOverPanel(t *testing.T) {
	t.Parallel()
	m := paletteModel(t)
	m.openHelp()
	m.mouseEnabled = true
	m, _ = drive(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelDown, Y: 0})
	if m.help.scroll != 0 {
		t.Fatal("transcript wheel scrolled help")
	}
	m, _ = drive(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelDown, Y: clickText(t, m, "Keys").Y})
	if m.help.scroll != 1 {
		t.Fatal("help did not scroll")
	}
}

func TestMouseGroupedLogin(t *testing.T) {
	t.Parallel()
	m := openLoginPanel(t, &fakeCaller{}, "")
	m.mouseEnabled = true
	m, _ = drive(t, m, clickText(t, m, "openai"))
	if m.login.phase != loginMethods || m.login.provider.Target.ID != "openai" {
		t.Fatal("wrong provider after group heading")
	}
	click := clickText(t, m, "Sign out")
	m, _ = drive(t, m, click)
	if m.mousePending.login == nil {
		t.Fatal("first click signed out")
	}
	_, cmd := drive(t, m, click)
	if cmd == nil {
		t.Fatal("second click did not sign out")
	}
}
