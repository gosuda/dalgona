package tui

import (
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

func (m *model) commitTool(key string, item rpc.Item, children []string) {
	summary := m.callRow(key, item, verbosityMedium)
	var full []string
	if isAskItem(item) {
		delete(m.live.asks, key)
	} else {
		full = m.withAttachments(item, m.renderSettled(item, children, verbosityFull))
	}
	m.commitSummary(key, summary, full)
}

func (m *model) commitSummary(key string, summary row, full []string) {
	head, _ := m.rowHead(summary, &summary.cuts)
	lines := []string{head, ""}
	if full == nil {
		full = lines
	}
	if m.keepEntry(key, full) {
		m.queueCommit(heldCommit{lines: lines, summary: &summary})
	}
}

func (m *model) callRow(key string, item rpc.Item, level string) row {
	switch {
	case item.Type == rpc.KindCommand:
		return m.commandRow(item, level)
	case item.Type == rpc.KindFileChange:
		return m.fileSummary(item)
	case item.Type == rpc.KindMCP:
		return m.mcpRow(item, level)
	case isAskItem(item):
		return m.askRow(key, item)
	case item.Tool == evalTool:
		return m.evalRow(item, level)
	case item.Tool == subagentTool:
		return m.subagentRow(item, nil, level)
	default:
		return m.toolRow(item, level)
	}
}

func (m *model) rowSuffix(r row, room int) string {
	s := &m.screen
	meta := m.rowMeta(r)
	if meta != "" {
		meta = " " + s.pad(meta, rowMetaCells-1)
	}
	required := s.cells(r.subject) + s.cells(meta)
	if r.diagnostic != "" {
		required += s.cells(r.diagnostic) + s.cells(s.iconSet().separator)
	}
	if r.duration != "" && required+rowDurationCells <= room {
		return meta + s.padLeft(s.theme.paint(roleDim, r.duration), rowDurationCells)
	}
	if required > room && (!strings.HasPrefix(r.meta, "exit ") || r.meta == "exit 0") {
		return ""
	}
	if required > room {
		return " " + m.rowMeta(r)
	}
	return meta
}

func (s *screenState) rowSubject(r row, room, offset int, cuts *linkCuts) string {
	if r.diagnostic == "" {
		return cuts.fit(s, r.subject, room, offset)
	}
	if r.subject == "" || room < 8 {
		return cuts.fit(s, r.diagnostic, room, offset)
	}
	separator := s.iconSet().separator
	free := room - s.cells(separator)
	target := min(s.cells(r.subject), max(free/2, free-s.cells(r.diagnostic)))
	subject := cuts.fit(s, r.subject, target, offset)
	diagnostic := cuts.fit(s, r.diagnostic, free-target, offset+len(subject)+len(separator))
	return subject + separator + diagnostic
}

func firstDiagnostic(lines []string) string {
	for _, line := range lines {
		if text := strings.TrimSpace(line); text != "" {
			return text
		}
	}
	return ""
}

func (r *row) output(lines []string, level string) {
	if level == verbosityFull {
		r.body, r.dimBody = lines, true
	} else if state := uilanguage.Status(r.state); state == uilanguage.Failed || state == uilanguage.Declined {
		r.diagnostic = firstDiagnostic(lines)
	}
}

func (m *model) fileSummary(item rpc.Item) row {
	r := row{label: "Change", state: item.Status, duration: durationText(item.DurationMs)}
	if len(item.Changes) == 0 {
		return m.proposedChange(item, r)
	}
	first := item.Changes[0]
	r.label, r.subject = changeLabel(first.Kind), firstLine(textinput.ApprovalText(first.Path))
	if len(item.Changes) > 1 {
		r.label = "Changed"
		r.subject = pluralText(len(item.Changes), "file") + m.iconSet().separator + r.subject
	}
	r.output(itemBody(item), verbosityMedium)
	for _, change := range item.Changes {
		if change.DiffOmitted {
			r.meta = "diff omitted"
			return r
		}
		r.additions += change.Additions
		r.deletions += change.Deletions
	}
	r.hasCounts = true
	return r
}

func (m *model) proposedChange(item rpc.Item, r row) row {
	r.output(itemBody(item), verbosityMedium)
	if item.Status != rpc.StatusDeclined {
		return r
	}
	targets := declinedEditTargets(item.Arguments)
	if len(targets) == 0 {
		return r
	}
	r.label, r.subject = "", firstLine(textinput.ApprovalText(targets[0]))
	if len(targets) > 1 {
		r.subject = pluralText(len(targets), "file") + m.iconSet().separator + r.subject
	}
	return r
}
