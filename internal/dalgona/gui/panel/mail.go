//go:build gui

package panel

import (
	"errors"
	"fmt"
	"strconv"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type mailPhase uint8

const (
	mailLoading mailPhase = iota
	mailLoaded
	mailUnavailable
	mailUnreadable
)

type mailPanel struct {
	thread  state.ThreadKey
	status  pending
	phase   mailPhase
	mail    rpc.MailStatus
	readErr string
	retry   Button
	toggle  operation
}

func (p *mailPanel) open(r shell.Route) {
	*p = mailPanel{thread: r.Thread}
}

func (p *mailPanel) release(out *[]state.Intent) {
	p.status.release(out)
	p.toggle.call.release(out)
}

func (p *mailPanel) read(s *scene) {
	p.phase, p.readErr = mailLoading, ""
	p.status.start(s, request{endpoint: p.thread.Endpoint, method: "dalgona/mail/status", params: rpc.DalgonaMailStatusParams{ThreadID: p.thread.Thread}})
}

func (p *mailPanel) settleStatus(s *scene) {
	v, done := p.status.settle(s)
	if !done {
		return
	}
	if v.State == state.CallSucceeded {
		status, err := decode[rpc.MailStatus](v)
		if err == nil {
			p.phase, p.mail = mailLoaded, status
			return
		}
		v.Err = err
	}
	if mailMissing(v.Err) {
		p.phase = mailUnavailable
		return
	}
	p.phase, p.readErr = mailUnreadable, failure(v)
}

func mailMissing(err error) bool {
	if data, ok := rpc.ErrorDataOf(err); ok && data.Kind == rpc.ErrorUnavailable {
		return true
	}
	coded, ok := errors.AsType[*rpc.RPCError](err)
	return ok && coded.Code == rpc.CodeMethodNotFound
}

func (p *mailPanel) act(gtx layout.Context, s *scene) {
	if p.toggle.run.Clicked(gtx) && !p.toggle.call.running() {
		params := rpc.DalgonaMailSetParams{ThreadID: p.thread.Thread, RunOnMail: !p.mail.RunOnMail}
		p.toggle.start(s, request{endpoint: p.thread.Endpoint, method: "dalgona/mail/set", params: params})
	}
	v, ok := p.toggle.settle(s)
	if !ok {
		return
	}
	s.announce(platform.AnnounceCompletion, "Run-on-mail updated")
	if status, err := decode[rpc.MailStatus](v); err == nil {
		p.phase, p.mail = mailLoaded, status
		return
	}
	p.read(s)
}

func (p *mailPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if p.thread.Thread == "" {
		return noThread(gtx, s, "mail")
	}
	if p.phase == mailLoading && !p.status.running() {
		p.read(s)
	}
	if p.retry.Clicked(gtx) {
		p.read(s)
	}
	p.settleStatus(s)
	p.act(gtx, s)
	content := p.state(s)
	content = append(content, p.toggle.status(s, "Changing run-on-mail")...)
	content = append(content, s.note("With run-on-mail on, mail from other threads starts a turn while the thread is idle. Your next message always takes the pending mail."))
	label := "Turn run-on-mail on"
	if p.mail.RunOnMail {
		label = "Turn run-on-mail off"
	}
	p.toggle.run.Disabled = p.phase != mailLoaded
	n, row := rows(content)
	return s.show(gtx, Content{
		Title: titles["mail"], Context: ThreadContext(s.env.View, p.thread), Rows: n, Row: row,
		Actions: []layout.Widget{p.toggle.button(s, label, "Changing", Point)},
	})
}

func (p *mailPanel) state(s *scene) []layout.Widget {
	switch p.phase {
	case mailLoading:
		return []layout.Widget{s.note("Reading mail status.")}
	case mailUnavailable:
		return []layout.Widget{s.para(fmt.Sprintf("Mail is unavailable on %s. Open the thread in dalgona to use mail.", endpointName(s.env.View, p.thread.Endpoint)))}
	case mailUnreadable:
		return []layout.Widget{
			s.alert("The mail status could not be read: " + p.readErr),
			func(gtx layout.Context) layout.Dimensions {
				return p.retry.Layout(gtx, s.frame, s.env, "Try again", Secondary)
			},
		}
	case mailLoaded:
	}
	word := "Run-on-mail is off"
	if p.mail.RunOnMail {
		word = "Run-on-mail is on"
	}
	out := []layout.Widget{s.legend(word), s.note(countMail(p.mail.Pending) + " · " + countAutoTurns(p.mail.AutoTurns))}
	if p.mail.HeldReason != "" {
		out = append(out, s.para(p.mail.HeldReason))
	}
	return out
}

func countMail(n int) string {
	if n == 1 {
		return "1 message pending"
	}
	return strconv.Itoa(n) + " messages pending"
}

func countAutoTurns(n int) string {
	if n == 1 {
		return "1 automatic turn"
	}
	return strconv.Itoa(n) + " automatic turns"
}
