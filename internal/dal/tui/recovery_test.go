package tui

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func firstRunResult(t *testing.T, command tea.Cmd, op string) resultMsg {
	t.Helper()
	for _, msg := range commandMsgs(command) {
		if reply, ok := msg.(resultMsg); ok && reply.op == op {
			return reply
		}
	}
	t.Fatalf("missing %s response", op)
	return resultMsg{}
}

func missingStartupModel(m *model) resultMsg {
	start := m.startThread()().(resultMsg)
	start.err = &rpc.RPCError{Code: -32600, Message: "agent: no model is configured; pick one with /model"}
	return start
}

func showFirstRunProviders(t *testing.T, m model, request tea.Cmd) model {
	t.Helper()
	reply := firstRunResult(t, request, "providers")
	reply.value = providerList()
	m, _ = drive(t, m, reply)
	return m
}

func isolatedDraftCache(t *testing.T) {
	t.Helper()
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
}

func TestFirstRunSetupRestoresSavedWorkspaceDraft(t *testing.T) {
	isolatedDraftCache(t)
	for _, tc := range []struct{ command, op string }{
		{"/model local/demo", "modelSet"},
		{"/preset Balanced", "presetSet"},
	} {
		t.Run(tc.op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const saved = "unsent work"
				ws := t.TempDir()
				typeKeys(t, humaneModel(t, new(fakeCaller), ws), saved)
				caller := new(fakeCaller)
				m := newTestModel(caller, Options{Cwd: ws})
				failure := missingStartupModel(&m)
				m, request := drive(t, m, failure)
				m = showFirstRunProviders(t, m, request)
				m, _ = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"test","target":{"kind":"provider","id":"chatgpt"},"provider":"chatgpt","state":"succeeded","success":true}`)))
				m = typeKeys(t, m, tc.command)
				checkRestartDraft(t, ws, saved)
				m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
				checkRestartDraft(t, ws, saved)
				selected := firstRunResult(t, save, tc.op)
				if tc.op == "presetSet" {
					selected.value.(*rpc.PresetListResult).Roles = map[string]rpc.RoleOverrideState{rpc.PresetRoleDefault: {Model: "local/demo"}}
				}
				m, open := drive(t, m, selected)
				started := firstRunResult(t, open, "new")
				started.value = &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "first"}, Cwd: ws, Model: "local/demo"}
				m, _ = drive(t, m, started)
				if m.thread.id != "first" || m.input.composer.Expanded() != saved || slices.Contains(callMethods(caller.calls), "turn/start") {
					t.Fatalf("after %s: thread %q, draft %q, calls %q", tc.command, m.thread.id, m.input.composer.Expanded(), callMethods(caller.calls))
				}
			})
		})
	}
}

func TestFirstRunPromptEditsStillReplaceAndClearSavedDraft(t *testing.T) {
	isolatedDraftCache(t)
	for _, prompt := range []string{"x", "//model", "/tmp/file"} {
		ws := t.TempDir()
		typeKeys(t, humaneModel(t, new(fakeCaller), ws), "old")
		m := newTestModel(new(fakeCaller), Options{Cwd: ws})
		m.startThread()
		m = typeKeys(t, m, prompt)
		checkRestartDraft(t, ws, prompt)
		for range prompt {
			m, _ = drive(t, m, press(tea.KeyBackspace, 0, ""))
		}
		checkRestartDraft(t, ws, "")
	}
}

func firstRunBehindHelp(t *testing.T) (model, *fakeCaller) {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	failure := missingStartupModel(&m)
	m, _ = drive(t, m, press('?', 0, "?"))
	m, command := drive(t, m, failure)
	commandMsgs(command)
	if m.help == nil || m.login != nil || !slices.Equal(callMethods(caller.calls), []string{"thread/start"}) {
		t.Fatalf("first result displaced Help or started login: %q, calls %q", m.View().Content, callMethods(caller.calls))
	}
	return m, caller
}

func TestFirstRunHelpDefersProviderListOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, caller := firstRunBehindHelp(t)
		checkFirstRunHelpDismissal(t, m, caller)
	})
}

func TestFirstRunSlashHelpDefersProviderListOnce(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before Enter", "after Enter"} {
		synctest.Test(t, func(t *testing.T) {
			caller := new(fakeCaller)
			m := newTestModel(caller, Options{})
			failure := missingStartupModel(&m)
			m = typeKeys(t, m, "/help")
			steps := []tea.Msg{failure, press(tea.KeyEnter, 0, "")}
			if when == "after Enter" {
				slices.Reverse(steps)
			}
			for _, step := range steps {
				var command tea.Cmd
				m, command = drive(t, m, step)
				commandMsgs(command)
			}
			if m.help == nil || m.login != nil || !slices.Equal(callMethods(caller.calls), []string{"thread/start"}) {
				t.Fatalf("no-model reply %s interrupted /help: %s, calls %q", when, m.View().Content, callMethods(caller.calls))
			}
			checkFirstRunHelpDismissal(t, m, caller)
		})
	}
}

func checkFirstRunHelpDismissal(t *testing.T, m model, caller *fakeCaller) {
	t.Helper()
	esc := press(tea.KeyEscape, 0, "")
	m, request := drive(t, m, esc)
	m = showFirstRunProviders(t, m, request)
	if m.help != nil || m.login == nil || m.login.phase != loginProviders {
		t.Fatalf("closing Help did not reveal the provider list: %s", m.View().Content)
	}
	assertShown(t, m, "chatgpt")
	for _, key := range []tea.KeyPressMsg{esc, press('?', 0, "?"), esc} {
		var command tea.Cmd
		m, command = drive(t, m, key)
		commandMsgs(command)
	}
	if m.login != nil || m.help != nil || !slices.Equal(callMethods(caller.calls), []string{"thread/start", rpc.MethodAuthProviders}) {
		t.Fatalf("cancelling the list reopened login or signed in: %s, calls %q", m.View().Content, callMethods(caller.calls))
	}
}

func TestFirstRunOpenedThreadRetiresDeferredLogin(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, caller := firstRunBehindHelp(t)
		opened := firstRunResult(t, m.newThread(), "new")
		opened.value = &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "ready"}, Model: "local/demo"}
		m, _ = drive(t, m, opened)
		m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
		commandMsgs(command)
		if m.thread.id != "ready" || m.login != nil || !slices.Equal(callMethods(caller.calls), []string{"thread/start", "thread/start"}) {
			t.Fatalf("closing Help after a successful open triggered login: %s, calls %q", m.View().Content, callMethods(caller.calls))
		}
	})
}

func TestFirstRunResumeSupersedesDeferredLogin(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, caller := firstRunBehindHelp(t)
		m = typeKeys(t, m, "/resume t1")
		m, request := drive(t, m, press(tea.KeyEnter, 0, ""))
		m, _ = drive(t, m, firstRunResult(t, request, "resumed"))
		if m.thread.id != "t1" || m.login != nil || !slices.Equal(callMethods(caller.calls), []string{"thread/start", "thread/resume"}) {
			t.Fatalf("resume lost to pending login: thread %q, calls %q", m.thread.id, callMethods(caller.calls))
		}
	})
}

func TestFirstRunDeferredLoginDoesNotPreemptRequestedPicker(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, caller := firstRunBehindHelp(t)
		m = typeKeys(t, m, "/model")
		m, request := drive(t, m, press(tea.KeyEnter, 0, ""))
		models := firstRunResult(t, request, "models")
		models.value = &rpc.ModelListResponse{Data: listModels()}
		m, _ = drive(t, m, models)
		if m.list == nil || m.list.kind != "model" || m.login != nil || slices.Contains(callMethods(caller.calls), rpc.MethodAuthProviders) {
			t.Fatalf("automatic login preempted the model picker: %s, calls %q", m.View().Content, callMethods(caller.calls))
		}
	})
}

func TestFirstRunPendingPickerTakesPriorityOverStartupFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		caller := new(fakeCaller)
		m := newTestModel(caller, Options{})
		failure := missingStartupModel(&m)
		m = typeKeys(t, m, "/model")
		m, request := drive(t, m, press(tea.KeyEnter, 0, ""))
		models := firstRunResult(t, request, "models")
		m, command := drive(t, m, failure)
		commandMsgs(command)
		models.value = &rpc.ModelListResponse{Data: listModels()}
		m, _ = drive(t, m, models)
		if m.list == nil || m.list.kind != "model" || m.login != nil || slices.Contains(callMethods(caller.calls), rpc.MethodAuthProviders) {
			t.Fatalf("startup interrupted pending /model: %s, calls %q", m.View().Content, callMethods(caller.calls))
		}
	})
}

func TestFirstRunDeferredLoginYieldsToSetupAndNavigation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ command, op string }{
		{"/model local/demo", "modelSet"},
		{"/preset Balanced", "presetSet"},
		{"/resume", "threads"},
	} {
		t.Run(tc.op, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				m, caller := firstRunBehindHelp(t)
				m = typeKeys(t, m, tc.command)
				m, request := drive(t, m, press(tea.KeyEnter, 0, ""))
				firstRunResult(t, request, tc.op)
				if m.login != nil || slices.Contains(callMethods(caller.calls), rpc.MethodAuthProviders) {
					t.Fatalf("login interrupted pending %s: %s, calls %q", tc.command, m.View().Content, callMethods(caller.calls))
				}
			})
		})
	}
}

func TestFirstRunDeferredLoginYieldsToMachineNavigation(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, caller := firstRunBehindHelp(t)
		m.conn.machine = "local"
		m = typeKeys(t, m, "/machines")
		m, request := drive(t, m, press(tea.KeyEnter, 0, ""))
		if !hasMsg[machineAction](commandMsgs(request)) || m.login != nil || slices.Contains(callMethods(caller.calls), rpc.MethodAuthProviders) {
			t.Fatalf("login interrupted /machines: %s, calls %q", m.View().Content, callMethods(caller.calls))
		}
	})
}

func TestFirstRunExplicitLoginSupersedesDeferredList(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m, caller := firstRunBehindHelp(t)
		m = typeKeys(t, m, "/login chatgpt")
		m, request := drive(t, m, press(tea.KeyEnter, 0, ""))
		m = showFirstRunProviders(t, m, request)
		if m.login == nil || m.login.phase != loginMethods || m.login.provider.Target.ID != "chatgpt" {
			t.Fatalf("automatic list replaced the requested provider: %s", m.View().Content)
		}
		esc := press(tea.KeyEscape, 0, "")
		m = pressKeys(t, m, esc, esc)
		if m.login != nil || !slices.Equal(callMethods(caller.calls), []string{"thread/start", rpc.MethodAuthProviders}) {
			t.Fatalf("explicit login was not final: %s, calls %q", m.View().Content, callMethods(caller.calls))
		}
	})
}

func TestRejectedPromptOffersOnlyUsefulRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err    error
		action string
	}{
		{&rpc.RPCError{Message: "chatgpt: not logged in"}, "/login"},
		{&rpc.RPCError{Message: "openai: HTTP 401: token expired"}, "/login"},
		{rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorUnavailable, Stage: "signin"}), "/login"},
		{&rpc.RPCError{Message: "openai: HTTP 429: insufficient_quota"}, "/model"},
		{&rpc.RPCError{Message: "quota exhausted"}, "/model"},
		{&rpc.RPCError{Message: "HTTP 429: temporarily rate limited"}, "Ctrl+R"},
		{&rpc.RPCError{Message: "service temporarily unavailable"}, "Ctrl+R"},
	} {
		m := linkedModel()
		m.thread.modelName = "openai/demo"
		m.input.composer.SetValue("newer")
		m.applyResult(resultMsg{op: "send", text: "first", err: tc.err})
		if m.input.composer.Value() != "first\nnewer" || !m.noticeError || !strings.Contains(m.notice, tc.action) {
			t.Errorf("%v: draft %q, notice %q, want %s", tc.err, m.input.composer.Value(), m.notice, tc.action)
		}
		if tc.action != "Ctrl+R" && strings.Contains(strings.ToLower(m.notice), "retry") {
			t.Errorf("%v: blind retry advice %q", tc.err, m.notice)
		}
	}
}

func TestHeldRecoveryOnlyOffersEmptyEnter(t *testing.T) {
	t.Parallel()
	for _, draft := range []string{"", "newer"} {
		m := linkedModel()
		m.input.composer.SetValue(draft)
		m.queue = []followup{{text: "later"}}
		m.applyResult(resultMsg{op: "followup", text: "first", err: &rpc.RPCError{Message: "busy"}})
		assertContains(t, m.notice, "busy", "2 held")
		if strings.Contains(m.notice, "Enter sends next") != (draft == "") {
			t.Fatalf("draft %q: misleading release shortcut %q", draft, m.notice)
		}
	}
}

func TestOfflineRecoveryNamesMachineOrProductAndKeepsDraft(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		machine string
		remedy  string
	}{
		{"", "Restart dal"},
		{"workbox", "/machines to connect"},
	} {
		m := linkedModel()
		m.conn.product, m.conn.machine = "dal", tc.machine
		m.thread.title = "Review estimates"
		m.conn.client = nil
		m.setState(stateDisconnected)
		m.input.composer.SetValue("unsent")
		m.conn.lost = m.connectionRecovery("socket closed").detail
		if m.submitPrompt() != nil || m.input.composer.Value() != "unsent" {
			t.Fatalf("lost or sent an offline draft for %q", tc.machine)
		}
		assertContains(t, m.notice, tc.machine, "socket closed", tc.remedy, "/resume", "Review estimates")
	}
}

func TestClippedRecoveryShowsActionAndPrintsCauseOnce(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m.screen.width, m.screen.height = 40, 12
	m.thread.id = "t1"
	m, _ = drive(t, m, resultMsg{op: "send", text: "inspect", err: &rpc.RPCError{Message: "rpc error -32600: remote\nprovider: quota exhausted"}})
	assertContains(t, liveRowText(m), "/model to switch")
	for _, width := range []int{80, 40} {
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 12})
	}
	var printed strings.Builder
	for _, entry := range m.out.entries {
		printed.WriteString(entry.text)
	}
	text := strings.Join(strings.Fields(stripANSI(printed.String())), " ")
	if strings.Count(text, "quota exhausted") != 1 || strings.Contains(text, "rpc error") {
		t.Fatalf("cause must print exactly once without wire details: %q", text)
	}
	assertContains(t, text, "Restore quota", "/model")
}

func TestUnknownEffectAfterDisconnectRequiresReconnectionFirst(t *testing.T) {
	t.Parallel()
	m := linkedModel()
	m.conn.machine = "workbox"
	m.thread.title = "Plan"
	m.setState(stateDisconnected)
	m.applyResult(resultMsg{op: "steer", text: "already sent", err: errors.New("connection dropped")})
	assertContains(t, m.notice, "outcome unknown", "history", "/machines to connect", "/resume to inspect Plan before resending")
	if strings.Index(m.notice, "/resume") < strings.Index(m.notice, "/machines") || m.thread.state != stateDisconnected {
		t.Fatalf("recovery changed offline state or asked for inspection before reconnect: %q", m.notice)
	}
}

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
