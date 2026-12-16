package tui

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestErrorNoticesNameRecovery(t *testing.T) {
	t.Parallel()
	bad := newNotification("item/started", []byte(`[]`))
	_, encodeErr := json.Marshal([]rpc.InputItem{{Type: "image", Data: jsontext.Value("{")}})
	if encodeErr == nil {
		t.Fatal("malformed image data encoded")
	}
	encodeCause := encodeErr.Error()
	probe := newModel(nil, Options{}, nil)
	_, cause := probe.applyDecodedNotification(bad)
	if cause == nil {
		t.Fatal("the malformed notification decoded")
	}
	for _, tc := range []struct {
		name string
		run  func(t *testing.T) model
		want string
	}{
		{
			name: "held notification that does not decode",
			run: func(t *testing.T) model {
				m := newModel(nil, Options{}, nil)
				m.thread.id = "t1"
				m.replayHeld([]notificationMsg{bad})
				return m
			},
			want: fmt.Sprintf("protocol error in item/started: %v; reconnect with /resume t1 or use /new", cause),
		},
		{
			name: "held notification with no thread yet",
			run: func(t *testing.T) model {
				m := newModel(nil, Options{}, nil)
				m.replayHeld([]notificationMsg{bad})
				return m
			},
			want: fmt.Sprintf("protocol error in item/started: %v; reconnect with /resume or use /new", cause),
		},
		{
			name: "cancel of a started sign-in fails",
			run: func(t *testing.T) model {
				m := startedLoginPanel(t)
				m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
				m, _ = drive(t, m, resultMsg{op: "loginCancel", err: errors.New("connection reset")})
				return m
			},
			want: "Could not stop sign-in: connection reset. Run /login again.",
		},
		{
			name: "sign-in start fails after Esc",
			run: func(t *testing.T) model {
				m := openLoginPanel(t, new(fakeCaller), "chatgpt")
				m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
				m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
				m, _ = drive(t, m, resultMsg{op: "login", err: errors.New("provider unreachable")})
				return m
			},
			want: "Login failed: provider unreachable. Run /login again.",
		},
		{
			name: "answer that fails the text check",
			run: func(t *testing.T) model {
				m, answer := openQuestion(t, pickQuestion(strings.Repeat("a", 2001)))
				m, _ = drive(t, m, press('1', 0, "1"))
				m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
				assertQuestionUnsent(t, answer)
				return m
			},
			want: "Answer not sent: invalid text: answer: text_too_large; edit the answer and submit again",
		},
		{
			name: "answer while the previous answer is still being sent",
			run: func(t *testing.T) model {
				m, answer := openQuestion(t, pickQuestion("Yes"))
				answer <- requestAnswer{}
				m, _ = drive(t, m, press('1', 0, "1"))
				m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
				return m
			},
			want: "Answer not sent: the previous answer is still being sent; wait for it, then submit again",
		},
		{
			name: "prompt input that does not encode",
			run: func(t *testing.T) model {
				m := newTestModel(new(fakeCaller), Options{})
				items := []rpc.InputItem{{Type: "image", Data: jsontext.Value("{")}}
				if m.promptFits("turn/start", m.promptStart(items), items) {
					t.Fatal("prompt input with malformed data fits")
				}
				return m
			},
			want: "Prompt encoding failed: " + encodeCause + ". Reduce the draft or remove an attachment.",
		},
		{
			name: "settings save fails after the panel closed",
			run: func(t *testing.T) model {
				m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "ask")
				m = pressKeys(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
				m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
				m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEscape})
				m, _ = drive(t, m, resultMsg{op: "settingsSave", err: errors.New("disk full")})
				return m
			},
			want: "Could not save settings: disk full; run /settings and save again",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tc.run(t)
			if !m.noticeError {
				t.Fatalf("notice %q is not an error notice", m.notice)
			}
			if m.notice != tc.want {
				t.Fatalf("notice = %q, want %q", m.notice, tc.want)
			}
		})
	}
}

func pickQuestion(label string) string {
	return `{"threadId":"t1","turnId":"turn-1","itemId":"call-q","isBlocking":true,"questions":[` +
		`{"id":"q1","header":"Pick","question":"Which?","isOther":false,"isSecret":false,"multiSelect":false,` +
		`"options":[{"label":"` + label + `","description":""},{"label":"No","description":""}]}]}`
}

func startedLoginPanel(t *testing.T) model {
	t.Helper()
	m := openLoginPanel(t, new(fakeCaller), "chatgpt")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, _ = drive(t, m, resultMsg{op: "login", value: &rpc.AuthStatus{
		TransactionID: "tx-1", State: rpc.AuthStateWaiting,
		Challenge: &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: "https://auth.example/start"},
	}})
	return m
}
