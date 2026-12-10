package tui

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type infoKind int

const (
	infoUsage infoKind = iota + 1
	infoFlow
	infoAgents
	infoBtw
	infoBug
	infoHandoff
	infoMCP
	infoKeywords
)

type mcpEntry struct {
	name          string
	source        string
	enabled       bool
	editable      bool
	healthy       bool
	runtimeStatus string
	authStatus    string
	toolsCount    int
	toolsError    string
	latencyMs     int64
}

type infoPanel struct {
	kind         infoKind
	title        string
	body         []string
	actions      []string
	cursor       int
	scroll       int
	loading      bool
	inputActive  bool
	inputLabel   string
	err          string
	status       string
	armedAt      time.Time
	seq          int
	btwQuestion  string
	btwAnswer    string
	btwModel     string
	bugNote      string
	bugResult    rpc.BugBundleResult
	bugSubmitted bool
	flowArg      string
	topology     *rpc.TopologyReadResult
	mcpItems     []mcpEntry
}

func (p *infoPanel) typing() bool {
	return p != nil && p.inputActive && !p.loading
}

func (m *model) infoTyping() bool {
	return m.info != nil && m.info.typing()
}

func (m *model) openInfo(panel *infoPanel) {
	m.closeList()
	m.confirm = nil
	m.help = nil
	m.settings = nil
	m.login = nil
	m.input.popup = nil
	m.info = panel
	if panel.inputActive {
		m.input.field = textField{}
	}
}

func (m *model) closeInfo() {
	m.info = nil
	m.input.field = textField{}
}

func (m *model) infoView() panelView {
	p := m.info
	body := p.body
	if p.loading && len(body) == 0 {
		body = []string{m.screen.dockTheme().paint(roleDim, "Loading…")}
	}
	actions := slices.Clone(p.actions)
	if p.err != "" {
		actions = append([]string{m.screen.dockTheme().paintBold(roleFailedText, p.err)}, actions...)
	} else if p.status != "" {
		actions = append([]string{m.screen.dockTheme().paint(roleDim, p.status)}, actions...)
	}
	return panelView{
		kind:    infoPanelName(p.kind),
		layout:  panelHelp,
		title:   p.title,
		body:    body,
		actions: actions,
		cursor:  p.cursor,
		scroll:  p.scroll,
	}
}

func infoPanelName(kind infoKind) string {
	switch kind {
	case infoUsage:
		return "usage"
	case infoFlow:
		return "flow"
	case infoAgents:
		return "agents"
	case infoBtw:
		return "btw"
	case infoBug:
		return "bug"
	case infoHandoff:
		return "handoff"
	case infoMCP:
		return "mcp"
	case infoKeywords:
		return "keywords"
	}
	return "info"
}

func (m *model) infoKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.info
	if p == nil {
		return nil
	}
	if p.typing() {
		return m.infoInputKey(msg)
	}
	key := msg.String()
	if key == "esc" {
		m.closeInfo()
		return nil
	}
	if m.infoScrollKey(key) {
		return nil
	}
	return m.infoActionKey(key)
}

func (m *model) infoInputKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch key {
	case "esc":
		m.closeInfo()
		return nil
	case "enter":
		return m.submitInfoInput()
	}
	if !m.input.field.edit(key) && msg.Text != "" {
		m.typeIntoField(msg.Text)
	}
	return nil
}

func (m *model) submitInfoInput() tea.Cmd {
	p := m.info
	text := m.input.field.value()
	m.input.field = textField{}
	switch p.kind {
	case infoBtw:
		return m.sendBtwQuestion(text)
	case infoHandoff:
		return m.sendHandoff(text)
	case infoUsage, infoFlow, infoAgents, infoBug, infoMCP, infoKeywords:
		return nil
	}
	return nil
}

func (m *model) infoScrollKey(key string) bool {
	p := m.info
	if p.cursor >= 0 {
		return m.moveInfoCursor(key)
	}
	delta := infoScrollDelta(key)
	if delta == 0 {
		return false
	}
	p.scroll = m.screen.scrolled(m.infoView(), delta)
	return true
}

func infoScrollDelta(key string) int {
	switch key {
	case "up", "k":
		return -1
	case "down", "j":
		return 1
	case "pgup":
		return -helpPage
	case "pgdown":
		return helpPage
	}
	return 0
}

func (m *model) moveInfoCursor(key string) bool {
	p := m.info
	count := len(p.body)
	if count == 0 {
		return false
	}
	switch key {
	case "up", "ctrl+p", "k":
		p.cursor = (p.cursor - 1 + count) % count
		return true
	case "down", "ctrl+n", "j":
		p.cursor = (p.cursor + 1) % count
		return true
	}
	return false
}

func (m *model) wheelInfo(msg tea.MouseWheelMsg) {
	if m.info == nil || (msg.Button != tea.MouseWheelUp && msg.Button != tea.MouseWheelDown) {
		return
	}
	delta := listWheelRows
	if msg.Button == tea.MouseWheelUp {
		delta = -listWheelRows
	}
	m.info.scroll = m.screen.scrolled(m.infoView(), delta)
}

func (m *model) infoActionKey(key string) tea.Cmd {
	switch m.info.kind {
	case infoUsage:
		return m.usageKey(key)
	case infoFlow:
		return m.flowKey(key)
	case infoAgents:
		return m.agentsKey(key)
	case infoBtw:
		return m.btwKey(key)
	case infoBug:
		return m.bugKey(key)
	case infoMCP:
		return m.mcpKey(key)
	case infoKeywords:
		return m.keywordsPanelKey(key)
	case infoHandoff:
		return nil
	}
	return nil
}

func (m *model) infoCall(op, method string, params, result any, seq int) tea.Cmd {
	return m.callSeq(seq, op, method, params, result)
}

func (m *model) nextInfoSeq() int {
	m.listSeq++
	return m.listSeq
}
