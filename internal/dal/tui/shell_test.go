package tui

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type shellCaller struct {
	fakeCaller
	result rpc.CommandExecResponse
}

func (f *shellCaller) Call(ctx context.Context, method string, params, result any) error {
	if method != "command/exec" {
		return f.fakeCaller.Call(ctx, method, params, result)
	}
	f.calls = append(f.calls, callRecord{method: method, params: params})
	out, ok := result.(*rpc.CommandExecResponse)
	if !ok {
		return errors.New("unexpected command/exec result")
	}
	*out = f.result
	return nil
}

func shellType(t *testing.T, m model, text string) model {
	t.Helper()
	for _, r := range text {
		m, _ = drive(t, m, press(r, 0, string(r)))
	}
	return m
}

func shellSubmit(t *testing.T, m model) model {
	t.Helper()
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	if command != nil {
		m, _ = drive(t, m, command())
	}
	return m
}

func shellCalls(caller *shellCaller) []string {
	var calls []string
	for _, call := range caller.calls {
		if call.method != "command/exec" {
			continue
		}
		raw, _ := json.Marshal(call.params)
		calls = append(calls, string(raw))
	}
	return calls
}

func TestBangRunsCommandExecAndAddsChip(t *testing.T) {
	t.Parallel()
	caller := &shellCaller{result: rpc.CommandExecResponse{Stdout: "hi\n"}}
	m := newTestModel(caller, Options{Cwd: "/work"})
	m = shellSubmit(t, shellType(t, m, "!echo hi"))
	calls := shellCalls(caller)
	if len(calls) != 1 {
		t.Fatalf("command/exec calls = %d, want 1: %v", len(calls), calls)
	}
	assertShellExecParams(t, calls[0])
	if got := m.input.composer.firstLine(); got != "[Shell #1 exit 0, 1 line]" {
		t.Fatalf("prompt = %q, want the shell chip", got)
	}
	if m.input.mode != inputShell {
		t.Fatalf("mode after Enter = %v, want shell: only esc leaves shell mode", m.input.mode)
	}
}

func assertShellExecParams(t *testing.T, call string) {
	t.Helper()
	var params struct {
		Command []string `json:"command"`
		Cwd     string   `json:"cwd"`
	}
	if err := json.Unmarshal([]byte(call), &params); err != nil {
		t.Fatalf("decode command/exec params: %v", err)
	}
	if len(params.Command) != 3 || params.Command[0] != "sh" || params.Command[1] != "-c" || params.Command[2] != "echo hi" {
		t.Fatalf("command/exec argv = %q, want sh -c echo hi", params.Command)
	}
	if params.Cwd != "/work" {
		t.Fatalf("command/exec cwd = %q, want /work", params.Cwd)
	}
}

type deadlineCaller struct {
	shellCaller
	deadline time.Time
}

func (f *deadlineCaller) Call(ctx context.Context, method string, params, result any) error {
	f.deadline, _ = ctx.Deadline()
	return f.shellCaller.Call(ctx, method, params, result)
}

func TestShellCommandDeadlineOutlastsItsTimeout(t *testing.T) {
	t.Parallel()
	caller := &deadlineCaller{}
	m := newTestModel(caller, Options{Cwd: "/work"})
	shellSubmit(t, shellType(t, m, "!sleep 100"))
	if remaining := time.Until(caller.deadline); remaining <= shellTimeoutMS*time.Millisecond {
		t.Fatalf("command/exec deadline is %v from now, want more than the %d ms command timeout", remaining, shellTimeoutMS)
	}
}

func TestShellExpansionFencesAndSpans(t *testing.T) {
	t.Parallel()
	cases := []struct{ command, output, want string }{
		{"cat notes", "a\n```\nb", "Output of `cat notes` (exit 0):\n````\na\n```\nb\n````"},
		{"echo `date`", "x", "Output of `` echo `date` `` (exit 0):\n```\nx\n```"},
	}
	for _, c := range cases {
		if got := shellExpansion(c.command, 0, c.output); got != c.want {
			t.Fatalf("shellExpansion(%q, %q) = %q, want %q", c.command, c.output, got, c.want)
		}
	}
}

func TestShellEscOnEmptyLineLeavesMode(t *testing.T) {
	t.Parallel()
	caller := &shellCaller{}
	m := newTestModel(caller, Options{Cwd: "/work"})
	m, _ = drive(t, m, press('!', 0, "!"))
	if m.input.mode != inputShell {
		t.Fatalf("mode after ! = %v, want shell", m.input.mode)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.input.mode != inputPrompt {
		t.Fatalf("mode after esc = %v, want prompt", m.input.mode)
	}
	if calls := shellCalls(caller); len(calls) != 0 {
		t.Fatalf("esc ran a command: %v", calls)
	}
}

func shellAfterRun(t *testing.T) (model, *shellCaller) {
	t.Helper()
	caller := &shellCaller{result: rpc.CommandExecResponse{Stdout: "hi\n"}}
	m := newTestModel(caller, Options{Cwd: "/work"})
	return shellSubmit(t, shellType(t, m, "!echo hi")), caller
}

func TestShellEscOnChipOnlyLineLeavesModeAndKeepsChip(t *testing.T) {
	t.Parallel()
	m, caller := shellAfterRun(t)
	if got := m.input.composer.firstLine(); m.input.mode != inputShell || got != "[Shell #1 exit 0, 1 line]" {
		t.Fatalf("after one run mode = %v and prompt = %q, want shell mode with the shell chip alone", m.input.mode, got)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.input.mode != inputPrompt {
		t.Fatalf("mode after esc on a chip-only line = %v, want prompt", m.input.mode)
	}
	if got := m.input.composer.firstLine(); got != "[Shell #1 exit 0, 1 line]" {
		t.Fatalf("prompt after esc = %q, want the shell chip kept", got)
	}
	want := "Output of `echo hi` (exit 0):\n```\nhi\n```"
	if got := m.input.composer.Expanded(); got != want {
		t.Fatalf("expanded chip after esc = %q, want %q", got, want)
	}
	if calls := shellCalls(caller); len(calls) != 1 {
		t.Fatalf("command/exec calls = %d, want 1: esc ran a command", len(calls))
	}
}

func TestShellEscWithTypedTextAfterChipStaysInMode(t *testing.T) {
	t.Parallel()
	m, _ := shellAfterRun(t)
	m = shellType(t, m, "x")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if m.input.mode != inputShell {
		t.Fatalf("mode after esc with typed text = %v, want shell", m.input.mode)
	}
	if got := m.input.composer.firstLine(); got != "[Shell #1 exit 0, 1 line]x" {
		t.Fatalf("prompt after esc = %q, want the chip and the typed text kept", got)
	}
}

func TestReviewShellCommandCannotBecomePrompt(t *testing.T) {
	t.Parallel()
	for _, state := range []string{stateIdle, stateRunning} {
		for _, prefix := range []string{"!", "!!"} {
			for _, key := range []tea.KeyPressMsg{press(tea.KeyEnter, 0, ""), press(tea.KeyEnter, tea.ModAlt, "")} {
				t.Run(state+"/"+prefix+"/"+key.String(), func(t *testing.T) {
					t.Parallel()
					synctest.Test(t, func(t *testing.T) {
						checkEditedReviewShellCommand(t, state, prefix, key)
					})
				})
			}
		}
	}
}

func checkEditedReviewShellCommand(t *testing.T, state, prefix string, key tea.KeyPressMsg) {
	t.Helper()
	caller := new(shellCaller)
	m, _ := drive(t, newTestModel(caller, Options{}), tea.WindowSizeMsg{Width: 80, Height: 24})
	m = loadThread(t, m, answerTurn("previous", "previous answer"))
	if state == stateRunning {
		m = startTurn(t, m)
	}
	const line = "echo  pending "
	m = shellType(t, m, prefix+line)
	m = askKeys(t, m, "review")
	askScreen(t, m, "Review ·", "previous answer")
	m = typeKeys(t, m, "/ex")
	m, _ = drive(t, m, press(tea.KeyHome, 0, ""))
	m, _ = drive(t, m, press(tea.KeyDelete, 0, ""))
	askScreen(t, m, "› ex")

	m, cmd := drive(t, m, key)
	commandMsgs(cmd)
	if len(caller.calls) != 0 || len(m.input.history.entries) != 0 || len(m.queue) != 0 {
		t.Fatalf("edited Review command escaped: RPCs=%v, history=%v, queue=%q", caller.calls, m.input.history.entries, queuedTexts(m.queue))
	}
	m = askKeys(t, m, "esc")
	assertComposerValue(t, m.input.composer, line)
	if got := strings.TrimSpace(m.promptGlyph()); got != prefix {
		t.Fatalf("after Esc, got %q prompt, want %q", got, prefix)
	}

	m = typeKeys(t, askKeys(t, m, "review"), "/help")
	m = askKeys(t, m, "enter")
	askScreen(t, m, "Keys")
}

func TestShellFailedCommandShowsFailedRowAndChipOutput(t *testing.T) {
	t.Parallel()
	caller := &shellCaller{result: rpc.CommandExecResponse{ExitCode: 3, Stdout: "a\n", Stderr: "boom\n"}}
	m := newTestModel(caller, Options{Cwd: "/work"})
	m = shellSubmit(t, shellType(t, m, "!make x"))
	row := lastEntry(t, m)
	for _, want := range []string{"Failed", "exit 3", "make x"} {
		if !strings.Contains(row, want) {
			t.Fatalf("row = %q, want it to contain %q", row, want)
		}
	}
	if got := m.input.composer.firstLine(); got != "[Shell #1 exit 3, 2 lines]" {
		t.Fatalf("prompt = %q, want the failed chip", got)
	}
	want := "Output of `make x` (exit 3):\n```\na\nboom\n```"
	if got := m.input.composer.Expanded(); got != want {
		t.Fatalf("expanded chip = %q, want %q", got, want)
	}
}

func shellArgv(t *testing.T, call string) []string {
	t.Helper()
	var params struct {
		Command []string `json:"command"`
	}
	if err := json.Unmarshal([]byte(call), &params); err != nil {
		t.Fatalf("decode command/exec params: %v", err)
	}
	return params.Command
}

func TestShellSecondRunSendsOnlyTheTypedLineAndKeepsBothChips(t *testing.T) {
	t.Parallel()
	m, caller := shellAfterRun(t)
	m = shellSubmit(t, shellType(t, m, "echo two"))
	calls := shellCalls(caller)
	if len(calls) != 2 {
		t.Fatalf("command/exec calls = %d, want 2: %v", len(calls), calls)
	}
	if argv := shellArgv(t, calls[1]); len(argv) != 3 || argv[2] != "echo two" {
		t.Fatalf("second command/exec argv = %q, want sh -c with only the typed line echo two", argv)
	}
	if got := m.input.composer.firstLine(); got != "[Shell #1 exit 0, 1 line][Shell #2 exit 0, 1 line]" {
		t.Fatalf("prompt = %q, want both shell chips in run order", got)
	}
	if m.input.mode != inputShell || m.input.composer.Value() != "" {
		t.Fatalf("mode = %v and typed text = %q after the second run, want shell mode and no typed text", m.input.mode, m.input.composer.Value())
	}
}

func TestShellEnterOnChipOnlyLineRunsNothing(t *testing.T) {
	t.Parallel()
	m, caller := shellAfterRun(t)
	m = shellSubmit(t, m)
	if calls := shellCalls(caller); len(calls) != 1 {
		t.Fatalf("command/exec calls = %d, want 1: Enter ran the chip text of a line with no typed text", len(calls))
	}
	if got := m.input.composer.firstLine(); got != "[Shell #1 exit 0, 1 line]" {
		t.Fatalf("prompt = %q, want the shell chip kept", got)
	}
}
