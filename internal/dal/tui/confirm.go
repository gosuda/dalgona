package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	revertNotice = "Later turns leave the active path. Files changed by later turns are not reverted."
	rewindNotice = "The prompt returns to the editor. Files changed by later turns are not reverted."
)

const (
	confirmRevert  = "revert"
	confirmRewind  = "rewind"
	confirmNew     = "new"
	confirmClear   = "clear"
	confirmCompact = "compact"
)

type confirmation struct {
	kind         string
	id           string
	title        string
	preview      string
	lines        []string
	action       string
	scroll       int
	armedAt      time.Time
	armScheduled time.Time
}

func (m *model) openConfirm(c confirmation) {
	c.armedAt = m.now()
	m.confirm = &c
	m.input.field = textField{}
}

func (m *model) openRevert(turnID, preview string) {
	m.openConfirm(confirmation{kind: confirmRevert, id: turnID, title: "Revert to before this turn?", preview: preview, action: "Enter revert · Esc keep"})
}

func (m *model) openRewind(turnID string) {
	m.openConfirm(confirmation{kind: confirmRewind, id: turnID, title: "Rewind to before this turn?", action: "Enter rewind · Esc keep"})
}

func (m *model) confirmReviewLines(c *confirmation) []string {
	lines := []string{c.title}
	if c.kind != confirmRevert && c.kind != confirmRewind {
		return append(lines, c.lines...)
	}
	if c.kind == confirmRevert {
		flat := strings.Join(strings.Fields(c.preview), " ")
		lines = append(lines, "`"+flat+"`")
		return append(lines, revertNotice)
	}
	return append(lines, rewindNotice)
}

func (m *model) openConfirmReview() {
	if m.review != nil {
		return
	}
	c := *m.confirm
	snapshot := newEntry("confirm:"+c.id, m.confirmReviewLines(&c))
	m.review = &reviewState{live: &snapshot}
	m.setReviewEntry(len(m.reviewEntries()) - 1)
}

func (m *model) confirmAction() (string, bool) {
	primary, keep, _ := strings.Cut(m.confirm.action, panelHintSeparator)
	if primary == "" || panelRows(panelConfirm, m.screen.height) < 2 || m.screen.cells(primary) > panelRowWidth(&m.screen) {
		return keep, false
	}
	return m.confirm.action, true
}

func (m *model) confirmPanel() panelView {
	c := m.confirm
	action, _ := m.confirmAction()
	actions := []string{m.iconSet().hint(action)}
	if !m.decisionArmed(c.armedAt) {
		rows := panelRows(panelConfirm, m.screen.height)
		actions = m.screen.panelActions(actions, rows)
		clear(actions)
		actions[0] = "Please wait"
		if len(actions) > 1 {
			actions[len(actions)-1] = "Ctrl+O view"
		}
	}
	return panelView{
		kind:     c.kind,
		id:       c.id,
		layout:   panelConfirm,
		decision: true,
		title:    c.title,
		body:     m.confirmBody(c),
		actions:  actions,
		cursor:   -1,
		scroll:   c.scroll,
	}
}

func (m *model) confirmBody(c *confirmation) []string {
	width := panelBodyWidth(&m.screen)
	if c.kind != confirmRevert && c.kind != confirmRewind {
		body := make([]string, 0, len(c.lines))
		for _, line := range c.lines {
			body = append(body, m.screen.fit(line, width))
		}
		return body
	}
	var body []string
	notice := rewindNotice
	if c.kind == confirmRevert {
		flat := strings.Join(strings.Fields(c.preview), " ")
		body = append(body, "`"+m.screen.fit(flat, width-2)+"`")
		notice = revertNotice
	}
	return append(body, m.screen.wrap(notice, width)...)
}

func (m *model) confirmKey(key string) tea.Cmd {
	if step := panelScrollStep(key); step != 0 {
		m.confirm.scroll = m.screen.scrolled(m.confirmPanel(), step)
		return nil
	}
	switch key {
	case "enter":
		if _, visible := m.confirmAction(); !visible || !m.decisionArmed(m.confirm.armedAt) {
			return nil
		}
		c := *m.confirm
		m.confirm = nil
		return m.confirmed(c)
	case "esc":
		if !m.decisionArmed(m.confirm.armedAt) {
			return nil
		}
		m.confirm = nil
	}
	return nil
}

func (m *model) confirmed(c confirmation) tea.Cmd {
	if m.machineOffline() || m.busyRefusal(c.kind) {
		return nil
	}
	switch c.kind {
	case confirmRevert:
		params := rpc.ThreadRevertParams{ThreadID: m.thread.id, BeforeTurnID: c.id}
		return m.call("revert", "thread/revert", params, nil, "")
	case confirmRewind:
		return m.rewind(c.id)
	case confirmNew:
		return m.newThread()
	case confirmClear:
		return m.clearContext(c.id)
	case confirmCompact:
		params := rpc.ThreadCompactStartParams{ThreadID: m.thread.id}
		return m.call("compact", "thread/compact/start", params, nil, "")
	case confirmUndoFiles:
		return m.executeUndoFiles()
	}
	return nil
}

func (m *model) clearContext(threadID string) tea.Cmd {
	if threadID != m.thread.id {
		m.noticef("thread changed; run /clear again")
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	params := rpc.ThreadCompactStartParams{ThreadID: threadID}
	return m.callState(confirmClear, "thread/clear", params, m.thread.turnRevision, threadID)
}

func (m *model) rewind(turnID string) tea.Cmd {
	threadID := m.thread.id
	client, done := m.conn.client, m.conn.done
	reply := resultMsg{op: "rewind", turnID: m.thread.turnID}
	return m.conn.link.scope(func() tea.Msg {
		if client == nil {
			reply.err = errors.New("rpc client is not connected")
			return reply
		}
		ctx, cancel := requestContext(done)
		defer cancel()
		var read rpc.ThreadReadResponse
		if reply.err = client.Call(ctx, "thread/read", rpc.ThreadReadParams{ThreadID: threadID, IncludeTurns: true}, &read); reply.err != nil {
			return reply
		}
		at := slices.IndexFunc(read.Thread.Turns, func(turn rpc.Turn) bool { return turn.ID == turnID })
		if at < 0 {
			reply.err = fmt.Errorf("turn %s is not on the active path", turnID)
			return reply
		}
		reply.text = turnPrompt(read.Thread.Turns[at])
		reply.err = client.Call(ctx, "thread/revert", rpc.ThreadRevertParams{ThreadID: threadID, BeforeTurnID: turnID}, nil)
		return reply
	})
}

func turnPrompt(turn rpc.Turn) string {
	for _, item := range turn.Items {
		if item.Type == rpc.KindUser {
			return item.Text
		}
	}
	return ""
}

func contextFraction(usage rpc.ThreadTokenUsage) (float64, bool) {
	if usage.ModelContextWindow <= 0 {
		return 0, false
	}
	last := usage.Last
	used := last.InputTokens + last.CachedInputTokens + last.CacheWriteInputTokens + last.OutputTokens
	if usage.EstimatedContextTokens != nil {
		used = *usage.EstimatedContextTokens
	}
	return min(1, max(0, float64(used)/float64(usage.ModelContextWindow))), true
}
