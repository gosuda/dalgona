package tui

import (
	"cmp"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	deciderKind     = "decider"
	presetDeciderID = "decider:"
	deciderListOp   = "deciderList"
	deciderSetOp    = "deciderSet"
	deciderCheckOp  = "deciderCheck"
	deciderSignIn   = "signin"
)

type deciderState struct {
	home        *listPanel
	list        rpc.DeciderListResponse
	loaded      bool
	loadFailed  bool
	listReply   *rpc.DeciderListResponse
	setReply    *rpc.DeciderListResponse
	pendingSpec string
	checkReply  *rpc.DeciderCheckResponse
	checkSpec   string
	result      *rpc.DeciderCheckResponse
	resultSpec  string
}

func presetDeciderItem() listItem {
	return listItem{id: presetDeciderID, label: "Decider", detail: "Loading"}
}

func (s *deciderState) candidate(spec string) (rpc.DeciderCandidate, bool) {
	i := slices.IndexFunc(s.list.Candidates, func(c rpc.DeciderCandidate) bool { return c.Spec == spec })
	if i < 0 {
		return rpc.DeciderCandidate{}, false
	}
	return s.list.Candidates[i], true
}

func (s *deciderState) labelOf(spec string) string {
	if c, ok := s.candidate(spec); ok && c.Label != "" {
		return sanitizeText(c.Label)
	}
	return sanitizeText(spec)
}

func (s *deciderState) selection(sep string) string {
	if s.list.Selected != "" {
		return s.labelOf(s.list.Selected)
	}
	if s.list.Resolved != "" {
		return "Automatic" + sep + s.labelOf(s.list.Resolved)
	}
	return "Automatic"
}

func (s *deciderState) signInWord(spec string) string {
	c, _ := s.candidate(spec)
	if c.Provider == "" {
		return "Unavailable"
	}
	return "Sign in with /login " + sanitizeText(c.Provider)
}

func (s *deciderState) state() string {
	spec := cmp.Or(s.list.Selected, s.list.Resolved)
	result := s.result
	if s.resultSpec != s.list.Selected {
		result = nil
	}
	switch {
	case s.checkReply != nil:
		return "Checking"
	case result == nil:
		if c, ok := s.candidate(spec); ok && !c.Authenticated {
			return s.signInWord(spec)
		}
		return "Not checked"
	case result.OK:
		return "Ready"
	case result.Error != nil && result.Error.Kind == deciderSignIn:
		return s.signInWord(spec)
	}
	return "Unavailable"
}

func (s *deciderState) detail(sep string) string {
	switch {
	case s.setReply != nil:
		return "Saving"
	case s.loadFailed:
		return "Unavailable"
	case !s.loaded:
		return "Loading"
	}
	return s.selection(sep) + sep + s.state()
}

func (s *deciderState) refresh(icons *iconSet) {
	i := slices.IndexFunc(s.home.items, func(item listItem) bool { return item.id == presetDeciderID })
	if i >= 0 {
		s.home.items[i].detail = s.detail(icons.separator)
	}
}

func (icons *iconSet) candidateDetail(c rpc.DeciderCandidate) string {
	text := sanitizeText(c.Spec)
	if !c.Authenticated && c.Provider != "" {
		return text + icons.separator + "Sign in with /login " + sanitizeText(c.Provider)
	}
	return text + icons.separator + "Signed in"
}

func (s *deciderState) pickerItems(icons *iconSet) []listItem {
	automatic := listItem{id: "", label: "Automatic", active: s.list.Selected == ""}
	if automatic.active && s.list.Resolved != "" {
		automatic.detail = s.labelOf(s.list.Resolved)
	}
	items := make([]listItem, 0, len(s.list.Candidates)+1)
	items = append(items, automatic)
	for _, c := range s.list.Candidates {
		items = append(items, listItem{
			id:     c.Spec,
			label:  sanitizeText(c.Label),
			detail: icons.candidateDetail(c),
			active: c.Spec == s.list.Selected,
		})
	}
	return items
}

func (m *model) loadDecider(s *deciderState) tea.Cmd {
	reply := new(rpc.DeciderListResponse)
	s.listReply = reply
	s.loadFailed = false
	s.refresh(m.iconSet())
	return m.call(deciderListOp, rpc.MethodDeciderList, struct{}{}, reply, "")
}

func (m *model) openDeciderPicker() tea.Cmd {
	s := m.list.decider
	if s == nil || s.setReply != nil {
		return nil
	}
	if s.loadFailed {
		return m.loadDecider(s)
	}
	if !s.loaded {
		return nil
	}
	items := s.pickerItems(m.iconSet())
	m.list = &listPanel{
		kind:    deciderKind,
		title:   "Choose a decider",
		items:   items,
		cursor:  max(slices.IndexFunc(items, func(item listItem) bool { return item.active }), 0),
		efforts: map[string]effortPick{},
		decider: s,
	}
	m.input.field = textField{}
	return nil
}

func (m *model) returnToPresets() {
	m.list = m.list.decider.home
	m.list.cursor = len(m.list.items) - 1
	m.input.field = textField{}
}

func (m *model) chooseDecider(item listItem) tea.Cmd {
	s := m.list.decider
	if c, ok := s.candidate(item.id); ok && !c.Authenticated && c.Provider != "" {
		m.closeList()
		cmd := m.openLogin(c.Provider)
		m.deciderLogin = c.Provider
		return cmd
	}
	m.returnToPresets()
	if item.id == s.list.Selected {
		return m.checkDecider(s, item.id)
	}
	return m.saveDecider(s, item.id)
}

func (m *model) resetDecider() tea.Cmd {
	s := m.list.decider
	if s == nil || !s.loaded || s.setReply != nil || s.list.Selected == "" {
		return nil
	}
	return m.saveDecider(s, "")
}

func (m *model) saveDecider(s *deciderState, spec string) tea.Cmd {
	reply := new(rpc.DeciderListResponse)
	s.setReply = reply
	m.pendingDecider = s
	s.pendingSpec = spec
	s.checkReply = nil
	s.home.err = ""
	s.refresh(m.iconSet())
	return m.call(deciderSetOp, rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: spec}, reply, "")
}

func (m *model) checkDecider(s *deciderState, spec string) tea.Cmd {
	reply := new(rpc.DeciderCheckResponse)
	s.checkReply = reply
	s.checkSpec = spec
	s.refresh(m.iconSet())
	return m.call(deciderCheckOp, rpc.MethodDeciderCheck, rpc.DeciderCheckParams{Spec: spec}, reply, "")
}

func (m *model) applyDecider(msg resultMsg) tea.Cmd {
	if msg.op == deciderSetOp {
		return m.applyDeciderSet(msg)
	}
	if m.list == nil || m.list.decider == nil {
		return nil
	}
	s := m.list.decider
	switch msg.op {
	case deciderListOp:
		s.applyList(msg)
	case deciderCheckOp:
		s.applyCheck(msg)
	}
	s.refresh(m.iconSet())
	return nil
}

func (s *deciderState) applyList(msg resultMsg) {
	reply := s.listReply
	if reply == nil || msg.value != reply {
		return
	}
	s.listReply = nil
	if msg.err != nil {
		s.loadFailed = true
		s.home.err = sanitizeText(fmt.Sprintf("Could not read the decider: %s. Retry in /preset", failureCause(msg.err)))
		return
	}
	s.list = *reply
	s.loaded = true
}

func (m *model) applyDeciderSet(msg resultMsg) tea.Cmd {
	s := m.pendingDecider
	if s == nil {
		return nil
	}
	reply := s.setReply
	if msg.value != reply {
		return nil
	}
	s.setReply = nil
	m.pendingDecider = nil
	s.listReply = nil
	if msg.err != nil {
		cause := failureCause(msg.err)
		if m.list != s.home {
			m.errorf("Decider not saved. Retry /preset: %s", cause)
			return nil
		}
		s.home.err = sanitizeText(fmt.Sprintf("Could not save the decider: %s. Retry in /preset.", cause))
		s.refresh(m.iconSet())
		return nil
	}
	s.list = *reply
	s.loaded = true
	s.loadFailed = false
	s.result = nil
	return m.checkDecider(s, s.pendingSpec)
}

func (s *deciderState) applyCheck(msg resultMsg) {
	reply := s.checkReply
	if reply == nil || msg.value != reply {
		return
	}
	s.checkReply = nil
	if msg.err != nil {
		reply = &rpc.DeciderCheckResponse{Error: &rpc.DeciderCheckError{Kind: "network", Message: fmt.Sprintf("Decider check failed: %s. Retry in /preset", failureCause(msg.err))}}
	}
	s.result = reply
	s.resultSpec = s.checkSpec
	s.home.err = deciderCheckMessage(reply)
}

func deciderCheckMessage(r *rpc.DeciderCheckResponse) string {
	if r.OK {
		return ""
	}
	if r.Error != nil && r.Error.Message != "" {
		return sanitizeText(r.Error.Message)
	}
	return "Decider check failed. Retry in /preset"
}
