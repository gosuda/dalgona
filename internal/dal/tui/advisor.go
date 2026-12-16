package tui

import (
	"cmp"
	"errors"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (m *model) applyAdvisorResult(msg resultMsg) tea.Cmd {
	if msg.err != nil {
		m.advisorFailed(msg.err)
		return nil
	}
	states, _ := msg.value.(*[]rpc.AdvisorState)
	switch msg.op {
	case "advisorPanel":
		return m.applyAdvisorPanel(msg, states)
	case "advisorStatus":
		if states == nil {
			return m.unexpectedResult("advisor status")
		}
		m.noticef("%s", advisorStatusText(*states, m.iconSet().separator))
	case "advisorSet":
		m.advisorToggled(msg.text == "true")
	case "advisorReset":
		m.finishAdvisorList()
		m.noticef("advisor reset; it reviews the current branch at the next turn")
	}
	return nil
}

func (m *model) applyAdvisorPanel(msg resultMsg, states *[]rpc.AdvisorState) tea.Cmd {
	if m.staleListReply(msg) {
		return nil
	}
	if states == nil {
		return m.unexpectedResult("advisor status")
	}
	if len(*states) == 0 {
		m.noticef("%s", advisorStatusText(*states, m.iconSet().separator))
		return nil
	}
	m.openAdvisorList(*states)
	return nil
}

func (m *model) advisorFailed(err error) {
	if m.list != nil && m.list.kind == "advisor" {
		m.list.err = advisorFailure(err)
		return
	}
	m.errorf("%s", advisorFailure(err))
}

func (m *model) advisorToggled(enabled bool) {
	m.finishAdvisorList()
	if enabled {
		m.noticef("advisor on; it reviews after each turn")
		return
	}
	m.noticef("advisor off; run /advisor to turn it back on")
}

func advisorFailure(err error) string {
	if rpcErr, ok := errors.AsType[*rpc.RPCError](err); ok && rpcErr.Code == -32001 {
		return sanitizeText(fmt.Sprintf("advisor unavailable: %s; set [advisor] enabled = true in config.toml, then restart dalgona", rpcErr.Message))
	}
	return sanitizeText(fmt.Sprintf("Advisor request failed: %s. Retry the /advisor command.", failureCause(err)))
}

func advisorStatusText(states []rpc.AdvisorState, separator string) string {
	if len(states) == 0 {
		return "no advisors configured; add [advisor] to config.toml"
	}
	lines := make([]string, 0, len(states))
	for _, state := range states {
		lines = append(lines, "advisor "+state.Name+separator+state.Status+separator+cmp.Or(state.Model, "default model")+separator+strconv.Itoa(state.Notes)+" notes")
	}
	return strings.Join(lines, "\n")
}
