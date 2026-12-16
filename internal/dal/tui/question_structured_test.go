package tui

import (
	"bytes"
	"encoding/json/jsontext"
	"image/color"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func askBatchInput(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../tool/ask/testdata/transitions/client-batch.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func askCorrectionText(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../tool/ask/testdata/transitions/correction.json")
	if err != nil {
		t.Fatal(err)
	}
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := d.ReadToken()
		if err != nil {
			t.Fatal(err)
		}
		if token.Kind() == jsontext.KindString && d.StackPointer() == "/invalid/answers/q1/text" {
			return token.String()
		}
	}
}

const askVerdicts = `{"threadId":"t1","turnId":"turn-1","itemId":"cleanup","isBlocking":true,"expiresAt":300000,"serverTime":1000,"questions":[
{"id":"q1","header":"Remove","question":"Remove the old format?","input":"boolean","default":{},"isOther":false,"isSecret":false,"multiSelect":false,"options":[{"id":"o1","label":"Remove","description":"Breaks old scripts"},{"id":"o2","label":"Keep","description":"Preserves old scripts"}]},
{"id":"q2","header":"Publish","question":"Publish the result?","input":"boolean","default":{"picks":["o2"]},"isOther":false,"isSecret":false,"multiSelect":false,"options":[{"id":"o1","label":"Publish","description":"Send to everyone"},{"id":"o2","label":"Hold","description":"Leave private"}]}]}`

func askEditorInput(input, extra string) string {
	return `{"threadId":"t1","turnId":"turn-1","itemId":"draft","isBlocking":true,"expiresAt":300000,"serverTime":1000,"questions":[{"id":"q1","header":"Draft","question":"What to keep?","isOther":false,"isSecret":false,"multiSelect":false,"input":"` + input + `","default":{},` + extra + `"options":null}]}`
}

func askKeys(t *testing.T, m model, keys ...string) model {
	t.Helper()
	for _, key := range keys {
		var msg tea.KeyPressMsg
		switch key {
		case "clear":
			msg = press('u', tea.ModCtrl, "")
		case "review":
			msg = press('o', tea.ModCtrl, "")
		default:
			code, ok := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown, "tab": tea.KeyTab, "space": tea.KeySpace, "backspace": tea.KeyBackspace, "left": tea.KeyLeft}[key]
			if ok {
				msg = press(code, 0, "")
			} else {
				msg = press(tea.KeyExtended, 0, key)
				if len(key) == 1 {
					msg.Code = rune(key[0])
				}
			}
		}
		m, _ = drive(t, m, msg)
	}
	return m
}

func askScreen(t *testing.T, m model, want ...string) string {
	t.Helper()
	view := m.View().Content
	assertFrame(t, strings.Split(view, "\n"), m.screen.width, m.screen.height)
	screen := ansi.Strip(view)
	assertContains(t, screen, want...)
	return screen
}

func requireAskReply(t *testing.T, answer chan requestAnswer, want string) {
	t.Helper()
	select {
	case response := <-answer:
		got, ok := response.value.(jsontext.Value)
		if !ok || response.err != nil {
			t.Fatalf("structured reply has type %T, error %v", response.value, response.err)
		}
		expected := jsontext.Value(want)
		if got.Canonicalize() != nil || expected.Canonicalize() != nil || string(got) != string(expected) {
			t.Fatalf("wrong structured answer: %s, want %s", got, expected)
		}
	default:
		t.Fatal("no structured reply")
	}
}

func TestStructuredAskFocusDefaultAndPrimaryCells(t *testing.T) {
	t.Parallel()
	input := askBatchInput(t)
	for _, width := range []int{40, 60, 80, 120} {
		m, answer := openQuestion(t, input)
		m.thread.id = "t1"
		m, _ = drive(t, m, tea.BackgroundColorMsg{Color: color.Black})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
		before := askScreen(t, m, "Storage", "1/3", "4:12", "Recommendations apply at timeout", "Choose where to keep this draft.", "1 ( ) Memory", "2 (x) Disk", "3 ( ) Other", "1-3", "Clears on exit.")
		if strings.Contains(before, "Memory  Recommended") || strings.Contains(before, "Retention") {
			t.Fatal("focus implied a recommendation or showed another question")
		}
		assertContains(t, before, "● 1 ( ) Memory", "Disk  Recommended")
		_, footer, found := strings.Cut(before, "╰─ ")
		if !found {
			t.Fatal("no primary key line")
		}
		first, _, _ := strings.Cut(footer, "\n")
		assertContains(t, first, "Enter Next")
		if width == 80 {
			assertPoint(t, m.View().Content, "Enter Next", nightFill, nightInk)
		}
		m = askKeys(t, m, "down")
		askScreen(t, m, "● 2 (x) Disk", "drafts/current.txt", "Survives a restart.")
		m = askKeys(t, m, "up", "enter")
		askScreen(t, m, "Retention", "7", "Recommended", "4:12", "Recommendations apply at timeout")
		m = askKeys(t, m, "enter", "enter")
		askScreen(t, m, "Copies", "Skip")
		m = askKeys(t, m, "s")
		askScreen(t, m, "Review", "Disk", "7", "Skipped", "Enter Submit", "4:12", "Recommendations apply at timeout")
		assertQuestionUnsent(t, answer)
		m = askKeys(t, m, "enter")
		requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"text":"7"},"q3":{}}}`)
		askScreen(t, m, "Answer sent", "4:12", "Recommendations apply at timeout")
		if row := liveRowText(m); row != "? Waiting for the server" {
			t.Fatalf("sent question at %d columns still invites a reply or lacks server status: %q", width, row)
		}
	}
}

func assertAskPrivacy(t *testing.T, m model) {
	t.Helper()
	for _, row := range m.out.entries {
		if strings.Contains(row.text, "private-note") || strings.Contains(row.text, "Storage") || strings.Contains(row.text, "Archive note") {
			t.Fatal("transcript retained private question content")
		}
	}
}

func TestStructuredAskNotesCorrectionAndPrivateReview(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, askBatchInput(t))
	m = askKeys(t, m, "1", "n", "private-note", "esc", "enter", "clear", "3.0", "enter", "2", "o", "Archive note", "esc", "1", "3", "Local", "esc", "enter")
	askScreen(t, m, "Review", "Memory", "private-note", "3.0", "Archive note", "Other: Local")
	assertQuestionUnsent(t, answer)
	m = askKeys(t, m, "up", "enter")
	askScreen(t, m, "Copies", "1 [x] Local", "2 [x] Archive")
	m = askKeys(t, m, "enter", "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o1"],"note":"private-note"},"q2":{"text":"3.0"},"q3":{"picks":["o1","o2"],"optionNotes":{"o2":"Archive note"},"other":"Local"}}}`)
	assertAskPrivacy(t, m)
	m, _ = drive(t, m, correctionWarning("other", "req-1", "answers.q3.optionNotes.o2"))
	m, _ = drive(t, m, questionRequest(answer, askBatchInput(t)))
	m = askKeys(t, m, "enter", "s", "d", "enter")
	assertQuestionUnsent(t, answer)
	askScreen(t, m, "Answer sent")
	m = askKeys(t, m, "review")
	view := m.View().Content
	if strings.Contains(view, "Storage") || strings.Contains(view, "private-note") || strings.Contains(view, "drafts/current.txt") {
		t.Fatal("generic review contains private Ask data")
	}
	m = askKeys(t, m, "esc")
	m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q3.optionNotes.o2"))
	askScreen(t, m, "Copies", "Archive note", "disallowed_control", "4:12", "Recommendations apply at timeout")
	m = askKeys(t, armModel(m), " corrected", "esc", "enter", "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o1"],"note":"private-note"},"q2":{"text":"3.0"},"q3":{"picks":["o1","o2"],"optionNotes":{"o2":"Archive note corrected"},"other":"Local"}}}`)
	m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
	m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q1.note"))
	if strings.Contains(m.View().Content, "another window") || strings.Contains(m.View().Content, "Archive note") {
		t.Fatal("resolution guessed the winner or reopened a private field")
	}
	assertAskPrivacy(t, m)
}

func TestStructuredAskUnmarkedBooleanRequiresVerdictOrSkip(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, askVerdicts)
	m = askKeys(t, m, "down", "enter")
	view := askScreen(t, m, "Remove the old format?", "1 ( ) Remove", "2 ( ) Keep", "Skip")
	if strings.Contains(view, "Other") || strings.Contains(view, "Recommended") {
		t.Fatal("unmarked boolean gained a hidden default or Other")
	}
	m = askKeys(t, m, "n")
	askScreen(t, m, "Publish the result?", "2 (x) Hold")
	m = askKeys(t, m, "a", "comment", "esc", "s")
	askScreen(t, m, "Review", "Keep", "Skipped", "comment")
	assertQuestionUnsent(t, answer)
	m = askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"note":"comment"}}}`)
	askKeys(t, m, "y", "n", "enter")
	assertQuestionUnsent(t, answer)
}

func TestStructuredAskEditorBoundariesAndDismissal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, extra, invalid, valid string }{
		{"range", `"min":-1,"max":0,`, "-1.1", "-1"},
		{"number", `"max":3,`, "1e9999", "3.00"},
		{"number", "", "01", "1e+3"},
		{"number", "", askCorrectionText(t), "1.0"},
		{"date", "", "2025-02-29", "2024-02-29"},
	} {
		m, answer := openQuestion(t, askEditorInput(tc.kind, tc.extra))
		m = askKeys(t, m, tc.invalid, "enter")
		askScreen(t, m, "What to keep?", tc.invalid)
		assertQuestionUnsent(t, answer)
		m = askKeys(t, m, "clear", tc.valid, "esc", "enter")
		askScreen(t, m, "Review", tc.valid)
		m = askKeys(t, m, "d")
		assertQuestionUnsent(t, answer)
		askScreen(t, m, "Dismiss", "Esc")
		askKeys(t, m, "esc", "enter")
		requireAskReply(t, answer, `{"answers":{"q1":{"text":"`+tc.valid+`"}}}`)
	}
	m, answer := openQuestion(t, askEditorInput("textarea", ""))
	m = askKeys(t, m, "s", "d", "n", "enter", "한字e\u0301", "backspace")
	m, _ = drive(t, m, tea.PasteMsg{Content: "\r\nend\r"})
	m = askKeys(t, m, "esc", "enter")
	askScreen(t, m, "Review", "sdn", "한字", "end")
	askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"text":"sdn\n한字\nend\n"}}}`)
	m, answer = openQuestion(t, askEditorInput("email", ""))
	m = askKeys(t, m, "typed", "esc", "esc")
	assertQuestionUnsent(t, answer)
	m = askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{}}`)
	askScreen(t, m, "Answer sent")
}

func TestStructuredAskComposerEscAndTransport(t *testing.T) {
	t.Parallel()
	answer := make(chan requestAnswer, 1)
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 12})
	m = typeKeys(t, m, "draft")
	m, _ = drive(t, m, questionRequest(answer, askEditorInput("url", "")))
	m = askKeys(t, armModel(m), "s", "d")
	askScreen(t, m, "draftsd", "Tab answer")
	m = askKeys(t, m, "tab")
	m = askKeys(t, armModel(m), "private answer", "esc")
	askScreen(t, m, "private answer", "Enter Review")
	m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
	m = askKeys(t, m, "x")
	screen := askScreen(t, m, "draftsdx")
	if strings.Contains(screen, "private answer") || strings.Contains(screen, "another window") {
		t.Fatal("close leaked a draft or invented the winner")
	}
	assertQuestionUnsent(t, answer)
	m, answer = openQuestionWith(t, new(fakeCaller), askEditorInput("text", ""))
	m = askKeys(t, m, "not for retry")
	askScreen(t, m, "not for retry")
	m = loseLink(t, m, io.EOF)
	if m.thread.state != stateDisconnected {
		t.Fatal("connection loss did not disconnect")
	}
	if strings.Contains(m.View().Content, "not for retry") {
		t.Fatal("connection loss retained an answer")
	}
	select {
	case response := <-answer:
		if response.err == nil || response.value != nil {
			t.Fatal("transport loss submitted an answer")
		}
	default:
		t.Fatal("connection loss abandoned the sender")
	}
}

func TestStructuredAskDuringReviewKeepsDraftFocus(t *testing.T) {
	t.Parallel()
	m := typeKeys(t, reviewModel(t, 80, 3), "read")
	m = askKeys(t, m, "review")
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askVerdicts))
	m = askKeys(t, armModel(m), "n")
	m, _ = drive(t, m, tea.PasteMsg{Content: "hidden"})
	if !m.View().AltScreen {
		t.Fatal("the incoming question displaced Review")
	}
	m = askKeys(t, m, "q", "y")
	assertComposerValue(t, m.input.composer, "ready")
	askScreen(t, m, "Tab answer")
	m = askKeys(t, m, "tab", "y")
	askScreen(t, m, "arming…")
	m = askKeys(t, armModel(m), "n", "enter")
	assertQuestionUnsent(t, answer)
	askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"picks":["o2"]}}}`)
}

func reviewWithIncomingVerdict(t *testing.T, caller *fakeCaller) (model, chan requestAnswer) {
	t.Helper()
	m, _ := drive(t, runningModel(caller), tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, commandDone("inspect"))
	m = typeKeys(t, m, "read")
	m = askKeys(t, m, "review")
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askVerdicts))
	if !m.View().AltScreen || m.thread.state != stateAwaitingInput {
		t.Fatal("the question must be waiting behind Review")
	}
	return armModel(m), answer
}

func TestReviewCommandExitsWithoutSteeringDraft(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		caller := new(fakeCaller)
		m, answer := reviewWithIncomingVerdict(t, caller)
		m = typeKeys(t, m, "/exit")
		m = finishQuestionExit(t, m, caller, answer)
		assertDraft(t, m, "after /exit", "read", 4)
	})
}

func TestReviewCommandEditAndEscapeRestoreSteering(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		caller := new(fakeCaller)
		m, answer := reviewWithIncomingVerdict(t, caller)
		m = typeKeys(t, m, "/exitx")
		m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
		commandMsgs(cmd)
		if m.quitting || len(caller.calls) != 0 || len(m.input.history.entries) != 0 {
			t.Fatalf("edited command quit=%t, RPCs=%v, history=%v", m.quitting, caller.calls, m.input.history.entries)
		}
		assertComposerValue(t, m.input.composer, "/exitx")
		m = askKeys(t, m, "backspace", "esc", "y")
		assertComposerValue(t, m.input.composer, "ready")
		askScreen(t, m, "Tab answer")
		assertQuestionUnsent(t, answer)
	})
}

func TestReviewCommandDoesNotChooseSteeringForIncomingQuestion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, draft string
		keys        []string
		wantDraft   string
	}{
		{"empty draft", "", []string{"esc"}, ""},
		{"existing draft", "read", []string{"esc", "y", "tab"}, "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				caller := new(fakeCaller)
				m, _ := drive(t, runningModel(caller), tea.WindowSizeMsg{Width: 80, Height: 24})
				m, _ = drive(t, m, commandDone("inspect"))
				m = typeKeys(t, m, tc.draft)
				m = askKeys(t, m, "review")
				askScreen(t, m, "Review ·")
				m = typeKeys(t, m, "/ex")
				answer := make(chan requestAnswer, 1)
				m, _ = drive(t, m, questionRequest(answer, askEditorInput("text", "")))
				askScreen(t, m, "› /ex")

				m = askKeys(t, m, tc.keys...)
				assertComposerValue(t, m.input.composer, tc.wantDraft)
				m = typeKeys(t, armModel(m), "private-note")
				m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
				commandMsgs(cmd)
				assertQuestionUnsent(t, answer)
				askScreen(t, m, "Review · 1 question", "private-note", "Enter Submit")

				m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
				commandMsgs(cmd)
				if len(caller.calls) != 0 || len(m.input.history.entries) != 0 {
					t.Fatalf("private answer escaped: RPCs=%v, history=%v", caller.calls, m.input.history.entries)
				}
				assertAskPrivacy(t, m)
				requireAskReply(t, answer, `{"answers":{"q1":{"text":"private-note"}}}`)
			})
		})
	}
}

func TestPanelCommandDoesNotMatchTransientText(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := new(keywordRecorder)
		run := startRecordedWith(client, 80, new(recordedOutput))
		defer run.stop()
		typeBurst(run, "read")
		run.send(press(tea.KeyLeft, 0, ""))
		run.send(press('q', tea.ModAlt, ""))
		typeBurst(run, "/help")
		pause(time.Second)
		expectMatches(t, client, "while editing a panel command")
		run.send(press(tea.KeyEscape, 0, ""))
		pause(time.Second)
		expectMatches(t, client, "after restoring the unchanged draft")
		typeBurst(run, "x")
		pause(time.Second)
		expectMatches(t, client, "after editing at the restored caret", keywordMatchParams{Text: "reaxd", Kind: "prompt"})
	})
}

func TestQuestionExitUsesActiveInput(t *testing.T) {
	t.Parallel()
	paste := []tea.Msg{tea.PasteStartMsg{}, tea.PasteMsg{Content: "/exit"}, tea.PasteEndMsg{}}
	for _, tc := range []struct {
		name, input, typed string
		events             []tea.Msg
	}{
		{"structured paste", askEditorInput("text", ""), "", paste},
		{"structured edit", askEditorInput("text", ""), "/exitt", []tea.Msg{press(tea.KeyBackspace, 0, "")}},
		{"structured choices", askVerdicts, "/exit", nil},
		{"basic paste", freeTextQuestion("basic"), "", paste},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				caller := new(fakeCaller)
				m, _ := drive(t, runningModel(caller), tea.WindowSizeMsg{Width: 80, Height: 24})
				answer := make(chan requestAnswer, 1)
				m, _ = drive(t, m, questionRequest(answer, tc.input))
				m = typeKeys(t, armModel(m), tc.typed)
				for _, event := range tc.events {
					m, _ = drive(t, m, event)
				}
				finishQuestionExit(t, m, caller, answer)
			})
		})
	}
}

func finishQuestionExit(t *testing.T, m model, caller *fakeCaller, answer chan requestAnswer) model {
	t.Helper()
	m, cmd := updateWithCommand(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting {
		t.Fatal("Enter on /exit did not start a graceful quit")
	}
	m = rawUpdate(t, m, dockQueryTimeoutMsg{query: m.anchorState().query})
	m, quit := finishRows(t, m, cmd, quitReturned)
	if !quit || len(caller.calls) != 0 || len(m.input.history.entries) != 0 {
		t.Fatalf("quit=%t, RPCs=%v, history=%v", quit, caller.calls, m.input.history.entries)
	}
	assertQuestionUnsent(t, answer)
	return m
}

func TestReviewCommandKeepsQuestionEditorsSeparate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, input string
	}{
		{"structured", askEditorInput("text", "")},
		{"basic", freeTextQuestion("basic")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, _ := drive(t, runningModel(new(fakeCaller)), tea.WindowSizeMsg{Width: 80, Height: 24})
			m = typeKeys(t, m, "read")
			m = askKeys(t, m, "left")
			answer := make(chan requestAnswer, 1)
			m, _ = drive(t, m, questionRequest(answer, tc.input))
			if tc.name == "structured" {
				m = askKeys(t, m, "tab")
			}
			m = typeKeys(t, armModel(m), "/exit")
			m = askKeys(t, m, "review", "enter")
			if !m.View().AltScreen || m.quitting {
				t.Fatal("Review activated the hidden answer")
			}
			m, _ = drive(t, m, tea.PasteMsg{Content: "hidden"})
			m = typeKeys(t, m, "/ex")
			m, _ = drive(t, m, tea.PasteStartMsg{})
			m, _ = drive(t, m, tea.PasteMsg{Content: "itx"})
			m, _ = drive(t, m, tea.PasteEndMsg{})
			askScreen(t, m, "› /exitx")
			m = askKeys(t, m, "enter", "esc")
			if m.quitting {
				t.Fatal("Enter used the hidden /exit instead of the edited command")
			}
			assertQuestionUnsent(t, answer)
			assertDraft(t, m, "after Esc", "read", 3)
			m = askKeys(t, armModel(m), "x")
			if tc.name == "basic" {
				assertTypedAnswerSent(t, m, answer, "/exitx")
				return
			}
			askKeys(t, m, "enter", "enter")
			requireAskReply(t, answer, `{"answers":{"q1":{"text":"/exitx"}}}`)
		})
	}
}

func TestStructuredAskReviewCannotActivateHiddenExit(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, askEditorInput("text", ""))
	m = typeKeys(t, m, "/exit")
	m = askKeys(t, m, "review", "enter")
	if !m.View().AltScreen {
		t.Fatal("Enter acted on the hidden question field")
	}
	m = askKeys(t, m, "q", "x", "enter")
	assertQuestionUnsent(t, answer)
	askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"text":"/exitx"}}}`)
}

func TestStructuredAskSteersCurrentTurnWithoutAnswering(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := armModel(readyModel(t, caller))
	m = notifyTurn(t, m, "turn/started", "inProgress")
	m = typeText(t, m, "  check first  ")
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askEditorInput("text", "")))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "steering Enter sent nothing")
	assertSteerSent(t, caller, "  check first  ", "turn-1")
	assertComposerValue(t, m.input.composer, "")
	if m.thread.state != stateAwaitingInput {
		t.Fatalf("steering changed the waiting turn to %q", m.thread.state)
	}
	askScreen(t, m, "Draft", "Answer: ", "Enter Review")
	assertQuestionUnsent(t, answer)
}

func TestStructuredAskRejectedSteerKeepsEditableDraft(t *testing.T) {
	t.Parallel()
	caller := new(refusedSteers)
	m := armModel(readyModel(t, caller))
	m = typeText(t, m, "check")
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askEditorInput("text", "")))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, cmd, "steering Enter sent nothing")
	assertSteerSent(t, &caller.fakeCaller, "check", "turn-1")
	if m.thread.state != stateAwaitingInput {
		t.Fatalf("rejected steering changed the waiting turn to %q", m.thread.state)
	}
	askScreen(t, m, "Draft", "Tab answer", "check")
	m = askKeys(t, m, "x", "tab")
	assertComposerValue(t, m.input.composer, "checkx")
	askScreen(t, m, "arming…")
	assertQuestionUnsent(t, answer)
	m = askKeys(t, armModel(m), "private-note", "enter", "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"text":"private-note"}}}`)
	assertAskPrivacy(t, m)
}

func beginAskSteer(t *testing.T, m model, input string) (model, tea.Cmd, chan requestAnswer) {
	t.Helper()
	m = typeText(t, m, "public")
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, input))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	assertComposerValue(t, m.input.composer, "")
	return m, cmd, answer
}

func TestStructuredAskRejectedSteerRestoresDraftAfterIgnoredInput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		armed  bool
		events []tea.Msg
	}{
		{"blocked Enter", false, []tea.Msg{press(tea.KeyEnter, 0, "")}},
		{"blocked Space", false, []tea.Msg{press(tea.KeySpace, 0, "")}},
		{"unbound letter", true, []tea.Msg{press('x', 0, "x")}},
		{"missing option", true, []tea.Msg{press('9', 0, "9")}},
		{"first page left", true, []tea.Msg{press(tea.KeyLeft, 0, "")}},
		{"above first line", true, []tea.Msg{press(tea.KeyPgUp, 0, "")}},
		{"below fitting page", true, []tea.Msg{press(tea.KeyPgDown, 0, "")}},
		{"tiny layout", true, []tea.Msg{tea.WindowSizeMsg{Width: 80, Height: 3}, press('y', 0, "y"), tea.WindowSizeMsg{Width: 80, Height: 24}}},
		{"discarded paste", true, []tea.Msg{tea.PasteMsg{Content: "not an answer"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			caller := new(refusedSteers)
			m, cmd, answer := beginAskSteer(t, armModel(readyModel(t, caller)), askVerdicts)
			if tc.armed {
				m = armModel(m)
			}
			for _, event := range tc.events {
				m, _ = drive(t, m, event)
			}
			m = runCommand(t, m, cmd, "missing steer")
			assertSteerSent(t, &caller.fakeCaller, "public", "turn-1")
			m = askKeys(t, m, "x", "tab")
			assertComposerValue(t, m.input.composer, "publicx")
			assertQuestionUnsent(t, answer)
			askKeys(t, armModel(m), "y", "enter", "enter")
			requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o1"]},"q2":{"picks":["o2"]}}}`)
		})
	}
}

func TestStructuredAskRejectedSteerKeepsDisarmedMouseFocus(t *testing.T) {
	t.Parallel()
	m, cmd, answer := beginAskSteer(t, armModel(readyModel(t, new(refusedSteers))), askVerdicts)
	m.mouseEnabled = true
	m, _ = drive(t, m, clickText(t, m, "2 ( ) Keep"))
	askScreen(t, m, "● 2 ( ) Keep", "arming…")
	m = runCommand(t, m, cmd, "missing steer")
	m = askKeys(t, armModel(m), "space", "enter", "enter")
	assertComposerValue(t, m.input.composer, "public")
	assertQuestionUnsent(t, answer)
	askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"picks":["o2"]}}}`)
}

func TestStructuredAskRejectedSteerKeepsChoiceInteraction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		key  tea.KeyPressMsg
		next []string
	}{
		{"selection", press('2', 0, "2"), nil},
		{"focus", press(tea.KeyDown, 0, ""), []string{"space"}},
		{"note editor", press('a', 0, "a"), []string{"esc", "2"}},
		{"preview", press('p', 0, "p"), []string{"esc", "2"}},
		{"scroll", press(tea.KeyPgDown, 0, ""), []string{"2"}},
		{"missing answer", press(tea.KeyEnter, 0, ""), []string{"2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, cmd, answer := beginAskSteer(t, readyModel(t, new(refusedSteers)), askVerdicts)
			m, _ = drive(t, armModel(m), tea.WindowSizeMsg{Width: 40, Height: 6})
			m, _ = drive(t, m, tc.key)
			m = runCommand(t, m, cmd, "missing steer")
			m = askKeys(t, m, tc.next...)
			assertComposerValue(t, m.input.composer, "public")
			m = askKeys(t, m, "enter", "enter")
			assertQuestionUnsent(t, answer)
			askKeys(t, m, "enter")
			requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"picks":["o2"]}}}`)
		})
	}
}

func TestStructuredAskRejectedSteerKeepsRefusedEditPrivate(t *testing.T) {
	t.Parallel()
	m, cmd, answer := beginAskSteer(t, readyModel(t, new(refusedSteers)), askEditorInput("text", ""))
	m, _ = drive(t, m, tea.PasteMsg{Content: "\x00"})
	m = runCommand(t, m, cmd, "missing steer")
	askScreen(t, m, "Edit refused", "disallowed_control")
	m = askKeys(t, m, "n")
	assertComposerValue(t, m.input.composer, "public")
	askKeys(t, armModel(m), "enter", "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"text":"n"}}}`)
}

func TestStructuredAskRejectedSteerKeepsPrivateEditor(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]tea.Msg{
		"IME":   press(tea.KeyExtended, 0, "한글"),
		"paste": tea.PasteMsg{Content: "한글"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			caller := new(refusedSteers)
			m, cmd, answer := beginAskSteer(t, readyModel(t, caller), askEditorInput("text", ""))
			m, _ = drive(t, m, edit)
			m = runCommand(t, m, cmd, "missing steer")
			assertSteerSent(t, &caller.fakeCaller, "public", "turn-1")
			m = askKeys(t, m, "n")
			assertComposerValue(t, m.input.composer, "public")
			askScreen(t, m, "Answer: 한글n")
			m = askKeys(t, armModel(m), "enter")
			askScreen(t, m, "Review", "한글n", "Enter Submit")
			assertQuestionUnsent(t, answer)
			askKeys(t, m, "enter")
			requireAskReply(t, answer, `{"answers":{"q1":{"text":"한글n"}}}`)
		})
	}
}

func TestStructuredAskRejectedSteerKeepsChangedPage(t *testing.T) {
	t.Parallel()
	m, cmd, answer := beginAskSteer(t, readyModel(t, new(refusedSteers)), askVerdicts)
	m = askKeys(t, armModel(m), "n")
	askScreen(t, m, "Publish the result?")
	m = runCommand(t, m, cmd, "missing steer")
	m = askKeys(t, m, "y")
	assertComposerValue(t, m.input.composer, "public")
	askScreen(t, m, "Review", "Keep", "Publish", "Enter Submit")
	assertQuestionUnsent(t, answer)
	askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"picks":["o1"]}}}`)
}

func TestStructuredAskRejectedSteerDoesNotFollowAnotherRequest(t *testing.T) {
	t.Parallel()
	input := askEditorInput("text", "")
	m, cmd, first := beginAskSteer(t, readyModel(t, new(refusedSteers)), input)
	next := make(chan requestAnswer, 1)
	offer := questionRequest(next, input)
	offer.requestID = "req-2"
	m, _ = drive(t, m, offer)
	m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
	m = runCommand(t, m, cmd, "missing steer")
	m = askKeys(t, m, "private-note")
	assertComposerValue(t, m.input.composer, "public")
	askScreen(t, m, "Answer: private-note")
	assertQuestionUnsent(t, first)
	assertQuestionUnsent(t, next)
}

func TestStructuredAskRejectedSteerDoesNotFocusAnotherTurn(t *testing.T) {
	t.Parallel()
	caller := new(refusedSteers)
	m := notifyTurn(t, readyModel(t, caller), "turn/started", "inProgress")
	offer := strings.Replace(askEditorInput("text", ""), `"turn-1"`, `"turn-2"`, 1)
	m, cmd, answer := beginAskSteer(t, m, offer)
	m = runCommand(t, m, cmd, "missing steer")
	assertSteerSent(t, &caller.fakeCaller, "public", "turn-1")
	m = askKeys(t, m, "private-note")
	assertComposerValue(t, m.input.composer, "public")
	askScreen(t, m, "Answer: private-note")
	assertQuestionUnsent(t, answer)
}

func TestStructuredAskRejectedSteerAtDeadlineKeepsEditsLocal(t *testing.T) {
	t.Parallel()
	now := time.Unix(2_000_000_000, 0)
	m := readyModel(t, new(refusedSteers))
	m.conn.clock = func() time.Time { return now }
	m, cmd, answer := beginAskSteer(t, m, askEditorInput("text", ""))
	now = now.Add(299 * time.Second)
	m = runCommand(t, m, cmd, "missing steer")
	m = askKeys(t, m, "private-note")
	assertComposerValue(t, m.input.composer, "public")
	askScreen(t, m, "Answer: private-note")
	assertAskWaiting(t, m)
	assertQuestionUnsent(t, answer)
}

func TestWaitingInputRequiresBoundSteer(t *testing.T) {
	t.Parallel()
	waiting := newNotification("thread/status/changed", []byte(`{"threadId":"t1","seq":10,"status":{"type":"active","activeFlags":["waitingOnUserInput"]}}`))
	for name, offer := range map[string]string{
		"status only":     "",
		"unrelated offer": strings.Replace(askEditorInput("text", ""), `"t1"`, `"t2"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			caller := new(fakeCaller)
			m, _ := drive(t, readyModel(t, caller), waiting)
			m = typeText(t, m, "check first")
			answer := make(chan requestAnswer, 1)
			if offer != "" {
				m, _ = drive(t, m, questionRequest(answer, offer))
			}
			m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
			m = runResults(t, m, cmd)
			if len(caller.calls) != 0 || m.thread.state != stateAwaitingInput {
				t.Fatalf("unknown turn: calls = %#v, state = %q", caller.calls, m.thread.state)
			}
			assertComposerValue(t, m.input.composer, "check first")
			m = rawUpdate(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"current-turn","items":[],"status":"inProgress"}}`)))
			m, _ = drive(t, m, waiting)
			m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
			m = runCommand(t, m, cmd, "tracked turn did not receive the draft")
			assertSteerSent(t, caller, "check first", "current-turn")
			assertComposerValue(t, m.input.composer, "")
			assertQuestionUnsent(t, answer)
		})
	}
}

func TestStructuredAskExpiredSteeringKeepsDraftLocal(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	now := time.Unix(2_000_000_000, 0)
	m := readyModel(t, caller)
	m.conn.clock = func() time.Time { return now }
	m = typeText(t, m, "check first")
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askEditorInput("text", "")))
	now = now.Add(299 * time.Second)
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runResults(t, m, cmd)
	assertComposerValue(t, m.input.composer, "check first")
	if len(caller.calls) != 0 {
		t.Fatalf("expired card dispatched a draft: %v", caller.calls)
	}
	assertAskWaiting(t, m)
	assertQuestionUnsent(t, answer)
}

func TestStructuredAskShortErrorsKeepActionAndDeadline(t *testing.T) {
	t.Parallel()
	for _, height := range []int{4, 5, 6, 8} {
		now := time.Unix(2_000_000_000, 0)
		m := timedAskModel(t, &now)
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: height})
		answer := make(chan requestAnswer, 1)
		m, _ = drive(t, m, questionRequest(answer, askEditorInput("date", "")))
		now = now.Add(time.Second)
		m = askKeys(t, m, "2025-02-29", "enter")
		askScreen(t, m, "2025-02-29", "YYYY-MM-DD", "Enter Review", "4:58 left")
		m, _ = drive(t, m, tea.PasteMsg{Content: "\x00"})
		askScreen(t, m, "2025-02-29", "disallowed_control", "Enter Review", "4:58 left")
		assertQuestionUnsent(t, answer)
		m = askKeys(t, m, "clear", "2024-02-29", "enter", "enter")
		requireAskReply(t, answer, `{"answers":{"q1":{"text":"2024-02-29"}}}`)
		now = now.Add(time.Second)
		m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q1.text"))
		askScreen(t, m, "2024-02-29", "disallowed_control", "arming…", "4:57 left")
		now = now.Add(time.Second)
		askScreen(t, m, "disallowed_control", "Enter Review", "4:56 left")
		assertNoEntry(t, m, "disallowed_control")
		assertNoEntry(t, m, "2024-02-29")
		now = now.Add(296 * time.Second)
		m = askKeys(t, m, "enter", "enter")
		assertAskWaiting(t, m)
		assertQuestionUnsent(t, answer)
	}
}

func TestStructuredAskShortDockKeepsFocusAndPreview(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, askBatchInput(t))
	for _, height := range []int{6, 8, 12} {
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: height})
		askScreen(t, m, "Storage", "4:12", "Recommendations apply at timeout", "1 ( ) Memory", "Enter Next")
		m = askKeys(t, m, "down")
		askScreen(t, m, "2 (x) Disk")
		m = askKeys(t, m, "p", "down", "down", "down")
		askScreen(t, m, "Preview", "drafts/current.txt")
		m = askKeys(t, m, "esc", "up")
	}
	assertQuestionUnsent(t, answer)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 6})
	m = askKeys(t, m, "esc")
	requireAskReply(t, answer, `{"answers":{}}`)
	sent := askScreen(t, m, "Answer sent", "4:12")
	if strings.Count(sent, "Recommendations apply at timeout") != 1 {
		t.Fatal("short sent card lost or repeated the timeout consequence")
	}
}

func TestStructuredAskSkipIsNotDismissAndOtherIsNotAChoice(t *testing.T) {
	t.Parallel()
	m, answer := openQuestion(t, askBatchInput(t))
	m = askKeys(t, m, "3", "Disk", "esc", "3", "clear", "esc", "enter")
	askScreen(t, m, "Storage", "Answer or Skip")
	m = askKeys(t, m, "s", "esc", "s", "s")
	assertQuestionUnsent(t, answer)
	m = askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{},"q2":{},"q3":{}}}`)
	askScreen(t, m, "Answer sent")
}

func TestStructuredAskQueueClockDisarmAndHostOnlyTimeout(t *testing.T) {
	t.Parallel()
	now := time.Date(2040, 1, 1, 12, 0, 0, 0, time.UTC)
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return now }
	m.thread.id = "t1"
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 60, Height: 24})
	first, answer := make(chan requestAnswer, 1), make(chan requestAnswer, 1)
	m, _ = drive(t, m, queuedApproval("host", "script", first))
	m, _ = drive(t, m, questionRequest(answer, askBatchInput(t)))
	now = now.Add(72 * time.Second)
	askScreen(t, m, "Approval", "queued", "3:00")
	m = askKeys(t, m, "n", "1", "enter", "s", "d", "enter")
	assertApprovalDecision(t, first, "decline")
	unarmed := askScreen(t, m, "Storage", "3:00", "2 (x) Disk")
	if strings.Contains(unarmed, "Dismiss question") {
		t.Fatal("disarmed confirmation opened")
	}
	assertNoPointFill(t, m.View().Content, nightFill)
	now = now.Add(1 * time.Second)
	m = askKeys(t, m, "enter", "enter", "s", "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"picks":["o2"]},"q2":{"text":"7"},"q3":{}}}`)
	now = now.Add(29 * time.Second)
	m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q2.text"))
	askScreen(t, m, "Retention", "2:30", "7", "disallowed_control", "Recommendations apply at timeout")
	now = now.Add(151 * time.Second)
	m = askKeys(t, m, "clear", "25")
	askScreen(t, m, "Retention", "0:00", "25")
	assertQuestionUnsent(t, answer)
	m, _ = drive(t, m, requestResolved("t1", "req-1", "timedOut"))
	if strings.Contains(m.View().Content, "Retention") || len(questionEntries(m, "Retention")) != 0 {
		t.Fatal("timeout retained a private question")
	}
	assertQuestionUnsent(t, answer)
}

func timedAskModel(t *testing.T, now *time.Time) model {
	t.Helper()
	m := newTestModel(nil, Options{})
	m.conn.clock = func() time.Time { return *now }
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func assertAskWaiting(t *testing.T, m model) {
	t.Helper()
	screen := askScreen(t, m, "0:00", "Waiting for the host")
	for _, stale := range []string{"Submit", "Dismiss", "Answer sent", "Question timed out", "Waiting for your answer", "needs an answer", "Click again to confirm", "Recommendations apply at timeout"} {
		if strings.Contains(screen, stale) {
			t.Fatalf("waiting card still shows %q:\n%s", stale, screen)
		}
	}
}

func TestStructuredAskDeadlineRejectsSubmitAndDismissal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare []string
		hint    string
		key     string
	}{
		{"review", []string{"n", "enter"}, "Enter Submit", "enter"},
		{"confirm", []string{"1", "d"}, "Enter Dismiss", "enter"},
		{"escape", nil, "Remove the old format?", "esc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			now := time.Unix(2_000_000_000, 0)
			m := timedAskModel(t, &now)
			answer := make(chan requestAnswer, 1)
			offer := questionRequest(answer, askVerdicts)
			offer.receivedAt = now.Add(-298 * time.Second)
			m, _ = drive(t, m, offer)
			now = now.Add(time.Second - time.Nanosecond)
			m = askKeys(t, m, tc.prepare...)
			askScreen(t, m, "0:01", tc.hint)
			assertQuestionUnsent(t, answer)

			replay := make(chan requestAnswer, 1)
			m, _ = drive(t, m, questionRequest(replay, askVerdicts))
			now = now.Add(time.Nanosecond)
			m = askKeys(t, m, tc.key)
			assertQuestionUnsent(t, answer)
			assertQuestionUnsent(t, replay)
			assertAskWaiting(t, m)
			if row := liveRowText(m); row != "? Waiting for the host" {
				t.Fatalf("expired question needs one host wait, got %q", row)
			}

			now = now.Add(time.Second)
			m = askKeys(t, m, tc.key, "d", "enter", "esc")
			assertQuestionUnsent(t, replay)
			assertAskWaiting(t, m)
			m, _ = drive(t, m, requestResolved("t1", "req-1", "answered"))
			askScreen(t, m, "Question answered")
			assertQuestionUnsent(t, replay)
		})
	}
}

func TestStructuredAskDeadlineKeepsLateCorrectionLocal(t *testing.T) {
	t.Parallel()
	now := time.Unix(2_000_000_000, 0)
	m := timedAskModel(t, &now)
	answer := make(chan requestAnswer, 1)
	m, _ = drive(t, m, questionRequest(answer, askEditorInput("text", "")))
	now = now.Add(299*time.Second - time.Nanosecond)
	m = askKeys(t, m, "private-note", "enter")
	askScreen(t, m, "0:01", "Enter Submit")
	assertQuestionUnsent(t, answer)
	m = askKeys(t, m, "enter")
	requireAskReply(t, answer, `{"answers":{"q1":{"text":"private-note"}}}`)

	now = now.Add(time.Nanosecond)
	askScreen(t, m, "0:00", "Answer sent", "Waiting for the host")
	m, _ = drive(t, m, correctionWarning("t1", "req-1", "answers.q1.text"))
	assertAskWaiting(t, m)
	askScreen(t, m, "private-note", "disallowed_control")
	now = now.Add(time.Second)
	m = askKeys(t, m, " corrected", "enter", "enter", "d", "enter")
	assertQuestionUnsent(t, answer)
	assertAskWaiting(t, m)
	askScreen(t, m, "private-note corrected")
	m, _ = drive(t, m, requestResolved("t1", "req-1", "timedOut"))
	askScreen(t, m, "Question timed out")
	assertAskPrivacy(t, m)
	assertQuestionUnsent(t, answer)
}

func TestStructuredAskDeadlineDisarmsMouseAndShortDock(t *testing.T) {
	t.Parallel()
	now := time.Unix(2_000_000_000, 0)
	m := timedAskModel(t, &now)
	m.mouseEnabled = true
	first, answer := make(chan requestAnswer, 1), make(chan requestAnswer, 1)
	m, _ = drive(t, m, queuedApproval("host", "script", first))
	m, _ = drive(t, m, questionRequest(answer, askVerdicts))
	now = now.Add(298 * time.Second)
	click := clickText(t, m, "y accept")
	m, _ = drive(t, m, click)
	askScreen(t, m, "Click again to confirm")
	m, _ = drive(t, m, requestResolved("t1", "host", "answered"))
	option := clickText(t, m, "2 ( ) Keep")
	now = now.Add(time.Second)
	assertAskWaiting(t, m)
	m, _ = drive(t, m, click)
	m, _ = drive(t, m, option)
	m = askKeys(t, m, "enter", "enter", "enter")
	askScreen(t, m, "2 ( ) Keep")
	assertQuestionUnsent(t, first)
	assertQuestionUnsent(t, answer)

	for _, height := range []int{4, 5, 6, 8} {
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: height})
		assertAskWaiting(t, m)
	}
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 40, Height: 6})
	assertContains(t, liveRowText(m), "Waiting for the host")
}
