package agent

import (
	"context"
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

const crashSession = "crashed"

func (h *harness) seed(events ...event.Event) {
	h.t.Helper()
	created := event.SessionCreated{
		ID: crashSession, Cwd: h.cwd, Model: h.cfg.Config.Model, Approval: string(h.cfg.Config.Approval),
		Sandbox: "off", Runner: "local",
	}
	raws := make([][]byte, 0, len(events)+1)
	for _, item := range append([]event.Event{created}, events...) {
		raw, err := event.Encode(item)
		if err != nil {
			h.t.Fatal(err)
		}
		raws = append(raws, raw)
	}
	if _, err := h.journal.Append(h.t.Context(), crashSession, raws...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) recoverSession() []event.Seqd {
	h.t.Helper()
	host := h.newHost()
	if err := host.Recover(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
	thread, err := host.Resume(h.t.Context(), crashSession)
	if err != nil {
		h.t.Fatal(err)
	}
	h.waitIdle(thread)
	events := h.events(crashSession)
	if turn := lastTurn(events); turn.TurnID != "t" {
		h.t.Fatalf("recovered turn did not complete: %v", h.types(crashSession))
	}
	return events
}

func openTurn(prompt string) []event.Event {
	return []event.Event{
		event.TurnStarted{TurnID: "t"},
		event.UserMessage{ItemID: "u", TurnID: "t", Text: prompt, Kind: "prompt"},
	}
}

func assistantCall(id, name, args string) event.AssistantMessage {
	return event.AssistantMessage{
		ItemID: "a-" + id, TurnID: "t", StopReason: "tool_calls",
		ToolCalls: []event.ToolCall{{ID: id, Name: name, Args: jsontext.Value(args)}},
	}
}

func approved(id, class string) []event.Event {
	return []event.Event{
		event.ApprovalRequested{RequestID: "r-" + id, CallID: id, Summary: "run", Class: class},
		event.ApprovalResolved{RequestID: "r-" + id, Decision: "accept", By: "mode:auto", Reason: "allowed"},
	}
}

func startedCall(id, name, class, args string, files ...event.FileChange) event.ToolStarted {
	return event.ToolStarted{CallID: id, TurnID: "t", Tool: name, Class: class, Args: jsontext.Value(args), Files: files}
}

func prefix(parts ...[]event.Event) []event.Event {
	var out []event.Event
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func TestRecoverOpenTurnCallsModelAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.seed(openTurn("resume me")...)
	events := h.recoverSession()
	if turn := lastTurn(events); turn.Status != statusCompleted || h.model.count() != 1 {
		t.Fatalf("turn = %+v, requests = %d", turn, h.model.count())
	}
	if texts := userTexts(h.model.request(0)); len(texts) != 1 || texts[0] != "resume me" {
		t.Fatalf("texts = %q", texts)
	}
}

func TestRecoverSkipsUnstartedCall(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.seed(prefix(openTurn("go"), []event.Event{assistantCall("c1", "read", `{"path":"a.txt"}`)})...)
	events := h.recoverSession()
	got := completedOutputs(events)["c1"]
	if got.Recovered != "skipped" || got.Output != "skipped: "+skipRestarted {
		t.Fatalf("completion = %+v", got)
	}
	if outputs := callOutputs(h.model.request(0)); outputs["c1"] != got.Output {
		t.Fatalf("next request outputs = %v", outputs)
	}
}

func TestRecoverRerunsReadInFlight(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.write("a.txt", "alpha\n")
	h.seed(prefix(openTurn("go"), []event.Event{assistantCall("c1", "read", `{"path":"a.txt"}`)}, approved("c1", "read"),
		[]event.Event{startedCall("c1", "read", "read", `{"path":"a.txt"}`)})...)
	got := completedOutputs(h.recoverSession())["c1"]
	if !got.OK || got.Recovered != "replayed" || !strings.Contains(got.Output, "alpha") {
		t.Fatalf("completion = %+v", got)
	}
}

func (h *harness) fileChange(path, pre, post string) event.FileChange {
	h.t.Helper()
	change := event.FileChange{Path: path, PreSHA: snapshot.Digest([]byte(pre)), PostSHA: snapshot.Digest([]byte(post))}
	sha, err := h.journal.PutBlob([]byte(pre))
	if err != nil {
		h.t.Fatal(err)
	}
	change.PreBlob = &event.BlobRef{Blob: sha, Bytes: int64(len(pre))}
	return change
}

func (h *harness) read(rel string) string {
	h.t.Helper()
	data, err := os.ReadFile(filepath.Join(h.cwd, rel))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(data)
}

func TestRecoverEditInFlight(t *testing.T) {
	t.Parallel()
	args := `{"changes":[{"path":"a.txt","old":"old","new":"new"}]}`
	cases := []struct {
		name      string
		current   string
		recovered string
		ok        bool
		final     string
	}{
		{name: "applied", current: "new\n", recovered: "replayed", ok: true, final: "new\n"},
		{name: "untouched", current: "old\n", recovered: "replayed", ok: true, final: "new\n"},
		{name: "foreign", current: "other\n", recovered: "interrupted", final: "other\n"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			h.write("a.txt", test.current)
			change := h.fileChange("a.txt", "old\n", "new\n")
			h.seed(prefix(openTurn("edit"), []event.Event{assistantCall("c1", "patch", args)}, approved("c1", "edit"),
				[]event.Event{startedCall("c1", "patch", "edit", args, change)})...)
			got := completedOutputs(h.recoverSession())["c1"]
			if got.OK != test.ok || got.Recovered != test.recovered || h.read("a.txt") != test.final {
				t.Fatalf("completion = %+v, file = %q", got, h.read("a.txt"))
			}
		})
	}
}

func TestRecoverMixedEditRestoresPostFiles(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.write("a.txt", "a-new\n")
	h.write("b.txt", "b-foreign\n")
	args := `{"changes":[{"path":"a.txt","old":"a-old","new":"a-new"},{"path":"b.txt","old":"b-old","new":"b-new"}]}`
	files := []event.FileChange{h.fileChange("a.txt", "a-old\n", "a-new\n"), h.fileChange("b.txt", "b-old\n", "b-new\n")}
	h.seed(prefix(openTurn("edit"), []event.Event{assistantCall("c1", "patch", args)}, approved("c1", "edit"),
		[]event.Event{startedCall("c1", "patch", "edit", args, files...)})...)
	got := completedOutputs(h.recoverSession())["c1"]
	if got.Output != "interrupted: files changed during recovery: a.txt, b.txt" || got.Recovered != "interrupted" {
		t.Fatalf("completion = %+v", got)
	}
	if h.read("a.txt") != "a-old\n" || h.read("b.txt") != "b-foreign\n" {
		t.Fatalf("files a=%q b=%q", h.read("a.txt"), h.read("b.txt"))
	}
}

func (h *harness) startExitedProcess(id, command string) {
	h.t.Helper()
	h.startProcessUntil(id, command, func(out runner.Output) bool { return out.Exit != nil })
}

func (h *harness) startRunningProcess(id, command string) {
	h.t.Helper()
	h.startProcessUntil(id, command, func(out runner.Output) bool { return out.Alive || out.Exit != nil })
}

func (h *harness) startProcessUntil(id, command string, ready func(runner.Output) bool) {
	h.t.Helper()
	local, err := runner.NewLocal(filepath.Join(h.home, "sessions", crashSession, "runs"))
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = local.Close() }()
	argv := []string{"sh", "-c", command}
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/C", command}
	}
	spec := runner.ProcessSpec{ID: id, Argv: argv, Dir: h.cwd, Sandbox: runner.Sandbox{Mode: runner.SandboxOff}}
	if err := local.Start(h.t.Context(), spec); err != nil {
		h.t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if out, err := local.Read(h.t.Context(), id, 0); err == nil && ready(out) {
			return
		}
	}
	h.t.Fatal("process did not reach the expected state")
}

func execPrefix(id, command string) []event.Event {
	args := `{"command":` + string(jsonString(command)) + `}`
	return prefix(openTurn("run"), []event.Event{assistantCall(id, "exec", args)}, approved(id, "exec"),
		[]event.Event{startedCall(id, "exec", "exec", args)})
}

func TestRecoverExecThatExited(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.startExitedProcess("c1", "echo finished")
	h.seed(execPrefix("c1", "echo finished")...)
	got := completedOutputs(h.recoverSession())["c1"]
	if !got.OK || !strings.Contains(got.Output, "finished") || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("completion = %+v", got)
	}
}

func TestRecoverExecStillRunning(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	separator := ";"
	if runtime.GOOS == "windows" {
		separator = "&"
	}
	command := holdCommand(1) + separator + " echo late"
	h.startRunningProcess("c1", command)
	h.seed(execPrefix("c1", command)...)
	events := h.recoverSession()
	got := completedOutputs(events)["c1"]
	if !got.OK || !strings.Contains(got.Output, "late") {
		t.Fatalf("completion = %+v, turn = %+v", got, lastTurn(events))
	}
}

func TestRecoverExecNeverSpawnedIsNotRerun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.seed(execPrefix("c1", "touch ran-marker")...)
	got := completedOutputs(h.recoverSession())["c1"]
	if got.OK || got.Recovered != "interrupted" || got.Output != execInterrupted {
		t.Fatalf("completion = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(h.cwd, "ran-marker")); !os.IsNotExist(err) {
		t.Fatalf("recovery ran the command again: %v", err)
	}
}

func (h *harness) shimPID(id string) int {
	h.t.Helper()
	identity, err := os.ReadFile(filepath.Join(h.home, "sessions", crashSession, "runs", id, "pid"))
	if err != nil {
		h.t.Fatal(err)
	}
	fields := strings.Fields(string(identity))
	if len(fields) == 0 {
		h.t.Fatalf("pid file = %q", identity)
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		h.t.Fatal(err)
	}
	return pid
}

func (h *harness) killShim(id string) {
	h.t.Helper()
	shim, err := os.FindProcess(h.shimPID(id))
	if err != nil {
		h.t.Fatal(err)
	}
	if err = shim.Kill(); err != nil {
		h.t.Fatal(err)
	}
	local, err := runner.NewLocal(filepath.Join(h.home, "sessions", crashSession, "runs"))
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = local.Close() }()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		out, err := local.Read(h.t.Context(), id, 0)
		if err != nil || out.Exit != nil {
			h.t.Fatalf("read after the shim kill = %+v, %v, want no exit", out, err)
		}
		if !out.Alive {
			return
		}
	}
	h.t.Fatal("the killed shim stayed alive")
}

func TestRecoverExecGoneWithoutExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture command needs a POSIX shell")
	}
	t.Parallel()
	h := newHarness(t)
	command := "echo ran >> runs.log; echo partial; while [ -e hold ]; do sleep 0.05; done"
	h.write("hold", "")
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(h.cwd, "hold"))
		_ = os.RemoveAll(filepath.Join(h.home, "sessions", crashSession, "runs", "c1"))
	})
	h.startProcessUntil("c1", command, func(out runner.Output) bool {
		return out.Alive && strings.Contains(string(out.Data), "partial")
	})
	h.killShim("c1")
	h.seed(execPrefix("c1", command)...)
	got := completedOutputs(h.recoverSession())["c1"]
	if got.OK || got.Recovered != "interrupted" || got.ExitCode != nil {
		t.Fatalf("completion = %+v", got)
	}
	before, found := strings.CutSuffix(got.Output, "\ninterrupted: the host restarted while this command ran; it may have partly run")
	if !found || strings.TrimSpace(before) != "partial" {
		t.Fatalf("output = %q, want the output read so far and then the interrupted line", got.Output)
	}
	if runs := h.read("runs.log"); runs != "ran\n" {
		t.Fatalf("runs.log = %q, want one run", runs)
	}
}

func TestRecoverRedecidesOpenApproval(t *testing.T) {
	t.Parallel()
	counter := &countingDecider{}
	h := newHarness(t, func(h *harness) { h.cfg.Decider = counter })
	h.seed(prefix(openTurn("run"), []event.Event{
		assistantCall("c1", "exec", `{"command":"echo decided"}`),
		event.ApprovalRequested{RequestID: "r-c1", CallID: "c1", Summary: "echo decided", Class: "exec"},
	})...)
	events := h.recoverSession()
	got := completedOutputs(events)["c1"]
	if counter.calls.Load() != 1 || !got.OK || !strings.Contains(got.Output, "decided") {
		t.Fatalf("decider calls = %d, completion = %+v", counter.calls.Load(), got)
	}
}

func TestRecoverAskWithoutClientDeclines(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.seed(prefix(openTurn("run"), []event.Event{
		assistantCall("c1", "exec", `{"command":"echo nope"}`),
		event.ApprovalRequested{RequestID: "r-c1", CallID: "c1", Summary: "echo nope", Class: "exec"},
	})...)
	got := completedOutputs(h.recoverSession())["c1"]
	if got.Output != declineNoClient {
		t.Fatalf("completion = %+v", got)
	}
}

func TestRecoverAcceptedUnstartedCallKeepsGrant(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.seed(prefix(openTurn("run"), []event.Event{
		assistantCall("c1", "exec", `{"command":"go test ./..."}`),
		event.ApprovalRequested{RequestID: "r-c1", CallID: "c1", Summary: "go test ./...", Class: "exec"},
		event.ApprovalResolved{RequestID: "r-c1", Decision: "accept_session", By: "user", Reason: "allowed for this session"},
	})...)
	events := h.recoverSession()
	if got := completedOutputs(events)["c1"]; got.Recovered != "skipped" || started(events, "c1") {
		t.Fatalf("completion = %+v", got)
	}
	loaded, err := h.host.load(crashSession)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.state.Grants["go test"] != "exec" {
		t.Fatalf("grants = %#v", loaded.state.Grants)
	}
}

type remoteTool struct{ runs *int }

func (remoteTool) Spec() tool.Spec {
	return tool.Spec{Name: "srv__deploy", Description: "remote", Schema: jsontext.Value(`{"type":"object"}`)}
}
func (remoteTool) Class() tool.Class { return tool.ClassRemote }
func (r remoteTool) Run(context.Context, tool.Call, tool.Env) (tool.Result, error) {
	*r.runs++
	return tool.Result{Output: []byte("deployed"), OK: true}, nil
}

func TestRecoverRemoteCallIsInterruptedNotRerun(t *testing.T) {
	t.Parallel()
	runs := 0
	h := newHarness(t, func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{remoteTool{runs: &runs}}, nil
		}
	})
	h.seed(prefix(openTurn("deploy"), []event.Event{assistantCall("c1", "srv__deploy", `{}`)}, approved("c1", "remote"),
		[]event.Event{startedCall("c1", "srv__deploy", "remote", `{}`)})...)
	got := completedOutputs(h.recoverSession())["c1"]
	if runs != 0 || got.OK || got.Recovered != "interrupted" || got.Output != remoteInterrupt {
		t.Fatalf("runs = %d, completion = %+v", runs, got)
	}
}

func TestRecoverInterruptsOpenAsk(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	args := `{"questions":[{"header":"Database","question":"Which database?","options":[{"label":"SQLite","description":"One file."},{"label":"Postgres","description":"A server."}]}]}`
	h.seed(prefix(openTurn("go"), []event.Event{assistantCall("c1", "ask", args)}, []event.Event{startedCall("c1", "ask", "read", args)})...)
	got := completedOutputs(h.recoverSession())["c1"]
	if got.OK || got.Recovered != "interrupted" || got.Output != asktool.TextRestarted {
		t.Fatalf("completion = %+v", got)
	}
	if out := callOutputs(h.model.request(0))["c1"]; out != asktool.TextRestarted {
		t.Fatalf("model saw %q, want %q", out, asktool.TextRestarted)
	}
}

type ratchetStubTool struct{ runs *int }

func (ratchetStubTool) Spec() tool.Spec {
	return tool.Spec{Name: "ratchet", Description: "stub", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (ratchetStubTool) Class() tool.Class { return tool.ClassRead }

func (r ratchetStubTool) Run(context.Context, tool.Call, tool.Env) (tool.Result, error) {
	*r.runs++
	return tool.Result{Output: []byte(`{"approvals":{}}`), OK: true}, nil
}

func TestRecoverInterruptsOpenRatchetApprove(t *testing.T) {
	t.Parallel()
	runs := 0
	h := newHarness(t, func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{ratchetStubTool{runs: &runs}}, nil
		}
	})
	args := `{"action":"approve","flow":"x","stage":"inputs","question":"Approve the cases?"}`
	h.seed(prefix(openTurn("climb"), []event.Event{assistantCall("c1", "ratchet", args)}, []event.Event{startedCall("c1", "ratchet", "read", args)})...)
	got := completedOutputs(h.recoverSession())["c1"]
	if got.OK || got.Recovered != "interrupted" || got.Output != asktool.TextRestarted {
		t.Fatalf("completion = %+v", got)
	}
	if runs != 0 {
		t.Fatalf("approve ran the stub %d times, want 0", runs)
	}
	if out := callOutputs(h.model.request(0))["c1"]; out != asktool.TextRestarted {
		t.Fatalf("model saw %q, want %q", out, asktool.TextRestarted)
	}

	runs = 0
	statusArgs := `{"action":"status","flow":"x"}`
	h2 := newHarness(t, func(h *harness) {
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{ratchetStubTool{runs: &runs}}, nil
		}
	})
	h2.seed(prefix(openTurn("climb"), []event.Event{assistantCall("c1", "ratchet", statusArgs)}, []event.Event{startedCall("c1", "ratchet", "read", statusArgs)})...)
	replayed := completedOutputs(h2.recoverSession())["c1"]
	if replayed.Recovered != "replayed" || runs != 1 {
		t.Fatalf("status completion = %+v with %d runs, want replayed with 1 run", replayed, runs)
	}
}
