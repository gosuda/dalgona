package tui

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func requireTranscriptASCII(t *testing.T, text, source string) {
	t.Helper()
	assertContains(t, text, source)
	for _, r := range strings.ReplaceAll(text, source, "") {
		if r >= utf8.RuneSelf {
			t.Fatalf("non-ASCII chrome %q outside %q:\n%s", r, source, text)
		}
	}
}

func TestTranscriptProfilesPairStates(t *testing.T) {
	t.Parallel()
	for _, profile := range []struct{ setting, working, separator string }{{"ascii", "*", " : "}, {"unicode", "▪", " · "}, {"nerd", "▪", " · "}} {
		m := rowModel(t, 40)
		m.screen.iconsSetting = profile.setting
		for _, tc := range []struct{ status, mark, word string }{
			{"inProgress", profile.working, "Working"},
			{"awaitingApproval", "?", "Waiting"},
			{"completed", "+", "Done"},
			{"declined", "-", "Declined"},
			{"failed", "x", "Failed"},
			{"timedOut", "~", "Timed out"},
			{"interrupted", "/", "Stopped"},
			{"disconnected", "!", "Offline"},
			{"unconfirmed", " ", "unconfirmed"},
			{"Done", " ", "Done"},
			{"", " ", ""},
		} {
			item := rpc.Item{Type: "mcpToolCall", Status: tc.status, Server: "docs", Tool: "check", Output: "trace"}
			rows := plainLines(m.renderItem(item, verbosityFull))
			if !strings.HasPrefix(rows[0], tc.mark+" "+tc.word+" ") || !strings.Contains(rows[0], "Called docs/check") || leadingSpaces(rows[1]) != 11 {
				t.Errorf("%s %q: lost state pair, target or body column: %q", profile.setting, tc.status, rows)
			}
			item.Type, item.Command = "commandExecution", "show"
			shell := plainLines(m.renderItem(item, verbosityMedium))[0]
			target := "Shell show"
			switch tc.status {
			case "failed", "declined":
				target += profile.separator + "trace"
			}
			if !strings.HasPrefix(shell, "$ "+tc.word+" ") || !strings.HasSuffix(shell, target) {
				t.Errorf("%s %q: command gutter displaced the word or target: %q", profile.setting, tc.status, shell)
			}
		}
	}
}

func TestTranscriptProfileChangesLeaveHistoryIntact(t *testing.T) {
	t.Parallel()
	const source = "Working · ↑/↓ … 文"
	for _, setting := range []string{"unicode", "nerd"} {
		m := rowModel(t, 80)
		m.screen.iconsSetting = setting
		prompt := rpc.Item{Type: "userMessage", Text: source}
		m.settleItem("old", prompt, nil)
		before := strings.Join(pendingRows(m), "\n")
		assertContains(t, before, "› "+source)
		m.applySetting(settingValue{Key: "icons", Value: "ascii"})
		m.settleItem("old", prompt, nil)
		if after := strings.Join(pendingRows(m), "\n"); after != before {
			t.Fatalf("changing %s to ASCII replaced or reprinted a completed row: %q", setting, after)
		}
		m.settleItem("new", prompt, nil)
		m.settleItem("answer", rpc.Item{Type: "agentMessage", Text: "`" + source + "`"}, nil)
		assertContains(t, entryText(t, m, "old"), "› "+source)
		assertContains(t, entryText(t, m, "new"), "> "+source)
		assertContains(t, entryText(t, m, "answer"), source)
	}
}

func TestTranscriptASCIIPreviewPreservesEvidence(t *testing.T) {
	t.Parallel()
	const source = "Done · ↑/↓ … − 文"
	m := rowModel(t, 120)
	m.screen.iconsSetting = "nerd"
	m.applyEnvMsg(tea.EnvMsg{"TERM=linux", "LANG=C.UTF-8"})
	summary := &rpc.ASTDiffSummary{Language: source, ChangedLines: 2, CollapseBody: true}
	change := rpc.FileChange{Path: source, Kind: "update", Diff: "-old " + source + "\n+new " + source, Additions: 12345, Deletions: 3000, ASTSummary: summary}
	item := rpc.Item{
		Type: "fileChange", Status: "completed", Changes: []rpc.FileChange{change},
		Images: []rpc.ItemImage{{Name: source, Mime: "image/png", Bytes: 2}}, Spill: &rpc.OutputSpill{Path: source, Bytes: 3, SHA256: "abcd"},
	}
	m.settleItem("change", item, nil)
	preview := strings.Join(pendingRows(m), "\n")
	assertContains(t, preview, "+ Done", "Edited "+source, "+12k -3k")
	if strings.Contains(preview, "-old ") || strings.Contains(preview, "+new ") || strings.Contains(preview, "changed lines collapsed") || strings.Contains(preview, "AST :") {
		t.Fatalf("preview leaked the original diff or AST detail: %q", preview)
	}
	requireTranscriptASCII(t, preview, source)
	full := entryText(t, m, "change")
	assertContains(t, full, "-old "+source, "+new "+source, "image "+source+" : image/png : 2 bytes", source+" : 3 bytes : sha256 abcd")
	requireTranscriptASCII(t, full, source)
}

func TestTranscriptASCIICommandKeepsSourceInReview(t *testing.T) {
	t.Parallel()
	const source = "Failed · ↑/↓ … 文"
	m := rowModel(t, 120)
	m.screen.iconsSetting = "ascii"
	m = notifyItem(t, m, "item/started", `{"type":"commandExecution","id":"c1","command":"show `+source+`","status":"inProgress"}`)
	m = rawUpdate(t, m, newNotification("item/commandExecution/outputDelta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c1","delta":"`+source+`"}`)))
	assertContains(t, stripANSI(m.liveRow()), "Running show "+source+" : "+source)
	output := numberedLines(11) + source
	completed := newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"commandExecution","id":"c1","status":"failed","exitCode":2,"aggregatedOutput":`+viewQuote(t, output)+`}}`))
	m, cmd := updateWithCommand(t, m, completed)
	chunks := printedChunks(cmd)
	if m.out.settling {
		m, cmd = updateWithCommand(t, m, settledMsg{n: m.out.settleN})
		chunks = append(chunks, printedChunks(cmd)...)
	}
	summary := strings.TrimSpace(stripANSI(strings.Join(chunks, "\n")))
	assertContains(t, summary, "$ Failed", "show "+source+" : line 1", "exit 2")
	if strings.Contains(summary, "\n") || strings.Contains(summary, "line 2") {
		t.Fatalf("command output escaped the closed row: %q", summary)
	}
	requireTranscriptASCII(t, summary, source)
	m = rawUpdate(t, settleFrames(m), press('o', tea.ModCtrl, ""))
	view := m.View()
	if !view.AltScreen {
		t.Fatal("Ctrl+O did not open the command review")
	}
	_, full, _ := strings.Cut(stripANSI(view.Content), "\n")
	const indent = "\n           "
	assertContains(t, full, "$ Failed", "Shell show "+source, "exit 2", indent+strings.ReplaceAll(output, "\n", indent))
	requireTranscriptASCII(t, full, source)
}

func TestTranscriptASCIICopyKeepsCommandBytes(t *testing.T) {
	t.Parallel()
	const command = "printf 'Ready · ↑/↓ … 文'\nnext"
	turns := []rpc.Turn{{ID: "turn-1", Items: []rpc.Item{{Type: "commandExecution", ID: "c1", Command: command}}}}
	m := copyModel(t, &treeCaller{turns: turns})
	m.screen.iconsSetting = "ascii"
	m, cmd := submitSlash(t, m, "/copy")
	m = runCommand(t, m, cmd, "copy picker did not read the thread")
	assertContains(t, dockText(m), "Command : printf 'Ready · ↑/↓ … 文'")
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	if got := clipboardText(t, cmd); got != command {
		t.Fatalf("ASCII picker changed command bytes: %q", got)
	}
	assertContains(t, m.notice, "clipboard : 2 lines")
}

func TestTranscriptASCIIKeepsMachineAndFailureText(t *testing.T) {
	t.Parallel()
	const machine, title = "box · ↑", "Done · … 文"
	m := kittyBlurred(t)
	m.screen.iconsSetting = "ascii"
	m.conn.machine, m.thread.title = machine, title
	m.queue = queued("later")
	cmd := m.applyNotification(newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	want := tea.RawMsg{Msg: "\x1b]99;;" + machine + ": Stopped : " + title + "\x07"}
	if !containsMsg(flatten(cmd), want) {
		t.Fatalf("interruption notification lost its machine, state or title: want %q", want.Msg)
	}
	assertContains(t, m.View().WindowTitle, "dalgona : "+machine+" : "+title+" : Stopped")
	assertContains(t, m.notice, "Held : 1 : Enter")
	m.applyMailResult(resultMsg{value: &rpc.MailStatus{Pending: 1, AutoTurns: 2, RunOnMail: true, HeldReason: title}})
	assertContains(t, m.notice, "1 mail pending : 2 automatic mail turns : run-on-mail on : "+title)
	m.applyResult(resultMsg{op: "send", text: "retry", err: &rpc.RPCError{Message: "quota exhausted " + title}})
	assertContains(t, m.notice, "quota exhausted "+title)
	assertContains(t, m.noticeAction, "/model to switch : quota exhausted")
}

func TestTranscriptASCIIPanelsKeepNamesAndErrors(t *testing.T) {
	t.Parallel()
	const source = "Waiting · ↑/↓ … 文"
	caller := &humaneCaller{
		flow:      rpc.FlowQueryResult{Updated: []rpc.FlowCaller{{Path: "x.go", Line: 4, Symbol: "F", Snippet: source}}},
		mcpHealth: mcpHealthResult{Servers: []mcpHealthRow{{Name: source, RuntimeStatus: "error", Error: source}}},
		undoDry:   rpc.UndoFilesResult{Files: []rpc.UndoFileEntry{{Path: source, RestoredSHA: "abcdef01"}}},
		bugPre:    rpc.BugBundleResult{BundlePath: source},
	}
	for _, tc := range []struct{ line, body, hint string }{
		{"/flow F", "x.go:4 : F : " + source, "Up/Down scroll : r refresh"},
		{"/mcp", source + " : error : 0 tools : " + source, "Up/Down choose : Space toggle"},
		{"/undo-files", source + " : abcdef01", "Restore 1 file"},
		{"/bug", "Tier 1 : Redacted local bundle ready", "Tier 2 : GitHub issue (opt-in)"},
	} {
		m := humaneModel(t, caller, "")
		m.screen.iconsSetting = "ascii"
		m, cmd := submitSlash(t, m, tc.line)
		m = runCommand(t, m, cmd, tc.line+" made no call")
		view := dockText(m)
		assertContains(t, view, tc.body, tc.hint)
		requireTranscriptASCII(t, view, source)
	}
}

func TestTranscriptASCIIDiagramCapturesProfile(t *testing.T) {
	t.Parallel()
	const source = "文 · ↑ -> …"
	m := rowModel(t, 80)
	m.screen.iconsSetting = "ascii"
	m.out.draw = func(context.Context, string, string) (string, error) { return "art · ↑", nil }
	m.commitDiagram("diagram", block{text: source, diagram: "d2"})
	assertContains(t, entryText(t, m, "diagram"), "diagram d2 : drawing", source)
	cmd := m.takeRenderCommands()
	m.applySetting(settingValue{Key: "icons", Value: "unicode"})
	msg, ok := cmd().(renderedMsg)
	if !ok || msg.diagram == nil {
		t.Fatal("diagram did not return a rendered entry")
	}
	m.applyRendered(msg)
	assertContains(t, entryText(t, m, "diagram"), "diagram d2 : 1 rows", "art · ↑")
	assertContains(t, strings.Join(msg.diagram.sourceLines, "\n"), "diagram d2 : source", source)
}
