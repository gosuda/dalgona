package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestAppendSanitizedShowsBidiAndKeepsPrivateUse(t *testing.T) {
	t.Parallel()
	got := appendSanitized([]byte("x"), []byte("a\u061cb\u200ec\u202ad\u2069e\U000f0000f\x1b[1mg"))
	const want = "xa<U+061C>b<U+200E>c<U+202A>d<U+2069>e\U000f0000fg"
	if string(got) != want {
		t.Fatalf("appendSanitized = %q, want %q", got, want)
	}
}

func committedText(m model) string {
	var b strings.Builder
	for _, entry := range m.out.entries {
		b.WriteString(entry.text)
		b.WriteByte('\n')
	}
	return b.String()
}

type untrustedCase struct {
	name    string
	msg     tea.Msg
	prepare func(t *testing.T) (model, tea.Msg)
}

func untrustedSettingsSave(t *testing.T) (model, tea.Msg) {
	t.Helper()
	m := openSettingsPanel(t, panelPicker(t, new(fakeCaller)), "ask")
	m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	return m, resultMsg{op: "settingsSave", err: errors.New(hostileAPC)}
}

func untrustedAdvisorList(err error) func(t *testing.T) (model, tea.Msg) {
	return func(t *testing.T) (model, tea.Msg) {
		t.Helper()
		m := advisorPanelOpen(t, panelPicker(t, new(fakeCaller)), []rpc.AdvisorState{{Name: "advisor", Status: "idle"}})
		return m, resultMsg{op: "advisorSet", err: err}
	}
}

func untrustedAdvisorNotice(t *testing.T) (model, tea.Msg) {
	t.Helper()
	return panelPicker(t, new(fakeCaller)), resultMsg{op: "advisorStatus", err: errors.New(hostileAPC)}
}

func untrustedFileSearch(t *testing.T) (model, tea.Msg) {
	t.Helper()
	m := newTestModel(&fileSearchCaller{}, Options{Cwd: "/work"})
	m, _ = typeCommand(t, m, "@a")
	return m, searchResultMsg{seq: m.input.popup.seq, files: []fileHit{{Path: hostileAPC}}}
}

const hostileAPC = "x\u001b_Gpwn\u001b\\y\u202e"

func TestUntrustedTextIsSanitizedAtEveryEntry(t *testing.T) {
	t.Parallel()
	const hostile = "x\u001b]0;pwn\u0007y\u202e"
	cases := []untrustedCase{
		{name: "agentMessage delta", msg: newNotification("item/agentMessage/delta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"x\u001b]0;pwn\u0007y\u202e"}`))},
		{name: "commandExecution output delta", msg: newNotification("item/commandExecution/outputDelta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"c1","delta":"x\u001b]0;pwn\u0007y\u202e"}`))},
		{name: "item/started command", msg: newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","item":{"type":"commandExecution","id":"c1","command":"x\u001b]0;pwn\u0007y\u202e"}}`))},
		{name: "error message", msg: newNotification("error", []byte(`{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"x\u001b]0;pwn\u0007y\u202e"}}`))},
		{name: "plan step", msg: newNotification("turn/plan/updated", []byte(`{"threadId":"t1","turnId":"turn-1","plan":[{"step":"x\u001b]0;pwn\u0007y\u202e","status":"inProgress"}]}`))},
		{name: "advisor note", msg: newNotification("dalgona/advisor/note", []byte(`{"threadId":"t1","advisor":"x\u001b]0;pwn\u0007y\u202e","severity":"info","note":"x\u001b]0;pwn\u0007y\u202e"}`))},
		{name: "model display name", msg: resultMsg{op: "models", value: &rpc.ModelListResponse{Data: []rpc.Model{{ID: "m1", DisplayName: hostile}}}}},
		{name: "thread list title", msg: resultMsg{op: "threads", value: &rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "t2", Name: hostile}}}}},
		{name: "login url", msg: resultMsg{op: "login", value: &rpc.AuthStatus{TransactionID: "tx-1", State: rpc.AuthStateWaiting, Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: "https://x\u001b]0;pwn\u0007y\u202e"}}}},
		{name: "settings save error", prepare: untrustedSettingsSave},
		{name: "advisor failure in the open list", prepare: untrustedAdvisorList(errors.New(hostileAPC))},
		{name: "advisor unavailable in the open list", prepare: untrustedAdvisorList(&rpc.RPCError{Code: -32001, Message: hostileAPC})},
		{name: "advisor failure notice", prepare: untrustedAdvisorNotice},
		{name: "shell output", msg: shellResultMsg{n: 1, command: "echo " + hostileAPC, result: rpc.CommandExecResponse{Stdout: hostileAPC, Stderr: hostileAPC}}},
		{name: "shell error", msg: shellResultMsg{n: 1, command: "echo " + hostileAPC, err: errors.New(hostileAPC)}},
		{name: "file search row", prepare: untrustedFileSearch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newModel(nil, Options{}, nil)
			m.thread.id = "t1"
			msg := tc.msg
			if tc.prepare != nil {
				m, msg = tc.prepare(t)
				m.thread.id = "t1"
			}
			m, _ = drive(t, m, msg)
			shown := m.View().Content + "\n" + committedText(m) + "\n" + m.liveText()
			if !strings.Contains(shown, "xy") {
				t.Errorf("view lost the visible text:\n%q", shown)
			}
			for _, forbidden := range []string{"\x1b]0;", "\x1b_", "pwn", "\u202e"} {
				if strings.Contains(shown, forbidden) {
					t.Errorf("view kept untrusted control text %q:\n%q", forbidden, shown)
				}
			}
		})
	}
}

func TestPastedControlsShowAsVisibleEscapesAndStayInTheDraft(t *testing.T) {
	t.Parallel()
	const hostile = "x\u001b]0;pwn\u0007y\u202e"
	fields := []struct {
		name  string
		open  func(t *testing.T) model
		value func(m model) string
		exact string
	}{
		{"composer", paletteModel, func(m model) string { return m.input.composer.Value() }, "x<U+001B>]0;pwn<U+0007>y<U+202E>"},
		{"filter", func(t *testing.T) model { return openModelPicker(t, new(fakeCaller)) }, func(m model) string { return m.input.field.value() }, ""},
	}
	for _, field := range fields {
		t.Run(field.name, func(t *testing.T) {
			t.Parallel()
			checkPastedControlsVisible(t, field.open, field.value, field.exact, hostile)
		})
	}
}

func checkPastedControlsVisible(t *testing.T, open func(t *testing.T) model, value func(m model) string, exact, hostile string) {
	t.Helper()
	m, _ := drive(t, open(t), tea.PasteMsg{Content: hostile})
	if got := value(m); got != hostile {
		t.Fatalf("draft holds %q, want the pasted text %q", got, hostile)
	}
	view := m.View().Content
	if exact != "" && !strings.Contains(view, exact) {
		t.Fatalf("view does not show the pasted controls as escapes:\n%q", view)
	}
	for _, raw := range []string{"\x1b]", "\x07", "\u202e"} {
		if strings.Contains(view, raw) {
			t.Errorf("view emits the raw control %q:\n%q", raw, view)
		}
	}
	for _, code := range []string{"001B", "0007", "202E"} {
		if !strings.Contains(view, code) {
			t.Errorf("view hides the code point %s of a pasted control:\n%q", code, view)
		}
	}
}

func TestUntrustedThreadNameIsSanitizedInState(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.thread.id = "t1"
	m, _ = drive(t, m, newNotification("thread/name/updated", []byte(`{"threadId":"t1","threadName":"x\u001b]0;pwn\u0007y\u202e"}`)))
	if want := "xy<U+202E>"; m.thread.title != want {
		t.Fatalf("thread title = %q, want %q", m.thread.title, want)
	}
}

func TestUntrustedApprovalThreadShowsAsEscapes(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.thread.id = "t1"
	answer := make(chan requestAnswer, 1)
	params := []byte(`{"threadId":"t1\u001b]0;pwn\u0007y\u202e","turnId":"turn-1","itemId":"c1","command":"echo hi","reason":"why"}`)
	m, _ = drive(t, m, serverRequestMsg{method: "item/commandExecution/requestApproval", params: params, answer: answer})
	if got, want := m.approvals[0].threadID, "t1\x1b]0;pwn\ay\u202e"; got != want {
		t.Fatalf("approval thread id = %q, want the decoded id %q", got, want)
	}
	view := m.View().Content
	if !strings.Contains(view, "thread t1<U+001B>]0;pwn<U+0007>y<U+202E>\n") {
		t.Fatalf("approval view lost the thread id text:\n%q", view)
	}
	if strings.Contains(view, "\x1b]0;") || strings.Contains(view, "\u202e") {
		t.Fatalf("approval view kept untrusted control text:\n%q", view)
	}
}
