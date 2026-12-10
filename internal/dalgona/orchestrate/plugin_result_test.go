package orchestrate_test

import (
	"context"
	"encoding/json/jsontext"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	corescript "github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

const (
	formatHook = `
def check(ctx, event):
    if event["is_error"]:
        return None
    if event["tool"] != "patch":
        return {"context": ""}
    return {"context": "gofmt " + event["args"]["path"] + " after " + event["call_id"] + ": " + event["output"]}

on("tool_result", check)
`
	noteHook        = "def note(ctx, event):\n    return {\"context\": \"second note\"}\non('tool_result', note)\n"
	hangResultHook  = "def hang(ctx, event):\n    time.sleep(3600)\non('tool_result', hang)\n"
	bothEventsHook  = "def seen(ctx, event):\n    if \"output\" in event:\n        return {\"context\": \"after\"}\n    return {\"decision\": \"allow\"}\non('tool_call', seen)\non('tool_result', seen)\n"
	startRecordHook = "def opened(ctx, event):\n    ctx.log(\"opened \" + event[\"thread\"])\non('session_start', opened)\n"
)

func patched(id string) orchestrate.CompletedCall {
	return orchestrate.CompletedCall{Call: tool.Call{ID: id, Name: "patch", Args: jsontext.Value(`{"path":"a.go"}`)}, Output: "patched 1 file"}
}

func TestToolResultHookAddsContext(t *testing.T) {
	plugins := loadPlugins(t, map[string]string{"aa-fmt.star": formatHook, "bb-note.star": noteHook})
	j := newScriptJournal(echoTool)
	got, err := plugins.ToolResult(t.Context(), j, patched("c1"))
	want := []orchestrate.HookContext{
		{By: "hook:aa-fmt.star:check", Text: "gofmt a.go after c1: patched 1 file"},
		{By: "hook:bb-note.star:note", Text: "second note"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("context = %+v, %v; want %+v", got, err, want)
	}
	const run = "c1/tool_result/hook:aa-fmt.star:check"
	if done, ok := j.completed[run]; !ok || done.Status != corescript.StatusCompleted {
		t.Fatalf("hook run completion = %+v, %v", done, ok)
	}
	const payload = `{"call_id":"c1","tool":"patch","args":{"path":"a.go"},"output":"patched 1 file","is_error":false}`
	if start := j.starts[run]; string(start.Args) != payload || start.Entry != "plugins/aa-fmt.star" {
		t.Fatalf("run start = %s at %s, want %s", start.Args, start.Entry, payload)
	}
}

func TestToolResultHookWithoutContextAddsNothing(t *testing.T) {
	plugins := loadPlugins(t, map[string]string{"fmt.star": formatHook})
	failed := patched("c1")
	failed.IsError = true
	read := orchestrate.CompletedCall{Call: tool.Call{ID: "c2", Name: "read"}, Output: "text"}
	for _, done := range []orchestrate.CompletedCall{failed, read} {
		j := newScriptJournal(echoTool)
		got, err := plugins.ToolResult(t.Context(), j, done)
		if err != nil || len(got) != 0 {
			t.Fatalf("%s: context = %+v, %v; want none", done.Call.ID, got, err)
		}
		if status := j.completed[done.Call.ID+"/tool_result/hook:fmt.star:check"].Status; status != corescript.StatusCompleted {
			t.Fatalf("%s: hook run status = %q", done.Call.ID, status)
		}
	}
	j := newScriptJournal(echoTool)
	if _, err := plugins.ToolResult(t.Context(), j, failed); err != nil {
		t.Fatal(err)
	}
	const payload = `{"call_id":"c1","tool":"patch","args":{"path":"a.go"},"output":"patched 1 file","is_error":true}`
	if got := string(j.starts["c1/tool_result/hook:fmt.star:check"].Args); got != payload {
		t.Fatalf("payload = %s, want %s", got, payload)
	}
}

func TestToolResultHookCannotDecideOrRewrite(t *testing.T) {
	results := map[string]string{
		"a decision":             `{"decision": "allow"}`,
		"a decision and context": `{"decision": "deny", "reason": "no", "context": "x"}`,
		"a replaced output":      `{"context": "x", "output": "rewritten"}`,
		"a context of no text":   `{"context": 1}`,
		"a bare string":          `"x"`,
	}
	for name, result := range results {
		t.Run(name, func(t *testing.T) {
			plugins := loadPlugins(t, map[string]string{
				"aa-bad.star":  "def bad(ctx, event):\n    return " + result + "\non('tool_result', bad)\n",
				"bb-note.star": noteHook,
			})
			got, err := plugins.ToolResult(t.Context(), newScriptJournal(echoTool), patched("c1"))
			const message = `hook:aa-bad.star:bad: hook result must be None or {"context": str}`
			if err == nil || err.Error() != message {
				t.Fatalf("error = %v, want %s", err, message)
			}
			if want := []orchestrate.HookContext{{By: "hook:bb-note.star:note", Text: "second note"}}; !slices.Equal(got, want) {
				t.Fatalf("context = %+v, want %+v", got, want)
			}
		})
	}
}

func TestToolResultRunIsSeparateFromTheToolCallRun(t *testing.T) {
	plugins := loadPlugins(t, map[string]string{"both.star": bothEventsHook})
	j := newScriptJournal(echoTool)
	done := patched("c1")
	decision, err := plugins.ToolCall(t.Context(), j, done.Call.ID, done.Call)
	if err != nil || decision != (orchestrate.HookDecision{Decision: "allow", By: "hook:both.star:seen"}) {
		t.Fatalf("decision = %+v, %v", decision, err)
	}
	got, err := plugins.ToolResult(t.Context(), j, done)
	if err != nil || !slices.Equal(got, []orchestrate.HookContext{{By: "hook:both.star:seen", Text: "after"}}) {
		t.Fatalf("context = %+v, %v", got, err)
	}
	if before, after := string(j.completed["c1/hook:both.star:seen"].Value), string(j.completed["c1/tool_result/hook:both.star:seen"].Value); before != `{"decision":"allow"}` || after != `{"context":"after"}` {
		t.Fatalf("run values = %s and %s", before, after)
	}
}

func TestToolResultHookDeadline(t *testing.T) {
	plugins := loadPlugins(t, map[string]string{"aa-hang.star": hangResultHook, "bb-note.star": noteHook}).WithHookTimeout(shortHookLimit)
	synctest.Test(t, func(t *testing.T) {
		j := newScriptJournal(echoTool)
		start := time.Now()
		got, err := plugins.ToolResult(t.Context(), j, patched("c1"))
		if err == nil || err.Error() != "plugin aa-hang.star hook timed out after 50ms" || time.Since(start) != shortHookLimit {
			t.Fatalf("error = %v after %v, want the hook timeout at 50ms", err, time.Since(start))
		}
		if want := []orchestrate.HookContext{{By: "hook:bb-note.star:note", Text: "second note"}}; !slices.Equal(got, want) {
			t.Fatalf("context = %+v, want %+v", got, want)
		}
		if done := j.completed["c1/tool_result/hook:aa-hang.star:hang"]; done.Status != corescript.StatusCancelled {
			t.Fatalf("hook run outcome = %+v, want cancelled", done)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		_, err := plugins.ToolResult(ctx, newScriptJournal(echoTool), patched("c1"))
		if err == nil || strings.Contains(err.Error(), "hook timed out") || !strings.Contains(err.Error(), "context deadline exceeded") {
			t.Fatalf("error = %v, want the caller deadline", err)
		}
	})
}

func TestHookEventNamesAreClosed(t *testing.T) {
	home := t.TempDir()
	writePlugin(t, home, "bad.star", "def f(ctx, event):\n    return None\non('prompt', f)\n")
	_, err := orchestrate.LoadPlugins(home)
	const message = `plugin bad.star: on: event must be "session_start", "tool_call", "tool_result", or "turn_end", got "prompt"`
	if err == nil || !strings.Contains(err.Error(), message) {
		t.Fatalf("load error = %v, want %s", err, message)
	}
	plugins := loadPlugins(t, map[string]string{"note.star": noteHook})
	j := newScriptJournal(echoTool)
	err = plugins.Emit(t.Context(), j, "c1", orchestrate.EventToolResult, jsontext.Value(`{}`))
	const refusal = `emit: event must be "session_start" or "turn_end", got "tool_result"`
	if err == nil || err.Error() != refusal || len(j.starts) != 0 {
		t.Fatalf("emit error = %v with %d runs, want %s and no run", err, len(j.starts), refusal)
	}
}

func TestSessionStartHooksRunInLoadOrder(t *testing.T) {
	plugins := loadPlugins(t, map[string]string{
		"aa-bad.star": "def broken(ctx, event):\n    fail(\"no start\")\non('session_start', broken)\n",
		"bb-log.star": startRecordHook,
		"cc-end.star": hangTurnEnd,
	})
	j := newScriptJournal(echoTool)
	err := plugins.Emit(t.Context(), j, "thread-1/session_start", orchestrate.EventSessionStart, jsontext.Value(`{"thread":"thread-1"}`))
	if err == nil || !strings.Contains(err.Error(), "hook:aa-bad.star:broken: failed") || !strings.Contains(err.Error(), "no start") {
		t.Fatalf("error = %v, want the failure of hook:aa-bad.star:broken", err)
	}
	if !slices.Equal(j.logs, []string{"opened thread-1"}) {
		t.Fatalf("logs = %v, want the later hook to run once", j.logs)
	}
	if done := j.completed["thread-1/session_start/hook:bb-log.star:opened"]; done.Status != corescript.StatusCompleted {
		t.Fatalf("hook run outcome = %+v", done)
	}
	if len(j.starts) != 2 {
		t.Fatalf("runs = %d, want only the two session_start hooks", len(j.starts))
	}
}
