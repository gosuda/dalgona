package tui

import (
	"cmp"
	"errors"
	"fmt"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const stateUnknown = "outcome unknown"

type recovery struct {
	detail string
	action string
}

func (m *model) showRecovery(r recovery) {
	m.errorf("%s", r.detail)
	m.noticeAction = r.action
}

func (m *model) inspectThread() string {
	if m.thread.id == "" {
		return "/resume"
	}
	title := cmp.Or(singleLine(m.thread.title), "Untitled thread")
	return "/resume to inspect " + title + " before resending"
}

func (m *model) connectionAction() string {
	if m.conn.machine != "" {
		return "/machines to connect"
	}
	return "Restart " + cmp.Or(singleLine(m.conn.product), "the client")
}

func (m *model) connectionRecovery(cause string) recovery {
	cause = strings.TrimSuffix(singleLine(cause), ".")
	event := "Connection lost"
	if m.conn.machine != "" {
		event = "Machine " + singleLine(m.conn.machine) + " offline"
	}
	if cause != "" {
		event += ": " + cause
	}
	action := m.connectionAction()
	remedy := action
	if m.conn.machine != "" {
		remedy = "Use " + action
	}
	if m.thread.id != "" {
		remedy += ", then " + m.inspectThread()
		if m.conn.machine == "" {
			action += ", then /resume"
		}
	}
	detail := event + ". " + remedy + "."
	if !m.input.composer.empty() {
		detail += " Your draft is kept."
	}
	return recovery{detail: detail, action: action}
}

func (m *model) uncertainPrompt(msg resultMsg) bool {
	switch msg.op {
	case "send", "steer", "followup":
	default:
		return false
	}
	data, _ := rpc.ErrorDataOf(msg.err)
	if data.Kind != rpc.ErrorUnknownOutcome {
		if _, rejected := errors.AsType[*rpc.RPCError](msg.err); rejected || m.conn.link.Endpoint == "" {
			return false
		}
	}
	m.reportUnknownPrompt(msg)
	return true
}

func (m *model) reportUnknownPrompt(msg resultMsg) {
	interruptUnsent := msg.op != "steer" && m.thread.interruptPending
	if msg.op != "steer" && m.thread.turnID == "" {
		m.thread.lastTurnStatus = stateUnknown
		m.setState(stateUnknown)
	}
	r := recovery{detail: "Use " + m.inspectThread() + ".", action: "/resume to inspect before resending"}
	if m.thread.state == stateDisconnected && msg.err != nil {
		r = m.connectionRecovery(failureCause(msg.err))
	}
	r.detail = operationLabels[msg.op] + " outcome unknown. The text is in history. " + r.detail
	if interruptUnsent {
		m.thread.interruptPending = false
		r.detail = "The interrupt was not sent. " + r.detail
	}
	m.showRecovery(r)
}

func (m *model) providerRecovery(cause, stage string) recovery {
	login := recovery{detail: "Use /login to sign in.", action: "/login to sign in"}
	if stage == "signin" {
		return login
	}
	text := strings.ToLower(cause)
	for _, marker := range []string{
		"quota exhausted", "quota exceeded", "insufficient_quota", "usage limit reached",
		"usage_limit_reached", "credit_balance_exhausted", "http 402", "quota_exhausted",
		"insufficient quota", "exceeded your current quota", "usage credits are required",
	} {
		if strings.Contains(text, marker) {
			return recovery{detail: "Restore quota or use /model to switch to a funded model.", action: m.iconSet().hint("/model to switch · quota exhausted")}
		}
	}
	for _, marker := range []string{
		"not logged in", "not signed in", "sign-in expired", "token expired", "authentication failed",
		"no credentials", "no provider", "invalid_api_key", "http 401", "run /login",
		"not authenticated", "expired token", "invalid_grant", "401 unauthorized",
		"no api key", "credentials expired", "expired sign-in",
	} {
		if strings.Contains(text, marker) {
			return login
		}
	}
	return recovery{}
}

func (m *model) promptRecovery(label, cause, stage string) recovery {
	r := m.providerRecovery(cause, stage)
	if stage == "signin" {
		if provider, _, ok := strings.Cut(m.thread.modelName, "/"); ok {
			r.detail = "Use /login " + singleLine(provider) + " to sign in."
		}
	}
	held := len(m.queue)
	if r.action == "" {
		r, held = m.recallRecovery(held)
	}
	if held > 0 {
		r.detail += fmt.Sprintf(" %d held.", held)
	}
	r.detail = fmt.Sprintf("%s failed: %s. %s", label, singleLine(cause), r.detail)
	return r
}

func (m *model) recallRecovery(held int) (recovery, int) {
	switch {
	case held > 0 && m.input.composer.empty() && !m.turnLive():
		action := fmt.Sprintf("Enter sends next%s%d held", m.iconSet().separator, held)
		return recovery{detail: action + ".", action: action}, 0
	case m.turnLive():
		return recovery{detail: "Inspect your draft, then press Enter to steer.", action: m.iconSet().hint("Ctrl+R to recall · steer failed")}, held
	default:
		return recovery{detail: "Use Ctrl+R to recall the prompt. Inspect it, then press Enter to send.", action: m.iconSet().hint("Ctrl+R to recall · turn failed")}, held
	}
}
