package tui

import (
	"cmp"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (m *model) applyProviders(msg resultMsg) {
	panel := m.login
	if panel == nil {
		return
	}
	panel.loading = false
	if msg.err != nil {
		panel.err = loginError(msg.err)
		return
	}
	response, ok := msg.value.(*rpc.AuthProvidersResponse)
	if !ok {
		panel.err = "providers response has an unexpected shape; reconnect and retry"
		return
	}
	if panel.setProviders(response) {
		m.openMethods()
	}
}

func (m *model) applyKeyStart(msg resultMsg) tea.Cmd {
	panel := m.login
	if panel == nil || panel.phase != loginAPIKey {
		return m.cancelOrphanAuthStart(msg)
	}
	status, ok := m.decodeKeyStart(msg)
	if !ok {
		return nil
	}
	if status.State != rpc.AuthStateAwaitingInput {
		panel.submitting, panel.pendingKey = false, ""
		m.applyTerminalKeyStatus(status)
		return nil
	}
	key := panel.pendingKey
	panel.txID, panel.pendingKey = status.TransactionID, ""
	if key == "" {
		panel.submitting = false
		return nil
	}
	return m.submitAuthKey(status.TransactionID, key)
}

func (m *model) cancelOrphanAuthStart(msg resultMsg) tea.Cmd {
	if msg.err != nil {
		return nil
	}
	status, ok := msg.value.(*rpc.AuthStatus)
	if !ok || status.TransactionID == "" || !liveAuthState(status.State) {
		return nil
	}
	return m.call("loginCancel", rpc.MethodAuthCancel, rpc.AuthTransactionParams{TransactionID: status.TransactionID}, new(rpc.AuthCancelResponse), "")
}

func (m *model) decodeKeyStart(msg resultMsg) (*rpc.AuthStatus, bool) {
	panel := m.login
	if msg.err != nil {
		panel.submitting, panel.pendingKey = false, ""
		panel.err = loginError(msg.err)
		return nil, false
	}
	status, ok := msg.value.(*rpc.AuthStatus)
	if !ok {
		panel.submitting, panel.pendingKey = false, ""
		panel.err = "sign-in response has an unexpected shape"
		return nil, false
	}
	return status, true
}

func (m *model) applyKeySubmit(msg resultMsg) {
	panel := m.login
	if panel == nil {
		return
	}
	panel.submitting = false
	if msg.err != nil {
		panel.err = loginError(msg.err)
		if authTransactionGone(msg.err) {
			panel.txID = ""
		}
		return
	}
	status, ok := msg.value.(*rpc.AuthStatus)
	if !ok {
		panel.err = "sign-in response has an unexpected shape"
		return
	}
	m.applyTerminalKeyStatus(status)
}

func (m *model) applyTerminalKeyStatus(status *rpc.AuthStatus) {
	if status.State == rpc.AuthStateSucceeded {
		m.closeLogin()
		return
	}
	if !liveAuthState(status.State) {
		m.login.txID = ""
		m.login.err = sanitizeText(cmp.Or(status.Error, "login failed"))
	}
}

func (m *model) applyManualSubmit(msg resultMsg) {
	panel := m.login
	if panel == nil {
		return
	}
	if msg.err != nil {
		panel.submitting = false
		panel.err = loginError(msg.err)
		return
	}
	status, ok := msg.value.(*rpc.AuthStatus)
	if !ok {
		panel.submitting = false
		panel.err = "sign-in response has an unexpected shape"
		return
	}
	m.input.field = textField{}
	switch status.State {
	case rpc.AuthStateExchanging:
		panel.submitting = true
	case rpc.AuthStateSucceeded:
		panel.submitting = false
		m.closeLogin()
	default:
		panel.submitting = false
		if !liveAuthState(status.State) {
			m.loginRetry(cmp.Or(status.Error, "sign-in "+status.State))
		}
	}
}

func authTransactionGone(err error) bool {
	data, ok := rpc.ErrorDataOf(err)
	return ok && (data.Kind == rpc.ErrorExpired || data.Kind == rpc.ErrorNotFound)
}

func (m *model) applyLoginStart(msg resultMsg) tea.Cmd {
	if m.login != nil && m.login.cancelled {
		return m.finishCancelledStart(msg)
	}
	if msg.err != nil {
		if m.login == nil {
			return m.applyResultError(msg)
		}
		m.loginRetry(loginError(msg.err))
		return nil
	}
	if m.login != nil && m.loginStarted(msg.value) {
		return nil
	}
	return m.applyLogin(msg.value)
}

func (m *model) finishCancelledStart(msg resultMsg) tea.Cmd {
	m.closeLogin()
	if msg.err != nil {
		m.loginFailed(loginError(msg.err))
		return nil
	}
	status, ok := msg.value.(*rpc.AuthStatus)
	if !ok || status.TransactionID == "" {
		return nil
	}
	return m.call("loginCancel", rpc.MethodAuthCancel, rpc.AuthTransactionParams{TransactionID: status.TransactionID}, new(rpc.AuthCancelResponse), "")
}

func (m *model) loginStarted(value any) bool {
	if m.login.phase != loginWaiting {
		return false
	}
	status, ok := value.(*rpc.AuthStatus)
	if !ok {
		m.loginRetry("sign-in response has an unexpected shape")
		return false
	}
	if status.State == rpc.AuthStateSucceeded {
		m.closeLogin()
		return true
	}
	if !liveAuthState(status.State) {
		m.loginRetry(cmp.Or(status.Error, "sign-in "+status.State))
		return true
	}
	url, code := challengeFields(status.Challenge)
	if url == "" {
		m.loginRetry("the provider returned no sign-in link")
		return false
	}
	m.login.txID, m.login.url, m.login.code = status.TransactionID, url, code
	printed := []string{"Sign-in URL: " + url}
	full := printed
	if code != "" {
		full = []string{printed[0], "User code: " + code}
	}
	m.commitFull("login-url:"+status.TransactionID, printed, full)
	return true
}

func challengeFields(challenge *rpc.AuthChallenge) (string, string) {
	if challenge == nil {
		return "", ""
	}
	return sanitizeText(cmp.Or(challenge.AuthorizationURL, challenge.VerificationURL)), sanitizeText(challenge.UserCode)
}

func (m *model) loginRetry(text string) {
	if m.login == nil || m.login.phase != loginWaiting {
		return
	}
	m.login.phase = loginMethods
	m.login.err = sanitizeText(text)
	m.login.txID, m.login.url, m.login.code, m.login.scroll, m.login.submitting = "", "", "", 0, false
	m.login.cursor = 0
}

func (m *model) loginTyping() bool {
	if m.login == nil {
		return false
	}
	if m.login.phase == loginAPIKey {
		return true
	}
	return m.login.phase == loginWaiting && m.login.flow == rpc.AuthFlowManualCode && m.login.txID != "" && !m.login.submitting
}
