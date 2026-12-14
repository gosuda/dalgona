package tui

import (
	json "encoding/json/v2"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

var rowSGR = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

func settledText(m *model, item rpc.Item) string {
	return strings.Join(m.renderItem(item, verbosityMedium), "\n")
}

func hasBackground(text string) bool {
	for _, match := range rowSGR.FindAllStringSubmatch(text, -1) {
		if backgroundParams(strings.Split(match[1], ";")) {
			return true
		}
	}
	return false
}

func backgroundParams(params []string) bool {
	for i := 0; i < len(params); i++ {
		code, _ := strconv.Atoi(params[i])
		if backgroundCode(code) {
			return true
		}
		if code == 38 && i+1 < len(params) && params[i+1] == "2" {
			i += 4
		}
	}
	return false
}

func backgroundCode(code int) bool {
	return code == 48 || (code >= 40 && code <= 47) || (code >= 100 && code <= 107)
}

func rowModel(t *testing.T, width int) model {
	t.Helper()
	m := newModel(nil, Options{}, nil)
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
	m = settleFrames(m)
	m = rawUpdate(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`)))
	return settleFrames(m)
}

func notifyItem(t *testing.T, m model, method, item string) model {
	t.Helper()
	params := []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":` + item + `}`)
	return rawUpdate(t, m, newNotification(method, params))
}

func fixtureItemKey(id string) string {
	return itemKey("t1", "turn-1", id)
}

func entryText(t *testing.T, m model, key string) string {
	t.Helper()
	for _, entry := range m.out.entries {
		if entry.key == key {
			return stripANSI(entry.text)
		}
	}
	t.Fatalf("no row committed under %q", key)
	return ""
}

func TestCommittedRowPrintedOnce(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	completed := newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":3,"item":{"type":"commandExecution","id":"i1","command":"go vet ./...","cwd":"/work","status":"completed","aggregatedOutput":"","exitCode":0}}`))
	m = rawUpdate(t, m, completed)
	m = settleFrames(m)
	m = rawUpdate(t, m, completed)
	if len(m.out.pending) != 0 || m.out.printing {
		t.Fatalf("second completion queued rows again: pending %v printing %v", m.out.pending, m.out.printing)
	}
}

func TestCommitSplitsByHeight(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 40)
	m.screen.height = 8
	m.screen.verbosity = "high"
	lines := make([]string, 30)
	for i := range lines {
		lines[i] = "line " + strconv.Itoa(i+1)
	}
	params, err := json.Marshal(map[string]any{
		"threadId": "t1", "turnId": "turn-1", "completedAtMs": 3,
		"item": map[string]any{"type": "commandExecution", "id": "i2", "command": "seq 30", "status": "completed", "aggregatedOutput": strings.Join(lines, "\n"), "exitCode": 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	m = rawUpdate(t, m, newNotification("item/completed", params))
	bound := m.screen.height - len(m.dockLines())
	if bound != 4 {
		t.Fatalf("bound = %d, want 4 for an 8-row window with a 4-row dock", bound)
	}
	want := m.out.entries[len(m.out.entries)-1].text
	var got []string
	for len(m.out.pending) > 0 {
		chunk := m.takeChunk(bound)
		if len(chunk) == 0 || len(chunk) > bound {
			t.Fatalf("chunk has %d rows, want 1 to %d", len(chunk), bound)
		}
		got = append(got, chunk...)
	}
	if strings.Join(got, "\n") != want {
		t.Fatalf("chunks lost or reordered rows:\n%q\nwant\n%q", strings.Join(got, "\n"), want)
	}
}

type rowStateCase struct {
	name    string
	item    rpc.Item
	columns []string
}

func rowStateCases() []rowStateCase {
	statuses := []struct{ status, word string }{{"completed", "Done"}, {"failed", "Failed"}, {"declined", "Declined"}, {"inProgress", "Working"}}
	var cases []rowStateCase
	for _, s := range statuses {
		command := rpc.Item{Type: "commandExecution", Command: strings.Repeat("a", 200), Status: s.status}
		change := rpc.Item{Type: "fileChange", Status: s.status, Changes: []rpc.FileChange{{Path: "a.go", Kind: "update", Additions: 1, Deletions: 1}}}
		cases = append(cases,
			rowStateCase{"command " + s.word, command, []string{"$", s.word, "a"}},
			rowStateCase{"file change " + s.word, change, []string{s.word, "Edited", "a.go"}},
		)
	}
	return cases
}

func assertRowSeparatesColumns(t *testing.T, m *model, tc rowStateCase, width int) {
	t.Helper()
	lines := m.renderItem(tc.item, verbosityMedium)
	for _, line := range lines {
		if cells := m.screen.cells(line); cells > width-1 {
			t.Fatalf("%s at %d columns is %d cells, want at most %d: %q", tc.name, width, cells, width-1, line)
		}
	}
	header := stripANSI(lines[0])
	fields := strings.Fields(header)
	if len(fields) < len(tc.columns) {
		t.Fatalf("%s at %d columns has %d fields in %q, want at least %d", tc.name, width, len(fields), header, len(tc.columns))
	}
	last := len(tc.columns) - 1
	if !slices.Equal(fields[:last], tc.columns[:last]) || !strings.HasPrefix(fields[last], tc.columns[last]) {
		t.Fatalf("%s at %d columns reads %q, want the fields %q kept apart", tc.name, width, header, tc.columns)
	}
}

func TestCommandSubjectUsesEmptyFieldsAtFortyColumns(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 40)
	for _, tc := range []struct {
		length   int
		exit     *int
		duration *int64
		want     string
	}{
		{28, nil, nil, ""},
		{18, new(0), nil, "exit 0"},
		{20, nil, new(int64(2000)), "2s"},
	} {
		command := strings.Repeat("x", tc.length)
		item := rpc.Item{Type: "commandExecution", Status: "completed", Command: command, ExitCode: tc.exit, DurationMs: tc.duration}
		header := plainLines(m.renderItem(item, verbosityMedium))[0]
		if !strings.Contains(header, command) || !strings.HasSuffix(header, tc.want) || m.screen.cells(header) > 39 {
			t.Errorf("command length %d, suffix %q: header %q must fit both in 39 cells", tc.length, tc.want, header)
		}
	}
}

func TestRowFitsOneCellShort(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 100} {
		m := newModel(nil, Options{}, nil)
		m.screen.width = width
		for _, tc := range rowStateCases() {
			assertRowSeparatesColumns(t, &m, tc, width)
		}
	}
}

func TestFileChangeRowShowsPathsAndDiff(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	item := rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "a.go", Kind: "update", Diff: "@@\n-old\n+new", Additions: 1, Deletions: 1}}}
	assertContains(t, stripANSI(settledText(&m, item)), "Edited a.go", "+1 −1", "-old", "+new")
}

func TestFileChangeRowWithOmittedDiffShowsNoCutMeta(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	item := rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "big.sql", Kind: "update", Additions: 3, Deletions: 2, DiffOmitted: true}}}
	text := stripANSI(settledText(&m, item))
	assertContains(t, text, "Edited big.sql", "diff omitted, larger than 1 MiB")
	for _, cut := range []string{"...", "+3", "−2"} {
		if strings.Contains(text, cut) {
			t.Fatalf("omitted-diff row holds %q: %q", cut, text)
		}
	}
}

func TestFailedRowIsBoldTextNotFill(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	m.screen.theme = newTheme(themeNight, true)
	row := m.renderItem(rpc.Item{Type: "commandExecution", Command: "go test", Status: "failed"}, verbosityMedium)[0]
	if !strings.Contains(stripANSI(row), "Failed") {
		t.Fatalf("failed row lost its text: %q", row)
	}
	if !emulatedRowBold(t, row) {
		t.Fatalf("no bold cell on the failed row: %q", row)
	}
	if hasBackground(row) {
		t.Fatalf("failed row paints a background: %q", row)
	}
}

func TestReviewRowCapsPaths(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 120
	m.screen.theme = newTheme(themeNight, true)
	four := strings.Join(m.renderReviewRow("flagged", "Flagged: removed code", []string{"a.go", "b.go", "c.go", "d.go"}, reviewAttribution{}), "\n")
	text := stripANSI(four)
	assertContains(t, text, "a.go", "b.go", "c.go", "+1 more")
	if strings.Contains(text, "d.go") {
		t.Fatalf("a fourth path is shown: %q", text)
	}
	three := stripANSI(strings.Join(m.renderReviewRow("flagged", "Flagged: removed code", []string{"a.go", "b.go", "c.go"}, reviewAttribution{}), "\n"))
	assertContains(t, three, "a.go", "b.go", "c.go")
	if strings.Contains(three, "more") {
		t.Fatalf("three paths still show a more suffix: %q", three)
	}
}

func TestNestedReadRowKeepsSlashID(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = notifyItem(t, m, "item/started", `{"type":"dynamicToolCall","id":"e1","tool":"eval","arguments":{"code":"tools.read(path = 'a.go')"},"status":"inProgress"}`)
	m = notifyItem(t, m, "item/started", `{"type":"dynamicToolCall","id":"e1/1","tool":"read","arguments":{"path":"a.go"},"status":"inProgress"}`)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"e1/1","tool":"read","arguments":{"path":"a.go"},"status":"completed"}`)
	assertContains(t, entryText(t, m, fixtureItemKey("e1/1")), "Read a.go")
}

func TestNestedRowPrintsBeforeItsEvalRow(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 100))
	m = notifyItem(t, m, "item/started", `{"type":"dynamicToolCall","id":"e1","tool":"eval","arguments":{"code":"tools.read(path = 'a.go')"},"status":"inProgress"}`)
	m = notifyItem(t, m, "item/started", `{"type":"dynamicToolCall","id":"e1/1","tool":"read","arguments":{"path":"a.go"},"status":"inProgress"}`)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"e1/1","tool":"read","arguments":{"path":"a.go"},"status":"completed"}`)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"e1","tool":"eval","arguments":{"code":"tools.read(path = 'a.go')"},"status":"completed"}`)
	printed := stripANSI(strings.Join(pendingText(m.out.pending), "\n"))
	nested, eval := strings.Index(printed, "Read a.go"), strings.Index(printed, "Eval")
	if nested < 0 || eval < 0 || nested > eval {
		t.Fatalf("nested row at %d, eval row at %d; want the nested row first:\n%s", nested, eval, printed)
	}
}

func TestNestedWebFetchRowShowsURL(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"e1/4","tool":"web_fetch","arguments":{"url":"https://example.com"},"status":"completed"}`)
	assertContains(t, entryText(t, m, fixtureItemKey("e1/4")), "Web_fetch", "https://example.com")
}

func TestNestedExecRowIsCommand(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = notifyItem(t, m, "item/completed", `{"type":"commandExecution","id":"e1/6","command":"go test ./...","status":"completed","aggregatedOutput":"","exitCode":0}`)
	text := entryText(t, m, fixtureItemKey("e1/6"))
	if !strings.HasPrefix(text, "$") {
		t.Fatalf("nested exec row does not start with $: %q", text)
	}
	assertContains(t, text, "go test ./...")
}

func TestNestedPatchRowIsEdit(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = notifyItem(t, m, "item/completed", `{"type":"fileChange","id":"e1/7","status":"completed","changes":[{"path":"a.go","kind":{"type":"update"},"diff":"@@\n-old\n+new","additions":1,"deletions":1}]}`)
	assertContains(t, entryText(t, m, fixtureItemKey("e1/7")), "Edited a.go", "+1 −1", "-old", "+new")
}

func TestEvalRowAtMediumIsOneLine(t *testing.T) {
	t.Parallel()
	m := holdPrints(rowModel(t, 100))
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"e1","tool":"eval","arguments":{"code":"a\nb\nc"},"status":"completed"}`)
	text := strings.TrimSpace(stripANSI(strings.Join(pendingText(m.out.pending), "\n")))
	if text != "Done     Eval 3 lines of code" {
		t.Fatalf("eval row = %q, want one line", text)
	}
}

func TestNestedTodoWritesNoToolRow(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = notifyItem(t, m, "item/completed", `{"type":"dynamicToolCall","id":"e1/2","tool":"todo","arguments":{"items":[]},"status":"completed"}`)
	for _, entry := range m.out.entries {
		if entry.key == fixtureItemKey("e1/2") && entry.text != "" {
			t.Fatalf("successful todo wrote a tool row: %q", entry.text)
		}
	}
}

func TestFailedEvalTranscript(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, output, body string
	}{
		{
			"parse",
			`{"invocation_id":"call_01a27386222173d8b78b0f261103eab8","status":"failed","error":{"code":"syntax","message":"eval:1:18: undefined: query\neval:1:41: undefined: allowed_domains\neval:1:58: undefined: undefined","stage":"parse"},"prints":{"lines":[],"truncated":false}}`,
			"parse: eval:1:18: undefined: query\neval:1:41: undefined: allowed_domains\neval:1:58: undefined: undefined",
		},
		{
			"nested",
			`{"invocation_id":"call_01a273863bad73d0a134ae3041f8e524","status":"failed","error":{"code":"error","message":"web_fetch: HTTP 403 Forbidden","stage":"run"},"prints":{"lines":[],"truncated":false}}`,
			"web_fetch: HTTP 403 Forbidden",
		},
		{
			"prints",
			`{"invocation_id":"call_3","status":"failed","error":{"code":"error","message":"lookup failed","stage":"run"},"prints":{"lines":["first","second"],"truncated":false}}`,
			"first\nsecond\nlookup failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := rpc.Marshal(rpc.Item{Type: rpc.KindDynamic, ID: "e1", Tool: "eval", Status: rpc.StatusFailed, Arguments: []byte(`{"code":"lookup()"}`), Output: tc.output})
			if err != nil {
				t.Fatal(err)
			}
			m := notifyItem(t, holdPrints(rowModel(t, 100)), "item/completed", string(raw))
			got := strings.TrimSpace(stripANSI(strings.Join(pendingText(m.out.pending), "\n")))
			want := "Failed   Eval 1 line of code\n           " + strings.ReplaceAll(tc.body, "\n", "\n           ")
			if got != want {
				t.Fatalf("row = %q, want %q", got, want)
			}
		})
	}
}

func TestFailedEvalKeepsLastTenOutputLines(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	var output []string
	for i := 1; i <= 12; i++ {
		output = append(output, fmt.Sprintf("out %02d", i))
	}
	item := rpc.Item{Type: "dynamicToolCall", Tool: "eval", Status: "failed", Arguments: []byte(`{"code":"tools.read(path = 'x')"}`), Output: strings.Join(output, "\n")}
	text := stripANSI(settledText(&m, item))
	assertContains(t, text, "Failed   Eval 1 line of code", "… 2 earlier lines", "out 03", "out 12")
	if strings.Contains(text, "out 02") {
		t.Fatalf("failed eval kept more than its last 10 output lines:\n%s", text)
	}
}

func TestEvalWithUndecodableArgumentsOmitsCount(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	item := rpc.Item{Type: "dynamicToolCall", Tool: "eval", Status: "completed", Arguments: []byte(`[1]`)}
	text := strings.TrimRight(stripANSI(settledText(&m, item)), "\n")
	if text != "  Done     Eval" {
		t.Fatalf("eval row = %q, want the count omitted", text)
	}
}

func TestToolOutputHidesAnchorLines(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	output := strings.Join([]string{
		"1:hello from a.txt",
		"[a.txt#A6857783]",
		"[a.txt#2886]",
		"[a.txt@r2edca789eb3d58601a41d15ddf9aedd4.1]",
		"[my notes.txt#A6857783]",
		"[Showing lines 1-1 of 1.]",
		"[notes#draft]",
		"[user@example.com]",
	}, "\n")
	item := rpc.Item{Type: "dynamicToolCall", Tool: "read", Status: "completed", Arguments: []byte(`{"path":"a.txt"}`), Output: output}
	text := stripANSI(strings.Join(m.renderItem(item, verbosityHigh), "\n"))
	assertContains(t, text, "1:hello from a.txt", "[Showing lines 1-1 of 1.]", "[notes#draft]", "[user@example.com]")
	if header, _, _ := strings.Cut(stripANSI(settledText(&m, item)), "\n"); !strings.Contains(header, "4 lines") {
		t.Fatalf("read row %q does not count the 4 lines left after the anchor lines", header)
	}
	for _, anchor := range []string{"[a.txt#A6857783]", "[a.txt#2886]", "[a.txt@r2edca789eb3d58601a41d15ddf9aedd4.1]", "[my notes.txt#A6857783]"} {
		if strings.Contains(text, anchor) {
			t.Fatalf("read row kept anchor line %q:\n%s", anchor, text)
		}
	}
}

func TestDiffDashLineInsideHunkIsRemovedLine(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	m.screen.theme = newTheme(themeNight, true)
	diff := "--- a/q.sql\n+++ b/q.sql\n@@ -1,2 +1,2 @@\n--- note\n+++ x\n"
	item := rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "q.sql", Kind: "update", Diff: diff, Additions: 1, Deletions: 1}}}
	row := settledText(&m, item)
	assertContains(t, row, m.screen.theme.paint(roleDim, "--- a/q.sql"), m.screen.theme.paint(roleFailedText, "--- note"), m.screen.theme.paint(roleAddedText, "+++ x"))
}

func TestEmptyAgentMessageAndNilCommitPrintNothing(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	if got := m.renderItem(rpc.Item{Type: "agentMessage", Text: ""}, verbosityMedium); len(got) != 0 {
		t.Fatalf("empty agent message rendered %q, want no rows", got)
	}
	m.commit(fixtureItemKey("empty"), nil)
	if len(m.out.entries) != 0 || len(m.out.pending) != 0 {
		t.Fatalf("empty commit recorded entries %d and pending %v", len(m.out.entries), m.out.pending)
	}
}

func leadingSpaces(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func TestDynamicAndMCPRowsShowDuration(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 60
	twoSeconds, threeSeconds := int64(2000), int64(3000)
	cases := []struct {
		name string
		item rpc.Item
		want string
	}{
		{"dynamic tool call", rpc.Item{Type: "dynamicToolCall", Tool: "read", Arguments: []byte(`{"path":"a.go"}`), Status: "completed", DurationMs: &twoSeconds}, "2s"},
		{"mcp tool call", rpc.Item{Type: "mcpToolCall", Server: "docs", Tool: "lookup", Status: "completed", DurationMs: &threeSeconds}, "3s"},
	}
	for _, tc := range cases {
		header, _, _ := strings.Cut(stripANSI(settledText(&m, tc.item)), "\n")
		if !strings.HasSuffix(strings.TrimRight(header, " "), tc.want) {
			t.Fatalf("%s: row %q does not end with duration %q", tc.name, header, tc.want)
		}
	}
}

func TestStatusCommandTailKeepsNewestBeyondCap(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m = notifyItem(t, m, "item/started", `{"type":"commandExecution","id":"c1","command":"seq","cwd":"/work","status":"inProgress"}`)
	delta := func(text string) notificationMsg {
		return newNotification("item/commandExecution/outputDelta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c1","delta":`+strconv.Quote(text)+`}`))
	}
	m = rawUpdate(t, m, delta("HEAD-START-AAA\n"))
	for range 70 {
		m = rawUpdate(t, m, delta(strings.Repeat("x", 1024)+"\n"))
	}
	m = rawUpdate(t, m, delta("TAIL-END-9ZQ\n"))
	if got := m.liveItem("t1", "turn-1", "c1").tail(); got != "TAIL-END-9ZQ" {
		t.Fatalf("command live tail = %q, want the newest line", got)
	}
	if got := stripANSI(m.liveRow()); !strings.Contains(got, "TAIL-END-9ZQ") {
		t.Fatalf("live row lacks the newest tail:\n%s", got)
	}
}

func TestCommittedRowsFitTheWindowWhereWrapUndercounts(t *testing.T) {
	t.Parallel()
	texts := []string{keycapText, strings.Repeat("x1️⃣", 12), " " + strings.Repeat("x", 80), strings.Repeat("-", 90)}
	for _, width := range []int{20, 40} {
		for _, text := range texts {
			requireCommittedRowsFit(t, width, text)
		}
	}
}

func requireCommittedRowsFit(t *testing.T, width int, text string) {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.screen.method = ansi.GraphemeWidth
	m.screen.width = width
	m.commit("undercount", []string{text})
	var rows []string
	for len(m.out.pending) > 0 {
		rows = append(rows, m.takeChunk(100)...)
	}
	for _, row := range rows {
		if got := ansi.StringWidth(row); got > width-1 {
			t.Errorf("%d columns: the committed row %q holds %d cells, want at most %d", width, row, got, width-1)
		}
	}
	if kept, want := removeSpaces(strings.Join(rows, "")), removeSpaces(text); kept != want {
		t.Errorf("%d columns: the committed rows lost text: %q", width, kept)
	}
}

const bodyColumn = 11

func countedLines(prefix string, n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("%s %03d", prefix, i+1)
	}
	return strings.Join(lines, "\n")
}

func plainLines(lines []string) []string {
	return strings.Split(stripANSI(strings.Join(lines, "\n")), "\n")
}

func shapeItems() []rpc.Item {
	exit := 0
	change := []rpc.FileChange{{Path: "a.go", Kind: "update", Diff: "+new", Additions: 1}}
	return []rpc.Item{
		{Type: "commandExecution", Command: "go test ./...", Status: "completed", Output: "ok a\nok b", ExitCode: &exit},
		{Type: "commandExecution", Command: "rm -rf build", Status: "declined", Output: "skipped"},
		{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"TODO"}`), Status: "completed", Output: "a.go\nb.go"},
		{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"TODO"}`), Status: "inProgress", Output: "a.go"},
		{Type: "fileChange", Status: "completed", Changes: change},
		{Type: "fileChange", Status: "declined", Arguments: []byte(`{"paths":["a.go"]}`), Output: "outside scope\nnot applied"},
		{Type: "dynamicToolCall", Tool: "task", Arguments: []byte(`{"prompt":"read"}`), Status: "completed", Output: `{"data":"done"}`},
		{Type: "mcpToolCall", Server: "github", Tool: "list_issues", Status: "completed", Output: "issue 1"},
	}
}

func requireBodyColumn(t *testing.T, width int, item rpc.Item, lines []string) {
	t.Helper()
	header := lines[0]
	if len(header) <= bodyColumn || header[bodyColumn-1] != ' ' || header[bodyColumn] == ' ' {
		t.Fatalf("%d columns, %s %s: the label or subject does not start at cell %d: %q", width, item.Type, item.Status, bodyColumn, header)
	}
	bodies := 0
	for _, line := range lines[1:] {
		if line == "" {
			continue
		}
		bodies++
		if got := leadingSpaces(line); got != bodyColumn {
			t.Fatalf("%d columns, %s %s: body starts at cell %d, want %d:\n%s", width, item.Type, item.Status, got, bodyColumn, strings.Join(lines, "\n"))
		}
	}
	if bodies == 0 {
		t.Fatalf("%d columns, %s %s: no body line:\n%s", width, item.Type, item.Status, strings.Join(lines, "\n"))
	}
}

func TestRowBodiesShareOneColumn(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 100, 150} {
		m := newModel(nil, Options{}, nil)
		m.screen.width = width
		for _, item := range shapeItems() {
			requireBodyColumn(t, width, item, plainLines(m.renderItem(item, verbosityMedium)))
		}
	}
}

func TestStateWordsPrintWhole(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	for status, word := range map[string]string{"interrupted": "Stopped", "timedOut": "Timed out", "awaitingApproval": "Waiting", "declined": "Declined", "inProgress": "Working"} {
		item := rpc.Item{Type: "commandExecution", Command: "go test", Status: status, Output: "x"}
		lines := plainLines(m.renderItem(item, verbosityMedium))
		if !strings.HasPrefix(lines[0], "$ "+word+" ") {
			t.Fatalf("status %s row = %q, want the whole word %q", status, lines[0], word)
		}
		if got := leadingSpaces(lines[1]); got != bodyColumn {
			t.Fatalf("status %s body starts at cell %d, want %d", status, got, bodyColumn)
		}
	}
}

func TestToolKeepsFirstThreeLinesAtMedium(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	cases := []struct {
		lines  int
		want   []string
		absent []string
	}{
		{3, []string{"out 003"}, []string{"more line"}},
		{4, []string{"out 004"}, []string{"more line"}},
		{5, []string{"out 003", "… 2 more lines · ctrl+o"}, []string{"out 004"}},
		{40, []string{"out 003", "… 37 more lines · ctrl+o"}, []string{"out 004", "out 040"}},
	}
	for _, tc := range cases {
		for _, item := range []rpc.Item{
			{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"*"}`), Status: "completed", Output: countedLines("out", tc.lines)},
			{Type: "mcpToolCall", Server: "github", Tool: "list_issues", Status: "completed", Output: countedLines("out", tc.lines)},
		} {
			text := stripANSI(settledText(&m, item))
			assertContains(t, text, tc.want...)
			for _, cut := range tc.absent {
				if strings.Contains(text, cut) {
					t.Fatalf("%s with %d lines holds %q:\n%s", item.Type, tc.lines, cut, text)
				}
			}
		}
	}
}

func TestReadPrintsOnlyItsLineCount(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	cases := []struct{ output, want string }{
		{countedLines("out", 70) + "\n[a.go#ABCD]", "70 lines"},
		{"", "0 lines"},
		{"\n  \n", "0 lines"},
		{"one", "1 line"},
		{countedLines("out", 12345), "12k lines"},
	}
	for _, tc := range cases {
		item := rpc.Item{Type: "dynamicToolCall", Tool: "read", Arguments: []byte(`{"path":"a.go"}`), Status: "completed", Output: tc.output}
		lines := plainLines(m.renderItem(item, verbosityMedium))
		if !strings.Contains(lines[0], tc.want) || strings.Contains(lines[0], "1 lines") || strings.Contains(lines[0], "...") {
			t.Fatalf("read row = %q, want %q in the meta field", lines[0], tc.want)
		}
		if len(lines) != 2 {
			t.Fatalf("read printed a body:\n%s", strings.Join(lines, "\n"))
		}
	}
	blank := rpc.Item{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"*"}`), Status: "completed", Output: "\n\n"}
	if lines := m.renderItem(blank, verbosityMedium); len(lines) != 2 {
		t.Fatalf("blank output printed a body: %q", lines)
	}
}

func TestDiffKeepsTwentyFourLinesAtMedium(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	summary := rpc.ASTDiffSummary{Path: "a.go", Language: "go", ChangedLines: 85, Symbols: []rpc.ASTSymbolDelta{{Kind: "func", Name: "New", Change: "added"}}}
	cases := []struct {
		name   string
		change rpc.FileChange
		kept   int
		marker string
	}{
		{"85 lines", rpc.FileChange{Path: "a.go", Kind: "add", Diff: countedLines("+line", 85), Additions: 85}, 24, "… 61 more lines · ctrl+o"},
		{"25 lines", rpc.FileChange{Path: "a.go", Kind: "add", Diff: countedLines("+line", 25), Additions: 25}, 25, ""},
		{"AST header", rpc.FileChange{Path: "a.go", Kind: "add", Diff: countedLines("+line", 85), Additions: 85, ASTSummary: &summary}, 24, "… 61 more lines · ctrl+o"},
	}
	for _, tc := range cases {
		text := stripANSI(settledText(&m, rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{tc.change}}))
		if got := strings.Count(text, "+line "); got != tc.kept {
			t.Fatalf("%s: medium kept %d diff lines, want %d:\n%s", tc.name, got, tc.kept, text)
		}
		if (tc.marker == "" && strings.Contains(text, "more line")) || (tc.marker != "" && !strings.Contains(text, tc.marker)) {
			t.Fatalf("%s: marker wrong, want %q:\n%s", tc.name, tc.marker, text)
		}
	}
}

func TestHighPrintsEveryLine(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	tool := rpc.Item{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"*"}`), Status: "completed", Output: countedLines("out", 40)}
	command := rpc.Item{Type: "commandExecution", Command: "seq 40", Status: "completed", Output: countedLines("out", 40)}
	read := rpc.Item{Type: "dynamicToolCall", Tool: "read", Arguments: []byte(`{"path":"a.go"}`), Status: "completed", Output: countedLines("out", 40)}
	for _, item := range []rpc.Item{tool, command, read} {
		text := stripANSI(strings.Join(m.renderItem(item, verbosityHigh), "\n"))
		assertContains(t, text, "out 001", "out 040")
		if strings.Contains(text, "more line") || strings.Contains(text, "earlier line") {
			t.Fatalf("high cut the %s body:\n%s", item.Type, text)
		}
	}
	change := rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "a.go", Kind: "add", Diff: countedLines("+line", 85), Additions: 85}}}
	if got := strings.Count(stripANSI(strings.Join(m.renderItem(change, verbosityHigh), "\n")), "+line "); got != 85 {
		t.Fatalf("high kept %d of 85 diff lines", got)
	}
}

func TestFailedToolKeepsItsLastTenLines(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	item := rpc.Item{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"*"}`), Status: "failed", Output: countedLines("out", 15)}
	for _, level := range []string{verbosityLow, verbosityMedium, verbosityHigh} {
		text := stripANSI(strings.Join(m.renderItem(item, level), "\n"))
		assertContains(t, text, "… 5 earlier lines", "out 006", "out 015")
		if strings.Contains(text, "out 005") || strings.Contains(text, "more line") {
			t.Fatalf("%s: failed tool did not keep exactly its last 10 lines:\n%s", level, text)
		}
	}
}

func TestLabelsPrintInFull(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	cases := []struct {
		item  rpc.Item
		label string
	}{
		{rpc.Item{Type: "dynamicToolCall", Tool: "apply_patch", Arguments: []byte(`{"path":"a.go"}`), Status: "completed"}, "Apply_patch"},
		{rpc.Item{Type: "fileChange", Status: "declined"}, "Change"},
		{rpc.Item{Type: "contextCompaction", Text: "kept the plan"}, "Compacted context"},
	}
	for _, tc := range cases {
		header := plainLines(m.renderItem(tc.item, verbosityMedium))[0]
		if strings.Contains(header, "...") || strings.Index(header, tc.label) != bodyColumn {
			t.Fatalf("row %q does not print the label %q in full at cell %d", header, tc.label, bodyColumn)
		}
	}
}

func TestCountsAbbreviateInsteadOfCutting(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	cases := []struct {
		additions, deletions int
		want                 string
	}{
		{12345, 3000, "+12k −3k"},
		{1234, 567, "+1k −567"},
		{999, 99, "+999 −99"},
	}
	for _, tc := range cases {
		item := rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "a.go", Kind: "update", Additions: tc.additions, Deletions: tc.deletions}}}
		header := plainLines(m.renderItem(item, verbosityMedium))[0]
		if !strings.Contains(header, tc.want) || strings.Contains(header, "...") {
			t.Fatalf("counts %d/%d show %q, want %q", tc.additions, tc.deletions, header, tc.want)
		}
	}
}

func TestRowsFitSixtyColumnsWithCJK(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("게임을 하나 만들어봐 ", 12)
	args, err := json.Marshal(map[string]string{"pattern": long, "path": long})
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := json.Marshal(map[string]string{"prompt": long})
	if err != nil {
		t.Fatal(err)
	}
	exit := 1
	items := []rpc.Item{
		{Type: "commandExecution", Command: long, Status: "failed", Output: long, ExitCode: &exit},
		{Type: "dynamicToolCall", Tool: "search", Arguments: args, Status: "completed", Output: long + "\n" + long},
		{Type: "dynamicToolCall", Tool: "read", Arguments: args, Status: "completed", Output: long},
		{Type: "dynamicToolCall", Tool: "task", Arguments: prompt, Status: "completed", Output: long},
		{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "게임/" + strings.Repeat("파일", 30) + ".go", Kind: "add", Diff: "+" + long, Additions: 12345, Deletions: 3000}}},
		{Type: "mcpToolCall", Server: "깃허브", Tool: long, Status: "completed", Output: long},
		{Type: "reasoning", Text: long},
	}
	m := newModel(nil, Options{}, nil)
	m.screen.width = 60
	for _, level := range []string{verbosityMedium, verbosityHigh, verbosityFull} {
		for _, item := range items {
			for _, line := range m.renderItem(item, level) {
				if cells := m.screen.cells(line); cells > 59 {
					t.Fatalf("%s %s at 60 columns holds a %d-cell line: %q", level, item.Type, cells, stripANSI(line))
				}
			}
		}
	}
}

func settledEntry(t *testing.T, item rpc.Item, level string) string {
	t.Helper()
	m := rowModel(t, 60)
	m.screen.verbosity = level
	m.settleItem(fixtureItemKey("x"), item, nil)
	return entryText(t, m, fixtureItemKey("x"))
}

func TestReviewEntryHoldsWholeOutput(t *testing.T) {
	t.Parallel()
	exit := 1
	summary := rpc.ASTDiffSummary{Path: "a.go", Language: "go", ChangedLines: 85, CollapseBody: true, Symbols: []rpc.ASTSymbolDelta{{Kind: "func", Name: "New", Change: "added"}}}
	cases := []struct {
		name string
		item rpc.Item
		want []string
	}{
		{"failed command", rpc.Item{Type: "commandExecution", Command: "go test ./... \\\n  -run TestX", Status: "failed", Output: countedLines("out", 200), ExitCode: &exit}, []string{"out 001", "out 200", "-run TestX"}},
		{"failed tool", rpc.Item{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"*"}`), Status: "failed", Output: countedLines("out", 40)}, []string{"out 001", "out 040"}},
		{"read", rpc.Item{Type: "dynamicToolCall", Tool: "read", Arguments: []byte(`{"path":"a.go"}`), Status: "completed", Output: countedLines("out", 70)}, []string{"out 001", "out 070"}},
		{"collapsed diff", rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: "a.go", Kind: "add", Diff: countedLines("+line", 85), Additions: 85, ASTSummary: &summary}}}, []string{"AST · ", "+line 001", "+line 085"}},
	}
	for _, level := range []string{verbosityLow, verbosityMedium, verbosityHigh} {
		for _, tc := range cases {
			entry := settledEntry(t, tc.item, level)
			assertContains(t, entry, tc.want...)
			for _, cut := range []string{"earlier line", "more line", "collapsed"} {
				if strings.Contains(entry, cut) {
					t.Fatalf("%s at %s: the review entry holds %q:\n%s", tc.name, level, cut, entry)
				}
			}
		}
	}
}

func TestReviewEntryHoldsCutSubjects(t *testing.T) {
	t.Parallel()
	longPath := "internal/dal/tui/some/really/long/path/name.go"
	cases := []struct {
		name string
		item rpc.Item
		want []string
	}{
		{"pattern and path", rpc.Item{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"TODO","path":"internal/"}`), Status: "completed"}, []string{"pattern: TODO", "path: internal/"}},
		{"eval code", rpc.Item{Type: "dynamicToolCall", Tool: "eval", Arguments: []byte(`{"code":"a = 1\nb = 2\nprint(a + b)"}`), Status: "completed"}, []string{"print(a + b)"}},
		{"task prompt", rpc.Item{Type: "dynamicToolCall", Tool: "task", Arguments: []byte(`{"prompt":"Read the README.\nThen report."}`), Status: "completed", Output: `{"data":"l1\nl2"}`}, []string{"Then report.", "l2"}},
		{"long path", rpc.Item{Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{{Path: longPath, Kind: "update", Diff: "+x", Additions: 1}}}, []string{longPath}},
		{"mcp arguments", rpc.Item{Type: "mcpToolCall", Server: "github", Tool: "list_issues", Arguments: []byte(`{"query":"is:open"}`), Status: "completed"}, []string{"query: is:open"}},
		{"long tool name", rpc.Item{Type: "dynamicToolCall", Tool: "mcp_github_search_issues_by_label", Arguments: []byte(`{"label":"bug"}`), Status: "completed"}, []string{"tool mcp_github_search_issues_by_label", "bug"}},
	}
	m := newModel(nil, Options{}, nil)
	m.screen.width = 60
	for _, tc := range cases {
		assertContains(t, settledEntry(t, tc.item, verbosityMedium), tc.want...)
		if printed := stripANSI(settledText(&m, tc.item)); strings.Contains(printed, "pattern: TODO") || strings.Contains(printed, "query: is:open") {
			t.Fatalf("%s: the printed row lists the arguments:\n%s", tc.name, printed)
		}
	}
}

func TestSubagentChildrenDoNotConsumeResultPreview(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	item := rpc.Item{Type: "dynamicToolCall", Tool: "task", Status: "completed", Output: `{"data":"5 files"}`}
	children := []string{"one", "two", "three", "four"}
	printed := stripANSI(strings.Join(m.renderSettled(item, children, verbosityMedium), "\n"))
	for _, id := range children {
		assertContains(t, printed, "child "+id+" · /resume "+id)
	}
	assertContains(t, printed, "5 files")
}

func TestSubagentResultOmitsAnchorsBeforePreviewAndReview(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	item := rpc.Item{Type: "dynamicToolCall", Tool: "task", Status: "completed", Output: `{"data":"done\n[a.go#ABCD]\nsecond\n[b.go#1234]\nthird"}`}
	for _, text := range []string{stripANSI(settledText(&m, item)), settledEntry(t, item, verbosityMedium)} {
		if strings.Contains(text, "[a.go#ABCD]") || strings.Contains(text, "[b.go#1234]") {
			t.Fatalf("anchor in subagent output:\n%s", text)
		}
		assertContains(t, text, "done", "second", "third")
	}
}

func TestReviewEntryNamesSpillAndImages(t *testing.T) {
	t.Parallel()
	spill := &rpc.OutputSpill{Path: "blob/ab12", Bytes: 70000, SHA256: "ab12"}
	images := []rpc.ItemImage{{Name: "shot.png", Mime: "image/png", Bytes: 2048, Path: "/tmp/shot.png"}}
	for _, item := range []rpc.Item{
		{Type: "dynamicToolCall", Tool: "search", Arguments: []byte(`{"pattern":"*"}`), Status: "completed", Output: "head", Spill: spill, Images: images},
		{Type: "userMessage", Text: "look at this", Images: images},
	} {
		entry := strings.TrimRight(settledEntry(t, item, verbosityMedium), "\n")
		const image = "image shot.png · image/png · 2048 bytes · /tmp/shot.png"
		assertContains(t, entry, image)
		suffix := image
		if item.Spill != nil {
			suffix = "full output spilled to blob/ab12 · 70000 bytes · sha256 ab12"
		}
		if !strings.HasSuffix(entry, suffix) {
			t.Fatalf("%s: review entry must end with %q:\n%s", item.Type, suffix, entry)
		}
	}
}

func TestReviewNotesDroppedEntriesAtItsTop(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 80)
	base := len(m.out.entries)
	for i := range maxReviewEntries + 1 {
		m.commit("row:"+strconv.Itoa(i), []string{"row " + strconv.Itoa(i)})
	}
	dropped := base + 2
	requireDroppedNotice(t, m, dropped, "row:"+strconv.Itoa(maxReviewEntries))
	m.commit("row:extra", []string{"extra"})
	requireDroppedNotice(t, m, dropped+1, "row:extra")
}

func requireDroppedNotice(t *testing.T, m model, dropped int, last string) {
	t.Helper()
	entries := m.out.entries
	if len(entries) != maxReviewEntries {
		t.Fatalf("review holds %d entries, want %d", len(entries), maxReviewEntries)
	}
	notices := slices.IndexFunc(entries[1:], func(e entry) bool { return e.key == droppedEntryKey })
	if entries[0].key != droppedEntryKey || notices >= 0 {
		t.Fatalf("the review does not open with one dropped note: first key %q, another at %d", entries[0].key, notices)
	}
	if want := pluralText(dropped, "older item") + " dropped"; !strings.Contains(stripANSI(entries[0].text), want) {
		t.Fatalf("dropped note = %q, want %q", entries[0].text, want)
	}
	if got := entries[len(entries)-1].key; got != last {
		t.Fatalf("newest entry = %q, want %q", got, last)
	}
}

func TestShellReviewEntryHoldsWholeOutput(t *testing.T) {
	t.Parallel()
	m := rowModel(t, 100)
	m.applyShell(shellResultMsg{n: 1, command: "echo one\nseq 30", result: rpc.CommandExecResponse{Stdout: countedLines("out", 30)}})
	assertContains(t, stripANSI(strings.Join(pendingText(m.out.pending), "\n")), "… 20 earlier lines")
	entry := entryText(t, m, "shell:1")
	assertContains(t, entry, "out 001", "out 030")
	if strings.Contains(entry, "earlier line") {
		t.Fatalf("the shell review entry is tailed:\n%s", entry)
	}
	if !slices.ContainsFunc(strings.Split(entry, "\n"), func(line string) bool { return strings.TrimSpace(line) == "seq 30" }) {
		t.Fatalf("the shell review entry lost the second command line:\n%s", entry)
	}
}

func TestLiveReviewEntryHoldsTheFullRender(t *testing.T) {
	t.Parallel()
	started := `{"type":"commandExecution","id":"c1","command":"go test ./... \\\n  -run TestX","cwd":"/work","status":"inProgress","aggregatedOutput":` + strconv.Quote(countedLines("out", 40)) + `}`
	m := notifyItem(t, rowModel(t, 60), "item/started", started)
	live := m.liveEntry()
	if live == nil {
		t.Fatal("no live review entry for a running command")
	}
	text := stripANSI(live.text)
	assertContains(t, text, "out 001", "out 040")
	if !slices.ContainsFunc(strings.Split(text, "\n"), func(line string) bool { return strings.TrimSpace(line) == "-run TestX" }) {
		t.Fatalf("the live review entry lost the second command line:\n%s", text)
	}
}
