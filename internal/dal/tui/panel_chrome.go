package tui

import (
	"fmt"
	"slices"
	"strings"
)

const (
	compactPanelColumns = 60
	panelHintSeparator  = " · "
)

func (s *screenState) compactPanel(layout panelKind) bool {
	rows := panelRows(layout, s.height)
	short := rows <= 2 || rows == 3 && layout == panelList
	return (s.width <= compactPanelColumns || short) && layout != panelConfirm && !decisionPanel(layout)
}

func (s *screenState) compactActions(p *panelView, rows int) {
	last := len(p.actions) - 1
	if last < 0 {
		return
	}
	if p.kind == "machines" && last > 0 {
		last--
	}
	hints := strings.Join(p.actions[last:], s.iconSet().separator)
	if !strings.HasPrefix(hints, "Esc ") && !strings.Contains(hints, panelHintSeparator+"Esc ") && !strings.Contains(hints, s.iconSet().separator+"Esc ") {
		return
	}
	p.actions = []string{s.compactFooter(p, rows, p.actions[:last:last], hints)}
}

func (s *screenState) compactFooter(p *panelView, rows int, status []string, hints string) string {
	if len(status) == 0 {
		return s.compactHint(hints)
	}
	if p.kind == "model" && strings.HasPrefix(status[0], modelSaveFailure) {
		return s.compactSaveHint(p, hints, rows)
	}
	if p.layout == panelList && rows <= 3 && len(status) == 1 {
		return s.compactHint(hints) + s.iconSet().separator + status[0]
	}
	p.preview = append(status, p.preview...)
	return s.compactHint(hints)
}

func (s *screenState) compactSaveHint(p *panelView, escape string, rows int) string {
	icons := s.iconSet()
	width := panelRowWidth(s)
	line := escape + icons.separator + p.actions[0]
	if strings.Contains(panelFooterLine(s, icons.bottomRail, line, width), modelSaveFailure) {
		return line
	}
	if rows >= 4 {
		p.preview = append(p.actions[:1:1], p.preview...)
		return escape
	}
	summary := escape + icons.separator + modelSaveFailure
	if s.cells(summary) <= width {
		return summary
	}
	if rows == 3 {
		p.title = modelSaveFailure
		return escape
	}
	return strings.TrimSuffix(escape, " filter") + strings.TrimSpace(icons.separator) + modelSaveFailure
}

func (icons *iconSet) panelPrimaryHints(text string) (escape, move, action string) {
	for hint := range strings.SplitSeq(text, icons.separator) {
		key, _, _ := strings.Cut(hint, " ")
		switch key {
		case "Esc":
			escape = hint
		case icons.upDown:
			move = hint
		case "Enter":
			action = hint
		case "Space", "Tab":
			if action == "" {
				action = hint
			}
		}
	}
	return escape, move, action
}

func (s *screenState) compactHint(text string) string {
	icons := s.iconSet()
	text = icons.hint(text)
	escape, first, second := icons.panelPrimaryHints(text)
	room := panelRowWidth(s) - s.cells(escape)
	if room < 0 || escape == "" {
		return ""
	}
	rail := s.cells(icons.bottomRail)
	if auto := strings.TrimSuffix(autoHint, panelHintSeparator); strings.HasPrefix(text, auto) {
		first, rail = auto, 1
	}
	sep := s.cells(icons.separator)
	if second != "" && s.cells(first)+s.cells(second)+2*sep > room-rail {
		first, second = second, first
	}
	if need := sep + s.cells(first); need <= room {
		rail = min(rail, room-need)
	}
	return s.packCompactHints(text, [3]string{escape, first, second}, room-rail, icons.separator)
}

func (s *screenState) packCompactHints(text string, priority [3]string, room int, separator string) string {
	line := priority[0]
	sep := s.cells(separator)
	add := func(hint string) {
		size := sep + s.cells(hint)
		if hint != "" && size <= room {
			line += separator + hint
			room -= size
		}
	}
	add(priority[1])
	add(priority[2])
	for hint := range strings.SplitSeq(text, separator) {
		if !slices.Contains(priority[:], hint) {
			add(hint)
		}
	}
	return line
}

func (s *screenState) selectionOnly(p panelView, rows int) bool {
	return rows <= 2 && s.compactPanel(p.layout) && p.cursor >= 0 && p.cursor < len(p.body)
}

func (s *screenState) shortSelection(p panelView, rows, width int) []string {
	if h := s.hits; h != nil {
		if p.targets == nil {
			h.item(0, p.cursor)
		} else if index, ok := p.targets[p.cursor]; ok {
			h.item(0, index)
		}
	}
	line := panelRowPrefix(s, true) + p.body[p.cursor]
	lines := []string{s.fit(line, width)}
	if rows == 2 {
		lines = s.appendPanelFooter(lines, nil, p.actions, width)
	}
	return lines
}

func (icons *iconSet) compactWindow(p panelView, rows int) (int, []string, []string) {
	if rows <= 0 {
		return 0, nil, nil
	}
	start, end := bodySpan(p, rows)
	if rows <= 1 || end == len(p.body) {
		return start, p.body[start:end], nil
	}
	start, end = bodySpan(p, rows-1)
	cue := fmt.Sprintf("%s %d more", icons.overflow, len(p.body)-end)
	if p.layout == panelLogin && p.cursor < 0 {
		cue += " lines" + icons.separator + "Ctrl+O full view"
	}
	return start, p.body[start:end], []string{cue}
}
