package tui

import (
	"context"
	"io"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/vt"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type lockedCaller struct {
	mu    sync.Mutex
	calls []callRecord
}

func (c *lockedCaller) Call(_ context.Context, method string, params, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, callRecord{method: method, params: params})
	return nil
}

func (c *lockedCaller) interrupted() []rpc.TurnInterruptParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []rpc.TurnInterruptParams
	for _, call := range c.calls {
		if params, ok := call.params.(rpc.TurnInterruptParams); ok && call.method == "turn/interrupt" {
			out = append(out, params)
		}
	}
	return out
}

func TestDoubleEscInterruptsHoweverTheBytesArrive(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		chunks []string
	}{
		{name: "two reads", chunks: []string{"\x1b", "\x1b"}},
		{name: "one read", chunks: []string{"\x1b\x1b"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var interrupts []rpc.TurnInterruptParams
			synctest.Test(t, func(t *testing.T) {
				em := vt.NewEmulator(100, 24)
				tmuxMode(em)
				run := startEmulatedProgram(em, em, nil)
				caller := new(lockedCaller)
				run.send(func(m *model) { m.conn.client = caller })
				run.send(resultMsg{op: "initialize", value: &rpc.InitializeResult{UserAgent: "dalgona/test", PlatformFamily: "unix"}})
				run.send(notificationMsg{method: "thread/started", params: []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle"},"turns":[]}}`)})
				run.send(turnStartedMsg())
				time.Sleep(time.Second)
				synctest.Wait()
				for _, chunk := range test.chunks {
					_, _ = io.WriteString(em.InputPipe(), chunk)
					time.Sleep(400 * time.Millisecond)
					synctest.Wait()
				}
				interrupts = caller.interrupted()
				run.stop()
				time.Sleep(10 * time.Second)
				synctest.Wait()
			})
			if len(interrupts) != 1 || interrupts[0].TurnID != "turn-1" {
				t.Fatalf("turn/interrupt calls after the double Esc = %+v, want one for turn-1", interrupts)
			}
		})
	}
}

func TestAltEscCountsAsTwoEscPresses(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m, command := drive(t, m, press(tea.KeyEscape, tea.ModAlt, ""))
	m = runCommand(t, m, command, "Alt+Esc sent no request")
	last := caller.calls[len(caller.calls)-1]
	if last.method != "turn/interrupt" || m.thread.state != stateInterrupted {
		t.Fatalf("Alt+Esc: last call %q, state %q, want turn/interrupt and stopped", last.method, m.thread.state)
	}
	if m.hint.text != "" || m.hint.pending != "" {
		t.Fatalf("hint %q pending %q after Alt+Esc, want none", m.hint.text, m.hint.pending)
	}
}

func TestAltEscAtAnIdlePromptOpensTheRewindList(t *testing.T) {
	t.Parallel()
	m, caller := escNoticeModel(stateIdle, "")
	m, command := drive(t, m, press(tea.KeyEscape, tea.ModAlt, ""))
	m = runCommand(t, m, command, "Alt+Esc at an idle prompt sent no request")
	if m.hint.pending != "" || len(caller.calls) == 0 || caller.calls[len(caller.calls)-1].method != "dalgona/thread/tree" {
		t.Fatalf("hint pending %q, calls %+v after Alt+Esc at an idle prompt, want the rewind list request", m.hint.pending, caller.calls)
	}
}
