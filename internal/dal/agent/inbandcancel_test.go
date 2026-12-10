package agent

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model/cursor/wire"
)

func cancelExecScript(stdout chan<- string) func(*cursorConn) {
	return func(c *cursorConn) {
		c.send(&wire.AgentServerMessage{Exec: &wire.ExecServerMessage{
			ID: 9, ExecIDView: []byte("exec-1"), Shell: &wire.ShellArgs{CommandView: []byte("echo cancelled"), ToolCallIDView: []byte("call-1")},
		}})
		stdout <- awaitExecStdout(c)
		c.endTurn("done")
	}
}

func awaitExecStdout(c *cursorConn) string {
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case message, ok := <-c.inbound:
			if !ok {
				return ""
			}
			if message.Exec != nil {
				return shellStdout(message.Exec)
			}
		case <-timer.C:
			return ""
		}
	}
}

func mustAwaitExecStdout(c *cursorConn) string {
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case message, ok := <-c.inbound:
			if !ok {
				c.t.Error("cursor client closed before the exec reply")
				return ""
			}
			if message.Exec != nil {
				return shellStdout(message.Exec)
			}
		case <-timer.C:
			c.t.Error("in-band exec reply timed out")
			return ""
		}
	}
}

func TestInBandCancelInterruptsTurn(t *testing.T) {
	t.Parallel()
	stdout := make(chan string, 1)
	h := newHarness(t, withCursor(t,
		cancelExecScript(stdout),
		func(c *cursorConn) { c.endTurn("kept going") },
	), withApproval(config.ApprovalAsk))
	thread := h.start()
	client := answerApprovals(t, thread, func(ApprovalPrompt) Reply { return ReplyCancel })
	h.submit(thread, "run it in band")
	h.waitIdle(thread)
	client.stop()
	checkInBandCancel(t, h, thread, stdout)
}

func checkInBandCancel(t *testing.T, h *harness, thread *Thread, stdout <-chan string) {
	t.Helper()
	if got := <-stdout; got != "" {
		t.Fatalf("cancelled in-band call executed a shell: %q", got)
	}
	events := h.events(thread.ID())
	if resolved := resolutions(events)["call-1"]; resolved.Decision != "cancel" {
		t.Fatalf("resolution = %+v", resolved)
	}
	if started(events, "call-1") {
		t.Fatal("cancelled call reached tool.started")
	}
	if status := lastTurn(events).Status; status != statusInterrupted {
		t.Fatalf("turn status after in-band cancel = %q, want interrupted", status)
	}
}

func TestInBandSecondCallDeclinedAfterCancel(t *testing.T) {
	t.Parallel()
	var prompts atomic.Int32
	secondOut := make(chan string, 1)
	thirdOut := make(chan string, 1)
	h := newHarness(t, withCursor(t,
		func(c *cursorConn) {
			c.send(&wire.AgentServerMessage{Exec: &wire.ExecServerMessage{
				ID: 1, ExecIDView: []byte("exec-1"), Shell: &wire.ShellArgs{CommandView: []byte("echo first"), ToolCallIDView: []byte("call-1")},
			}})
			mustAwaitExecStdout(c)
			c.send(&wire.AgentServerMessage{Exec: &wire.ExecServerMessage{
				ID: 2, ExecIDView: []byte("exec-2"), Shell: &wire.ShellArgs{CommandView: []byte("echo cancel"), ToolCallIDView: []byte("call-2")},
			}})
			secondOut <- awaitExecStdout(c)
			c.send(&wire.AgentServerMessage{Exec: &wire.ExecServerMessage{
				ID: 3, ExecIDView: []byte("exec-3"), Shell: &wire.ShellArgs{CommandView: []byte("echo after"), ToolCallIDView: []byte("call-3")},
			}})
			thirdOut <- awaitExecStdout(c)
			c.endTurn("")
		},
		func(c *cursorConn) {
			c.send(&wire.AgentServerMessage{Exec: &wire.ExecServerMessage{
				ID: 4, ExecIDView: []byte("exec-4"), Shell: &wire.ShellArgs{CommandView: []byte("echo later"), ToolCallIDView: []byte("call-4")},
			}})
			mustAwaitExecStdout(c)
			c.endTurn("kept going")
		},
	), withApproval(config.ApprovalAsk))
	thread := h.start()
	client := answerApprovals(t, thread, func(p ApprovalPrompt) Reply {
		prompts.Add(1)
		if p.CallID == "call-2" {
			return ReplyCancel
		}
		return ReplyAccept
	})
	h.submit(thread, "cancel mid stream")
	h.waitIdle(thread)
	checkDeclinedAfterCancel(t, h.events(thread.ID()), <-secondOut, <-thirdOut, prompts.Load())

	h.submit(thread, "next turn after cancel")
	h.waitIdle(thread)
	client.stop()
	checkLaterCursorTurn(t, h, thread)
}

func checkCancelledCallsSkipped(t *testing.T, events []event.Seqd) {
	t.Helper()
	if !started(events, "call-1") || started(events, "call-2") || started(events, "call-3") {
		t.Fatalf("started flags: call-1=%t call-2=%t call-3=%t", started(events, "call-1"), started(events, "call-2"), started(events, "call-3"))
	}
	done := completedOutputs(events)["call-3"]
	if done.OK || !strings.Contains(done.Output, "cancelled by user") {
		t.Fatalf("call-3 completion = %+v, want cancellation", done)
	}
	if got := resolutions(events)["call-3"]; got.Decision != "cancel" {
		t.Fatalf("call-3 resolution = %+v, want cancel", got)
	}
}

func checkDeclinedAfterCancel(t *testing.T, events []event.Seqd, secondOut, thirdOut string, prompts int32) {
	t.Helper()
	if secondOut != "" || thirdOut != "" {
		t.Fatalf("cancelled calls ran shell: second=%q third=%q", secondOut, thirdOut)
	}
	if prompts != 2 {
		t.Fatalf("approval prompts = %d, want 2 (call-3 must not prompt)", prompts)
	}
	checkCancelledCallsSkipped(t, events)
	if status := lastTurn(events).Status; status != statusInterrupted {
		t.Fatalf("turn status = %q, want interrupted", status)
	}
}

func checkLaterCursorTurn(t *testing.T, h *harness, thread *Thread) {
	t.Helper()
	events := h.events(thread.ID())
	if !started(events, "call-4") {
		t.Fatal("later in-band call never reached tool.started")
	}
	out := completedOutputs(events)["call-4"]
	if !out.OK {
		t.Fatalf("later in-band completion = %+v, want OK", out)
	}
	if got := resolutions(events)["call-4"]; got.Decision == "cancel" {
		t.Fatalf("later in-band resolution = %+v, want accept", got)
	}
	if status := lastTurn(events).Status; status != statusCompleted {
		t.Fatalf("later turn status = %q, want completed", status)
	}
}
