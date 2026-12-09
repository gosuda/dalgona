package tui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type loginPhase int

const (
	loginProviders loginPhase = iota
	loginMethods
	loginAPIKey
	loginWaiting
)

const (
	loginProvidersHint = "↑/↓ choose · Enter select · Esc close"
	loginMethodsHint   = "↑/↓ choose · Enter select · Esc back"
	loginKeyHint       = "Enter save · Esc back"
	loginWaitingHint   = "Esc cancel the sign-in · waiting for the provider"
	loginManualHint    = "Paste code or redirect URL · Enter submit · Esc cancel"
	loginCancelHint    = "Cancelling sign-in…"
)

const (
	panelMarkerCells = 2
	signOutKind      = "logout"
)

type loginMethod struct {
	label string
	kind  string
}

type loginPanel struct {
	phase      loginPhase
	loading    bool
	want       string
	providers  []rpc.AuthDescriptor
	provider   rpc.AuthDescriptor
	methods    []loginMethod
	cursor     int
	err        string
	flow       string
	txID       string
	pendingKey string
	submitting bool
	url        string
	code       string
	scroll     int
	cancelled  bool
}

func (p *loginPanel) move(delta, count int) {
	if count == 0 {
		p.cursor = 0
		return
	}
	p.cursor = (p.cursor + delta + count) % count
}

func (m *model) openLogin(provider string) tea.Cmd {
	m.login = &loginPanel{loading: true, want: sanitizeText(provider)}
	m.input.field = textField{}
	return m.call("providers", rpc.MethodAuthProviders, rpc.AuthProvidersParams{}, new(rpc.AuthProvidersResponse), "")
}

func (m *model) closeLogin() {
	m.login = nil
	m.input.field = textField{}
}

func (m *model) closeWaitingLogin() {
	if m.login != nil && m.login.phase == loginWaiting {
		m.closeLogin()
	}
}

func authCallbackMode(flow string) string {
	switch flow {
	case rpc.AuthFlowBrowserCallback:
		return rpc.AuthCallbackLoopback
	case rpc.AuthFlowManualCode:
		return rpc.AuthCallbackManual
	case rpc.AuthFlowDeviceCode:
		return rpc.AuthCallbackDevice
	}
	return ""
}

func authFlowMethodLabel(flow string) string {
	switch flow {
	case rpc.AuthFlowAPIKey:
		return "API key"
	case rpc.AuthFlowBrowserCallback:
		return "Browser"
	case rpc.AuthFlowManualCode:
		return "Manual code"
	case rpc.AuthFlowDeviceCode:
		return "Device code"
	case rpc.AuthFlowCursorDeepLink:
		return "Cursor app"
	}
	return ""
}

func authFlowShortLabel(flow string) string {
	switch flow {
	case rpc.AuthFlowAPIKey:
		return "API key"
	case rpc.AuthFlowBrowserCallback:
		return "browser"
	case rpc.AuthFlowManualCode:
		return "manual code"
	case rpc.AuthFlowDeviceCode:
		return "device code"
	case rpc.AuthFlowCursorDeepLink:
		return "Cursor app"
	}
	return ""
}

func loginMethodsFor(provider rpc.AuthDescriptor) []loginMethod {
	var methods []loginMethod
	for _, flow := range provider.Flows {
		if label := authFlowMethodLabel(flow); label != "" {
			methods = append(methods, loginMethod{label: label, kind: flow})
		}
	}
	if provider.SignedIn {
		methods = append(methods, loginMethod{label: "Sign out", kind: signOutKind})
	}
	return methods
}

func loginFlowsText(provider rpc.AuthDescriptor) string {
	var parts []string
	for _, flow := range provider.Flows {
		if label := authFlowShortLabel(flow); label != "" {
			parts = append(parts, label)
		}
	}
	if len(parts) == 0 {
		return cmp.Or(sanitizeText(provider.UnavailableReason), "terminal")
	}
	return strings.Join(parts, ", ")
}

func signedInText(signedIn bool) string {
	if signedIn {
		return "Signed in"
	}
	return "Not signed in"
}

func loginError(err error) string {
	return sanitizeText(strings.Join(strings.Fields(err.Error()), " "))
}

func loginActions(err, hint string) []string {
	if err == "" {
		return []string{hint}
	}
	return []string{err, hint}
}

func liveAuthState(state string) bool {
	return state == rpc.AuthStateAwaitingInput || state == rpc.AuthStateWaiting || state == rpc.AuthStateExchanging
}

func (m *model) loginPanelView() panelView {
	switch m.login.phase {
	case loginProviders:
		return m.loginProvidersView()
	case loginMethods:
		return m.loginMethodsView()
	case loginAPIKey:
		return m.loginKeyView()
	case loginWaiting:
		return m.loginWaitingView()
	}
	return panelView{}
}

func (m *model) loginProvidersView() panelView {
	panel := m.login
	view := panelView{kind: "login", layout: panelLogin, title: "Log in to a provider", cursor: panel.cursor}
	if panel.loading {
		view.body = []string{"Loading providers…"}
		view.cursor = -1
	}
	idCells, stateCells := 0, 0
	for _, p := range panel.providers {
		idCells = max(idCells, m.screen.cells(sanitizeText(p.Target.ID)))
		stateCells = max(stateCells, m.screen.cells(signedInText(p.SignedIn)))
	}
	for _, p := range panel.providers {
		row := m.screen.pad(sanitizeText(p.Target.ID), idCells) + "  " + m.screen.pad(signedInText(p.SignedIn), stateCells) + "  " + loginFlowsText(p)
		view.body = append(view.body, row)
	}
	view.actions = loginActions(panel.err, loginProvidersHint)
	return view
}

func (m *model) loginMethodsView() panelView {
	panel := m.login
	id := sanitizeText(panel.provider.Target.ID)
	view := panelView{kind: "login", layout: panelLogin, title: "Log in to " + id, cursor: panel.cursor, scroll: panel.scroll}
	if len(panel.methods) == 0 {
		view.body = []string{m.loginUnavailableNote(panel.provider)}
		view.cursor = -1
	}
	for _, method := range panel.methods {
		view.body = append(view.body, method.label)
	}
	if len(panel.methods) == 1 && panel.methods[0].kind == signOutKind {
		note := m.loginUnavailableNote(panel.provider)
		view.body = append(view.body, "")
		for _, line := range m.screen.wrap(note, m.loginBodyWidth()) {
			view.body = append(view.body, m.screen.dockTheme().paint(roleDim, line))
		}
	}
	view.actions = loginActions(panel.err, loginMethodsHint)
	return view
}

func (m *model) loginUnavailableNote(provider rpc.AuthDescriptor) string {
	if provider.UnavailableReason != "" {
		return sanitizeText(provider.UnavailableReason)
	}
	return "Run `" + cmp.Or(m.conn.product, "dalgona") + " login " + sanitizeText(provider.Target.ID) + "` in a shell to sign in."
}

func (m *model) loginKeyView() panelView {
	panel := m.login
	id := sanitizeText(panel.provider.Target.ID)
	return panelView{
		kind:    "login",
		layout:  panelLogin,
		title:   "API key for " + id,
		body:    []string{"Type the key. It is saved only when " + id + " accepts it."},
		actions: loginActions(panel.err, loginKeyHint),
		cursor:  -1,
	}
}

func (m *model) loginBodyWidth() int {
	return max(1, panelRowWidth(&m.screen)-panelRailCells-panelMarkerCells)
}

func (m *model) loginURLRows(url string) []string {
	return strings.Split(m.screen.method.Hardwrap(m.screen.expand(url), m.loginBodyWidth(), true), "\n")
}

func (m *model) loginCodeRows(code string) []string {
	row := m.screen.expand("Enter code " + code + " at")
	if m.screen.cells(row) <= m.loginBodyWidth() {
		return []string{row}
	}
	return m.loginURLRows(code)
}

func (m *model) loginWaitingView() panelView {
	panel := m.login
	view := panelView{kind: "login", layout: panelLogin, title: "Log in to " + sanitizeText(panel.provider.Target.ID), cursor: -1, scroll: panel.scroll}
	hint := loginWaitingHint
	switch {
	case panel.cancelled:
		hint = loginCancelHint
	case m.loginTyping():
		hint = loginManualHint
	}
	if panel.url == "" {
		view.body = []string{"Starting sign-in…"}
	} else {
		if panel.code != "" {
			view.body = m.loginCodeRows(panel.code)
		}
		view.body = append(view.body, m.loginURLRows(panel.url)...)
	}
	view.actions = loginActions(panel.err, hint)
	return view
}

func (m *model) loginKey(msg tea.KeyPressMsg) tea.Cmd {
	switch m.login.phase {
	case loginProviders:
		return m.providersKey(msg.String())
	case loginMethods:
		return m.methodsKey(msg.String())
	case loginAPIKey:
		return m.apiKeyKey(msg)
	case loginWaiting:
		return m.waitingKey(msg)
	}
	return nil
}

func (m *model) waitingKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if key == "esc" {
		return m.cancelLogin()
	}
	if m.loginTyping() {
		return m.manualWaitingKey(msg, key)
	}
	if step := panelScrollStep(key); step != 0 {
		m.login.scroll = m.screen.scrolled(m.loginWaitingView(), step)
	}
	return nil
}

func (m *model) manualWaitingKey(msg tea.KeyPressMsg, key string) tea.Cmd {
	if key == "enter" {
		return m.submitManualCode()
	}
	if step := panelScrollStep(key); step != 0 {
		m.login.scroll = m.screen.scrolled(m.loginWaitingView(), step)
		return nil
	}
	if m.input.field.edit(key) || (msg.Text != "" && m.typeIntoField(msg.Text)) {
		m.login.err = ""
	}
	return nil
}

func (m *model) providersKey(key string) tea.Cmd {
	panel := m.login
	count := len(panel.providers)
	switch key {
	case "up", "ctrl+p":
		panel.move(-1, count)
	case "down", "ctrl+n":
		panel.move(1, count)
	case "enter":
		if count > 0 {
			m.openMethods()
		}
	case "esc":
		m.closeLogin()
	}
	return nil
}

func (m *model) methodsKey(key string) tea.Cmd {
	panel := m.login
	count := len(panel.methods)
	switch key {
	case "up", "ctrl+p":
		if panel.cursor > 0 {
			panel.move(-1, count)
		} else {
			m.scrollMethods(key)
		}
	case "down", "ctrl+n":
		if panel.cursor < count-1 {
			panel.move(1, count)
		} else {
			m.scrollMethods(key)
		}
	case "enter":
		if count > 0 {
			return m.startLogin(panel.methods[panel.cursor])
		}
	case "esc":
		m.backToProviders()
	}
	return nil
}

func (m *model) scrollMethods(key string) {
	if step := panelScrollStep(key); step != 0 {
		m.login.scroll = m.screen.scrolled(m.loginMethodsView(), step)
	}
}

func (m *model) apiKeyKey(msg tea.KeyPressMsg) tea.Cmd {
	switch key := msg.String(); key {
	case "enter":
		return m.submitAPIKey()
	case "esc":
		return m.leaveAPIKey()
	default:
		if m.input.field.edit(key) || (msg.Text != "" && m.typeIntoField(msg.Text)) {
			m.login.err = ""
		}
	}
	return nil
}

func (m *model) leaveAPIKey() tea.Cmd {
	panel := m.login
	id := panel.txID
	m.input.field = textField{}
	panel.err, panel.txID, panel.pendingKey, panel.submitting = "", "", "", false
	panel.phase, panel.cursor = loginMethods, 0
	if id == "" {
		return nil
	}
	return m.call("loginCancel", rpc.MethodAuthCancel, rpc.AuthTransactionParams{TransactionID: id}, new(rpc.AuthCancelResponse), "")
}

func (m *model) openMethods() {
	panel := m.login
	panel.provider = panel.providers[panel.cursor]
	panel.methods = loginMethodsFor(panel.provider)
	panel.phase = loginMethods
	panel.cursor = 0
	panel.scroll = 0
	panel.err = ""
}

func (m *model) backToProviders() {
	panel := m.login
	panel.phase = loginProviders
	panel.err = ""
	panel.cursor = max(0, slices.IndexFunc(panel.providers, func(p rpc.AuthDescriptor) bool {
		return p.Target.ID == panel.provider.Target.ID
	}))
}

func (m *model) startLogin(method loginMethod) tea.Cmd {
	panel := m.login
	panel.err = ""
	switch method.kind {
	case rpc.AuthFlowAPIKey:
		panel.phase = loginAPIKey
		panel.flow, panel.txID, panel.pendingKey, panel.submitting = rpc.AuthFlowAPIKey, "", "", false
		m.input.field = textField{}
		return nil
	case signOutKind:
		params := rpc.AuthTargetParams{Target: panel.provider.Target, OperationID: rpc.NewOperationID()}
		return m.call("logout", rpc.MethodAuthLogout, params, new(rpc.AuthLogoutResponse), panel.provider.Target.ID)
	}
	panel.phase = loginWaiting
	panel.flow = method.kind
	panel.txID, panel.url, panel.code, panel.scroll = "", "", "", 0
	panel.cancelled, panel.submitting = false, false
	m.input.field = textField{}
	params := rpc.AuthStartParams{
		Target:       panel.provider.Target,
		Flow:         method.kind,
		CallbackMode: authCallbackMode(method.kind),
		OperationID:  rpc.NewOperationID(),
	}
	return m.call("login", rpc.MethodAuthStart, params, new(rpc.AuthStatus), "")
}

func (m *model) submitAPIKey() tea.Cmd {
	panel := m.login
	if panel.submitting {
		return nil
	}
	key := m.input.field.value()
	if textinput.Blank(key) {
		panel.err = "Enter the API key."
		return nil
	}
	panel.err = ""
	panel.submitting = true
	if panel.txID != "" {
		return m.submitAuthKey(panel.txID, key)
	}
	panel.pendingKey = key
	params := rpc.AuthStartParams{
		Target:      panel.provider.Target,
		Flow:        rpc.AuthFlowAPIKey,
		OperationID: rpc.NewOperationID(),
	}
	return m.call("loginKeyStart", rpc.MethodAuthStart, params, new(rpc.AuthStatus), "")
}

func (m *model) submitAuthKey(txID, key string) tea.Cmd {
	params := rpc.AuthSubmitParams{
		TransactionID: txID,
		Response:      rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: key},
		OperationID:   rpc.NewOperationID(),
	}
	return m.call("loginKeySubmit", rpc.MethodAuthSubmit, params, new(rpc.AuthStatus), "")
}

func (m *model) submitManualCode() tea.Cmd {
	panel := m.login
	if panel.submitting || panel.txID == "" {
		return nil
	}
	value := m.input.field.value()
	if textinput.Blank(value) {
		panel.err = "Paste the redirect URL or authorization code."
		return nil
	}
	kind := rpc.AuthResponseAuthorizationCode
	if strings.Contains(value, "://") {
		kind = rpc.AuthResponseRedirectURL
	}
	panel.err = ""
	panel.submitting = true
	params := rpc.AuthSubmitParams{
		TransactionID: panel.txID,
		Response:      rpc.AuthResponse{Kind: kind, Value: value},
		OperationID:   rpc.NewOperationID(),
	}
	return m.call("loginSubmit", rpc.MethodAuthSubmit, params, new(rpc.AuthStatus), "")
}

func (m *model) cancelLogin() tea.Cmd {
	panel := m.login
	if panel.txID == "" {
		panel.cancelled = true
		return nil
	}
	id := panel.txID
	m.closeLogin()
	return m.call("loginCancel", rpc.MethodAuthCancel, rpc.AuthTransactionParams{TransactionID: id}, new(rpc.AuthCancelResponse), "")
}

func (m *model) applyLoginResult(msg resultMsg) (tea.Cmd, bool) {
	switch msg.op {
	case "providers":
		m.applyProviders(msg)
	case "loginKeyStart":
		return m.applyKeyStart(msg), true
	case "loginKeySubmit":
		m.applyKeySubmit(msg)
	case "loginSubmit":
		m.applyManualSubmit(msg)
	case "login":
		return m.applyLoginStart(msg), true
	case "loginCancel", "logout":
		m.applyLoginEndResult(msg)
	default:
		return nil, false
	}
	return nil, true
}

func (m *model) applyLoginEndResult(msg resultMsg) {
	if msg.op == "logout" {
		m.applyLogout(msg)
		return
	}
	if msg.err != nil {
		m.errorf("cancel sign-in failed: %v; run /login again", msg.err)
	}
}

func (m *model) applyLogout(msg resultMsg) {
	panel := m.login
	if msg.err != nil {
		if panel == nil {
			m.errorf("Sign out failed: %v; run /login to retry", msg.err)
			return
		}
		panel.err = "Sign out failed: " + loginError(msg.err)
		return
	}
	m.noticef("Signed out of %s. Run /login to sign in again", msg.text)
	if panel == nil {
		return
	}
	for i := range panel.providers {
		if panel.providers[i].Target.ID == msg.text {
			panel.providers[i].SignedIn = false
		}
	}
	if panel.phase == loginMethods && panel.provider.Target.ID == msg.text {
		m.backToProviders()
	}
}

func (p *loginPanel) setProviders(response *rpc.AuthProvidersResponse) bool {
	providers := make([]rpc.AuthDescriptor, 0, len(response.Targets))
	for _, target := range response.Targets {
		if target.Target.Kind == rpc.AuthKindProvider {
			providers = append(providers, target)
		}
	}
	p.providers = providers
	p.cursor = 0
	if p.want == "" {
		return false
	}
	index := slices.IndexFunc(p.providers, func(prov rpc.AuthDescriptor) bool { return prov.Target.ID == p.want })
	if index < 0 {
		p.err = "unknown provider " + p.want + "; choose one below"
		return false
	}
	p.cursor = index
	return true
}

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
