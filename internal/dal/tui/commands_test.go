package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func firstRunPicker(t *testing.T) (model, *fakeCaller, resultMsg) {
	t.Helper()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{Approval: "ask", Sandbox: "read-only"})
	m.screen.width, m.screen.height = 80, 24
	m.input.composer.SetValue("keep this draft")
	attempt := m.startThread()
	if strings.Contains(liveRowText(m), "Ready") {
		t.Error("startup claims the thread is ready before it opens")
	}
	start := attempt().(resultMsg)
	start.err = &rpc.RPCError{Code: -32600, Message: "agent: no model is configured; pick one with /model"}
	list := m.applyResult(start)
	if list == nil || m.login == nil {
		t.Fatalf("missing first-run provider request: %q", m.notice)
	}
	providers := list().(resultMsg)
	providers.value = providerList()
	m, _ = drive(t, m, providers)
	assertContains(t, stripANSI(m.View().Content), "No model yet", "choose a provider", "chatgpt")
	assertContains(t, m.View().WindowTitle, "Sign in")
	if strings.Contains(liveRowText(m), "Ready") {
		t.Error("sign-in claims a thread is ready")
	}
	return m, caller, start
}

func TestFirstRunCancelKeepsDraftWithoutReopening(t *testing.T) {
	t.Parallel()
	m, caller, start := firstRunPicker(t)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	assertContains(t, liveRowText(m), "/login")
	m.applyResult(start)
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.login != nil || m.input.composer.Value() != "keep this draft" || strings.Contains(liveRowText(m), "Ready") {
		t.Fatalf("cancel reopened login, lost the draft or claimed readiness: %s", m.View().Content)
	}
	assertContains(t, liveRowText(m), "/login")
	if got := callMethods(caller.calls); !slices.Equal(got, []string{"thread/start", rpc.MethodAuthProviders}) {
		t.Fatalf("cancel or duplicate startup issued calls %q", got)
	}
}

func TestFirstRunTitleTracksStartupAndUnknownDelivery(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m.conn.product = "dal"
	open := m.startThread()
	assertContains(t, m.View().WindowTitle, "Starting")
	assertContains(t, liveRowText(m), "Starting")
	start := open().(resultMsg)
	start.value = &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "t1", Name: "Plan"}, Model: "local/demo"}
	m.applyResult(start)
	assertContains(t, m.View().WindowTitle, "Plan", "Ready")
	m.applyResult(resultMsg{op: "send", text: "sent once", err: rpc.NativeKind(rpc.ErrorUnknownOutcome)})
	assertContains(t, m.View().WindowTitle, "Plan", "Unknown")
	assertContains(t, liveRowText(m), "Unknown")
}

func TestFirstRunConfiguredSkipsLoginAndWaitsForEnter(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{Model: "local/demo"})
	m.input.composer.SetValue("kept draft")
	start := m.startThread()().(resultMsg)
	start.value = &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "ready"}, Model: "local/demo"}
	commandMsgs(m.applyResult(start))
	if m.login != nil || m.thread.id != "ready" || m.input.composer.Value() != "kept draft" {
		t.Fatalf("configured startup lost draft or opened login: %s", m.View().Content)
	}
	if got := callMethods(caller.calls); !slices.Equal(got, []string{"thread/start"}) {
		t.Fatalf("configured startup issued calls %q", got)
	}
	commandMsgs(m.submitPrompt())
	requireLastPrompt(t, caller.calls, 2, "turn/start", "kept draft")
}

func signedInFirstRun(t *testing.T) (model, *fakeCaller) {
	t.Helper()
	m, caller, _ := firstRunPicker(t)
	m = typeText(t, m, "chatgpt")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	authenticate := m.loginKey(press(tea.KeyEnter, 0, ""))
	if authenticate == nil {
		t.Fatal("provider picker did not offer sign-in")
	}
	started := authenticate().(resultMsg)
	status := started.value.(*rpc.AuthStatus)
	status.Challenge = &rpc.AuthChallenge{Kind: rpc.AuthFlowBrowserCallback, AuthorizationURL: "https://example.test/start"}
	m.applyResult(started)
	if m.login == nil || m.login.txID != "tx-1" || m.login.provider.Target.ID != "chatgpt" {
		t.Fatal("provider transaction was not waiting for confirmation")
	}
	notify := newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"tx-1","target":{"kind":"provider","id":"chatgpt"},"provider":"chatgpt","state":"succeeded","success":true}`))
	m, _ = drive(t, m, notify)
	assertContains(t, m.notice, "chatgpt", "/model", "/preset")
	assertContains(t, liveRowText(m), "/model", "/preset")
	if m.login != nil || !slices.Equal(callMethods(caller.calls), []string{"thread/start", rpc.MethodAuthProviders, rpc.MethodAuthStart}) {
		t.Fatalf("sign-in opened a thread or sent a draft: %q", callMethods(caller.calls))
	}
	return m, caller
}

func TestFirstRunStartsOnceOnlyAfterModelOrPreset(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"model", "preset"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			m, caller := signedInFirstRun(t)
			failed := m.executeSlash(command, "unavailable")().(resultMsg)
			failed.err = errors.New("not saved")
			commandMsgs(m.applyResult(failed))
			if len(caller.calls) != 4 {
				t.Fatalf("failed selection started a thread: %q", callMethods(caller.calls))
			}
			selected := m.executeSlash(command, "openai/demo")().(resultMsg)
			if command == "preset" {
				response, ok := selected.value.(*rpc.PresetListResult)
				if !ok {
					t.Fatal("preset ignored the configured model returned by the host")
				}
				response.Roles = map[string]rpc.RoleOverrideState{rpc.PresetRoleDefault: {Model: "openai/demo"}}
			}
			verifyFirstStart(t, &m, caller, selected)
		})
	}
}

func TestFirstRunFailedStartupDoesNotLoopBackToLogin(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m.input.composer.SetValue("not sent")
	start := m.startThread()().(resultMsg)
	start.err = &rpc.RPCError{Message: "workspace unavailable"}
	commandMsgs(m.applyResult(start))
	assertContains(t, m.notice, "workspace unavailable", "/new")
	commandMsgs(m.submitPrompt())
	if m.login != nil || m.input.composer.Value() != "not sent" || len(caller.calls) != 1 {
		t.Fatalf("failed startup opened login, sent the draft or retried on Enter: %q", callMethods(caller.calls))
	}
	assertContains(t, m.notice, "/new")
	explicit := m.newThread()().(resultMsg)
	explicit.err = &rpc.RPCError{Message: "agent: no model is configured; pick one with /model"}
	commandMsgs(m.applyResult(explicit))
	if m.login != nil || len(caller.calls) != 2 {
		t.Fatal("explicit /new restarted onboarding")
	}
	assertContains(t, m.notice, "/model", "/preset")
}

func TestFirstRunLateModelReplyCannotOverrideResume(t *testing.T) {
	t.Parallel()
	m, caller := signedInFirstRun(t)
	selected := m.executeSlash("model", "openai/demo")().(resultMsg)
	resumed := m.resumeThread("t1")().(resultMsg)
	commandMsgs(m.applyResult(resumed))
	commandMsgs(m.applyResult(selected))
	if m.thread.modelName != "local/qwen-test" || m.thread.id != "t1" || m.input.composer.Value() != "keep this draft" {
		t.Fatalf("late selection changed resumed thread: %q, %q, %q", m.thread.id, m.thread.modelName, m.input.composer.Value())
	}
	if got := callMethods(caller.calls); !slices.Equal(got, []string{"thread/start", rpc.MethodAuthProviders, rpc.MethodAuthStart, "config/value/write", "thread/resume"}) {
		t.Fatalf("superseded startup caused extra work: %q", got)
	}
}

func TestFirstRunModelSelectionWaitsForEffort(t *testing.T) {
	t.Parallel()
	m, caller := signedInFirstRun(t)
	m.applyResult(resultMsg{op: "models", value: &rpc.ModelListResponse{}})
	assertContains(t, m.notice, "no models", "/login")
	m.applyResult(resultMsg{op: "models", value: &rpc.ModelListResponse{Data: listModels()}})
	m.listKey(press(tea.KeyRight, 0, ""))
	selectModel := m.listKey(press(tea.KeyEnter, 0, ""))
	if selectModel == nil {
		t.Fatal("Enter did not save the highlighted model")
	}
	modelSaved := selectModel().(resultMsg)
	effort := m.applyResult(modelSaved)
	if effort == nil {
		t.Fatal("model selection lost the chosen effort")
	}
	effortSaved := effort().(resultMsg)
	commandMsgs(m.applyResult(modelSaved))
	if got := callMethods(caller.calls[3:]); !slices.Equal(got, []string{"config/value/write", "config/value/write"}) {
		t.Fatalf("thread started before effort save: %q", got)
	}
	commandMsgs(m.applyResult(effortSaved))
	if got := callMethods(caller.calls[5:]); !slices.Equal(got, []string{"thread/start"}) {
		t.Fatalf("after effort confirmation: %q", got)
	}
}

func TestFirstRunPresetResetOrMissingDefaultCannotStart(t *testing.T) {
	t.Parallel()
	m, caller := signedInFirstRun(t)
	for _, name := range []string{"", "incomplete"} {
		selected := m.setPresetWithScope(name, rpc.PresetScopeGlobal, name == "")().(resultMsg)
		if result, ok := selected.value.(*rpc.PresetListResult); ok && name == "" {
			result.Roles = map[string]rpc.RoleOverrideState{rpc.PresetRoleDefault: {Model: "inherited/model"}}
		}
		commandMsgs(m.applyResult(selected))
	}
	for _, call := range caller.calls[3:] {
		if call.method == "thread/start" || call.method == "turn/start" {
			t.Fatalf("reset or unresolved default started work: %q", callMethods(caller.calls))
		}
	}
	if m.input.composer.Value() != "keep this draft" {
		t.Fatal("preset reset consumed the draft")
	}
}

func verifyFirstStart(t *testing.T, m *model, caller *fakeCaller, selected resultMsg) {
	t.Helper()
	messages := commandMsgs(m.applyResult(selected))
	commandMsgs(m.applyResult(selected))
	for _, msg := range messages {
		started, ok := msg.(resultMsg)
		if !ok || started.op != "new" {
			continue
		}
		started.value = &rpc.ThreadStartResponse{Thread: rpc.Thread{ID: "first"}, Model: "openai/demo"}
		commandMsgs(m.applyResult(started))
	}
	commandMsgs(m.applyResult(selected))
	if m.thread.id != "first" || m.input.composer.Value() != "keep this draft" {
		t.Fatalf("wrong thread %q or draft %q after startup", m.thread.id, m.input.composer.Value())
	}
	checkFirstStartCalls(t, caller.calls[1:])
}

func checkFirstStartCalls(t *testing.T, calls []callRecord) {
	t.Helper()
	starts := 0
	for _, call := range calls {
		switch call.method {
		case "thread/start":
			starts++
			checkFirstStartParams(t, call.params.(rpc.ThreadStartParams))
		case "turn/start", "turn/steer":
			t.Fatal("configuration sent the draft without Enter")
		}
	}
	if starts != 1 {
		t.Fatalf("wanted one successful start after the initial rejection, calls %q", callMethods(calls))
	}
}

func checkFirstStartParams(t *testing.T, params rpc.ThreadStartParams) {
	t.Helper()
	if params.Model != "openai/demo" || params.ApprovalPolicy != "untrusted" || params.Sandbox != "read-only" {
		t.Fatalf("wrong model or changed authority: %+v", params)
	}
}

type threadDirCaller struct {
	fakeCaller
	resumeCwds  map[string]string
	resumeErr   error
	execCwds    []string
	searchRoots [][]string
}

func (f *threadDirCaller) Call(ctx context.Context, method string, params, result any) error {
	switch method {
	case "thread/resume":
		return f.callResume(result, params)
	case "thread/read":
		return errors.New("resume must use one coherent snapshot")
	case "thread/start":
		return f.callStart(result)
	case "command/exec":
		return f.callExec(result, params)
	case "fuzzyFileSearch":
		return f.callFileSearch(params)
	}
	return f.fakeCaller.Call(ctx, method, params, result)
}

func (f *threadDirCaller) callResume(result any, params any) error {
	if f.resumeErr != nil {
		return f.resumeErr
	}
	out, ok := result.(*rpc.ThreadResumeResponse)
	if !ok {
		return errors.New("unexpected thread/resume result")
	}
	id := params.(rpc.ThreadResumeParams).ThreadID
	out.Thread = rpc.Thread{ID: id, Name: "resumed"}
	out.Cwd = f.resumeCwds[id]
	out.Model = "local/qwen-test"
	return nil
}

func (f *threadDirCaller) callStart(result any) error {
	out, ok := result.(*rpc.ThreadStartResponse)
	if !ok {
		return errors.New("unexpected thread/start result")
	}
	out.Thread = rpc.Thread{ID: "t9", Name: "started"}
	out.Cwd = "/elsewhere"
	out.Model = "server-model"
	return nil
}

func (f *threadDirCaller) callExec(result any, params any) error {
	f.execCwds = append(f.execCwds, params.(shellParams).Cwd)
	out, ok := result.(*rpc.CommandExecResponse)
	if !ok {
		return errors.New("unexpected command/exec result")
	}
	out.Stdout = "hi\n"
	return nil
}

func (f *threadDirCaller) callFileSearch(params any) error {
	f.searchRoots = append(f.searchRoots, params.(fileSearchParams).Roots)
	return nil
}

func resumedDirModel(t *testing.T, cwds map[string]string) (*threadDirCaller, model) {
	t.Helper()
	caller := &threadDirCaller{resumeCwds: cwds}
	m := newTestModel(caller, Options{Cwd: "/work"})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	return caller, m
}

func resumeDrive(t *testing.T, m model, id string) model {
	t.Helper()
	m, _ = drive(t, m, m.resumeThread(id)())
	return m
}

func TestShellRunsInResumedThreadDirectory(t *testing.T) {
	t.Run("resumed directory reaches shell and file search", testResumedDirectoryReachesShellAndFileSearch)
	t.Run("folder help and welcome show the supplied directory", testFolderHelpShowsResumedDirectory)
	t.Run("start response directory replaces launch input", testStartResponseDirectoryReplacesLaunchInput)
	t.Run("switch to another resumed directory", testSwitchToAnotherResumedDirectory)
	t.Run("failed resume keeps the previous directory", testFailedResumeKeepsPreviousDirectory)
	t.Run("before a thread opens uses the launch directory", testBeforeThreadUsesLaunchDirectory)
}

func testResumedDirectoryReachesShellAndFileSearch(t *testing.T) {
	caller, m := resumedDirModel(t, map[string]string{"t1": "/other"})
	m = resumeDrive(t, m, "t1")
	m, command := typeCommand(t, m, "@mod")
	m = runFileSearch(t, m, command)
	if len(caller.searchRoots) != 1 || len(caller.searchRoots[0]) != 1 || caller.searchRoots[0][0] != "/other" {
		t.Fatalf("file search roots = %q, want [[/other]]", caller.searchRoots)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m.input.composer.SetValue("")
	shellSubmit(t, shellType(t, m, "!pwd"))
	if len(caller.execCwds) != 1 || caller.execCwds[0] != "/other" {
		t.Fatalf("command/exec cwds = %q, want [/other]", caller.execCwds)
	}
}

func testFolderHelpShowsResumedDirectory(t *testing.T) {
	_, m := resumedDirModel(t, map[string]string{"t1": "/other"})
	if row := bandRowOf(m); strings.Contains(row, "other") {
		t.Fatalf("band shows the resumed directory before a resume: %q", row)
	}
	m = resumeDrive(t, m, "t1")
	if row := bandRowOf(m); !strings.Contains(row, "other") {
		t.Fatalf("band lacks the resumed directory: %q", row)
	}
	m, _ = drive(t, m, press('?', 0, "?"))
	legend := strings.Join(m.helpBody(), "\n")
	if !strings.Contains(legend, "other") || !strings.Contains(legend, "folder") {
		t.Fatalf("help legend lacks the resumed directory: %q", legend)
	}
	welcome := strings.Join(m.welcomeLines(m.thread.modelName), "\n")
	if !strings.Contains(welcome, "/other") {
		t.Fatalf("welcome lacks the resumed directory: %q", welcome)
	}
}

func testStartResponseDirectoryReplacesLaunchInput(t *testing.T) {
	caller, m := resumedDirModel(t, nil)
	m, _ = drive(t, m, m.newThread()())
	if got := m.workDir(); got != "/elsewhere" {
		t.Fatalf("workDir after thread/start = %q, want /elsewhere", got)
	}
	shellSubmit(t, shellType(t, m, "!pwd"))
	if len(caller.execCwds) != 1 || caller.execCwds[0] != "/elsewhere" {
		t.Fatalf("command/exec cwds = %q, want [/elsewhere]", caller.execCwds)
	}
}

func testSwitchToAnotherResumedDirectory(t *testing.T) {
	caller, m := resumedDirModel(t, map[string]string{"t1": "/other", "t2": "/moved"})
	m = resumeDrive(t, m, "t1")
	m = resumeDrive(t, m, "t2")
	shellSubmit(t, shellType(t, m, "!pwd"))
	if len(caller.execCwds) != 1 || caller.execCwds[0] != "/moved" {
		t.Fatalf("command/exec cwds = %q, want [/moved]", caller.execCwds)
	}
}

func testFailedResumeKeepsPreviousDirectory(t *testing.T) {
	caller, m := resumedDirModel(t, map[string]string{"t1": "/other", "t2": "/moved"})
	m = resumeDrive(t, m, "t1")
	caller.resumeErr = errors.New("resume failed")
	m = resumeDrive(t, m, "t2")
	if got := m.workDir(); got != "/other" {
		t.Fatalf("workDir after failed resume = %q, want /other", got)
	}
	if m.thread.id != "t1" {
		t.Fatalf("thread id after failed resume = %q, want t1", m.thread.id)
	}
	shellSubmit(t, shellType(t, m, "!pwd"))
	if len(caller.execCwds) != 1 || caller.execCwds[0] != "/other" {
		t.Fatalf("command/exec cwds = %q, want [/other]", caller.execCwds)
	}
}

func testBeforeThreadUsesLaunchDirectory(t *testing.T) {
	caller, m := resumedDirModel(t, map[string]string{"t1": "/other"})
	m, command := typeCommand(t, m, "@mod")
	m = runFileSearch(t, m, command)
	if len(caller.searchRoots) != 1 || len(caller.searchRoots[0]) != 1 || caller.searchRoots[0][0] != "/work" {
		t.Fatalf("file search roots = %q, want [[/work]]", caller.searchRoots)
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m.input.composer.SetValue("")
	m = shellSubmit(t, shellType(t, m, "!pwd"))
	if len(caller.execCwds) != 1 || caller.execCwds[0] != "/work" {
		t.Fatalf("command/exec cwds = %q, want [/work]", caller.execCwds)
	}
	if row := bandRowOf(m); !strings.Contains(row, "work") {
		t.Fatalf("band lacks the launch directory: %q", row)
	}
	if welcome := strings.Join(m.welcomeLines(m.thread.modelName), "\n"); !strings.Contains(welcome, "/work") {
		t.Fatalf("welcome lacks the launch directory: %q", welcome)
	}
}

func TestLongResumedThreadPrintsItsCutNote(t *testing.T) {
	t.Parallel()
	turn := rpc.Turn{ID: "turn-1", Status: "completed"}
	for i := range 201 {
		turn.Items = append(turn.Items, rpc.Item{Type: "agentMessage", ID: fmt.Sprintf("a%03d", i), Text: fmt.Sprintf("answer-%03d", i)})
	}
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = loadThread(t, m, turn)
	notes := slices.DeleteFunc(slices.Clone(m.out.entries), func(e entry) bool { return !strings.HasPrefix(e.key, "earlier:") })
	if len(notes) != 1 || notes[0].key != "earlier:t1:1" || stripANSI(notes[0].text) != "  1 earlier item not shown; the replay keeps the newest 200" {
		t.Fatalf("cut notes = %+v, want one earlier:t1:1 naming the 1 dropped item and the 200 cap", notes)
	}
	if entriesHolding(m, "answer-000") != 0 || entriesHolding(m, "answer-001") != 1 || entriesHolding(m, "answer-200") != 1 {
		t.Fatal("the resume did not keep exactly the newest 200 items")
	}
}
