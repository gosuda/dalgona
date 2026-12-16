package tui

import (
	"fmt"
	"strings"
	"time"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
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
	return max(1, panelRowWidth(s)-panelPrefixCells(s))
}

func panelPrefixCells(s *screenState) int {
	icons := s.iconSet()
	return s.cells(icons.focusRail) + s.cells(icons.focusMark)
}

func dockHairline(s *screenState, width int) string {
	if width <= 0 {
		return ""
	}
	rule := s.iconSet().rule
	unit := max(1, s.cells(rule))
	return s.dockTheme().paintHairline(strings.Repeat(rule, width/unit))
}

func panelRowPrefix(s *screenState, selected bool) string {
	t, icons := s.dockTheme(), s.iconSet()
	if selected {
		return t.paintBold(roleText, icons.focusRail) + t.paintBold(roleAccentText, icons.focusMark)
	}
	return t.paint(roleFaint, s.pad(icons.sideRail, panelPrefixCells(s)))
}

func panelEmptyRow(s *screenState, width int) string {
	return s.fit(s.dockTheme().paint(roleFaint, s.iconSet().blankRail), width)
}

func panelActionPrefix(s *screenState, index int) string {
	rail := s.iconSet().bottomRail
	if index == 0 {
		return rail
	}
	return strings.Repeat(" ", s.cells(rail))
}

func panelFooterLine(s *screenState, prefix, text string, width int) string {
	t := s.dockTheme()
	if space := width - s.cells(text); space >= 0 && space < s.cells(prefix) {
		prefix = s.fit(prefix, space)
	}
	room := max(0, width-s.cells(prefix))
	shown := s.fit(text, room)
	if !strings.Contains(shown, "\x1b") {
		shown = t.paint(roleDim, shown)
	}
	return s.fit(t.paint(roleFaint, prefix)+shown, width)
}

func panelCounter(p panelView, start, bodyRows int) string {
	total := len(p.body)
	if total == 0 || p.layout == panelApproval {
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
	rail := s.iconSet().topRail
	avail := max(0, width-s.cells(rail))
	counterCells := s.cells(counter)
	if counter != "" && counterCells > 0 && avail >= counterCells+6 {
		shown := s.fit(title, avail-counterCells-2)
		gap := max(2, avail-s.cells(shown)-counterCells)
		head := t.paint(roleFaint, rail) + t.paintBold(roleText, shown) + strings.Repeat(" ", gap) + t.paint(roleDim, counter)
		return s.fit(head, width)
	}
	head := t.paint(roleFaint, rail) + t.paintBold(roleText, s.fit(title, avail))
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
	targets  map[int]int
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
	match       ranker.Match
	matchOffset int
	id          string
	lead        string
	label       string
	preview     string
	date        string
	detail      string
	snippet     string
	keys        []string
	active      bool
}

type effortPick struct {
	levels  []string
	base    string
	current string
	auto    bool
	fixed   string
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
	decider       *deciderState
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
	candidates := make([]ranker.Candidate, len(p.items))
	for i, item := range p.items {
		candidates[i] = ranker.Candidate{ID: item.id, Fields: append([]string{item.label}, item.keys...)}
	}
	matches := ranker.Rank(query, candidates, 0)
	items := make([]listItem, len(matches))
	for i, match := range matches {
		items[i] = p.items[match.Index]
	}
	return items
}

func (s *screenState) fitPanelBody(p *panelView, rows int) int {
	capacity := s.panelBodyCapacity(p, rows)
	if capacity <= 1 || (p.layout != panelList && p.layout != panelHelp) {
		return capacity
	}
	_, items, cue := s.panelWindow(*p, capacity)
	if p.layout == panelHelp {
		return capacity - max(0, len(cue)-1)
	}
	return len(items)
}

func (s *screenState) panelBodyCapacity(p *panelView, rows int) int {
	actionRows := rows
	if p.layout == panelLogin && p.cursor < 0 {
		actionRows -= max(0, len(p.body)-1)
	}
	original := p.actions
	if s.compactPanel(p.layout) {
		s.compactActions(p, rows)
	} else {
		p.actions = s.panelActions(p.actions, actionRows)
	}
	p.actions = p.actions[max(0, len(p.actions)-max(rows-1, 0)):]
	if p.decision && p.layout == panelApproval && len(p.actions) > 0 && !strings.Contains(p.actions[len(p.actions)-1], approvalReviewKey) {
		p.actions[len(p.actions)-1] = s.compactApprovalHint(original[len(original)-1])
	}
	p.preview = p.preview[:min(len(p.preview), max(0, rows-len(p.actions)-2))]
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
	rows := panelRows(p.layout, s.height)
	last := max(len(p.body)-s.fitPanelBody(&p, rows), 0)
	return min(max(min(p.scroll, last)+step, 0), last)
}

func (s *screenState) panelActions(actions []string, rows int) []string {
	width := panelRowWidth(s) - s.cells(s.iconSet().bottomRail)
	var wrapped []string
	extra := max(0, rows-2-len(actions))
	for i, action := range actions {
		if s.cells(action) <= width {
			if wrapped != nil {
				wrapped = append(wrapped, action)
			}
			continue
		}
		if wrapped == nil {
			wrapped = actions[:i:i]
		}
		before := len(wrapped)
		wrapped = s.appendHints(wrapped, action, width)
		used := min(extra, len(wrapped)-before-1)
		wrapped = wrapped[:before+1+used]
		extra -= used
	}
	if wrapped == nil {
		return actions
	}
	return wrapped
}

func (s *screenState) appendHints(lines []string, text string, width int) []string {
	sep := s.iconSet().separator
	limit := max(1, panelRowWidth(s))
	start, end := 0, 0
	for hint := range strings.SplitSeq(text, sep) {
		next := end + len(hint)
		if end > start && s.cells(text[start:next]) > width {
			lines = append(lines, text[start:end-len(sep)])
			start = end
		}
		if s.cells(hint) > limit {
			lines = append(lines, s.greedyRows(hint, limit, plainSpace)...)
			start = next + len(sep)
		}
		end = next + len(sep)
	}
	if start < end {
		lines = append(lines, text[start:])
	}
	return lines
}

func framePanel(s *screenState, p panelView, rows int) []string {
	if rows <= 0 {
		return nil
	}
	width := panelRowWidth(s)
	bodyRows := s.panelBodyCapacity(&p, rows)
	if s.selectionOnly(p, rows) {
		return s.shortSelection(p, rows, width)
	}
	start, shown, cue := s.panelWindow(p, bodyRows)
	lines := []string{panelHeader(s, p.title, panelCounter(p, start, bodyRows), width)}
	marked := p.cursor >= 0
	for i, line := range shown {
		prefix := panelRowPrefix(s, marked && start+i == p.cursor)
		lines = append(lines, s.fit(prefix+line, width))
	}
	lines = s.appendPanelCue(lines, cue, width)
	for len(lines) < 1+bodyRows {
		lines = append(lines, panelEmptyRow(s, width))
	}
	lines = s.appendPanelFooter(lines, p.preview, p.actions, width)
	if s.hits != nil {
		s.hits.panel(p, start, len(shown))
		if p.layout == panelApproval || p.layout == panelConfirm {
			s.hits.actions(s, lines, p.actions)
		}
	}
	return lines
}

func (s *screenState) appendPanelCue(lines, cue []string, width int) []string {
	for i, line := range cue {
		prefix := panelRowPrefix(s, false)
		if i > 0 {
			prefix = strings.Repeat(" ", panelPrefixCells(s))
		}
		lines = append(lines, panelFooterLine(s, prefix, line, width))
	}
	return lines
}

func (s *screenState) appendPanelFooter(lines, preview, actions []string, width int) []string {
	rowTheme := s.dockTheme()
	for _, line := range preview {
		lines = append(lines, s.fit(panelRowPrefix(s, false)+rowTheme.paint(roleDim, line), width))
	}
	for i, action := range actions {
		lines = append(lines, panelFooterLine(s, panelActionPrefix(s, i), action, width))
	}
	return lines
}

func (s *screenState) panelWindow(p panelView, rows int) (int, []string, []string) {
	if p.layout == panelApproval {
		return s.approvalWindow(p, rows)
	}
	icons := s.iconSet()
	if s.compactPanel(p.layout) {
		return icons.compactWindow(p, rows)
	}
	start, shown := icons.bodyWindow(p, rows)
	if rows <= 1 || len(shown) < rows {
		return start, shown, nil
	}
	_, end := bodySpan(p, rows)
	if end == len(p.body) {
		return start, shown, nil
	}
	for {
		items := shown[:len(shown)-1]
		cue := s.appendHints(nil, shown[len(items)], panelBodyWidth(s))
		if len(cue) >= rows {
			return start, items, cue[:1]
		}
		reserved := len(cue)
		if len(items)+reserved == rows {
			return start, items, cue
		}
		start, shown = icons.bodyWindow(p, rows-reserved+1)
	}
}

func (icons *iconSet) bodyWindow(p panelView, rows int) (int, []string) {
	if rows <= 0 {
		return 0, nil
	}
	start, end := bodySpan(p, rows)
	if end == len(p.body) || rows == 1 {
		return start, p.body[start:end]
	}
	start, end = bodySpan(p, rows-1)
	cue := fmt.Sprintf("%s %d more lines", icons.overflow, len(p.body)-end) + icons.hint(" · Ctrl+O full view · ↑/↓ scroll")
	return start, append(p.body[start:end:end], cue)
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
