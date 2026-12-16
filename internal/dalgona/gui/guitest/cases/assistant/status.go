//go:build gui

package assistant

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
)

func statusCases() []cases.Case {
	const (
		advisorOn  = "Turn advisor on"
		advisorOff = "Turn advisor off"
		reset      = "Reset advisor"
		mailOn     = "Turn run-on-mail on"
		mailOff    = "Turn run-on-mail off"
		held       = "Mail held: turn interrupted; send a message to continue"
		readError  = "Journal unreadable"
		writeError = "Thread is read-only"
	)
	status := func(result any) exchange {
		return call("dalgona/advisor/status", rpc.DalgonaAdvisorStatusParams{ThreadID: guitest.ThreadID}, result)
	}
	inbox := func(result any) exchange {
		return call("dalgona/mail/status", rpc.DalgonaMailStatusParams{ThreadID: guitest.ThreadID}, result)
	}
	current := status([]rpc.AdvisorState{
		{Name: "Reviewer", Model: "claude-opus-4", Status: "reviewing", Notes: 2},
		{Name: "Planner", Model: "gpt-5.4", Status: "halted", Notes: 1},
	})
	off := status([]rpc.AdvisorState{{Name: "Reviewer", Model: "claude-opus-4", Status: "disabled"}})
	idle := status([]rpc.AdvisorState{{Name: "Reviewer", Model: "claude-opus-4", Status: "idle"}})
	waiting := inbox(rpc.MailStatus{Pending: 2, AutoTurns: 3, HeldReason: held})
	delivered := rpc.MailStatus{RunOnMail: true, Pending: 1, AutoTurns: 4}
	denied := &rpc.RPCError{Code: rpc.CodeInternal, Message: writeError}
	var out []cases.Case
	for _, tc := range []struct {
		panel
		on, off, loading, unavailable, ready string
		read                                 func(any) exchange
		missing                              error
		loaded                               exchange
	}{
		{advisor, advisorOn, advisorOff, "Reading advisor status", "The advisor is unavailable on Local", "Reviewing · 2 notes", status, &rpc.RPCError{Code: rpc.CodeNotAvailable, Message: "Advisor not configured"}, current},
		{mail, mailOn, mailOff, "Reading mail status", "Mail is unavailable on Local", "1 message pending · 4 automatic turns", inbox, rpc.NativeKind(rpc.ErrorUnavailable), inbox(delivered)},
	} {
		unreadable := tc.read(&rpc.RPCError{Code: rpc.CodeInternal, Message: readError})
		out = append(out,
			tc.screen("loading", "read", tc.loading, script(tc.read(pending{})), func(t *testing.T, r *guitest.Rig) {
				button(t, r, tc.on, disabled)
			}),
			tc.screen("unavailable", "disabled", tc.unavailable, script(tc.read(tc.missing)), func(t *testing.T, r *guitest.Rig) {
				must(t, r.Wait(tc.unavailable))
				button(t, r, tc.on, disabled)
				if r.HasLabel("Try again") {
					t.Fatal("unavailable feature offered a read retry")
				}
			}),
			tc.screen("unreadable", "retry-offered", "Try again", script(unreadable), func(t *testing.T, r *guitest.Rig) {
				panelError(t, r, readError)
				button(t, r, tc.on, disabled)
				button(t, r, "Try again", enabled)
			}),
			tc.screen("recovered", "retry", tc.ready, script(unreadable, tc.loaded), func(t *testing.T, r *guitest.Rig) {
				must(t, r.Wait("Try again"))
				must(t, r.Click("Try again"))
				must(t, r.Wait(tc.ready))
				button(t, r, tc.off, enabled)
				if r.HasLabel(readError) || r.HasLabel("Try again") {
					t.Fatal("retry left the failed read on screen")
				}
			}),
		)
	}
	return append(out,
		advisor.screen("unattached", "open", "No advisor is attached", script(status([]rpc.AdvisorState{})), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("No advisor is attached"))
			button(t, r, advisorOn, enabled)
			button(t, r, reset, disabled)
		}),
		advisor.screen("current", "open", "Reviewing · 2 notes", script(current), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Reviewer · claude-opus-4", "Planner · gpt-5.4", "Halted · 1 note"))
			button(t, r, advisorOff, enabled)
			button(t, r, reset, enabled)
		}),
		advisor.screen("disabled", "turn-off", "Off · 0 notes", script(current,
			call("dalgona/advisor/set", rpc.DalgonaAdvisorSetParams{ThreadID: guitest.ThreadID}, struct{}{}), off), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait(advisorOff))
			must(t, r.Click(advisorOff))
			must(t, r.Wait("Off · 0 notes"))
			button(t, r, advisorOn, enabled)
		}),
		advisor.screen("idle", "turn-on", "Idle · 0 notes", script(off,
			call("dalgona/advisor/set", rpc.DalgonaAdvisorSetParams{ThreadID: guitest.ThreadID, Enabled: true}, struct{}{}), idle), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Off · 0 notes"))
			must(t, r.Click(advisorOn))
			must(t, r.Wait(advisorOff))
		}),
		advisor.screen("reset", "refreshed", "Idle · 0 notes", script(current,
			call("dalgona/advisor/reset", rpc.DalgonaAdvisorStatusParams{ThreadID: guitest.ThreadID}, struct{}{}), idle), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Reviewing · 2 notes"))
			must(t, r.Click(reset))
			must(t, r.Wait("Idle · 0 notes"))
			button(t, r, reset, enabled)
		}),
		advisor.screen("failed", "reset", writeError, script(current,
			call("dalgona/advisor/reset", rpc.DalgonaAdvisorStatusParams{ThreadID: guitest.ThreadID}, denied)), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait(advisorOff))
			must(t, r.Click(reset))
			panelError(t, r, writeError)
			must(t, r.Wait("Reviewing · 2 notes"))
			button(t, r, reset, enabled)
		}),
		mail.screen("held", "open", held, script(waiting), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Run-on-mail is off", "2 messages pending · 3 automatic turns"))
			button(t, r, mailOn, enabled)
		}),
		mail.screen("enabled", "turn-on", "Run-on-mail is on", script(waiting,
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID, RunOnMail: true}, delivered)), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait(held))
			must(t, r.Click(mailOn))
			must(t, r.Wait("1 message pending · 4 automatic turns"))
			button(t, r, mailOff, enabled)
			if r.HasLabel(held) {
				t.Fatal("stale held reason after enabling run-on-mail")
			}
		}),
		mail.screen("empty", "turn-off", "0 messages pending · 0 automatic turns", script(inbox(delivered),
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID}, rpc.MailStatus{})), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait(mailOff))
			must(t, r.Click(mailOff))
			must(t, r.Wait("Run-on-mail is off"))
			button(t, r, mailOn, enabled)
		}),
		mail.screen("saving", "turn-off", "Changing run-on-mail", script(inbox(delivered),
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID}, pending{})), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait(mailOff))
			must(t, r.Click(mailOff))
			must(t, r.Wait("Changing run-on-mail"))
			button(t, r, "Changing", disabled)
		}),
		mail.screen("failed", "turn-off", writeError, script(inbox(delivered),
			call("dalgona/mail/set", rpc.DalgonaMailSetParams{ThreadID: guitest.ThreadID}, denied)), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait(mailOff))
			must(t, r.Click(mailOff))
			panelError(t, r, writeError)
			button(t, r, mailOff, enabled)
			must(t, r.Wait("Run-on-mail is on"))
		}),
	)
}
