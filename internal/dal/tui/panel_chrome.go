package tui

import (
	"fmt"
	"strings"
)

const (
	compactPanelColumns = 60
	panelHintSeparator  = " · "
)

func (s *screenState) compactPanel(layout panelKind) bool {
	return s.width <= compactPanelColumns && layout != panelConfirm && !decisionPanel(layout)
}

func (s *screenState) compactActions(p *panelView, rows int) {
	last := len(p.actions) - 1
	if last < 0 {
		return
	}
	if p.kind == "machines" && last > 0 {
		last--
	}
	hints := strings.Join(p.actions[last:], panelHintSeparator)
	if !strings.Contains(hints, "Esc ") {
		return
	}
	if p.kind == "model" && last > 0 {
		p.actions = []string{s.compactSaveHint(p, hints, rows)}
		return
	}
	if last > 0 {
		p.preview = append(p.actions[:last:last], p.preview...)
	}
	p.actions = []string{s.compactHint(hints)}
}

func (s *screenState) compactSaveHint(p *panelView, escape string, rows int) string {
	width := panelRowWidth(s)
	line := escape + panelHintSeparator + p.actions[0]
	if strings.Contains(panelFooterLine(s, panelBottomRail, line, width), modelSaveFailure) {
		return line
	}
	if rows >= 4 {
		p.preview = append(p.actions[:1:1], p.preview...)
		return escape
	}
	summary := escape + panelHintSeparator + modelSaveFailure
	if s.cells(summary) <= width {
		return summary
	}
	if rows == 3 {
		p.title = modelSaveFailure
		return escape
	}
	return strings.TrimSuffix(escape, " filter") + strings.TrimSpace(panelHintSeparator) + modelSaveFailure
}

func panelPrimaryHints(text string) (escape, move, enter string) {
	for hint := range strings.SplitSeq(text, panelHintSeparator) {
		key, _, _ := strings.Cut(hint, " ")
		switch key {
		case "Esc":
			escape = hint
		case "↑/↓":
			move = hint
		case "Enter":
			enter = hint
		}
	}
	return escape, move, enter
}

func (s *screenState) compactHint(text string) string {
	escape, move, enter := panelPrimaryHints(text)
	line := escape
	room := panelRowWidth(s) - s.cells(panelBottomRail) - s.cells(line)
	if strings.HasPrefix(text, autoHint) {
		move = strings.TrimSuffix(autoHint, panelHintSeparator)
		room += s.cells(panelBottomRail) - 1
	}
	sepCells := s.cells(panelHintSeparator)
	if s.cells(move)+s.cells(enter)+2*sepCells > room {
		move, enter = enter, move
	}
	add := func(hint string) {
		size := sepCells + s.cells(hint)
		if hint != "" && size <= room {
			line += panelHintSeparator + hint
			room -= size
		}
	}
	add(move)
	add(enter)
	for hint := range strings.SplitSeq(text, panelHintSeparator) {
		if hint != escape && hint != move && hint != enter {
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
	line := panelRowPrefix(s.dockTheme(), true) + p.body[p.cursor]
	lines := []string{s.fit(line, width)}
	if rows == 2 {
		lines = s.appendPanelFooter(lines, nil, p.actions, width)
	}
	return lines
}

func compactWindow(p panelView, rows int) (int, []string, []string) {
	if rows <= 0 {
		return 0, nil, nil
	}
	start, end := bodySpan(p, rows)
	if rows <= 1 || end == len(p.body) {
		return start, p.body[start:end], nil
	}
	start, end = bodySpan(p, rows-1)
	cue := fmt.Sprintf("↓ %d more", len(p.body)-end)
	if p.layout == panelLogin && p.cursor < 0 {
		cue += " lines · Ctrl+O full view"
	}
	return start, p.body[start:end], []string{cue}
}
