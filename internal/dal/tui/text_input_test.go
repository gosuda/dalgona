package tui

import (
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestComposerSendsTheExactDraftAndRefusesABlankOne(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m = typeText(t, m, " \u3000 ")
	if _, command := drive(t, m, press(tea.KeyEnter, 0, "")); command != nil || len(caller.calls) != 0 {
		t.Fatalf("a blank draft sent %#v", caller.calls)
	}
	m.input.composer.SetValue("")
	m = typeText(t, m, "  hi \u3000")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, command, "Enter did not send the prompt")
	assertTurnStartText(t, caller, "  hi \u3000")
	if got := historyTexts(m); len(got) != 1 || got[0] != "  hi \u3000" {
		t.Fatalf("history = %q, want the exact prompt", got)
	}
}

func TestSteerAndFollowUpKeepTheExactDraft(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id, m.thread.turnID = "t1", "turn-1"
	m.setState(stateRunning)
	m = typeText(t, m, " later ")
	m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
	if len(m.queue) != 1 || m.queue[0].text != " later " {
		t.Fatalf("queue = %#v, want the exact follow-up", m.queue)
	}
	m = typeText(t, m, "  more\u00a0")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	runCommand(t, m, command, "Enter did not steer the turn")
	assertLastCallText(t, caller, 1, "turn/steer", "  more\u00a0")
}

func TestShellCommandKeepsItsExactText(t *testing.T) {
	t.Parallel()
	caller := &shellCaller{result: rpc.CommandExecResponse{Stdout: "hi\n"}}
	m := newTestModel(caller, Options{Cwd: "/work"})
	shellSubmit(t, shellType(t, m, "!  echo hi  "))
	calls := shellCalls(caller)
	if len(calls) != 1 || !strings.Contains(calls[0], `"command":["sh","-c","  echo hi  "]`) {
		t.Fatalf("command/exec calls = %v, want the command with its spaces", calls)
	}
}

func TestPrivateUseTextIsTextAndNeverAChip(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.thread.id = "t1"
	text := "\U000F0000\U000F0001x\ue000\U0010FFFD\ufffc"
	m, _ = drive(t, m, tea.PasteMsg{Content: text})
	if len(m.input.composer.chips) != 0 || m.input.composer.Expanded() != text {
		t.Fatalf("draft = %q with %d chips, want the pasted scalars as text", m.input.composer.Expanded(), len(m.input.composer.chips))
	}
	pasted := pasteLines(11) + "\n" + text
	m, _ = drive(t, m, tea.PasteMsg{Content: pasted})
	if len(m.input.composer.chips) != 1 || m.input.composer.Expanded() != text+pasted {
		t.Fatalf("draft = %q with %d chips, want the text and one chip", m.input.composer.Expanded(), len(m.input.composer.chips))
	}
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	runCommand(t, m, command, "Enter did not send the prompt")
	assertTurnStartText(t, caller, text+pasted)
}

func TestQuestionLabelsStayDistinctAndSendTheirSource(t *testing.T) {
	t.Parallel()
	data := `{"threadId":"t1","turnId":"turn-1","itemId":"call-q","isBlocking":true,"questions":[` +
		`{"id":"q1","header":"Pick","question":"Which?","isOther":false,"isSecret":false,"multiSelect":false,` +
		`"options":[{"label":"Yes","description":""},{"label":"Yes\u200b","description":""},{"label":"\u001b[1mBold","description":""}]}]}`
	for key, want := range map[rune]string{'2': "Yes\u200b", '3': "\x1b[1mBold"} {
		m, answer := openQuestion(t, data)
		view := strings.Join(m.questionLines(60, 13), "\n")
		for _, shown := range []string{"1. Yes", "2. Yes<U+200B>", "3. Bold"} {
			assertContains(t, stripANSI(view), shown)
		}
		if strings.Contains(view, "Recommended") || strings.Contains(view, "\x1b[1mBold") || strings.Contains(view, "\u200b") {
			t.Fatalf("view kept a hidden difference raw: %q", view)
		}
		m, _ = drive(t, m, press(key, 0, string(key)))
		drive(t, m, press(tea.KeyEnter, 0, ""))
		got := (<-answer).value.(rpc.ToolRequestUserInputResponse).Answers["q1"].Answers
		if len(got) != 1 || got[0] != want {
			t.Fatalf("row %c sent %q, want the offered label %q", key, got, want)
		}
	}
}

func TestAPIKeyIsSentExactlyAndABlankKeyIsRefused(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openLoginPanel(t, caller, "openai")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = typeText(t, m, "\u3000 ")
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if command != nil || m.login.err != "Enter the API key." {
		t.Fatalf("blank key gave command %v and error %q", command != nil, m.login.err)
	}
	m = typeText(t, m, "sk-1 ")
	m, command = drive(t, m, press(tea.KeyEnter, 0, ""))
	runPickCommand(t, m, command)
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.AuthSubmitParams)
	if last.method != rpc.MethodAuthSubmit || !ok || params.Response != (rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: "\u3000 sk-1 "}) {
		t.Fatalf("last call = %s %#v, want the key exactly as typed", last.method, last.params)
	}
}

func TestHistoryRowCutsAtAClusterAndShowsControls(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", historyLabelBytes-1) + "e\u0301z"
	if got := historyLabel(long); got != strings.Repeat("a", historyLabelBytes-1) {
		t.Fatalf("history row of %d bytes ends with %q, want the cut before the cluster", len(got), got[len(got)-3:])
	}
	if got, want := historyLabel(" a\x1b]0;x\x07b\u202e \u3000 c\n"), "ab<U+202E> c"; got != want {
		t.Fatalf("history row = %q, want %q", got, want)
	}
}

type questionLoop struct {
	handler *programHandler
	answers chan requestAnswer
}

func (questionLoop) Notification(string, jsontext.Value) {}

func (l questionLoop) Request(ctx context.Context, _ string, _ jsontext.Value) (any, error) {
	return l.handler.answerQuestion(ctx, l.answers)
}

func answerOf(text string) requestAnswer {
	return requestAnswer{value: rpc.ToolRequestUserInputResponse{Answers: map[string]rpc.ToolRequestUserInputAnswer{"q1": {Answers: []string{text}}}}}
}

func closeConns(t *testing.T, conns ...*rpc.Conn) {
	t.Helper()
	for _, c := range conns {
		if err := c.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	}
}

func refuseBad(checked *[]string) rpc.ResponseCheck {
	return func(result jsontext.Value) error {
		var got rpc.ToolRequestUserInputResponse
		if err := json.Unmarshal(result, &got); err != nil {
			return err
		}
		*checked = append(*checked, got.Answers["q1"].Answers[0])
		if got.Answers["q1"].Answers[0] == "bad" {
			return errors.New("refused")
		}
		return nil
	}
}

func TestQuestionAnswerLoopSendsACorrectionOnTheSameRequest(t *testing.T) {
	t.Parallel()
	hostEnd, clientEnd := net.Pipe()
	loop := questionLoop{handler: &programHandler{done: make(chan struct{})}, answers: make(chan requestAnswer, 1)}
	client := rpc.Dial(t.Context(), clientEnd, loop)
	host := rpc.NewConn(t.Context(), hostEnd, nil)
	t.Cleanup(func() { closeConns(t, client, host) })
	var checked []string
	check := refuseBad(&checked)
	done := make(chan error, 1)
	var result rpc.ToolRequestUserInputResponse
	go func() {
		call := rpc.CheckedCall{Method: "item/tool/requestUserInput", Params: map[string]any{}, Check: check}
		done <- host.CallIDChecked(t.Context(), "req-1", call, &result)
	}()
	loop.answers <- answerOf("bad")
	loop.answers <- answerOf("good")
	select {
	case err := <-done:
		if err != nil || !reflect.DeepEqual(checked, []string{"bad", "good"}) || result.Answers["q1"].Answers[0] != "good" {
			t.Fatalf("call = %v after checks %q with result %+v, want the correction accepted", err, checked, result)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the correction never reached the host; checks %q", checked)
	}
}

func TestQuestionRefusesAnOfferedLabelThatFailsTheTextCheck(t *testing.T) {
	t.Parallel()
	data := `{"threadId":"t1","turnId":"turn-1","itemId":"call-q","isBlocking":true,"questions":[` +
		`{"id":"q1","header":"Pick","question":"Which?","isOther":false,"isSecret":false,"multiSelect":false,` +
		`"options":[{"label":"a\u0000b","description":""},{"label":"No","description":""}]}]}`
	answer := make(chan requestAnswer, 1)
	m, _ := drive(t, newTestModel(nil, Options{}), questionRequest(answer, data))
	if len(m.approvals) != 0 || !m.noticeError || !strings.Contains(m.notice, "NUL") {
		t.Fatalf("invalid offer produced %d cards, notice %q", len(m.approvals), m.notice)
	}
	select {
	case response := <-answer:
		if response.value != nil || response.err == nil || !strings.Contains(response.err.Error(), "NUL") {
			t.Fatalf("NUL offer returned an answer instead of a refusal: %#v", response)
		}
	default:
		t.Fatal("NUL offer left the request pending")
	}
	assertQuestionUnsent(t, answer)
}

const inputCorpusPath = "../../../docs/dal/spec/input-text-cases.json"

type corpusVector struct {
	ID                 string `json:"id"`
	Text               string `json:"text"`
	GraphemeBoundaries []int  `json:"graphemeBoundaries"`
	Policy             string `json:"policy"`
}

type corpusInvalid struct {
	ID       string `json:"id"`
	Encoding string `json:"encoding"`
	Input    string `json:"input"`
}

type inputCorpus struct {
	Vectors          []corpusVector  `json:"vectors"`
	InvalidEncodings []corpusInvalid `json:"invalidEncodings"`
}

func loadInputCorpus(t *testing.T) inputCorpus {
	t.Helper()
	data, err := os.ReadFile(inputCorpusPath)
	if err != nil {
		t.Fatalf("read %s: %v", inputCorpusPath, err)
	}
	var corpus inputCorpus
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatalf("decode %s: %v", inputCorpusPath, err)
	}
	if len(corpus.Vectors) != 36 || len(corpus.InvalidEncodings) != 9 {
		t.Fatalf("corpus holds %d vectors and %d invalid encodings, want 36 and 9", len(corpus.Vectors), len(corpus.InvalidEncodings))
	}
	return corpus
}

func corpusModel(t *testing.T) (model, *fakeCaller) {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.thread.id = "t1"
	return m, caller
}

func pastedCorpusDraft(t *testing.T, text string) (model, *fakeCaller) {
	t.Helper()
	m, caller := corpusModel(t)
	m, _ = drive(t, m, tea.PasteMsg{Content: text})
	if got := m.input.composer.Expanded(); got != text || len(m.input.composer.chips) != 0 {
		t.Fatalf("pasted draft = %q with %d chips, want %q as text", got, len(m.input.composer.chips), text)
	}
	return m, caller
}

func userMessageCompleted(t *testing.T, text string) notificationMsg {
	t.Helper()
	params, err := json.Marshal(rpc.ItemCompletedNotification{ThreadID: "t1", TurnID: "turn-1", Item: rpc.Item{Type: "userMessage", ID: "u1", Text: text}})
	if err != nil {
		t.Fatalf("encode item/completed: %v", err)
	}
	return newNotification("item/completed", params)
}

func TestCorpusVectorsKeepTheirScalarsInTheComposer(t *testing.T) {
	t.Parallel()
	for _, v := range loadInputCorpus(t).Vectors {
		t.Run(v.ID, func(t *testing.T) {
			t.Parallel()
			switch v.Policy {
			case "accept":
				assertCorpusTyped(t, v)
				assertCorpusDeletes(t, v)
				assertCorpusUndoRedo(t, v)
				assertCorpusSendAndRecall(t, v)
			case "multiline_adapter_lf":
				m, _ := corpusModel(t)
				m, _ = drive(t, m, tea.PasteMsg{Content: v.Text})
				if got := m.input.composer.Expanded(); got != "\n" {
					t.Fatalf("pasted draft = %q, want one line feed", got)
				}
			case "reject_disallowed_control":
				assertCorpusRefused(t, tea.PasteMsg{Content: v.Text})
			default:
				t.Fatalf("unknown policy %q", v.Policy)
			}
		})
	}
}

func assertCorpusTyped(t *testing.T, v corpusVector) {
	t.Helper()
	if strings.ContainsFunc(v.Text, unicode.IsControl) {
		return
	}
	m, _ := corpusModel(t)
	m = typeText(t, m, v.Text)
	if got := m.input.composer.Expanded(); got != v.Text {
		t.Fatalf("typed draft = %q, want %q", got, v.Text)
	}
}

func assertCorpusDeletes(t *testing.T, v corpusVector) {
	t.Helper()
	scalars := []rune(v.Text)
	bounds := v.GraphemeBoundaries
	for i := 1; i < len(bounds); i++ {
		want := string(scalars[:bounds[i-1]]) + string(scalars[bounds[i]:])
		m, _ := pastedCorpusDraft(t, v.Text)
		m.input.composer.cursor = bounds[i]
		m, _ = drive(t, m, press(tea.KeyBackspace, 0, ""))
		if got := m.input.composer.Expanded(); got != want {
			t.Fatalf("backspace at scalar %d left %q, want %q", bounds[i], got, want)
		}
		m, _ = pastedCorpusDraft(t, v.Text)
		m.input.composer.cursor = bounds[i-1]
		m, _ = drive(t, m, press(tea.KeyDelete, 0, ""))
		if got := m.input.composer.Expanded(); got != want {
			t.Fatalf("delete at scalar %d left %q, want %q", bounds[i-1], got, want)
		}
	}
}

func assertCorpusUndoRedo(t *testing.T, v corpusVector) {
	t.Helper()
	m, _ := pastedCorpusDraft(t, v.Text)
	m, _ = drive(t, m, press('_', tea.ModCtrl, ""))
	if got := m.input.composer.Expanded(); got != "" {
		t.Fatalf("undo left %q, want an empty draft", got)
	}
	m, _ = drive(t, m, press('^', tea.ModCtrl, ""))
	if got := m.input.composer.Expanded(); got != v.Text {
		t.Fatalf("redo left %q, want %q", got, v.Text)
	}
}

func assertCorpusSendAndRecall(t *testing.T, v corpusVector) {
	t.Helper()
	m, caller := pastedCorpusDraft(t, v.Text)
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if v.ID == "spaces_preserved" {
		if command != nil || len(caller.calls) != 0 || m.input.composer.Expanded() != v.Text {
			t.Fatalf("a draft of white space sent %#v and left %q", caller.calls, m.input.composer.Expanded())
		}
		return
	}
	m = runCommand(t, m, command, "Enter did not send the prompt")
	assertTurnStartText(t, caller, v.Text)
	m, _ = drive(t, m, userMessageCompleted(t, v.Text))
	if got := historyTexts(m); !slices.Equal(got, []string{v.Text}) {
		t.Fatalf("history = %q, want the one sent prompt %q", got, v.Text)
	}
	m, _ = drive(t, m, press(tea.KeyUp, 0, ""))
	if got := m.input.composer.Expanded(); got != v.Text {
		t.Fatalf("recalled draft = %q, want %q", got, v.Text)
	}
}

func assertCorpusRefused(t *testing.T, msg tea.Msg) {
	t.Helper()
	m, caller := pastedCorpusDraft(t, "keep")
	m, _ = drive(t, m, msg)
	if got := m.input.composer.Expanded(); got != "keep" {
		t.Fatalf("draft = %q after refused input, want keep", got)
	}
	if len(m.input.history.entries) != 0 || len(caller.calls) != 0 {
		t.Fatalf("refused input left %d history entries and calls %#v", len(m.input.history.entries), caller.calls)
	}
}

func TestCorpusInvalidEncodingsNeverEnterTheDraftOrHistory(t *testing.T) {
	t.Parallel()
	for _, v := range loadInputCorpus(t).InvalidEncodings {
		t.Run(v.ID, func(t *testing.T) {
			t.Parallel()
			switch v.Encoding {
			case "utf8_hex":
				raw, err := hex.DecodeString(strings.ReplaceAll(v.Input, " ", ""))
				if err != nil {
					t.Fatalf("hex %q: %v", v.Input, err)
				}
				assertCorpusRefused(t, tea.PasteMsg{Content: string(raw)})
			case "utf16_hex":
				assertCorpusRefused(t, corpusCompletedJSON(`"\u`+v.Input+`"`))
			case "json_text":
				assertCorpusRefused(t, corpusCompletedJSON(v.Input))
			default:
				t.Fatalf("unknown encoding %q", v.Encoding)
			}
		})
	}
}

func corpusCompletedJSON(text string) notificationMsg {
	return newNotification("item/completed", jsontext.Value(`{"threadId":"t1","turnId":"turn-1","item":{"type":"userMessage","id":"u1","text":`+text+`}}`))
}
