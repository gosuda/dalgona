package orchestrate_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	corescript "github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

func TestWorkflowReplaysRecordedEffectsAfterCrash(t *testing.T) {
	t.Parallel()
	code := "ctx.tools.exec(command = \"echo one >> log.txt\")\nctx.tools.exec(command = \"echo two >> log.txt\")\n" +
		"a = ctx.judge(\"hold\", {\"ok\": {\"type\": \"noul\"}})\nctx.tools.exec(command = \"echo three >> log.txt\")\na.answers[\"ok\"].noul\n"
	crashed, threadID, home := crashWorkflow(t, code)
	judge := newJudgeServer(t, nil)
	revived, events := reviveWorkflow(t, crashed.cwd, home, threadID, judge)
	log, err := os.ReadFile(filepath.Join(crashed.cwd, "log.txt"))
	if err != nil || !slices.Equal(logLines(log), []string{"one", "two", "three"}) {
		t.Fatalf("log = %q, %v", log, err)
	}
	if judge.requests.Load() != 1 || revived.model.requests("dalgona run flow.star") != 0 {
		t.Fatalf("judge requests = %d, model requests = %d", judge.requests.Load(), revived.model.requests("dalgona run flow.star"))
	}
	completed, turn := workflowOutcome(events)
	if len(completed) != 1 || !completed[0].OK || !strings.Contains(string(completed[0].Value), "0.9") || turn.Status != "completed" {
		t.Fatalf("script.completed = %+v, turn = %+v", completed, turn)
	}
}

func TestScriptHostWiresCommandsRunCommandAndSessionStart(t *testing.T) {
	t.Parallel()
	logs := &lockedBuffer{}
	pluginSrc := `
def on_start(ctx, ev):
    ctx.log("started:" + ev["thread"])

def run_echo(ctx, args):
    out = ctx.tools.exec(command = "echo cmd-" + args)
    return {"arg": args, "ran": len(out) > 0}

on("session_start", on_start)
command("echo-cmd", "Echo an argument through exec.", run_echo)
`
	h := newHostHarness(t, func(h *hostHarness) {
		h.scripts.Plugins = loadPlugins(t, map[string]string{"wired.star": pluginSrc})
		h.scripts.Core.Logger = slog.New(slog.NewTextHandler(logs, nil))
	})
	commands := orchestrate.PluginCommands(h.scripts)
	if len(commands) != 1 || commands[0].Name != "echo-cmd" {
		t.Fatalf("PluginCommands = %+v, want echo-cmd", commands)
	}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if err = orchestrate.EmitSessionStart(t.Context(), thread, h.scripts); err != nil {
		t.Fatalf("EmitSessionStart = %v", err)
	}
	if !strings.Contains(logs.String(), "started:"+thread.ID()) {
		t.Fatalf("session_start hook did not log thread id; logs = %s", logs.String())
	}
	assertWiredPluginCommand(t, thread, h)
}

func assertWiredPluginCommand(t *testing.T, thread *agent.Thread, h *hostHarness) {
	t.Helper()
	outcome, err := orchestrate.RunPluginCommand(t.Context(), thread, h.scripts, orchestrate.CommandCall{Name: "echo-cmd", Args: "ok"})
	if err != nil {
		t.Fatalf("RunPluginCommand = %v", err)
	}
	if outcome.Status != corescript.StatusCompleted || string(outcome.Value) != `{"arg":"ok","ran":true}` {
		t.Fatalf("RunPluginCommand outcome = %+v", outcome)
	}
	events := h.events(thread.ID())
	if got := countEvents(events, event.TypeScriptCompleted); got != 2 {
		t.Fatalf("script.completed count = %d, want 2 (session_start + command)", got)
	}
}

func logLines(data []byte) []string {
	raw := strings.Split(string(data), "\n")
	if len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		lines = append(lines, strings.TrimRight(line, " \r"))
	}
	return lines
}

func crashWorkflow(t *testing.T, code string) (*hostHarness, string, string) {
	t.Helper()
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	crashed := newHostHarness(t, withJudge(newJudgeServer(t, hold)))
	thread, err := crashed.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = orchestrate.RunThreadWorkflow(t.Context(), thread, crashed.scripts, orchestrate.Workflow{ID: thread.ID(), Entry: "flow.star", Source: []byte(code)})
	}()
	crashed.await(thread.ID(), nestedDone(thread.ID()+"/2"))
	home := t.TempDir()
	copyHome(t, crashed.home, home)
	return crashed, thread.ID(), home
}

func reviveWorkflow(t *testing.T, cwd, home, threadID string, judge *judgeServer) (*hostHarness, []event.Seqd) {
	t.Helper()
	revived := newHostHarness(t, withJudge(judge), func(h *hostHarness) { h.cwd, h.cfg.Config.Cwd = cwd, cwd })
	revived.open(home)
	if err := revived.host.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	resumed, err := revived.host.Resume(t.Context(), threadID)
	if err != nil {
		t.Fatal(err)
	}
	return revived, revived.idle(resumed)
}

func workflowOutcome(events []event.Seqd) ([]event.ScriptCompleted, event.TurnCompleted) {
	var completed []event.ScriptCompleted
	var turn event.TurnCompleted
	for _, item := range events {
		switch value := item.Event.(type) {
		case event.ScriptCompleted:
			completed = append(completed, value)
		case event.TurnCompleted:
			turn = value
		}
	}
	return completed, turn
}
