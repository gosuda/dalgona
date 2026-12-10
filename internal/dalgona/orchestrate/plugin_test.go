package orchestrate_test

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	corescript "github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

func TestPluginEffectsAtLoadTimeAreRejected(t *testing.T) {
	for _, effect := range []string{"time.time()", "time.sleep(0)"} {
		home := t.TempDir()
		writePlugin(t, home, "bad.star", "started = "+effect+"\n")
		writePlugin(t, home, "good.star", "def impl(ctx):\n    return 1\ncommand('hi', 'Say hi.', impl)\n")
		plugins, err := orchestrate.LoadPlugins(home)
		if err == nil || !strings.Contains(err.Error(), "plugin bad.star: effects are not allowed at load time") {
			t.Fatalf("%s: load error = %v", effect, err)
		}
		if commands := plugins.Commands(); len(commands) != 1 || commands[0].Name != "hi" {
			t.Fatalf("%s: a bad file blocked the good one: %v", effect, commands)
		}
	}
}

const qualityPlugin = `
def todos(ctx, path = "."):
    found = ctx.tools.search(pattern = "TODO", path = path)
    return {"found": found["args"], "at": time.time() > 0}

tool("quality.todos", "Count TODO markers.\nLonger help.", {"type": "object", "properties": {"path": {"type": "string"}}}, todos)

def guard(ctx, event):
    if event["tool"] == "exec" and "rm -rf" in event["args"]["command"]:
        return {"decision": "deny", "reason": "destructive"}
    if event["tool"] == "read":
        return {"decision": "allow"}
    return None

on("tool_call", guard)

def greet(ctx, args):
    ctx.log("greeted " + args)
    return "hello " + args

command("greet", "Greet someone.", greet)
`

func TestPluginToolRunsAsDurableScript(t *testing.T) {
	j := newScriptJournal(echoTool)
	tools := loadPlugins(t, map[string]string{"quality.star": qualityPlugin}).Tools(j)
	if len(tools) != 1 || tools[0].Spec().Name != "quality.todos" || tools[0].Class() != tool.ClassScript {
		t.Fatalf("plugin tools = %v", tools)
	}
	result, err := tools[0].Run(t.Context(), tool.Call{ID: "call-9", Name: "quality.todos", Args: jsontext.Value(`{"path":"src"}`)}, tool.Env{})
	if err != nil {
		t.Fatal(err)
	}
	got := decodePluginReply(t, result)
	if got.Status != "completed" || string(got.Value) != `{"found":{"pattern":"TODO","path":"src"},"at":true}` {
		t.Fatalf("reply = %+v", got)
	}
	requirePluginRunJournaled(t, j, "call-9")
}

func requirePluginRunJournaled(t *testing.T, j *fakeScriptJournal, id string) {
	t.Helper()
	if rec, ok := j.Lookup(id, 1); !ok || rec.Op != corescript.ToolOp("search") {
		t.Fatalf("inner call not journaled under the plugin run: %+v", rec)
	}
	if start := j.starts[id]; start.Entry != "plugins/quality.star" || string(start.Source) != qualityPlugin {
		t.Fatalf("run start = %+v", start)
	}
}

func TestToolCallHookDecisions(t *testing.T) {
	plugins := loadPlugins(t, map[string]string{"quality.star": qualityPlugin})
	j := newScriptJournal(echoTool)
	cases := []struct {
		call tool.Call
		want orchestrate.HookDecision
	}{
		{tool.Call{ID: "c1", Name: "exec", Args: jsontext.Value(`{"command":"rm -rf /"}`)}, orchestrate.HookDecision{Decision: "deny", Reason: "destructive", By: "hook:quality.star:guard"}},
		{tool.Call{ID: "c2", Name: "read", Args: jsontext.Value(`{"path":"a"}`)}, orchestrate.HookDecision{Decision: "allow", By: "hook:quality.star:guard"}},
		{tool.Call{ID: "c3", Name: "exec", Args: jsontext.Value(`{"command":"ls"}`)}, orchestrate.HookDecision{}},
	}
	for _, c := range cases {
		got, err := plugins.ToolCall(t.Context(), j, c.call.ID, c.call)
		if err != nil || got != c.want {
			t.Fatalf("%s: decision = %+v, %v; want %+v", c.call.ID, got, err, c.want)
		}
		if done, ok := j.completed[c.call.ID+"/hook:quality.star:guard"]; !ok || done.Status != corescript.StatusCompleted {
			t.Fatalf("%s: hook run completion = %+v, %v", c.call.ID, done, ok)
		}
	}
}

func TestPluginCommandAndInvalidHookResult(t *testing.T) {
	plugins := loadPlugins(t, map[string]string{
		"quality.star": qualityPlugin,
		"zz.star":      "def bad(ctx, event):\n    return {\"decision\": \"deny\"}\non('tool_call', bad)\n",
	})
	j := newScriptJournal(echoTool)
	outcome, err := plugins.RunCommand(t.Context(), j, orchestrate.CommandCall{RunID: "cmd-1", Name: "greet", Args: "ana"})
	if err != nil || string(outcome.Value) != `"hello ana"` || len(j.logs) != 1 {
		t.Fatalf("command outcome = %+v, %v, logs %v", outcome, err, j.logs)
	}
	decision, err := plugins.ToolCall(t.Context(), j, "c4", tool.Call{ID: "c4", Name: "exec", Args: jsontext.Value(`{"command":"ls"}`)})
	if err == nil || !strings.Contains(err.Error(), "hook:zz.star:bad") {
		t.Fatalf("deny without reason error = %v", err)
	}
	if decision != (orchestrate.HookDecision{}) {
		t.Fatalf("invalid hook returned a decision: %+v", decision)
	}
}
