package tui

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	composerFuzzOps   = 96
	replacementScalar = "\uFFFD"
)

var composerFuzzKeys = []tea.KeyPressMsg{
	press(tea.KeyEnter, 0, ""),
	press(tea.KeyEscape, 0, ""),
	press(tea.KeyTab, 0, ""),
	press(tea.KeyBackspace, 0, ""),
	press(tea.KeyDelete, 0, ""),
	press(tea.KeyUp, 0, ""),
	press(tea.KeyDown, 0, ""),
	press(tea.KeyLeft, 0, ""),
	press(tea.KeyRight, 0, ""),
	press(tea.KeyHome, 0, ""),
	press(tea.KeyEnd, 0, ""),
	press(tea.KeyLeft, tea.ModAlt, ""),
	press(tea.KeyRight, tea.ModAlt, ""),
	press(tea.KeyEnter, tea.ModShift, ""),
	press('j', tea.ModCtrl, ""),
	press('w', tea.ModCtrl, ""),
	press('u', tea.ModCtrl, ""),
	press('k', tea.ModCtrl, ""),
	press('a', tea.ModCtrl, ""),
	press('e', tea.ModCtrl, ""),
	press('_', tea.ModCtrl, ""),
	press('^', tea.ModCtrl, ""),
	press('r', tea.ModCtrl, ""),
	press(tea.KeyEnter, tea.ModAlt, ""),
	press(tea.KeyUp, tea.ModAlt, ""),
	press('\\', 0, "\\"),
}

var composerFuzzPhrases = []string{"/", "/mo", "/model ", "//x", "@", "@src/", "hi \\", "a b", " "}

var composerFuzzTexts = sync.OnceValue(func() []string {
	return []string{
		"\x1b[31mred\x1b[0m\x1b]0;title\x07\x1b[2J\x1b[201~\x1bP1$r\x1b\\",
		"one\r\ntwo\rthree\n",
		"\u202eevil\u202c \u2066rtl\u2069 \u05e9\u05dc\u05d5\u05dd",
		"\u1100\u1161\u11a8\u1100",
		"e\u0301\u0302 a\u0308",
		"\U0001F469\u200d\U0001F469\u200d\U0001F467\U0001F1F0\U0001F1F7\U0001F1FA",
		"\x00nul",
		"bad \xff\xc0 utf8",
		"\x07\x08\x7f\u0085\u2028\ufeff\U000F0000",
		strings.Repeat("row\n", 12),
		strings.Repeat("wide 글자 ", 30),
	}
})

var composerFuzzBulk = sync.OnceValue(func() string {
	return strings.Repeat("0123456789abcd\r\n", pasteLimit/16)
})

type composerFuzz struct {
	t      *testing.T
	m      model
	caller *fakeCaller
	texts  []string
	bulk   bool
	fffd   bool
	trail  []string
}

type composerStep struct {
	msg    tea.Msg
	before editor
}

func newComposerFuzz(t *testing.T) *composerFuzz {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 24, Height: 24})
	m.thread.id = "t1"
	texts := composerFuzzTexts()
	for _, v := range loadInputCorpus(t).Vectors {
		texts = append(texts, v.Text)
	}
	return &composerFuzz{t: t, m: m, caller: caller, texts: texts}
}

func (f *composerFuzz) next(r *fuzzReader) tea.Msg {
	switch r.pick(8) {
	case 0, 1:
		return composerFuzzKeys[r.pick(len(composerFuzzKeys))]
	case 2:
		return clusterPress(f.texts[r.pick(len(f.texts))], r.pick(16))
	case 3:
		text := f.texts[r.pick(len(f.texts))]
		first, _ := utf8.DecodeRuneInString(text)
		return press(first, 0, text)
	case 4:
		return tea.PasteMsg{Content: f.pasted(r)}
	case 5:
		return tea.WindowSizeMsg{Width: 1 + r.pick(48), Height: 24}
	case 6:
		phrase := composerFuzzPhrases[r.pick(len(composerFuzzPhrases))]
		return press(rune(phrase[0]), 0, phrase)
	}
	if r.pick(2) == 0 {
		return searchResultMsg{seq: f.m.input.fileSeq, files: composerFuzzHits}
	}
	return fuzzNote("turn/completed", `{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)
}

var composerFuzzHits = []fileHit{{Path: "src/e\u0301.go"}, {Path: "docs/\u05e9\u05dc.md"}, {Path: "bad\x00nul"}, {Path: "a b/\U0001F469\u200d\U0001F467.txt"}}

func clusterPress(text string, n int) tea.KeyPressMsg {
	bounds := textinput.Boundaries(text)
	if len(bounds) < 2 {
		return press(' ', 0, " ")
	}
	i := n % (len(bounds) - 1)
	cluster := text[bounds[i]:bounds[i+1]]
	first, _ := utf8.DecodeRuneInString(cluster)
	return press(first, 0, cluster)
}

func (f *composerFuzz) pasted(r *fuzzReader) string {
	if r.pick(32) == 0 && !f.bulk {
		f.bulk = true
		return composerFuzzBulk()
	}
	return f.texts[r.pick(len(f.texts))]
}

func (f *composerFuzz) step(msg tea.Msg) {
	f.t.Helper()
	step := composerStep{msg: msg, before: cloneEditor(f.m.input.composer)}
	f.trail = append(f.trail, ansi.Truncate(fmt.Sprintf("%#v", msg), 160, "…"))
	defer func() {
		if f.t.Failed() {
			f.t.Logf("steps:\n%s", strings.Join(f.trail, "\n"))
		}
	}()
	calls := len(f.caller.calls)
	f.fffd = f.fffd || strings.Contains(composerInput(msg), replacementScalar)
	f.m, _ = drive(f.t, f.m, msg)
	f.assertCanonical(step)
	f.assertCaret()
	f.assertShown()
	f.assertFrameInert()
	f.assertUndo(step)
	f.assertSent(step, calls)
}

func (f *composerFuzz) assertCanonical(step composerStep) {
	f.t.Helper()
	c := f.m.input.composer
	text := string(c.text)
	if strings.ContainsAny(text, "\x00\r") || !f.fffd && strings.Contains(text, replacementScalar) {
		f.t.Fatalf("after %#v the draft holds %q, with NUL, CR, or a replacement scalar no input held", step.msg, text)
	}
	if !slices.IsSortedFunc(c.chips, func(a, b chip) int { return a.at - b.at }) {
		f.t.Fatalf("chips out of order: %#v", c.chips)
	}
	for _, ch := range c.chips {
		if ch.at < 0 || ch.at > len(c.text) {
			f.t.Fatalf("chip at %d outside a draft of %d runes", ch.at, len(c.text))
		}
	}
}

func composerInput(msg tea.Msg) string {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return msg.Text
	case tea.PasteMsg:
		return msg.Content
	}
	return ""
}

func (f *composerFuzz) assertCaret() {
	f.t.Helper()
	c := f.m.input.composer
	if c.cursor < 0 || c.cursor > len(c.text) || c.lead < 0 || c.lead > c.chipsAt(c.cursor) {
		f.t.Fatalf("caret %d lead %d outside a draft of %d runes with %d chips there", c.cursor, c.lead, len(c.text), c.chipsAt(c.cursor))
	}
	if c.hasChipsAt(c.cursor) {
		return
	}
	start, end := c.segmentStart(), c.segmentEnd()
	segment := string(c.text[start:end])
	at := len(string(c.text[start:c.cursor]))
	if !textinput.IsBoundary(segment, at) {
		f.t.Fatalf("caret at byte %d of %q is not on a grapheme boundary", at, segment)
	}
}

func (f *composerFuzz) assertShown() {
	f.t.Helper()
	width := f.m.screen.width
	lines, row, col := f.m.input.composer.layout(&f.m.screen, width, nil, f.m.screen.dockTheme())
	for _, line := range lines {
		plain := ansi.Strip(line)
		if strings.ContainsFunc(plain, func(r rune) bool { return r < 0x20 || r >= 0x7f && r <= 0x9f }) {
			f.t.Fatalf("composer row shows a raw control: %q", plain)
		}
	}
	if row < 0 || row >= len(lines) || col < 0 || col > editorCells(width) {
		f.t.Fatalf("caret row %d col %d outside %d rows of %d cells", row, col, len(lines), editorCells(width))
	}
}

var composerFuzzLeaks = []string{"\x1b]0;title", "\x1b[2J", "\x1bP1$r", "\x1b[201~", "\u202e", "\u2066", "\u0085", "\u2028", "\x00", "\x08", "\x7f"}

func (f *composerFuzz) assertFrameInert() {
	f.t.Helper()
	content := f.m.View().Content
	for _, leak := range composerFuzzLeaks {
		if strings.Contains(content, leak) {
			f.t.Fatalf("the frame passes the raw control %q from typed or pasted text to the terminal", leak)
		}
	}
}

func (f *composerFuzz) assertUndo(step composerStep) {
	f.t.Helper()
	after := f.m.input.composer
	if sameDraft(after, step.before) || f.assertUndoKey(step.msg, step.before, after) || len(after.undo.past) == 0 && len(after.undo.future) == 0 {
		return
	}
	f.assertUndoStep(step, after)
	redone := pressUndo(pressUndo(cloneEditor(after), "ctrl+_"), "ctrl+^")
	if !sameState(redone, after) {
		f.t.Fatalf("undo then redo gave %q caret %d, want %q caret %d", string(redone.text), redone.cursor, string(after.text), after.cursor)
	}
}

func (f *composerFuzz) assertUndoStep(step composerStep, after editor) {
	f.t.Helper()
	past, was := len(after.undo.past), len(step.before.undo.past)
	switch {
	case past > was || past == maxUndo:
		f.assertUndoRestores(after, step.before)
	case !step.before.undo.typing || composerInput(step.msg) == "":
		f.t.Fatalf("%#v changed the draft from %q to %q with no undo step", step.msg, string(step.before.text), string(after.text))
	}
}

func (f *composerFuzz) assertUndoKey(msg tea.Msg, before, after editor) bool {
	f.t.Helper()
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false
	}
	steps := map[string][]editorState{"ctrl+_": before.undo.past, "ctrl+^": before.undo.future}[key.String()]
	if len(steps) == 0 {
		return false
	}
	want := steps[len(steps)-1]
	if !slices.Equal(after.text, want.text) || !slices.Equal(after.chips, want.chips) || after.cursor != want.cursor || after.lead != want.lead {
		f.t.Fatalf("%s gave %q caret %d, want %q caret %d", key.String(), string(after.text), after.cursor, string(want.text), want.cursor)
	}
	return true
}

func (f *composerFuzz) assertUndoRestores(after, before editor) {
	f.t.Helper()
	undone := pressUndo(cloneEditor(after), "ctrl+_")
	if !sameState(undone, before) {
		f.t.Fatalf("undo gave %q caret %d lead %d, want %q caret %d lead %d", string(undone.text), undone.cursor, undone.lead, string(before.text), before.cursor, before.lead)
	}
}

func (f *composerFuzz) assertSent(step composerStep, calls int) {
	f.t.Helper()
	key, ok := step.msg.(tea.KeyPressMsg)
	if !ok || key.String() != "enter" || len(f.caller.calls) == calls || step.before.readsSlash() {
		return
	}
	input, ok := promptItems(f.caller.calls[len(f.caller.calls)-1].params)
	if want := step.before.Expanded(); ok && (len(input) != 1 || input[0].Text != want) {
		f.t.Fatalf("Enter sent %#v, want the draft %q", input, want)
	}
}

func promptItems(params any) ([]rpc.InputItem, bool) {
	switch params := params.(type) {
	case rpc.TurnStartParams:
		return params.Input, true
	case rpc.TurnSteerParams:
		return params.Input, true
	}
	return nil, false
}

func pressUndo(c editor, key string) editor {
	c.undoKey(key)
	return c
}

func sameDraft(a, b editor) bool {
	return slices.Equal(a.text, b.text) && slices.Equal(a.chips, b.chips)
}

func sameState(a, b editor) bool {
	return sameDraft(a, b) && a.cursor == b.cursor && a.lead == b.lead
}

func cloneEditor(c editor) editor {
	c.text, c.chips, c.verbatimText = slices.Clone(c.text), slices.Clone(c.chips), slices.Clone(c.verbatimText)
	c.undo.past, c.undo.future = slices.Clone(c.undo.past), slices.Clone(c.undo.future)
	return c
}

func runComposerFuzz(t *testing.T, data []byte) {
	f := newComposerFuzz(t)
	r := &fuzzReader{data: data}
	for range composerFuzzOps {
		if !r.more() || f.m.quitting {
			return
		}
		f.step(f.next(r))
	}
}

func FuzzComposerInput(f *testing.F) {
	f.Add([]byte{2, 5, 0, 2, 5, 1, 1, 7, 1, 5, 1, 9})
	f.Add([]byte{4, 0, 4, 1, 0, 9, 0, 20, 0, 21, 4, 9, 0, 3})
	f.Add([]byte{6, 6, 6, 0, 0, 0, 0, 20, 0, 20, 0, 21})
	f.Add([]byte{3, 5, 5, 3, 0, 5, 0, 5, 0, 6, 0, 8, 0, 3, 0, 20})
	f.Add([]byte{6, 0, 0, 0, 2, 0, 0, 2, 0, 0, 0, 7, 0, 7})
	f.Add([]byte{6, 0, 5, 0, 0, 4, 0, 4, 0, 0, 0, 4, 2, 7, 4})
	f.Add([]byte{6, 7, 0, 0, 7, 1, 6, 7, 0, 5, 6, 8, 0, 6, 0, 20})
	f.Fuzz(runComposerFuzz)
}
