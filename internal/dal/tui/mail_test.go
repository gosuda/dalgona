package tui

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func runMail(t *testing.T, m model, line string) model {
	t.Helper()
	m.input.composer.SetValue(line)
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	return runCommand(t, m, command, line+" made no call")
}

func TestModelMailCommands(t *testing.T) {
	t.Parallel()
	caller := &fakeCaller{mailHeld: "Mail held: turn interrupted; send a message to continue"}
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m = runMail(t, m, "/mail")
	if call := caller.calls[0]; call.method != "dalgona/mail/status" || call.params != (rpc.DalgonaMailStatusParams{ThreadID: "t1"}) {
		t.Fatalf("/mail call = %#v", call)
	}
	assertContains(t, m.notice, "1 mail pending · 0 automatic mail turns · run-on-mail off; run /mail on to answer mail without a prompt")
	m = runMail(t, m, "/mail on")
	if call := caller.calls[1]; call.method != "dalgona/mail/set" || call.params != (rpc.DalgonaMailSetParams{ThreadID: "t1", RunOnMail: true}) {
		t.Fatalf("/mail on call = %#v", call)
	}
	assertContains(t, m.notice, "run-on-mail on · Mail held: turn interrupted; send a message to continue")
	m = runMail(t, m, "/mail off")
	if call := caller.calls[2]; call.params != (rpc.DalgonaMailSetParams{ThreadID: "t1"}) {
		t.Fatalf("/mail off call = %#v", call)
	}
	m.input.composer.SetValue("/mail later")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if len(caller.calls) != 3 {
		t.Fatalf("/mail later sent %#v", caller.calls[3:])
	}
	assertContains(t, m.notice, "usage: /mail, /mail on, or /mail off")
}

func TestModelMailFailures(t *testing.T) {
	t.Parallel()
	m := newModel(new(fakeCaller), Options{}, nil)
	m.thread.id = "t1"
	missing := fmt.Errorf("rpc error: %w", &rpc.RPCError{Code: rpc.CodeMethodNotFound, Message: "method not found"})
	m, _ = drive(t, m, resultMsg{op: "mailStatus", err: missing})
	assertShown(t, m, "mail unavailable: this server has no postbox; open the thread in dalgona")
	m, _ = drive(t, m, resultMsg{op: "mailSet", err: fmt.Errorf("post: no mailbox for thread %q", "t1")})
	assertShown(t, m, "Mail request failed: post: no mailbox for thread \"t1\". Retry the /mail command.")
}
