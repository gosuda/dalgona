package tui

import (
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (m *model) mailCommand(argument string) tea.Cmd {
	if argument != "" && argument != "on" && argument != "off" {
		m.noticef("usage: /mail, /mail on, or /mail off")
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	if argument == "" {
		return m.call("mailStatus", "dalgona/mail/status", rpc.DalgonaMailStatusParams{ThreadID: m.thread.id}, new(rpc.MailStatus), "")
	}
	params := rpc.DalgonaMailSetParams{ThreadID: m.thread.id, RunOnMail: argument == "on"}
	return m.call("mailSet", "dalgona/mail/set", params, new(rpc.MailStatus), "")
}

func (m *model) applyMailResult(msg resultMsg) tea.Cmd {
	if msg.err != nil {
		m.errorf("%s", mailFailure(msg.err))
		return nil
	}
	status, ok := msg.value.(*rpc.MailStatus)
	if !ok || status == nil {
		return m.unexpectedResult("mail status")
	}
	m.noticef("%s", mailStatusText(*status))
	return nil
}

func mailStatusText(status rpc.MailStatus) string {
	state := "off; run /mail on to answer mail without a prompt"
	if status.RunOnMail {
		state = "on"
	}
	text := fmt.Sprintf("%d mail pending · %d automatic mail turns · run-on-mail %s", status.Pending, status.AutoTurns, state)
	if status.HeldReason != "" {
		text += " · " + status.HeldReason
	}
	return sanitizeText(text)
}

func mailFailure(err error) string {
	if rpcErr, ok := errors.AsType[*rpc.RPCError](err); ok && rpcErr.Code == rpc.CodeMethodNotFound {
		return "mail unavailable: this server has no postbox; open the thread in dalgona"
	}
	return sanitizeText(fmt.Sprintf("Mail request failed: %s. Retry the /mail command.", failureCause(err)))
}
