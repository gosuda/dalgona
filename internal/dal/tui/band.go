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
	id, text, full string
	cells          int
}

func (m *model) iconSet() *iconSet {
	return m.screen.iconSet()
}

func (s *screenState) iconSet() *iconSet {
	switch {
	case s.asciiOnly || s.iconsSetting == "ascii":
		return asciiIcons
	case s.iconsSetting == "nerd" || s.kittyNerd && s.kittyAuto():
		return nerdIcons
	default:
		return unicodeIcons
	}
}

func (m *model) bandRow() string {
	s := &m.screen
	room := terminalWidth(s.width)
	left, right := m.bandSegments()
	left, right, gap := s.fitBand(left, right, room)
	if s.hits != nil {
		s.hits.band(s, left, room)
	}
	var row strings.Builder
	for i, item := range left {
		if i > 0 {
			row.WriteByte(' ')
		}
		row.WriteString(item.text)
	}
	end := row.Len()
	for _, item := range right {
		row.WriteString(strings.Repeat(" ", gap))
		row.WriteString(item.text)
		gap = 1
	}
	plain := strings.TrimRight(row.String(), " ")
	th := s.dockTheme()
	if m.live.subagents.failed == 0 || left[len(left)-1].id != "agents" {
		return th.paint(roleDim, plain)
	}
	prefix, _, _ := strings.CutLast(plain[:end], " ")
	start := strings.LastIndexByte(prefix, ' ') + 1
	return th.paint(roleDim, plain[:start]) + th.paintBold(roleFailedText, plain[start:end]) + th.paint(roleDim, plain[end:])
}

func bandText(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(sanitizeText(text), "\n", " "), "\t", " ")
}

func (m *model) bandSegments() (left, right []segment) {
	icons := m.iconSet()
	add := func(group []segment, item segment) []segment {
		if item.text == "" && item.cells == 0 || slices.Contains(m.screen.statusHide, item.id) {
			return group
		}
		return append(group, item)
	}
	left = make([]segment, 0, 9)
	right = make([]segment, 0, 3)
	if m.conn.machine != "" {
		name := m.conn.machine
		if m.conn.remote != "" {
			name = "@" + m.conn.remote
		}
		left = append(left, segment{id: "machine", text: bandText(name) + " [" + bandText(m.conn.machinePhase) + "]"})
	}
	left = append(left, segment{id: "model", text: cmp.Or(bandText(m.thread.modelName), "default")})
	left = add(left, m.bandEffort(icons))
	mode := m.thread.approvalMode
	if m.thread.id == "" {
		mode = cmp.Or(mode, m.prefs["approval"])
	}
	glyph := icons.approval[mode]
	left = add(left, segment{id: "approval", text: glyph, full: glyph + " " + mode})
	left = add(left, m.bandSandbox(icons))
	left = add(left, segment{id: "folder", text: m.folderText(icons)})
	left = add(left, bandQueue(icons, len(m.queue)))
	if m.live.subagents.rendered != "" {
		left = append(left, m.bandAgents())
	}
	right = add(right, segment{id: "cost", text: m.costText()})
	right = add(right, m.bandContext(icons))
	right = add(right, segment{id: "mark", text: bandText(m.conn.product)})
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

const autoEffort = "auto"

func (m *model) bandEffort(icons *iconSet) segment {
	levels := m.thread.levels[m.thread.modelName]
	hasAuto := len(levels) > 0 && levels[0] == autoEffort
	if hasAuto {
		levels = levels[1:]
	}
	if len(levels) < 2 {
		return segment{}
	}
	effort, auto := m.effectiveEffort()
	cells := 0
	for _, glyph := range icons.effort {
		cells = max(cells, m.screen.cells(glyph))
	}
	if hasAuto || auto || m.thread.effort == autoEffort {
		cells += m.screen.cells(autoEffort + icons.separator)
	}
	return segment{id: "effort", text: icons.effortText(levels, effort, auto), cells: cells}
}

func (m *model) effectiveEffort() (string, bool) {
	effort := m.thread.effort
	auto := effort == autoEffort
	if m.thread.turnID != "" && m.thread.turnEffort != nil {
		effort, auto = *m.thread.turnEffort, m.thread.turnEffortAuto
	} else if m.thread.turnID != "" || m.thread.turnSent {
		effort = ""
	}
	return effort, auto
}

func (icons *iconSet) effortText(levels []string, effort string, auto bool) string {
	glyph := ""
	if rank := slices.Index(levels, effort); rank >= 0 {
		glyph = icons.effort[int(math.Round(float64(rank*3)/float64(len(levels)-1)))]
	}
	if !auto {
		return glyph
	}
	if glyph == "" {
		return autoEffort
	}
	return autoEffort + icons.separator + glyph
}

func (m *model) bandSandbox(icons *iconSet) segment {
	mode := m.sandboxStatus()
	glyph := icons.sandbox[mode]
	if glyph == "" {
		return segment{}
	}
	suffix := ""
	if m.outerSandbox() {
		suffix = " outer"
	}
	return segment{id: "sandbox", text: glyph + suffix, full: glyph + " " + strings.TrimSuffix(mode, "-write") + suffix}
}

func (m *model) folderText(icons *iconSet) string {
	dir := m.workDir()
	if dir == "" {
		return ""
	}
	return icons.folder + " " + m.screen.fit(bandText(filepath.Base(dir)), folderNameCells)
}

func bandQueue(icons *iconSet, n int) segment {
	if n == 0 {
		return segment{}
	}
	count := numberText(n)
	pad := strings.Repeat(" ", 3-len(count))
	var text string
	if icons.nerd {
		text = icons.queue + " " + pad + count
	} else {
		text = pad + icons.queue + count
	}
	return segment{id: "queue", text: text, full: text + " queued"}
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

func (m *model) bandContext(icons *iconSet) segment {
	fraction, ok := contextFraction(m.thread.usage)
	if !ok {
		return segment{}
	}
	value := fmt.Sprintf("%d%%", int(math.Round(fraction*100)))
	prefix := strings.Repeat(" ", 4-len(value))
	if glyph := icons.context(fraction); glyph != "" {
		prefix = glyph + " " + prefix
	}
	return segment{id: "context", text: prefix + value, full: prefix + "Context " + value}
}

func (s *screenState) bandExtent(group []segment) int {
	cells := len(group)
	for i := range group {
		item := &group[i]
		if item.cells == 0 {
			item.cells = s.cells(item.text)
		}
		cells += item.cells
	}
	return cells
}

func (s *screenState) fitBand(left, right []segment, room int) ([]segment, []segment, int) {
	spare := room + 1 - s.bandExtent(left) - s.bandExtent(right)
	drop := func(group []segment, id string) []segment {
		if spare >= 0 {
			return group
		}
		for i, item := range group {
			if item.id == id {
				spare += item.cells + 1
				return slices.Delete(group, i, i+1)
			}
		}
		return group
	}
	left = drop(left, "folder")
	left = drop(left, "queue")
	left = drop(left, "agents")
	right = drop(right, "cost")
	left = drop(left, "effort")
	right = drop(right, "mark")
	if spare < 0 {
		return s.cutBand(left, right, room, spare)
	}
	gap := s.expandBand(left, right, spare)
	return s.spaceEffort(left), right, gap
}

func (s *screenState) expandBand(left, right []segment, spare int) int {
	show := func(group []segment, id string) {
		i := slices.IndexFunc(group, func(item segment) bool { return item.id == id })
		if i < 0 || group[i].full == "" {
			return
		}
		item := &group[i]
		extra := s.cells(item.full) - item.cells
		if extra <= spare {
			spare -= extra
			item.text = item.full
		}
	}
	show(left, "agents")
	show(left, "approval")
	show(right, "context")
	show(left, "sandbox")
	show(left, "queue")
	return spare + 1
}

func (s *screenState) spaceEffort(left []segment) []segment {
	i := slices.IndexFunc(left, func(item segment) bool { return item.id == "effort" })
	if i < 0 {
		return left
	}
	item := &left[i]
	if item.text == "" {
		*item = segment{text: strings.Repeat(" ", item.cells)}
	} else if pad := item.cells - s.cells(item.text); pad > 0 {
		left = slices.Insert(left, i+1, segment{text: strings.Repeat(" ", pad-1)})
	}
	return left
}

func (s *screenState) cutBand(left, right []segment, room, spare int) ([]segment, []segment, int) {
	index := 0
	if left[0].id == "machine" {
		index = 1
		if left[index].cells+spare < 1 {
			left[0].text = s.fitMachine(left[0].text, room)
			return left[:1], nil, 0
		}
	} else if last := len(left) - 1; left[last].id == "sandbox" && left[last].cells+2 > room {
		spare += left[last].cells + 1
		left = left[:last]
	}
	budget := left[index].cells + spare
	if budget < 1 && len(right) > 0 {
		budget += right[0].cells + 1
		right = nil
	}
	for budget < 1 && len(left) > 1 {
		budget += left[1].cells + 1
		left = slices.Delete(left, 1, 2)
	}
	name := cmp.Or(s.fit(left[index].text, budget), ".")
	left[index].text = name
	return left, right, budget - s.cells(name) + 1
}

func (s *screenState) fitMachine(text string, room int) string {
	if s.cells(text) <= room {
		return text
	}
	name, phase, _ := strings.CutLast(text, " [")
	suffix := " [" + phase
	if cells := room - s.cells(suffix); cells >= 4 {
		return s.fit(name, cells) + suffix
	}
	return s.fit(name, room)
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

func asciiTerminal(msg tea.EnvMsg) bool {
	switch msg.Getenv("TERM") {
	case "linux", "dumb":
		return true
	}
	locale := cmp.Or(msg.Getenv("LC_ALL"), msg.Getenv("LC_CTYPE"), msg.Getenv("LANG"))
	if locale == "" {
		return false
	}
	locale, _, _ = strings.Cut(locale, "@")
	if _, encoding, ok := strings.Cut(locale, "."); ok {
		locale = encoding
	}
	return !strings.EqualFold(locale, "UTF-8") && !strings.EqualFold(locale, "UTF8")
}

func (s *screenState) kittyAuto() bool {
	return s.kittyWindow && s.iconsSetting == "auto" && !s.asciiOnly
}

func (m *model) applyEnvMsg(msg tea.EnvMsg) tea.Cmd {
	m.screen.asciiOnly = asciiTerminal(msg)
	m.screen.kittyWindow = msg.Getenv("KITTY_WINDOW_ID") != ""
	m.applyEnv(msg)
	m.screen.imgProto = detectImageProto(msg.Getenv)
	return m.requestKittyFont()
}

func (m *model) requestKittyFont() tea.Cmd {
	if m.conn.link.Endpoint != "" && !m.conn.foreground {
		return nil
	}
	if !m.screen.kittyAuto() || m.screen.kittyAsked {
		return nil
	}
	m.screen.kittyAsked = true
	return tea.RequestCapability(kittyFontQuery)
}

func (m *model) applyCapability(msg tea.CapabilityMsg) {
	if !m.screen.kittyAsked || !m.screen.kittyAuto() {
		return
	}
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
