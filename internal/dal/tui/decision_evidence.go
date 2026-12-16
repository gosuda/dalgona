package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func (m *model) queuedQuestion() *approval {
	var nearest *approval
	for i := 1; i < len(m.approvals); i++ {
		item := &m.approvals[i]
		if !item.deadline.IsZero() && (nearest == nil || item.deadline.Before(nearest.deadline)) {
			nearest = item
		}
	}
	return nearest
}

func (m *model) questionClock(deadline time.Time) string {
	if deadline.IsZero() {
		return ""
	}
	remaining := deadline.Sub(m.now())
	var seconds int64
	if remaining > 0 {
		seconds = int64((remaining-1)/time.Second) + 1
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

func (m *model) queuedSuffix(width int) string {
	n := len(m.approvals) - 1
	if n <= 0 {
		return ""
	}
	count := "+" + strconv.Itoa(n)
	if m.screen.cells(count) > width {
		return ""
	}
	if next := m.queuedQuestion(); next != nil {
		timed := count + " " + m.questionClock(next.deadline)
		if m.screen.cells(timed) <= width {
			return timed
		}
	}
	return count
}

func (m *model) decisionTitle(title, foreground string, width int) string {
	s := &m.screen
	if s.cells(foreground) > width {
		foreground = ""
	}
	room := width
	if foreground != "" {
		room -= s.cells(foreground) + 1
	}
	suffix := strings.TrimSpace(foreground + " " + m.queuedSuffix(room))
	if suffix == "" {
		return s.fit(title, max(0, width))
	}
	room = width - s.cells(suffix)
	if room < 4 {
		return s.fit(suffix, max(0, width))
	}
	shown := s.fit(title, room-1)
	return shown + strings.Repeat(" ", room-s.cells(shown)) + suffix
}

func (s *screenState) approvalWindow(p panelView, rows int) (int, []string, []string) {
	if rows <= 0 {
		return 0, nil, nil
	}
	start, end := bodySpan(p, rows)
	if rows == 1 || end == len(p.body) {
		return start, p.body[start:end], nil
	}
	end--
	icons := s.iconSet()
	cue := icons.overflow + " " + pluralText(len(p.body)-end, "more line")
	if scroll := icons.separator + icons.upDown + " scroll"; s.cells(cue)+s.cells(scroll) <= panelBodyWidth(s) {
		cue += scroll
	}
	return start, p.body[start:end], []string{cue}
}

type approvalFacts struct {
	requestKey
	method, turnID, itemID string
	command, cwd, reason   string
	escalated              bool
	target, title, sandbox string
}

type approvalProof struct {
	facts   approvalFacts
	changes []rpc.FileChange
}

func (m *model) approvalFacts(open approval) approvalFacts {
	facts := approvalFacts{
		requestKey: requestKey{open.threadID, open.requestID},
		method:     open.method, turnID: open.turnID, itemID: open.itemID,
		command: open.command, cwd: open.cwd, reason: open.reason, escalated: open.escalated,
		target: cmp.Or(m.conn.remote, m.conn.machine, "local"),
		title:  m.thread.titles[open.threadID],
	}
	if open.threadID == m.thread.id {
		facts.cwd = cmp.Or(open.cwd, m.thread.cwd)
		facts.title = cmp.Or(m.thread.title, "Untitled thread")
		facts.sandbox = m.sandboxStatus()
	}
	return facts
}

func (m *model) approvalProof(open approval) *approvalProof {
	return &approvalProof{facts: m.approvalFacts(open), changes: slices.Clone(m.approvalChanges(open))}
}

func (m *model) matchesApproval(proof *approvalProof, open approval) bool {
	return proof != nil && proof.facts == m.approvalFacts(open) && slices.Equal(proof.changes, m.approvalChanges(open))
}

func (m *model) approvalTarget(facts approvalFacts, files int) string {
	thread := "From thread " + textinput.Escaped(facts.threadID)
	if facts.threadID == m.thread.id {
		thread = "Thread " + textinput.Escaped(facts.title) + " (" + textinput.Escaped(facts.threadID) + ")"
	} else if facts.title != "" {
		thread += " (" + textinput.Escaped(facts.title) + ")"
	}
	sep := m.iconSet().separator
	line := "Target " + textinput.Escaped(facts.target) + sep + thread
	if files > 0 {
		line += sep + pluralText(files, "file")
	}
	return line
}

func (m *model) approvalConsequences(lines []string, facts approvalFacts) []string {
	if facts.cwd == "" {
		lines = append(lines, "cwd not supplied")
	}
	if !facts.escalated {
		lines = append(lines, "Sandbox "+textinput.Escaped(cmp.Or(facts.sandbox, "not supplied")))
	}
	if facts.method == "item/fileChange/requestApproval" {
		lines = append(lines, "File grants match the named tool.")
	} else {
		lines = append(lines, "Command grants match the executable prefix and escalation.", "Compound commands do not create grants.", "For remote calls, grants match the named tool.")
	}
	lines = append(lines,
		"Matching calls may run without asking in this thread, even after restart.",
		"Decline refuses this item. Esc: cancel and interrupt the turn.",
		"Timeout never grants approval.",
	)
	if next := m.queuedQuestion(); next != nil {
		lines = append(lines, "Queued question: "+questionTimeout(next.card.params.Questions))
	}
	return lines
}

func questionTimeout(questions []rpc.ToolRequestUserInputQuestion) string {
	for _, question := range questions {
		d := question.Default
		if d != nil && (len(d.Picks) > 0 || d.Text != "") {
			return "Recommendations apply at timeout. Others get no answer."
		}
	}
	return "No answer at timeout."
}

func (m *model) questionReviewLines(current approval) []string {
	if current.card.ask != nil {
		return []string{strings.Join([]string{"Ask", pluralText(len(current.card.params.Questions), "question"), "Waiting"}, m.iconSet().separator)}
	}
	lines := current.card.reviewLines()
	if current.threadID != m.thread.id {
		lines = slices.Insert(lines, 0, "From thread "+textinput.Escaped(current.threadID))
	}
	return lines
}

func (m *model) approvalLines(current approval, full bool) []string {
	if current.card != nil {
		return m.questionReviewLines(current)
	}
	facts := m.approvalFacts(current)
	current.cwd = facts.cwd
	changes := m.approvalChanges(current)
	var lines []string
	for _, change := range changes {
		lines = append(lines, m.approvalChangeLinesMode(change, full)...)
	}
	if current.method == "item/fileChange/requestApproval" && len(changes) == 0 {
		lines = append(lines, "Changed files not supplied")
	}
	target := m.approvalTarget(facts, len(changes))
	if current.method == "item/fileChange/requestApproval" {
		lines = append(lines, target)
	}
	lines = append(lines, m.approvalDetails(current, full)...)
	if textinput.Blank(facts.reason) {
		lines = append(lines, "Reason not supplied")
	}
	if current.method != "item/fileChange/requestApproval" {
		lines = append(lines, target)
	}
	lines = m.approvalConsequences(lines, facts)
	if full {
		return lines
	}
	return m.screen.wrapEvidence(lines)
}

func (s *screenState) wrapEvidence(lines []string) []string {
	width := panelBodyWidth(s)
	var rows []string
	start := 0
	for i, line := range lines {
		if s.cells(line) <= width {
			continue
		}
		rows = append(rows, lines[start:i]...)
		rows = append(rows, s.wrap(line, width)...)
		start = i + 1
	}
	if start == 0 {
		return lines
	}
	return append(rows, lines[start:]...)
}
