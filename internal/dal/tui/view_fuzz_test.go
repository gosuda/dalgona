package tui

import (
	"encoding/json/jsontext"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	viewMaxOps    = 48
	viewMaxWidth  = 300
	viewMaxHeight = 80
	viewTypeRunes = 40

	viewSettleRounds = 10000
)

var viewWideTexts = []string{
	"한글 텍스트 안녕하세요 세계 あいうえお 中文字 ",
	"👩\U0000200d👩\U0000200d👧 🇰🇷🇯🇵 👍🏽 ❤\U0000fe0f 1\U0000fe0f\U000020e3 ",
	"e\U00000301\U00000302 Z\U00000324\U00000354a\U00000308\U00000356 o\U00000319\U00000314 ",
	"क्षत्रिय สวัสดีครับ مرحبا بالعالم ",
	"a\U0000200bb\U0000200cc\U0000feffd\U000000ade ＡＢＣ１２３ ｱｲｳ ",
	strings.Repeat("中", 400),
	strings.Repeat("😀", 200),
	"| 열 | 列 |\n|---|---|\n| 한글 | 😀😀 |\n\n",
	"~~~go\nfunc f() {\n\treturn \"한글\"\n}\n~~~\n",
	"\tindented\t한\tglyph\n",
	"\x1b[31mred\x1b[0m\r\x08\x7f tail\n",
	"\n\n",
}

type viewSession struct {
	t        *testing.T
	m        model
	width    int
	height   int
	now      time.Time
	answers  []chan requestAnswer
	printed  strings.Builder
	contents map[string]string
	marks    int
	rowMarks []string
}

type viewOp func(s *viewSession, r *fuzzReader)

const (
	viewOpResize = iota
	viewOpStream
	viewOpOutput
	viewOpNotify
	viewOpRequest
	viewOpKey
	viewOpPanel
	viewOpDiff
	viewOpRows
	viewOpTick
	viewOpAdvance
	viewOpType
	viewOpMode
	viewOpStorm
)

var viewOps = [...]viewOp{
	viewOpResize:  viewResize,
	viewOpStream:  viewStream,
	viewOpOutput:  viewOutput,
	viewOpNotify:  viewNotify,
	viewOpRequest: viewRequest,
	viewOpKey:     viewKey,
	viewOpPanel:   viewPanel,
	viewOpDiff:    viewDiff,
	viewOpRows:    viewRows,
	viewOpTick:    viewTick,
	viewOpAdvance: viewAdvance,
	viewOpType:    viewType,
	viewOpMode:    viewMode,
	viewOpStorm:   viewStormSize,
}

func (s *viewSession) content(rows []string) string {
	var content strings.Builder
	for _, row := range rows {
		text, ok := s.contents[row]
		if !ok {
			text = strings.Map(func(r rune) rune {
				if unicode.IsSpace(r) {
					return -1
				}
				return r
			}, ansi.Strip(row))
			s.contents[row] = text
		}
		content.WriteString(text)
	}
	return content.String()
}

func printedChunks(command tea.Cmd) []string {
	if command == nil {
		return nil
	}
	name := runtime.FuncForPC(reflect.ValueOf(command).Pointer()).Name()
	switch {
	case strings.HasPrefix(name, "charm.land/bubbletea/v2.Println."):
		return []string{reflect.ValueOf(command()).Field(0).String()}
	case strings.HasPrefix(name, "charm.land/bubbletea/v2.compactCmds["):
		commands := reflect.ValueOf(command())
		var chunks []string
		for i := range commands.Len() {
			inner, _ := reflect.TypeAssert[tea.Cmd](commands.Index(i))
			chunks = append(chunks, printedChunks(inner)...)
		}
		return chunks
	}
	return nil
}

func viewQuote(t *testing.T, text string) string {
	t.Helper()
	quoted, err := jsontext.AppendQuote(nil, text)
	if err != nil {
		t.Fatalf("quote %q: %v", text, err)
	}
	return string(quoted)
}

func (s *viewSession) step(msg tea.Msg) {
	s.t.Helper()
	waiting := slices.Clone(s.m.out.pending)
	updated, command := s.m.Update(msg)
	next, ok := updated.(model)
	if !ok {
		s.t.Fatalf("Update returned %T for %T, want model", updated, msg)
	}
	s.m = next
	chunks := printedChunks(command)
	s.assertPrints(msg, chunks)
	s.assertWaitingKept(msg, waiting, chunks)
	s.printed.WriteString(s.content(chunks))
	for _, answer := range s.answers {
		for len(answer) > 0 {
			<-answer
		}
	}
	s.assertView(msg)
}

func (s *viewSession) assertWaitingKept(msg tea.Msg, waiting []pendingRow, chunks []string) {
	s.t.Helper()
	pending := s.m.out.pending
	if len(chunks) == 0 {
		if len(pending) < len(waiting) || !slices.Equal(pending[:len(waiting)], waiting) {
			s.t.Fatalf("%T changed the rows that wait to print at %dx%d", msg, s.width, s.height)
		}
		return
	}
	before, after := s.content(pendingText(waiting)), s.content(chunks)+s.content(pendingText(pending))
	if !strings.HasPrefix(after, before) {
		s.t.Logf("waiting: %+v, printed: %q, pending: %+v", waiting, chunks, pending)
		s.t.Fatalf("rows that waited before %T were lost or repeated at %dx%d:\nbefore: %q\nafter:  %q", msg, s.width, s.height, before, after)
	}
}

func (s *viewSession) settle() {
	s.t.Helper()
	for range viewSettleRounds {
		s.step(flushMsg{})
		switch {
		case s.m.out.settling:
			s.step(settledMsg{n: s.m.out.settleN})
		case s.m.out.printing:
			s.step(printedMsg{})
		default:
			return
		}
	}
	s.t.Fatalf("frames did not settle at %dx%d: %d rows wait, printing %t, settling %t, moving %t, review %t, dock %d", s.width, s.height, len(s.m.out.pending), s.m.out.printing, s.m.out.settling, s.m.anchorState().moving, s.m.review != nil, len(s.m.dockLines()))
}

func (s *viewSession) resume() {
	s.t.Helper()
	if s.m.leaving && !s.m.suspending && !s.m.quitting {
		s.step(tea.ResumeMsg{})
		s.settle()
	}
}

func soleCluster(screen *screenState, row string) bool {
	plain := ansi.Strip(row)
	if plain == "" {
		return false
	}
	cluster, _ := screen.step(plain)
	return cluster == plain
}

func (s *viewSession) wrapFits(row string, limit int) bool {
	return s.m.screen.cells(row) <= limit || soleCluster(&s.m.screen, row)
}

func (s *viewSession) assertPrints(msg tea.Msg, chunks []string) {
	s.t.Helper()
	limit := terminalWidth(s.m.screen.width)
	for _, chunk := range chunks {
		rows := strings.Split(chunk, "\n")
		if dock := len(s.m.dockLines()); len(rows) > s.m.screen.height-dock {
			s.t.Fatalf("%T printed %d rows at height %d above a dock of %d rows", msg, len(rows), s.m.screen.height, dock)
		}
		for _, row := range rows {
			if !s.wrapFits(row, limit) {
				s.t.Fatalf("%T printed a row of %d cells at width %d: %q", msg, s.m.screen.cells(row), s.m.screen.width, row)
			}
		}
	}
}

func (s *viewSession) reviewing() bool {
	return s.m.review != nil && !s.m.out.printing && !s.m.leaving && s.m.out.started
}

func (s *viewSession) assertView(msg tea.Msg) {
	s.t.Helper()
	m := &s.m
	view := m.View()
	s.assertWidths(msg, view.Content, s.reviewing())
	switch {
	case m.leaving || !m.out.started:
	case s.reviewing():
		s.assertRows(msg, view.Content, max(1, m.screen.height-1))
	case m.screen.height < 2:
		if text := strings.TrimSpace(ansi.Strip(view.Content)); text != "" {
			s.t.Fatalf("after %T at height %d: view shows %q, want no dock row", msg, m.screen.height, text)
		}
	case m.out.printing || m.review != nil:
		s.assertRows(msg, view.Content, m.screen.height-1)
	default:
		s.assertRows(msg, view.Content, m.screen.height-1)
		s.assertDock(msg, view)
	}
}

func (s *viewSession) assertRows(msg tea.Msg, content string, limit int) {
	s.t.Helper()
	if rows := lineCount(content); rows > limit {
		s.t.Fatalf("after %T at %dx%d: view has %d rows, want at most %d", msg, s.width, s.height, rows, limit)
	}
}

func (s *viewSession) assertWidths(msg tea.Msg, content string, reviewing bool) {
	s.t.Helper()
	limit := terminalWidth(s.m.screen.width)
	for line := range strings.SplitSeq(content, "\n") {
		if s.m.screen.cells(line) > limit && (!reviewing || !s.wrapFits(line, limit)) {
			s.t.Fatalf("after %T at %dx%d printing %t review %t: line has %d cells, want at most %d: %q\n%s", msg, s.width, s.height, s.m.out.printing, reviewing, s.m.screen.cells(line), limit, line, content)
		}
	}
}

func (m *model) shownPanel() (panelKind, bool) {
	deciding := len(m.approvals) > 0
	for _, panel := range []struct {
		shown bool
		kind  panelKind
	}{
		{deciding && m.approvals[0].card != nil, panelAsk},
		{deciding, panelApproval},
		{m.confirm != nil, panelConfirm},
		{m.list != nil, panelList},
		{m.popupShown(), panelPopup},
		{m.settings != nil, panelSettings},
		{m.login != nil, panelLogin},
		{m.help != nil, panelHelp},
		{m.info != nil, panelHelp},
	} {
		if panel.shown {
			return panel.kind, true
		}
	}
	return 0, false
}

func (s *viewSession) composerRows(panelLen int) int {
	m := &s.m
	if m.panelOpen() {
		return 1
	}
	wrapped, _, _ := m.input.composer.layout(&m.screen, m.screen.width, nil, m.screen.dockTheme())
	limit := min(composerMaxRows, max(1, m.screen.height-3))
	if m.popupShown() {
		limit = min(limit, max(1, m.screen.height-1-panelLen))
	}
	return min(len(wrapped), limit)
}

func (s *viewSession) expectedDockTail(panel []string, composer int) (int, []string) {
	m := &s.m
	agentRow := m.subagentDockRow()
	plan := planDockBands(composer, len(panel), agentRow != "", m.screen.height-1)
	hairline := 0
	if plan.hairline {
		hairline = 1
	}
	want := slices.Clone(panel)
	if plan.agents {
		want = append(want, agentRow)
	}
	if plan.live {
		want = append(want, m.liveRow())
	}
	if plan.band {
		want = append(want, m.screen.fit(m.bandRow(), terminalWidth(m.screen.width)))
	}
	return hairline, want
}

func (s *viewSession) assertDock(msg tea.Msg, view tea.View) {
	s.t.Helper()
	m := &s.m
	lines := m.dockLines()
	fail := func(format string, args ...any) {
		s.t.Helper()
		s.t.Fatalf("after %T at %dx%d: %s\ndock:\n%s", msg, s.width, s.height, fmt.Sprintf(format, args...), strings.Join(lines, "\n"))
	}
	kind, open := m.shownPanel()
	panel := m.panelLines()
	if open && len(panel) != panelRows(kind, m.screen.height) {
		fail("panel %d has %d rows, want %d", kind, len(panel), panelRows(kind, m.screen.height))
	}
	composer := s.composerRows(len(panel))
	hairline, want := s.expectedDockTail(panel, composer)
	if len(lines) != hairline+composer+len(want) || !slices.Equal(lines[hairline+composer:], want) {
		fail("want %d hairline, %d composer rows, then %d panel rows, then %d band rows", hairline, composer, len(panel), len(want)-len(panel))
	}
	if hairline == 1 && lines[0] != dockHairline(&m.screen, terminalWidth(m.screen.width)) {
		fail("row 0 is %q, want dock hairline", lines[0])
	}
	if lineCount(view.Content) != len(lines) {
		fail("view has %d rows, dock has %d", lineCount(view.Content), len(lines))
	}
	s.assertDockCaret(fail, view.Cursor, hairline, composer)
}

func (s *viewSession) assertDockCaret(fail func(string, ...any), cursor *tea.Cursor, hairline, composer int) {
	if s.m.caretLanding() {
		if cursor != nil {
			fail("landing caret visible at %d,%d, want hidden", cursor.X, cursor.Y)
		}
		return
	}
	if cursor == nil {
		return
	}
	if !s.caretInside(cursor.X, cursor.Y, hairline, composer) {
		fail("caret at %d,%d outside the composer", cursor.X, cursor.Y)
	}
}

func (s *viewSession) caretInside(x, y, top, rows int) bool {
	return y >= top && y < top+rows && x >= 0 && x <= max(0, s.m.screen.width-1)
}

func (s *viewSession) resize(width, height int) {
	s.t.Helper()
	s.width, s.height = width, height
	s.step(tea.WindowSizeMsg{Width: width, Height: height})
}

func (s *viewSession) steady(msg tea.Msg) {
	s.t.Helper()
	rows := len(s.m.dockLines())
	s.step(msg)
	if got := len(s.m.dockLines()); got != rows {
		s.t.Fatalf("%T changed the dock from %d to %d rows at %dx%d", msg, rows, got, s.width, s.height)
	}
}

func (s *viewSession) note(method, params string) notificationMsg {
	return newNotification(method, []byte(params))
}

func (s *viewSession) delta(method, itemID, text string) notificationMsg {
	return s.note(method, `{"threadId":"t1","turnId":"turn-1","itemId":"`+itemID+`","delta":`+viewQuote(s.t, text)+"}")
}

func (s *viewSession) mark() string {
	s.marks++
	return "mk" + strconv.Itoa(s.marks) + "q"
}

func viewResize(s *viewSession, r *fuzzReader) {
	high, low := int(r.next()), int(r.next())
	s.resize(1+(high<<8|low)%viewMaxWidth, 1+int(r.next())%viewMaxHeight)
}

func viewStormSize(s *viewSession, r *fuzzReader) {
	size := viewStorm[r.pick(len(viewStorm))]
	s.resize(size.Width, size.Height)
}

func viewStream(s *viewSession, r *fuzzReader) {
	text := viewWideTexts[r.pick(len(viewWideTexts))]
	s.steady(s.delta("item/agentMessage/delta", "a1", "\n\n"+s.mark()+" "+text))
}

func viewOutput(s *viewSession, r *fuzzReader) {
	text := viewWideTexts[r.pick(len(viewWideTexts))]
	s.steady(s.delta("item/commandExecution/outputDelta", "c1", text+"\n"))
}

func viewNotify(s *viewSession, r *fuzzReader) {
	notes := fuzzNotifications()
	s.step(notes[r.pick(len(notes))])
}

func viewRequest(s *viewSession, r *fuzzReader) {
	requests := fuzzRequests()
	request := requests[r.pick(len(requests))]
	request.answer = make(chan requestAnswer, fuzzAnswerCap)
	s.answers = append(s.answers, request.answer)
	s.step(request)
}

func viewKey(s *viewSession, r *fuzzReader) {
	s.step(fuzzKeys[r.pick(len(fuzzKeys))])
}

func viewListItems() []listItem {
	items := make([]listItem, len(viewWideTexts))
	for i, text := range viewWideTexts {
		items[i] = listItem{id: strconv.Itoa(i), label: sanitizeText(firstLine(text)), date: "12-07"}
	}
	return items
}

var viewPanels = []func(m *model){
	func(m *model) { m.openHelp() },
	func(m *model) { m.openSettings() },
	func(m *model) { m.openQueue() },
	func(m *model) { m.openHistorySearch() },
	func(m *model) { m.openLogin("") },
	func(m *model) { m.openRevert("turn-1", viewWideTexts[0]+viewWideTexts[5]) },
	func(m *model) {
		m.openList(&listPanel{kind: "resume", title: "resume " + viewWideTexts[0], items: viewListItems()})
	},
	func(m *model) {
		m.openConfirm(confirmation{kind: confirmNew, title: "Start a new thread? " + viewWideTexts[1], action: "[enter] go"})
	},
	func(m *model) { m.openReview() },
}

func viewPanel(s *viewSession, r *fuzzReader) {
	open := viewPanels[r.pick(len(viewPanels))]
	if s.m.panelOpen() || s.m.review != nil {
		return
	}
	open(&s.m)
	s.step(flushMsg{})
}

func viewLongDiff() string {
	var diff strings.Builder
	diff.WriteString("--- a/한글/경로.go\n+++ b/한글/경로.go\n@@ -1,60 +1,60 @@\n")
	for i := range 60 {
		text := viewWideTexts[i%5]
		fmt.Fprintf(&diff, "-old %d\t%s\n+new %d\t%s%s\n", i, text, i, text, strings.Repeat("x", i))
	}
	return diff.String()
}

func (s *viewSession) diffChanges() string {
	return `[{"path":"한글/아주/긴/경로/that/keeps/going/a.go","kind":{"type":"update"},"diff":` + viewQuote(s.t, viewLongDiff()) + `,"additions":60,"deletions":60}]`
}

func viewDiff(s *viewSession, r *fuzzReader) {
	changes := s.diffChanges()
	switch r.pick(3) {
	case 0:
		s.step(s.note("item/started", `{"threadId":"t1","turnId":"turn-1","startedAtMs":5,"item":{"type":"fileChange","id":"f9","status":"inProgress","changes":[]}}`))
		s.step(s.note("item/fileChange/patchUpdated", `{"threadId":"t1","turnId":"turn-1","itemId":"f9","changes":`+changes+"}"))
	case 1:
		answer := make(chan requestAnswer, fuzzAnswerCap)
		s.answers = append(s.answers, answer)
		s.step(serverRequestMsg{method: "item/fileChange/requestApproval", requestID: "r9", answer: answer, params: []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"f9","startedAtMs":5,"reason":"edit 한글 파일"}`)})
	default:
		s.step(s.note("item/completed", `{"threadId":"t1","turnId":"turn-1","completedAtMs":6,"item":{"type":"fileChange","id":"f9","status":"completed","changes":`+changes+"}}"))
	}
}

func viewRows(s *viewSession, r *fuzzReader) {
	mark := "rw" + strconv.Itoa(len(s.rowMarks)) + "q"
	s.rowMarks = append(s.rowMarks, mark)
	text := sanitizeText(viewWideTexts[r.pick(len(viewWideTexts))])
	s.m.commit("view:"+mark, []string{mark + " " + text, ""})
	s.step(flushMsg{})
}

func viewTick(s *viewSession, _ *fuzzReader) {
	s.now = s.now.Add(time.Second)
	s.steady(s.m.screen.spin.Tick())
}

func viewAdvance(s *viewSession, _ *fuzzReader) {
	switch {
	case s.m.out.settling:
		s.step(settledMsg{n: s.m.out.settleN})
	case s.m.out.printing:
		s.step(printedMsg{})
	default:
		s.step(flushMsg{})
	}
}

func viewType(s *viewSession, r *fuzzReader) {
	text := []rune(sanitizeText(viewWideTexts[r.pick(len(viewWideTexts))]))
	for _, char := range text[:min(len(text), viewTypeRunes)] {
		s.step(press(char, 0, string(char)))
	}
}

func viewMode(s *viewSession, _ *fuzzReader) {
	s.step(tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeSet})
}

func (s *viewSession) finish() {
	s.t.Helper()
	if s.m.review != nil {
		s.step(press(tea.KeyEscape, 0, ""))
	}
	if s.height < 2 {
		s.resize(80, 24)
	}
	s.settle()
	if n := len(s.m.out.pending); n > 0 {
		s.t.Fatalf("%d committed rows never printed at %dx%d", n, s.width, s.height)
	}
	printed := s.printed.String()
	for _, mark := range s.rowMarks {
		if n := strings.Count(printed, mark); n != 1 {
			s.t.Fatalf("committed row %s printed %d times", mark, n)
		}
	}
	for i := 1; i <= s.marks; i++ {
		mark := "mk" + strconv.Itoa(i) + "q"
		if n := strings.Count(printed, mark); n > 1 {
			s.t.Fatalf("streamed block %s printed %d times", mark, n)
		}
	}
}

func runViewSequence(t *testing.T, data []byte) {
	s := &viewSession{t: t, contents: make(map[string]string), now: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC), width: 80, height: 24}
	s.m = newTestModel(&fakeCaller{}, Options{})
	s.m.conn.clock = func() time.Time { return s.now }
	s.resize(s.width, s.height)
	s.settle()
	r := &fuzzReader{data: data}
	for range viewMaxOps {
		if !r.more() || s.m.quitting {
			break
		}
		code := r.next()
		viewOps[int(code>>1)%len(viewOps)](s, r)
		if code&1 == 1 {
			s.settle()
		}
		s.resume()
	}
	s.finish()
}

func viewStep(op byte, settle bool, args ...byte) []byte {
	code := op << 1
	if settle {
		code |= 1
	}
	return append([]byte{code}, args...)
}

func viewSizes(sizes ...byte) []byte {
	var steps []byte
	for _, size := range sizes {
		steps = append(steps, viewStep(viewOpStorm, false, size)...)
	}
	return steps
}

var viewStorm = []tea.WindowSizeMsg{
	{Width: 1, Height: 1},
	{Width: 300, Height: 80},
	{Width: 2, Height: 2},
	{Width: 7, Height: 3},
	{Width: 40, Height: 8},
	{Width: 13, Height: 4},
	{Width: 3, Height: 5},
	{Width: 120, Height: 2},
	{Width: 80, Height: 24},
}

var viewStormAll = []byte{0, 1, 2, 3, 4, 5, 6, 7, 8}

func viewSeeds() [][]byte {
	const leadingNonJoinerAt2x2 = "\a\x00\a\x01\x02X20202070\x02078000000000000"
	start := fuzzSeed(viewStep(viewOpNotify, true, 0), viewStep(viewOpNotify, true, 1))
	return [][]byte{
		[]byte(leadingNonJoinerAt2x2),
		fuzzSeed(start, viewStep(viewOpStream, false, 0), viewSizes(0, 1, 2, 3), viewStep(viewOpStream, false, 8), viewSizes(4, 5, 6, 7, 8), viewStep(viewOpStream, true, 5), viewStep(viewOpNotify, true, 11)),
		fuzzSeed(start, viewStep(viewOpRequest, true, 1), viewSizes(viewStormAll...), viewStep(viewOpKey, true, 6), viewStep(viewOpRequest, true, 4), viewSizes(viewStormAll...)),
		fuzzSeed(start, viewStep(viewOpPanel, true, 1), viewSizes(viewStormAll...), viewStep(viewOpKey, true, 1), viewStep(viewOpPanel, true, 6), viewSizes(viewStormAll...), viewStep(viewOpPanel, true, 3)),
		fuzzSeed(start, viewStep(viewOpDiff, true, 0), viewStep(viewOpDiff, true, 1), viewSizes(viewStormAll...), viewStep(viewOpKey, true, 7), viewStep(viewOpDiff, false, 2), viewSizes(viewStormAll...), viewStep(viewOpAdvance, true)),
		fuzzSeed(start, viewStep(viewOpRows, false, 0), viewStep(viewOpRows, false, 1), viewStep(viewOpRows, false, 2), viewSizes(0, 1, 2), viewStep(viewOpRows, false, 5), viewStep(viewOpStream, false, 1), viewSizes(3, 4, 5, 6, 7, 8), viewStep(viewOpType, true, 0), viewStep(viewOpOutput, true, 6)),
		fuzzSeed(start, viewStep(viewOpRows, true, 3), viewStep(viewOpPanel, true, 8), viewStep(viewOpRows, false, 6), viewSizes(viewStormAll...), viewStep(viewOpTick, true)),
	}
}

func TestPrintedChunksReadsThePrint(t *testing.T) {
	t.Parallel()
	m := newTestModel(&fakeCaller{}, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.commit("probe", []string{"probe row"})
	_, command := m.Update(flushMsg{})
	if got := printedChunks(command); !slices.Equal(got, []string{"probe row"}) {
		t.Fatalf("printed chunks = %q, want the probe row", got)
	}
}

func FuzzView(f *testing.F) {
	for _, seed := range viewSeeds() {
		f.Add(seed)
	}
	f.Fuzz(runViewSequence)
}
