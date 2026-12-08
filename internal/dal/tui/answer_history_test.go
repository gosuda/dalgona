package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestResumedRunningCommandKeepsLiveUpdates(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 80
	running := rpc.Turn{ID: "turn-1", Status: rpc.StatusInProgress, Items: []rpc.Item{
		{ID: "u1", Type: rpc.KindUser, Text: "go"},
		{ID: "cmd1", Type: rpc.KindCommand, Command: "go test ./...", Status: rpc.StatusInProgress, Output: "part"},
	}}
	m = loadThread(t, m, running)
	m, _ = drive(t, m, newNotification("item/commandExecution/outputDelta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"cmd1","delta":"ial"}`)))
	m, _ = drive(t, m, newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"commandExecution","id":"cmd1","command":"go test ./...","cwd":"/work","status":"completed","aggregatedOutput":"partial","exitCode":0}}`)))
	requireCopies(t, m, "resumed command after its delta", map[string]int{"partial": 1})
}

func liveAnswer(t *testing.T, m model, turn, id, text string) model {
	t.Helper()
	send := func(method, params string) {
		m, _ = drive(t, m, newNotification(method, []byte(params)))
	}
	send("turn/started", `{"threadId":"t1","turn":{"id":"`+turn+`","items":[],"status":"inProgress"}}`)
	send("item/started", `{"threadId":"t1","turnId":"`+turn+`","startedAtMs":1,"item":{"type":"agentMessage","id":"`+id+`","text":""}}`)
	send("item/agentMessage/delta", `{"threadId":"t1","turnId":"`+turn+`","itemId":"`+id+`","delta":"`+text+`"}`)
	send("item/completed", `{"threadId":"t1","turnId":"`+turn+`","completedAtMs":2,"item":{"type":"agentMessage","id":"`+id+`","text":"`+text+`"}}`)
	send("turn/completed", `{"threadId":"t1","turn":{"id":"`+turn+`","items":[],"status":"completed"}}`)
	return m
}

func answerTurn(turn, id, text string) rpc.Turn {
	return rpc.Turn{ID: turn, Status: "completed", Items: []rpc.Item{{ID: id, Type: "agentMessage", Text: text}}}
}

func loadThread(t *testing.T, m model, turns ...rpc.Turn) model {
	t.Helper()
	m, _ = drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t1", Name: "Plan", Turns: turns}}})
	return m
}

func entriesHolding(m model, text string) int {
	count := 0
	for _, e := range m.out.entries {
		if strings.Contains(stripANSI(e.text), text) {
			count++
		}
	}
	return count
}

func requireCopies(t *testing.T, m model, step string, want map[string]int) {
	t.Helper()
	for text, n := range want {
		if got := entriesHolding(m, text); got != n {
			t.Fatalf("%s: %d rows hold %q, want %d", step, got, text, n)
		}
	}
}

func TestAnswerPrintsOncePerThreadTurnAndItem(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 80
	m = loadThread(t, m)
	m = liveAnswer(t, m, "turn-1", "a1", "first answer")
	requireCopies(t, m, "live turn-1", map[string]int{"first answer": 1})
	m = loadThread(t, m, answerTurn("turn-1", "a1", "first answer"))
	requireCopies(t, m, "reload after the live answer", map[string]int{"first answer": 1})
	m = liveAnswer(t, m, "turn-2", "a1", "second answer")
	requireCopies(t, m, "same item ID in a later live turn", map[string]int{"first answer": 1, "second answer": 1})
	turns := []rpc.Turn{answerTurn("turn-1", "a1", "first answer"), answerTurn("turn-2", "a1", "second answer"), answerTurn("turn-3", "a1", "third answer")}
	m = loadThread(t, m, turns...)
	m = loadThread(t, m, turns...)
	requireCopies(t, m, "two reloads", map[string]int{"first answer": 1, "second answer": 1, "third answer": 1})
}

func TestReloadSkipsPrintedAnswerWhoseTextGrew(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 80
	m = loadThread(t, m)
	m = liveAnswer(t, m, "turn-1", "a1", "first answer")
	m = loadThread(t, m, answerTurn("turn-1", "a1", "first answer\n\nlate tail"))
	requireCopies(t, m, "reload of a printed item with more text", map[string]int{"first answer": 1, "late tail": 0})
}

func TestHistoryAnswerPrintsDiagramFenceAsCard(t *testing.T) {
	t.Parallel()
	m := playTerminal(newModel(nil, Options{}, nil))
	m.screen.width = 80
	m.out.draw = func(context.Context, string, string) (string, error) { return "ART-ROW", nil }
	text := "intro line\n\n```mermaid\ngraph LR\n a-->b\n```\n\noutro line"
	m, command := drive(t, m, resultMsg{op: "resumed", value: &resumedThread{Thread: rpc.Thread{ID: "t1", Name: "Plan", Turns: []rpc.Turn{answerTurn("turn-1", "a1", text)}}}})
	requireCopies(t, m, "while the diagram renders", map[string]int{"intro line": 1, "outro line": 1, "diagram mermaid · drawing": 1, "```": 0})
	for _, msg := range flatten(command) {
		if drawn, ok := msg.(renderedMsg); ok {
			m, _ = drive(t, m, drawn)
		}
	}
	requireCopies(t, m, "after the render", map[string]int{"diagram mermaid · 1 rows": 1, "ART-ROW": 1, "diagram mermaid · drawing": 0, "```": 0})
}
