package tui

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type treeCaller struct {
	fakeCaller
	tree    rpc.ThreadTreeResponse
	turns   []rpc.Turn
	readErr error
}

func (f *treeCaller) Call(ctx context.Context, method string, params, result any) error {
	switch out := result.(type) {
	case *rpc.ThreadTreeResponse:
		f.calls = append(f.calls, callRecord{method: method, params: params})
		*out = f.tree
		return nil
	case *rpc.ThreadReadResponse:
		f.calls = append(f.calls, callRecord{method: method, params: params})
		out.Thread = rpc.Thread{ID: "t1", Turns: f.turns}
		return f.readErr
	}
	return f.fakeCaller.Call(ctx, method, params, result)
}

func promptTurn(id string, texts ...string) rpc.Turn {
	turn := rpc.Turn{ID: id, Status: "completed"}
	for i, text := range texts {
		turn.Items = append(turn.Items, rpc.Item{Type: "userMessage", ID: id + "-u" + strconv.Itoa(i), Text: text}, rpc.Item{Type: "agentMessage", ID: id + "-a" + strconv.Itoa(i), Text: "answer"})
	}
	return turn
}

func confirmRewindKeys(t *testing.T, m model) model {
	t.Helper()
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, command, "second esc produced no command")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = armModel(m)
	m, command = drive(t, m, press(tea.KeyEnter, 0, ""))
	return runCommand(t, m, command, "confirm produced no command")
}

func callMethods(calls []callRecord) []string {
	methods := make([]string, 0, len(calls))
	for _, call := range calls {
		methods = append(methods, call.method)
	}
	return methods
}

func rewindTree() rpc.ThreadTreeResponse {
	return rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{
		{TurnID: "turn-1", Preview: "first prompt", Active: true},
		{TurnID: "turn-2", Preview: "second prompt", Active: true},
		{TurnID: "turn-3", Preview: "branch prompt", Active: false},
	}}
}

func idleRewindModel(caller caller) model {
	m := newTestModel(caller, Options{})
	m.thread.id = "t1"
	m.thread.state = stateIdle
	return m
}

func TestEscEscRewindRestoresPrompt(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{tree: rewindTree(), turns: []rpc.Turn{promptTurn("turn-1", "first prompt"), promptTurn("turn-2", "second prompt", "a steer of turn 2")}}
	m := idleRewindModel(caller)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, command, "second esc produced no command")
	assertContains(t, m.View().Content, "Rewind to before a turn", "second prompt")
	if strings.Contains(m.View().Content, "branch prompt") {
		t.Fatalf("the rewind list shows an inactive turn:\n%s", m.View().Content)
	}
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	assertDisarmedDecision(t, m.View().Content)
	m = armModel(m)
	assertContains(t, m.View().Content, "Rewind to before this turn?", "Enter rewind · Esc keep")
	m, command = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, command, "confirm produced no command")
	if got, want := callMethods(caller.calls), []string{"dalgona/thread/tree", "thread/read", "thread/revert"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	if read, ok := caller.calls[1].params.(rpc.ThreadReadParams); !ok || read != (rpc.ThreadReadParams{ThreadID: "t1", IncludeTurns: true}) {
		t.Fatalf("read call = %#v", caller.calls[1])
	}
	last := caller.calls[len(caller.calls)-1]
	params, ok := last.params.(rpc.ThreadRevertParams)
	if !ok || params != (rpc.ThreadRevertParams{ThreadID: "t1", BeforeTurnID: "turn-2"}) {
		t.Fatalf("revert call = %#v", last)
	}
	if got := m.input.composer.Value(); got != "second prompt" {
		t.Fatalf("prompt after rewind = %q, want the first user message of turn-2", got)
	}
}

func TestRewindRestoresFullUnsanitizedPrompt(t *testing.T) {
	t.Parallel()
	family := "\U0001F468\u200D\U0001F469\u200D\U0001F467"
	prompt := strings.Repeat("p", 78) + family + "\n\tsecond line with \x1b[31m and a long tail " + strings.Repeat("z", 200)
	preview := strings.Repeat("p", 78) + "\U0001F468\u200D"
	if n := utf8.RuneCountInString(preview); n != 80 {
		t.Fatalf("fixture preview holds %d scalars, want the 80 the server cuts at", n)
	}
	caller := &treeCaller{tree: rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{{TurnID: "turn-1", Preview: preview, Active: true}}}, turns: []rpc.Turn{promptTurn("turn-1", prompt)}}
	m := confirmRewindKeys(t, idleRewindModel(caller))
	if got := m.input.composer.Value(); got != prompt {
		t.Fatalf("prompt after rewind = %q, want the whole user message %q", got, prompt)
	}
	if strings.Contains(m.notice, "80") {
		t.Fatalf("notice after a full restore = %q, want none about a cut draft", m.notice)
	}
}

func TestRewindRestoresSlashPromptVerbatim(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{tree: rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{{TurnID: "turn-1", Preview: "/model is a word", Active: true}}}, turns: []rpc.Turn{promptTurn("turn-1", "/model is a word")}}
	m := confirmRewindKeys(t, idleRewindModel(caller))
	if got := m.input.composer.Value(); got != "/model is a word" {
		t.Fatalf("prompt after rewind = %q", got)
	}
	if !m.input.composer.verbatim() {
		t.Fatal("a restored prompt that starts with / would run as a command; want it sent unchanged")
	}
}

func TestRewindReadFailureSendsNoRevert(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{tree: rewindTree(), readErr: errors.New("boom")}
	m := rawUpdate(t, idleRewindModel(caller), tea.WindowSizeMsg{Width: 100, Height: 12})
	m = confirmRewindKeys(t, m)
	if got, want := callMethods(caller.calls), []string{"dalgona/thread/tree", "thread/read"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %q, want %q: a rewind that cannot read the prompt must not revert", got, want)
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("composer after the failed rewind = %q, want it empty", got)
	}
	assertShown(t, m, "Rewind failed: boom")
}

func TestRewindOfTurnAbsentFromReadSendsNoRevert(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{tree: rewindTree(), turns: []rpc.Turn{promptTurn("turn-1", "first prompt")}}
	m := rawUpdate(t, idleRewindModel(caller), tea.WindowSizeMsg{Width: 100, Height: 12})
	m = confirmRewindKeys(t, m)
	if got, want := callMethods(caller.calls), []string{"dalgona/thread/tree", "thread/read"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	assertShown(t, m, "Rewind failed: turn turn-2 is not on the active path")
}

func TestEscEscRewindRestoresMultilinePrompt(t *testing.T) {
	t.Parallel()
	preview := "Show this:\n hello"
	caller := &treeCaller{tree: rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{{TurnID: "turn-1", Preview: preview, Active: true}}}, turns: []rpc.Turn{promptTurn("turn-1", preview)}}
	m := idleRewindModel(caller)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, command, "second esc produced no command")
	assertContains(t, m.View().Content, "Show this: hello")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = armModel(m)
	m, command = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, command, "confirm produced no command")
	if got := m.input.composer.Value(); got != preview {
		t.Fatalf("prompt after rewind = %q, want the turn prompt %q", got, preview)
	}
}

func TestRewindHintInLiveRow(t *testing.T) {
	t.Parallel()
	m := rawUpdate(t, idleRewindModel(nil), tea.WindowSizeMsg{Width: 100, Height: 12})
	before := len(m.dockLines())
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if got := len(m.dockLines()); got != before {
		t.Fatalf("dock height after the rewind hint = %d, want %d", got, before)
	}
	assertShown(t, m, "Esc again to rewind")
}

func TestShellModeEscLeavesWithoutRewind(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{tree: rewindTree()}
	m := idleRewindModel(caller)
	m, _ = drive(t, m, press('!', 0, "!"))
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.input.mode != inputPrompt {
		t.Fatalf("mode after the first esc = %v, want the prompt", m.input.mode)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if len(caller.calls) != 0 || m.list != nil {
		t.Fatalf("esc after leaving shell mode opened the rewind list: calls %#v", caller.calls)
	}
	if m.hint.pending != "rewind" || m.hint.text != "Esc again to rewind" {
		t.Fatalf("hint = %#v, want the rewind hint", m.hint)
	}
}

func TestEscAfterEndedTurnDoesNotRewind(t *testing.T) {
	t.Parallel()
	for _, state := range []string{stateFailed, stateInterrupted, stateDisconnected} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			caller := &treeCaller{tree: rewindTree()}
			m := idleRewindModel(caller)
			m.thread.state = state
			m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
			if m.hint.pending == "rewind" {
				t.Fatalf("first esc in state %s set the rewind hint", state)
			}
			m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
			if len(caller.calls) != 0 || m.list != nil {
				t.Fatalf("esc in state %s opened the rewind list: calls %#v", state, caller.calls)
			}
		})
	}
}

func TestRewindWithoutThreadDoesNothing(t *testing.T) {
	t.Parallel()
	caller := &treeCaller{tree: rewindTree()}
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.hint.pending == "rewind" {
		t.Fatalf("esc with no thread set the rewind hint %q", m.hint.text)
	}
	m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
	if command != nil || len(caller.calls) != 0 {
		t.Fatalf("esc with no thread sent a request: command %v, calls %#v", command != nil, caller.calls)
	}
	if m.list != nil {
		t.Fatal("esc with no thread opened a list")
	}
}

func TestTurnListErrorNamesTheList(t *testing.T) {
	t.Parallel()
	m := rawUpdate(t, idleRewindModel(&treeCaller{}), tea.WindowSizeMsg{Width: 100, Height: 12})
	m, _ = drive(t, m, resultMsg{op: "rewindTree", err: errors.New("boom")})
	assertShown(t, m, "Turn list failed: boom")
	if strings.Contains(m.View().Content, "rewindTree") {
		t.Fatalf("the error names the internal op:\n%s", m.View().Content)
	}
}
