package tui

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	kittyFontQuery  = "kitty-query-font_family"
	folderNameCells = 16
	costCells       = 7
	moonSteps       = 14
)

var nerdFontName = regexp.MustCompile(`(?i:nerd ?font)|NF[MP]?(-|$)`)

var moonGlyphs = [moonSteps + 1]rune{0xE38D, 0xE38E, 0xE38F, 0xE390, 0xE391, 0xE392, 0xE393, 0xE394, 0xE395, 0xE396, 0xE397, 0xE398, 0xE399, 0xE39A, 0xE39B}

type segment struct {
	id, text string
	rank     int
}

type iconSet struct {
	nerd     bool
	effort   [4]string
	approval map[string]string
	sandbox  map[string]string
	folder   string
	queue    string
}

var unicodeIcons = iconSet{
	effort:   [4]string{"\u28c0", "\u28e4", "\u28f6", "\u28ff"},
	approval: map[string]string{"ask": "?", "auto": "\u2713", "yolo": "!"},
	sandbox:  map[string]string{"read-only": "\u22a0", "workspace-write": "\u22a1", "off": "\u2298"},
	folder:   "\u25b8",
	queue:    "+",
}

var nerdIcons = iconSet{
	nerd:     true,
	effort:   [4]string{"\U000f0873", "\U000f0875", "\U000f029a", "\U000f0874"},
	approval: map[string]string{"ask": "\U000f0e47", "auto": "\U000f167a", "yolo": "\U000f0238"},
	sandbox:  map[string]string{"read-only": "\U000f0341", "workspace-write": "\U000f03d7", "off": "\U000f002a"},
	folder:   "\U000f0256",
	queue:    "\U000f051f",
}

func (m *model) iconSet() iconSet {
	switch m.screen.iconsSetting {
	case "nerd":
		return nerdIcons
	case "unicode":
		return unicodeIcons
	}
	if m.screen.kittyNerd {
		return nerdIcons
	}
	return unicodeIcons
}

func (m *model) bandRow() string {
	left, right := m.bandSegments()
	plain := renderBand(&m.screen, left, right, m.screen.width)
	th := m.screen.dockTheme()
	if m.live.subagents.failed > 0 {
		failedWord := fmt.Sprintf("%d failed", m.live.subagents.failed)
		if before, after, ok := strings.Cut(plain, failedWord); ok {
			return th.paint(roleDim, before) + th.paintBold(roleFailedText, failedWord) + th.paint(roleDim, after)
		}
	}
	return th.paint(roleDim, plain)
}

func (m *model) bandSegments() (left, right []segment) {
	icons := m.iconSet()
	hidden := m.screen.statusHide
	add := func(list []segment, id, text string, rank int) []segment {
		if text == "" || slices.Contains(hidden, id) {
			return list
		}
		return append(list, segment{id: id, text: text, rank: rank})
	}
	if m.conn.machine != "" {
		suffix := " [" + m.conn.machinePhase + "]"
		name := m.conn.machine
		if m.conn.remote != "" {
			name = "@" + sanitizeText(m.conn.remote)
		}
		if cells := terminalWidth(m.screen.width) - len(suffix); cells >= 4 {
			name = m.screen.fit(name, cells)
		}
		left = append(left, segment{id: "machine", text: name + suffix})
	}
	left = append(left, segment{id: "model", text: cmp.Or(sanitizeText(m.thread.modelName), "default")})
	left = add(left, "effort", m.effortText(icons), 6)
	mode := m.thread.approvalMode
	if m.thread.id == "" {
		mode = cmp.Or(mode, m.prefs["approval"])
	}
	left = add(left, "approval", icons.approval[mode], 0)
	left = add(left, "sandbox", m.sandboxText(icons), 0)
	left = add(left, "folder", m.folderText(icons), 2)
	left = add(left, "queue", queueText(icons, len(m.queue)), 3)
	left = add(left, "agents", m.agentsCapsuleText(), 4)
	left = append(left, segment{id: "status", text: m.candyStatusWord(), rank: 1})
	right = add(nil, "cost", m.costText(), 5)
	right = add(right, "context", m.contextText(icons), 0)
	right = add(right, "mark", m.conn.product, 7)
	return left, right
}

func (m model) highContext() bool {
	if m.thread.compacted {
		return false
	}
	fraction, ok := contextFraction(m.thread.usage)
	return ok && int(math.Round(fraction*100)) >= candyHighContextPct
}

func (m model) candyState() candyState {
	if m.highContext() || m.thread.candyFails >= candyFailLimit {
		return candyHairlineCrack
	}
	return m.thread.candy
}

func (m model) candyStatusWord() string {
	switch m.candyState() {
	case candyHairlineCrack:
		if m.highContext() {
			return "High context · 85%+"
		}
		return fmt.Sprintf("Stuck · %d fails", m.thread.candyFails)
	case candyStampedClean:
		return "Verified"
	case candyIntact:
		return "Ready"
	}
	return "Ready"
}

func (m *model) effortText(icons iconSet) string {
	levels := m.thread.levels[m.thread.modelName]
	if len(levels) == 0 {
		return ""
	}
	effort := m.thread.effort
	auto := effort == autoEffort
	if m.thread.turnEffort != nil && m.thread.turnID != "" {
		effort, auto = *m.thread.turnEffort, m.thread.turnEffortAuto
	} else if m.thread.turnID != "" && !auto {
		return ""
	}
	glyph := effortGlyph(icons, levels, effort)
	switch {
	case !auto:
		return glyph
	case glyph == "":
		return autoEffort
	}
	return autoEffort + " · " + glyph
}

const autoEffort = "auto"

func effortGlyph(icons iconSet, supported []string, effort string) string {
	levels := supported
	if len(levels) > 0 && levels[0] == autoEffort {
		levels = levels[1:]
	}
	rank := slices.Index(levels, effort)
	if len(levels) < 2 || rank < 0 {
		return ""
	}
	return icons.effort[int(math.Round(float64(rank*3)/float64(len(levels)-1)))]
}

func (m *model) sandboxText(icons iconSet) string {
	glyph := icons.sandbox[m.sandboxStatus()]
	if glyph == "" {
		return ""
	}
	if m.outerSandbox() {
		return glyph + " outer"
	}
	return glyph
}

func (m *model) folderText(icons iconSet) string {
	dir := m.workDir()
	if dir == "" {
		return ""
	}
	return icons.folder + " " + m.screen.fit(sanitizeText(filepath.Base(dir)), folderNameCells)
}

func queueText(icons iconSet, n int) string {
	if n == 0 {
		return ""
	}
	if icons.nerd {
		return fmt.Sprintf("%s %3d", icons.queue, n)
	}
	return fmt.Sprintf("+%3d", n)
}

func (m *model) costText() string {
	micros := m.thread.usage.CostUsdMicros
	if micros == nil || *micros < 0 {
		return ""
	}
	return fmt.Sprintf("%*s", costCells, formatCost(*micros, m.thread.usage.CostPartial))
}

func formatCost(micros int64, partial bool) string {
	cents := micros / 10000
	if micros%10000 >= 5000 {
		cents++
	}
	if cents >= 1000000 {
		return "$9999+"
	}
	text := fmt.Sprintf("$%d", cents/100)
	if cents < 10000 {
		text = fmt.Sprintf("$%d.%02d", cents/100, cents%100)
	}
	if partial {
		text += "+"
	}
	return text
}

func (m *model) contextText(icons iconSet) string {
	fraction, ok := contextFraction(m.thread.usage)
	if !ok {
		return ""
	}
	field := fmt.Sprintf("%3d%%", int(math.Round(fraction*100)))
	if !icons.nerd {
		return field
	}
	return string(moonGlyphs[int(math.Round(fraction*moonSteps))]) + " " + field
}

func renderBand(s *screenState, left, right []segment, width int) string {
	room := terminalWidth(width)
	for bandCells(s, left, right) > room {
		var ok bool
		left, right, ok = dropLowest(left, right)
		if !ok {
			break
		}
	}
	if bandCells(s, left, right) > room {
		left = cutModel(s, left, right, room)
		if len(left) > 0 && left[0].id == "machine" && bandCells(s, left, right) > room {
			return s.fit(left[0].text, room)
		}
	}
	if s.hits != nil {
		s.hits.band(s, left, room)
	}
	return s.fit(bandJoin(s, left, right, room), room)
}

func dropLowest(left, right []segment) ([]segment, []segment, bool) {
	lowest := 0
	for _, group := range [][]segment{left, right} {
		for _, seg := range group {
			if seg.rank > 0 && (lowest == 0 || seg.rank < lowest) {
				lowest = seg.rank
			}
		}
	}
	if lowest == 0 {
		return left, right, false
	}
	drop := func(seg segment) bool { return seg.rank == lowest }
	return slices.DeleteFunc(left, drop), slices.DeleteFunc(right, drop), true
}

func cutModel(s *screenState, left, right []segment, room int) []segment {
	i := slices.IndexFunc(left, func(seg segment) bool { return seg.id == "model" })
	if i < 0 {
		return left
	}
	other := bandCells(s, left, right) - s.cells(left[i].text)
	left[i].text = s.fit(left[i].text, max(0, room-other))
	return left
}

func bandCells(s *screenState, left, right []segment) int {
	total := groupCells(s, left)
	if len(right) > 0 {
		total += 1 + groupCells(s, right)
	}
	return total
}

func groupCells(s *screenState, group []segment) int {
	total := max(0, len(group)-1)
	for _, seg := range group {
		total += s.cells(seg.text)
	}
	return total
}

func bandJoin(s *screenState, left, right []segment, room int) string {
	row := joinSegments(left)
	if len(right) == 0 {
		return row
	}
	rightText := joinSegments(right)
	gap := max(1, room-s.cells(row)-s.cells(rightText))
	return row + strings.Repeat(" ", gap) + rightText
}

func joinSegments(group []segment) string {
	texts := make([]string, 0, len(group))
	for _, seg := range group {
		texts = append(texts, seg.text)
	}
	return strings.Join(texts, " ")
}

func (m *model) setStatusHide(value any) {
	items, _ := value.([]any)
	var hide []string
	for _, item := range items {
		id, ok := item.(string)
		if !ok {
			continue
		}
		if id == "model" {
			m.noticef("The model segment cannot be hidden.")
			continue
		}
		hide = append(hide, id)
	}
	m.screen.statusHide = hide
}

func (m *model) applyEnvMsg(msg tea.EnvMsg) tea.Cmd {
	m.applyEnv(msg)
	m.screen.kittyWindow = msg.Getenv("KITTY_WINDOW_ID") != ""
	m.screen.imgProto = detectImageProto(msg.Getenv)
	return m.requestKittyFont()
}

func (m *model) requestKittyFont() tea.Cmd {
	if !m.screen.kittyWindow || m.screen.iconsSetting != "auto" || m.screen.kittyAsked {
		return nil
	}
	m.screen.kittyAsked = true
	return tea.RequestCapability(kittyFontQuery)
}

func (m *model) applyCapability(msg tea.CapabilityMsg) {
	if value, ok := kittyFontValue(msg.Content); ok {
		m.screen.kittyNerd = nerdFontName.MatchString(value)
	}
}

func kittyFontValue(content string) (string, bool) {
	for field := range strings.SplitSeq(content, ";") {
		name, value, _ := strings.Cut(field, "=")
		if name == kittyFontQuery {
			return value, true
		}
	}
	return "", false
}

func (m *model) rememberLevels(models []rpc.Model) {
	if m.thread.levels == nil {
		m.thread.levels = make(map[string][]string)
	}
	if m.thread.inputModalities == nil {
		m.thread.inputModalities = make(map[string][]string)
	}
	m.thread.models = slices.DeleteFunc(slices.Clone(models), func(item rpc.Model) bool { return item.Hidden })
	if popup := m.input.popup; popup != nil && popup.kind == popupFile && popup.query != "" {
		popup.refreshMentions(m.thread.models)
	}
	for _, item := range models {
		levels := make([]string, 0, len(item.SupportedReasoningEfforts))
		for _, option := range item.SupportedReasoningEfforts {
			levels = append(levels, option.ReasoningEffort)
		}
		m.thread.levels[item.ID] = levels
		m.thread.inputModalities[item.ID] = item.InputModalities
	}
}
