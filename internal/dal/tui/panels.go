package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

type panelKind int

const (
	panelPopup panelKind = iota
	panelList
	panelConfirm
	panelApproval
	panelAsk
	panelSettings
	panelLogin
	panelHelp
)

const (
	panelRailCells   = 2
	panelMarkerCells = 2
	panelRowCells    = 78
	panelBodyCells   = panelRowCells - panelRailCells
	panelTopRail     = "╭─ "
	panelSideRail    = "│ "
	panelBlankRail   = "│"
	panelFocusRail   = "┃ "
	panelFocusMark   = "● "
	panelBottomRail  = "╰─ "
	dockHairlineChar = "─"
)

var panelHeights = [...]int{8, 12, 6, 9, 13, 17, 12, 14}

const (
	decisionMinWindow = 4
	decisionMinRows   = 3
)

func decisionPanel(kind panelKind) bool {
	return kind == panelApproval || kind == panelAsk
}

func panelRows(kind panelKind, windowHeight int) int {
	rows := min(panelHeights[kind], windowHeight-4)
	if decisionPanel(kind) && windowHeight >= decisionMinWindow {
		rows = max(rows, min(decisionMinRows, windowHeight-2))
	}
	return max(0, rows)
}

func panelRowWidth(s *screenState) int {
	return min(terminalWidth(s.width), panelRowCells)
}

func panelBodyWidth(s *screenState) int {
	return max(1, panelRowWidth(s)-panelRailCells-panelMarkerCells)
}

func dockHairline(s *screenState, width int) string {
	if width <= 0 {
		return ""
	}
	unit := max(1, s.cells(dockHairlineChar))
	return s.dockTheme().paintSubtle(strings.Repeat(dockHairlineChar, width/unit))
}

func panelRowPrefix(t theme, selected bool) string {
	if selected {
		return t.paintBold(roleText, panelFocusRail) + t.paintBold(roleAccentText, panelFocusMark)
	}
	return t.paint(roleFaint, panelSideRail) + "  "
}

func panelEmptyRow(s *screenState, width int) string {
	return s.fit(s.dockTheme().paint(roleFaint, panelBlankRail), width)
}

func panelActionPrefix(s *screenState, index int) string {
	if index == 0 {
		return panelBottomRail
	}
	return strings.Repeat(" ", s.cells(panelBottomRail))
}

func panelFooterLine(s *screenState, prefix, text string, width int) string {
	t := s.dockTheme()
	room := max(0, width-s.cells(prefix))
	shown := s.fit(text, room)
	if !strings.Contains(shown, "\x1b") {
		shown = t.paint(roleDim, shown)
	}
	return s.fit(t.paint(roleFaint, prefix)+shown, width)
}

func panelCounter(p panelView, start, bodyRows int) string {
	total := len(p.body)
	if total == 0 {
		return ""
	}
	if (p.layout == panelList || p.kind == "machines") && p.cursor >= 0 && p.cursor < total {
		return fmt.Sprintf("%d/%d", p.cursor+1, total)
	}
	if bodyRows > 0 && total > bodyRows {
		return fmt.Sprintf("%d/%d", start+1, total)
	}
	return ""
}

func panelHeader(s *screenState, title, counter string, width int) string {
	t := s.dockTheme()
	avail := max(0, width-s.cells(panelTopRail))
	counterCells := s.cells(counter)
	if counter != "" && counterCells > 0 && avail >= counterCells+6 {
		shown := s.fit(title, avail-counterCells-2)
		gap := max(2, avail-s.cells(shown)-counterCells)
		head := t.paint(roleFaint, panelTopRail) + t.paintBold(roleText, shown) + strings.Repeat(" ", gap) + t.paint(roleDim, counter)
		return s.fit(head, width)
	}
	head := t.paint(roleFaint, panelTopRail) + t.paintBold(roleText, s.fit(title, avail))
	return s.fit(head, width)
}

func alignFooterMeta(s *screenState, left, right string, width int) string {
	if right == "" {
		return s.fit(left, width)
	}
	leftCells, rightCells := s.cells(left), s.cells(right)
	if leftCells+2+rightCells > width {
		return s.fit(left, width)
	}
	return left + strings.Repeat(" ", width-leftCells-rightCells) + right
}

type panelView struct {
	kind     string
	id       string
	layout   panelKind
	decision bool
	title    string
	body     []string
	preview  []string
	actions  []string
	cursor   int
	scroll   int
}

type listItem struct {
	id      string
	lead    string
	label   string
	preview string
	date    string
	detail  string
	snippet string
	active  bool
}

type effortPick struct {
	levels  []string
	base    string
	current string
}

type listPanel struct {
	kind          string
	title         string
	items         []listItem
	cursor        int
	scroll        int
	err           string
	efforts       map[string]effortPick
	pendingEffort string
	pending       string
	empty         string
	revision      uint64
	search        *resumeSearch
	copies        []copyTarget
	openedAt      time.Time
}

func (p *listPanel) visible(query string) []listItem {
	if p.search != nil {
		return p.search.rows
	}
	return p.filtered(query)
}

func (p *listPanel) filtered(query string) []listItem {
	if query == "" {
		return p.items
	}
	type ranked struct{ index, score int }
	ranks := make([]ranked, 0, len(p.items))
	for i, item := range p.items {
		if score := fuzzyScore(query, item.label); score > 0 {
			ranks = append(ranks, ranked{index: i, score: score})
		}
	}
	slices.SortStableFunc(ranks, func(a, b ranked) int { return cmp.Compare(b.score, a.score) })
	items := make([]listItem, len(ranks))
	for i, r := range ranks {
		items[i] = p.items[r.index]
	}
	return items
}

func fuzzyScore(query, text string) int {
	q := strings.ToLower(query)
	t := strings.ToLower(text)
	switch {
	case strings.HasPrefix(t, q):
		return 3
	case strings.Contains(t, q):
		return 2
	case isSubsequence(q, t):
		return 1
	default:
		return 0
	}
}

func isSubsequence(query, text string) bool {
	rest := []rune(query)
	for _, r := range text {
		if len(rest) > 0 && r == rest[0] {
			rest = rest[1:]
		}
	}
	return len(rest) == 0
}

func panelBodyRows(p panelView, rows int) int {
	return max(rows-1-len(p.actions)-len(p.preview), 0)
}

func panelScrollStep(key string) int {
	switch key {
	case "up":
		return -1
	case "down":
		return 1
	}
	return 0
}

func (s *screenState) scrolled(p panelView, step int) int {
	last := max(len(p.body)-panelBodyRows(p, panelRows(p.layout, s.height)), 0)
	return min(max(min(p.scroll, last)+step, 0), last)
}

func framePanel(s *screenState, p panelView, rows int) []string {
	if rows <= 0 {
		return nil
	}
	rowTheme := s.dockTheme()
	width := panelRowWidth(s)
	actions := p.actions
	if len(actions) > rows-1 {
		actions = actions[len(actions)-(rows-1):]
	}
	bodyRows := panelBodyRows(p, rows)
	start, shown := bodyWindow(p, bodyRows)
	lines := []string{panelHeader(s, p.title, panelCounter(p, start, bodyRows), width)}
	marked := p.cursor >= 0
	for i, line := range shown {
		prefix := panelRowPrefix(rowTheme, marked && start+i == p.cursor)
		lines = append(lines, s.fit(prefix+line, width))
	}
	for len(lines) < rows-len(actions)-len(p.preview) {
		lines = append(lines, panelEmptyRow(s, width))
	}
	return s.appendPanelFooter(lines, p.preview, actions, width)
}

func (s *screenState) appendPanelFooter(lines, preview, actions []string, width int) []string {
	rowTheme := s.dockTheme()
	for _, line := range preview {
		lines = append(lines, s.fit(panelRowPrefix(rowTheme, false)+rowTheme.paint(roleDim, line), width))
	}
	actionWidth := terminalWidth(s.width)
	for i, action := range actions {
		lines = append(lines, panelFooterLine(s, panelActionPrefix(s, i), action, actionWidth))
	}
	return lines
}

func bodyWindow(p panelView, rows int) (int, []string) {
	if rows <= 0 {
		return 0, nil
	}
	start, end := bodySpan(p, rows)
	if end == len(p.body) || rows == 1 {
		return start, slices.Clone(p.body[start:end])
	}
	start, end = bodySpan(p, rows-1)
	shown := slices.Clone(p.body[start:end])
	if end < len(p.body) {
		shown = append(shown, fmt.Sprintf("↓ %d more lines · Ctrl+O full view · ↑/↓ scroll", len(p.body)-end))
	}
	return start, shown
}

func bodySpan(p panelView, rows int) (int, int) {
	start := min(max(p.scroll, 0), max(len(p.body)-rows, 0))
	if p.cursor >= 0 {
		start = min(start, p.cursor)
		if p.cursor >= start+rows {
			start = p.cursor - rows + 1
		}
	}
	start = min(start, max(len(p.body)-1, 0))
	return start, min(start+rows, len(p.body))
}
