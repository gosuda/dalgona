//go:build gui

package panel

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestMailPanelShowsStatusAndTogglesRunOnMail(t *testing.T) {
	h := threadPanel(t, "mail", "")
	h.want("Reading mail status.")
	status := h.call("dalgona/mail/status")
	if p := params[rpc.DalgonaMailStatusParams](t, status); p.ThreadID != threadA.Thread || status.Endpoint != threadA.Endpoint {
		t.Fatalf("mail status %+v on %s", p, status.Endpoint)
	}
	h.answer(status, rpc.MailStatus{Pending: 2, HeldReason: "Mail held: turn interrupted; send a message to continue"})
	h.want("Run-on-mail is off", "2 messages pending · 0 automatic turns", "Mail held: turn interrupted; send a message to continue")
	h.click("Turn run-on-mail on")
	set := h.call("dalgona/mail/set")
	if p := params[rpc.DalgonaMailSetParams](t, set); p.ThreadID != threadA.Thread || !p.RunOnMail || !set.Operation {
		t.Fatalf("mail set %+v", p)
	}
	h.take()
	h.answer(set, rpc.MailStatus{RunOnMail: true, Pending: 1, AutoTurns: 1})
	h.want("Run-on-mail is on", "1 message pending · 1 automatic turn", "Turn run-on-mail off")
	h.reject("Mail held: turn interrupted; send a message to continue")
}

func TestMailPanelReportsUnavailableAndUnreadableStatus(t *testing.T) {
	h := threadPanel(t, "mail", "")
	status := h.call("dalgona/mail/status")
	h.calls[status.ID] = state.CallView{ID: status.ID, Endpoint: status.Endpoint, Generation: 1, State: state.CallFailed, Err: rpc.NativeKind(rpc.ErrorUnavailable)}
	h.settle()
	h.want("Open the thread in dalgona to use mail.")
	h.open(shell.Route{Panel: "mail", Thread: threadA})
	h.fail(h.call("dalgona/mail/status"), "journal unreadable")
	h.want("The mail status could not be read: journal unreadable", "Try again")
}
