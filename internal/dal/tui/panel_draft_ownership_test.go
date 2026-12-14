package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func checkRestartDraft(t *testing.T, ws, want string) {
	t.Helper()
	restarted := newTestModel(new(humaneCaller), Options{Cwd: ws})
	restarted, _ = drive(t, restarted, resultMsg{op: "new", value: &rpc.ThreadStartResponse{
		Cwd: ws, Thread: rpc.Thread{ID: "restart"},
	}})
	if got := restarted.input.composer.Expanded(); got != want {
		t.Errorf("restart restored %q, want %q", got, want)
	}
}

func TestPanelCommandNeverReplacesWorkspaceDraft(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, text := range []string{"", "unfinished", "/he"} {
		ws := t.TempDir()
		m := typeKeys(t, humaneModel(t, new(humaneCaller), ws), text)
		m = typeKeys(t, startPanelSlash(t, m, "queue"), "he")
		checkRestartDraft(t, ws, text)
		m = typeKeys(t, startPanelSlash(t, m, "queue"), "exit")
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
		if !m.quitting || m.thread.turnSent {
			t.Fatalf("/exit: quitting=%t, sent=%t", m.quitting, m.thread.turnSent)
		}
		checkRestartDraft(t, ws, text)
	}
}

func TestPanelCommandCannotDiscardRejectedPrompt(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, op := range []string{"send", "steer"} {
		for _, action := range []string{"esc", "help", "exit"} {
			stages := []string{"before", "open", "during"}
			if action != "exit" {
				stages = append(stages, "after")
			}
			for _, when := range stages {
				t.Run(op+"/"+action+"/"+when, func(t *testing.T) {
					checkPanelRejection(t, op, action, when)
				})
			}
		}
	}
}

func checkPanelRejection(t *testing.T, op, action, when string) {
	t.Helper()
	ws := t.TempDir()
	m := typeKeys(t, humaneModel(t, new(humaneCaller), ws), "newer")
	want := "newer"
	reject := func(stage string) {
		if stage == when {
			m, _ = drive(t, m, resultMsg{op: op, text: "/retry", err: &rpc.RPCError{Code: -32602, Message: "rejected"}})
			want = "/retry\nnewer"
			checkRestartDraft(t, ws, want)
		}
	}
	reject("before")
	m.openQueue()
	reject("open")
	m = typeKeys(t, m, "/he")
	reject("during")
	if got := m.input.composer.Value(); got != "/he" {
		t.Errorf("rejection changed command to %q", got)
	}
	m = finishPanelRetryCommand(t, m, action)
	reject("after")
	checkRestartDraft(t, ws, want)
	if action != "exit" && (m.input.composer.Expanded() != want || !m.input.composer.verbatim()) {
		t.Errorf("retry draft = %q, want verbatim %q", m.input.composer.Expanded(), want)
	}
}

func finishPanelRetryCommand(t *testing.T, m model, action string) model {
	t.Helper()
	switch action {
	case "esc":
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	case "help":
		m = typeKeys(t, m, "lp")
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
		if m.help == nil {
			t.Error("/help did not open help")
		}
	case "exit":
		m = typeKeys(t, startPanelSlash(t, m, "queue"), "exit")
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
		if !m.quitting || m.thread.turnSent {
			t.Error("/exit failed to quit without submitting a prompt")
		}
	}
	return m
}

func TestPanelEscapeKeepsOutstandingSend(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	for _, tc := range []struct{ newer, want string }{{"", "first"}, {"newer", "first\nnewer"}} {
		ws := t.TempDir()
		m := typeKeys(t, humaneModel(t, new(fakeCaller), ws), "first")
		m, start := drive(t, m, press(tea.KeyEnter, 0, ""))
		reply := startReply(t, start)
		checkRestartDraft(t, ws, "")
		m = typeKeys(t, m, tc.newer)
		m, _ = drive(t, m, press('q', tea.ModAlt, ""))
		m = typeKeys(t, m, "/he")
		reply.err = &rpc.RPCError{Code: -32602, Message: "rejected"}
		m, _ = drive(t, m, reply)
		checkRestartDraft(t, ws, tc.want)
		m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		if got := m.input.composer.Expanded(); got != tc.want {
			t.Errorf("Esc restored %q, want %q", got, tc.want)
		}
	}
}
