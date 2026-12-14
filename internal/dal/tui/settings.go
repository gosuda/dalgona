package tui

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	settingsLabelCells = 15
	settingsHint       = "↑/↓ row · ←/→ value · Space toggle · Enter save · Esc close"
	detailRows         = 7
	sandboxRootsKey    = "sandbox.writable_roots"

	statusColumnCells = 16
)

type settingRow struct {
	key     string
	label   string
	options []string
}

var settingRows = []settingRow{
	{key: "approval", label: "Approval", options: []string{"ask", "auto", "yolo"}},
	{key: "sandbox.mode", label: "Sandbox", options: []string{"read-only", "workspace-write", "off"}},
	{key: sandboxRootsKey, label: "Writable roots"},
	{key: "sandbox.network", label: "Network", options: []string{"allow", "deny"}},
	{key: "sandbox.on_unavailable", label: "On unavailable", options: []string{"adaptive", "ask", "prompt-each", "allow", "fail"}},
	{key: "tool_mode", label: "Tool mode", options: []string{"normal", "eval-first", "eval-only"}},
	{key: "edit_style", label: "Edit style", options: []string{"anchor", "magic", "hashline"}},
	{key: "shell_env", label: "Shell env", options: []string{"snapshot", "inherit"}},
	{key: "usage_reserve_pct", label: "Usage reserve"},
	{key: "verbosity", label: "Verbosity", options: []string{"low", "medium", "high"}},
	{key: "theme", label: "Theme", options: []string{"auto", "auto-soft", "day", "soft-day", "night", "soft-night"}},
	{key: "icons", label: "Icons", options: []string{"auto", "unicode", "nerd"}},
	{key: "statusHide", label: "Status"},
	{key: "editReview", label: "Edit review", options: []string{"off", "on"}},
	{key: "memory.enabled", label: "Memory", options: []string{"on", "off"}},
	{key: "lsp.enabled", label: "LSP", options: []string{"off", "on"}},
	{key: "notifications", label: "Notifications", options: []string{"on", "off"}},
}

var prefSettingKeys = []string{
	"approval", "sandbox.mode", sandboxRootsKey, "sandbox.network", "sandbox.on_unavailable",
	"tool_mode", "edit_style", "shell_env",
	"usage_reserve_pct", "editReview", "memory.enabled", "lsp.enabled", "notifications",
}

var statusItemIDs = []string{"effort", "approval", "sandbox", "folder", "queue", "cost", "context", "mark"}

type settingsPanel struct {
	rows           []settingRow
	focus          int
	statusItem     int
	roots          textField
	reserveEditing bool
	saved          map[string]string
	preview        map[string]string
	saveErr        string
	saveErrPrinted bool
}

type settingEdit struct {
	KeyPath       string `json:"keyPath"`
	Value         any    `json:"value"`
	MergeStrategy string `json:"mergeStrategy"`
}

type settingsBatch struct {
	Edits []settingEdit `json:"edits"`
}

func (p *settingsPanel) clone() *settingsPanel {
	return &settingsPanel{rows: p.rows, saved: maps.Clone(p.saved), preview: maps.Clone(p.preview)}
}

func (p *settingsPanel) edits() []settingEdit {
	var edits []settingEdit
	for _, row := range p.rows {
		if p.preview[row.key] == p.saved[row.key] {
			continue
		}
		edits = append(edits, settingEdit{KeyPath: row.key, Value: wireSettingValue(row.key, p.preview[row.key]), MergeStrategy: "replace"})
	}
	return edits
}

func (m *model) setPref(key, text string) {
	if m.prefs == nil {
		m.prefs = map[string]string{}
	}
	m.prefs[key] = text
}

func (m *model) rememberSetting(setting settingValue) {
	switch setting.Key {
	case "approval", "sandbox.mode", "sandbox.network", "sandbox.on_unavailable", "tool_mode", "edit_style", "shell_env":
		if text, ok := setting.Value.(string); ok {
			m.setPref(setting.Key, text)
		}
	case sandboxRootsKey:
		m.setPref(setting.Key, writableRootsText(setting.Value))
	case "usage_reserve_pct":
		if pct, ok := reservePctValue(setting.Value); ok {
			m.setPref(setting.Key, strconv.Itoa(pct))
		}
	case "editReview", "memory.enabled", "lsp.enabled", "notifications":
		if text := flagText(setting.Value); text != "" {
			m.setPref(setting.Key, text)
		}
	}
}

func writableRootsText(value any) string {
	if roots, ok := value.([]string); ok {
		return strings.Join(roots, "\x00")
	}
	items, _ := value.([]any)
	roots := make([]string, 0, len(items))
	for _, item := range items {
		if path, ok := item.(string); ok {
			roots = append(roots, path)
		}
	}
	return strings.Join(roots, "\x00")
}

func reservePctValue(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return validReservePct(typed)
	case int64:
		return validReservePct(int(typed))
	case float64:
		if math.IsInf(typed, 0) || math.Trunc(typed) != typed {
			return 0, false
		}
		return validReservePct(int(typed))
	default:
		return 0, false
	}
}

func validReservePct(pct int) (int, bool) {
	return pct, pct >= 0 && pct <= 100
}

func clampReservePct(pct int) int {
	return min(max(pct, 0), 100)
}

func parseReservePct(text string) int {
	pct, err := strconv.Atoi(text)
	if err != nil {
		return 10
	}
	return clampReservePct(pct)
}

func flagText(value any) string {
	flag, ok := value.(bool)
	if !ok {
		return ""
	}
	if flag {
		return "on"
	}
	return "off"
}

func hiddenIDs(text string) []string {
	if text == "" {
		return []string{}
	}
	return strings.Split(text, ",")
}

func hiddenText(ids []string) string {
	var hidden []string
	for _, id := range statusItemIDs {
		if slices.Contains(ids, id) {
			hidden = append(hidden, id)
		}
	}
	return strings.Join(hidden, ",")
}

func wireSettingValue(key, text string) any {
	switch key {
	case sandboxRootsKey:
		return slices.DeleteFunc(strings.Split(text, "\x00"), func(path string) bool { return path == "" })
	case "statusHide":
		return hiddenIDs(text)
	case "usage_reserve_pct":
		return parseReservePct(text)
	case "editReview", "memory.enabled", "lsp.enabled", "notifications":
		return text == "on"
	}
	return text
}

func (m *model) savedSettings() map[string]string {
	return map[string]string{
		"approval":               cmp.Or(m.prefs["approval"], "auto"),
		"sandbox.mode":           cmp.Or(m.prefs["sandbox.mode"], "workspace-write"),
		sandboxRootsKey:          m.prefs[sandboxRootsKey],
		"sandbox.network":        cmp.Or(m.prefs["sandbox.network"], "allow"),
		"sandbox.on_unavailable": cmp.Or(m.prefs["sandbox.on_unavailable"], "adaptive"),

		"tool_mode":         cmp.Or(m.prefs["tool_mode"], "eval-first"),
		"edit_style":        cmp.Or(m.prefs["edit_style"], "anchor"),
		"shell_env":         cmp.Or(m.prefs["shell_env"], "snapshot"),
		"usage_reserve_pct": cmp.Or(m.prefs["usage_reserve_pct"], "10"),
		"verbosity":         cmp.Or(m.screen.verbosity, "medium"),
		"theme":             cmp.Or(m.screen.themeSetting, "auto"),
		"icons":             cmp.Or(m.screen.iconsSetting, "auto"),
		"statusHide":        hiddenText(m.screen.statusHide),
		"editReview":        cmp.Or(m.prefs["editReview"], "off"),
		"memory.enabled":    cmp.Or(m.prefs["memory.enabled"], "on"),
		"lsp.enabled":       cmp.Or(m.prefs["lsp.enabled"], "off"),
		"notifications":     cmp.Or(m.prefs["notifications"], "on"),
	}
}

func (m *model) openSettings() {
	values := m.savedSettings()
	rows := settingRows
	if m.conn.product == "dal" {
		rows = slices.DeleteFunc(slices.Clone(rows), func(row settingRow) bool {
			return row.key == "editReview" || row.key == "memory.enabled" || row.key == "lsp.enabled"
		})
	}
	roots := []rune(values[sandboxRootsKey])
	m.settings = &settingsPanel{
		rows: rows, saved: values, preview: maps.Clone(values),
		roots: textField{text: roots, cursor: len(roots)},
	}
}

func (m *model) showSetting(key, text string) {
	switch key {
	case "theme":
		m.screen.themeSetting = text
		m.screen.theme = theme{}
		m.screen.setTheme()
	case "verbosity":
		m.screen.verbosity = text
	case "icons":
		m.screen.iconsSetting = text
	case "statusHide":
		m.screen.statusHide = hiddenIDs(text)
	}
}

func (m *model) showSettings(values map[string]string) {
	for _, key := range []string{"theme", "verbosity", "icons", "statusHide"} {
		m.showSetting(key, values[key])
	}
}

func (m *model) closeSettings() {
	if m.settings != nil {
		m.showSettings(m.settings.saved)
	}
	m.settings = nil
}

func (m *model) settingsKey(msg tea.KeyPressMsg) tea.Cmd {
	switch key := msg.String(); key {
	case "up", "down":
		m.settings.moveFocus(key)
	case "enter":
		return m.saveSettings()
	case "esc":
		m.closeSettings()
	default:
		m.editSetting(msg)
	}
	return nil
}

func (m *model) editSetting(msg tea.KeyPressMsg) {
	if m.focusedRow().key == sandboxRootsKey {
		m.editWritableRoots(msg.String(), msg.Text)
		return
	}
	switch key := msg.String(); key {
	case "left", "right":
		m.settings.reserveEditing = false
		m.stepSetting(settingStep(key))
	case "space":
		m.settings.reserveEditing = false
		m.toggleSetting()
	default:
		if m.focusedRow().key == "usage_reserve_pct" {
			m.editReservePct(key)
		}
	}
}

func (m *model) pasteWritableRoots(text string) bool {
	if m.settings == nil || m.focusedRow().key != sandboxRootsKey || m.review != nil || m.confirm != nil || len(m.approvals) != 0 {
		return false
	}
	m.editWritableRoots("", text)
	return true
}

func (m *model) editWritableRoots(key, text string) {
	p := m.settings
	switch key {
	case "tab":
		text = "\n"
	case "space":
		text = " "
	case "ctrl+u":
		p.roots = textField{}
		text = ""
	default:
		if text == "" && !p.roots.edit(key) {
			return
		}
	}
	if text != "" {
		if err := p.insertRootPaths(text); err != nil {
			m.noticef("%s", pasteRefusal(err))
			return
		}
	}
	p.preview[sandboxRootsKey] = strings.Trim(p.roots.value(), "\x00")
}

func (p *settingsPanel) insertRootPaths(text string) error {
	policy := textinput.Policy{Lines: textinput.MultiLine, Limit: fieldPolicy.Limit}
	draft, err := p.roots.draft().Replace(policy, text)
	if err != nil {
		return err
	}
	start := p.roots.cursor
	p.roots.apply(draft)
	for i := start; i < p.roots.cursor; i++ {
		if p.roots.text[i] == '\n' {
			p.roots.text[i] = 0
		}
	}
	return nil
}

func (p *settingsPanel) moveFocus(key string) {
	p.reserveEditing = false
	if key == "up" {
		p.focus = max(p.focus-1, 0)
		return
	}
	p.focus = min(p.focus+1, len(p.rows)-1)
}

func settingStep(key string) int {
	if key == "left" {
		return -1
	}
	return 1
}

func (m *model) focusedRow() settingRow {
	return m.settings.rows[m.settings.focus]
}

func (m *model) stepSetting(step int) {
	p := m.settings
	switch m.focusedRow().key {
	case "statusHide":
		p.statusItem = (p.statusItem + step + len(statusItemIDs)) % len(statusItemIDs)
	case "usage_reserve_pct":
		m.stepReservePct(step)
	default:
		m.cycleValue(m.focusedRow(), step)
	}
}

func (m *model) stepReservePct(step int) {
	next := clampReservePct(parseReservePct(m.settings.preview["usage_reserve_pct"]) + step)
	m.settings.preview["usage_reserve_pct"] = strconv.Itoa(next)
}

func (m *model) editReservePct(key string) {
	p := m.settings
	if key == "backspace" {
		cur := p.preview["usage_reserve_pct"]
		if len(cur) > 1 {
			p.preview["usage_reserve_pct"] = cur[:len(cur)-1]
		} else {
			p.preview["usage_reserve_pct"] = "0"
		}
		p.reserveEditing = true
		return
	}
	if len(key) != 1 || key[0] < '0' || key[0] > '9' {
		return
	}
	if !p.reserveEditing || p.preview["usage_reserve_pct"] == "0" {
		p.preview["usage_reserve_pct"] = key
		p.reserveEditing = true
		return
	}
	next := clampReservePct(parseReservePct(p.preview["usage_reserve_pct"] + key))
	p.preview["usage_reserve_pct"] = strconv.Itoa(next)
}

func (m *model) cycleValue(row settingRow, step int) {
	options := row.options
	index := slices.Index(options, m.settings.preview[row.key])
	next := options[(index+step+len(options))%len(options)]
	m.settings.preview[row.key] = next
	m.showSetting(row.key, next)
}

func (m *model) toggleSetting() {
	p := m.settings
	switch m.focusedRow().key {
	case "usage_reserve_pct":
		m.stepReservePct(5)
		return
	case "statusHide":
	default:
		m.cycleValue(m.focusedRow(), 1)
		return
	}
	id := statusItemIDs[p.statusItem]
	ids := hiddenIDs(p.preview["statusHide"])
	if slices.Contains(ids, id) {
		ids = slices.DeleteFunc(ids, func(s string) bool { return s == id })
	} else {
		ids = append(ids, id)
	}
	p.preview["statusHide"] = hiddenText(ids)
	m.showSetting("statusHide", p.preview["statusHide"])
}

func (m *model) saveSettings() tea.Cmd {
	if m.saving != nil {
		return nil
	}
	edits := m.settings.edits()
	if len(edits) == 0 {
		m.closeSettings()
		return nil
	}
	m.saving = m.settings.clone()
	return m.call("settingsSave", "config/batchWrite", settingsBatch{Edits: edits}, new(rpc.ConfigWriteResponse), "")
}

func (m *model) applySettingsSaved(msg resultMsg) tea.Cmd {
	saved := m.saving
	m.saving = nil
	m.settings = nil
	if saved == nil {
		return nil
	}
	m.showSettings(saved.preview)
	threadPolicyChanged := false
	for _, key := range prefSettingKeys {
		if saved.preview[key] != saved.saved[key] && (key == "approval" || strings.HasPrefix(key, "sandbox.")) {
			threadPolicyChanged = true
		}
		m.setPref(key, saved.preview[key])
	}
	m.applyNotifications(settingValue{Key: "notifications", Value: saved.preview["notifications"] == "on"})
	if threadPolicyChanged {
		m.noticef("saved; open threads keep their approval and sandbox")
		return nil
	}
	path := ""
	if response, ok := msg.value.(*rpc.ConfigWriteResponse); ok {
		path = response.FilePath
	}
	m.noticef("Saved to %s", path)
	return nil
}

func (m *model) settingsFailed(msg resultMsg) bool {
	if msg.op != "settingsSave" {
		return false
	}
	m.saving = nil
	text := sanitizeText(fmt.Sprintf("Could not save settings: %v", msg.err))
	if m.settings == nil {
		m.errorf("%s; run /settings and save again", text)
		return true
	}
	saveErr := text + "; press Enter to try again"
	if saveErr != m.settings.saveErr {
		m.settings.saveErr, m.settings.saveErrPrinted = saveErr, false
	}
	if !m.settings.saveErrPrinted {
		m.settings.saveErrPrinted = m.commitOverflow(saveErr, saveErr, true)
	}
	return true
}

func (m *model) settingsView() panelView {
	p := m.settings
	body := make([]string, 0, len(p.rows))
	for i, row := range p.rows {
		body = append(body, m.settingLine(row, i == p.focus, p.preview[row.key] != p.saved[row.key]))
	}
	var preview []string
	if panelRows(panelSettings, m.screen.height)-2 > detailRows {
		preview = m.settingsDetail()
	}
	hint := settingsHint
	if m.focusedRow().key == sandboxRootsKey {
		hint = "Tab separate paths · Ctrl+U clear · Enter save · Esc close"
	}
	return panelView{kind: "settings", layout: panelSettings, title: "Settings", body: body, preview: preview, actions: []string{hint}, cursor: p.focus}
}

func (m *model) settingValue(row settingRow) string {
	value := m.settings.preview[row.key]
	switch row.key {
	case sandboxRootsKey:
		return m.writableRootsValue()
	case "usage_reserve_pct":
		return value + "%"
	case "statusHide":
		if len(hiddenIDs(value)) == 0 {
			return "all shown"
		}
		return fmt.Sprintf("%d hidden", len(hiddenIDs(value)))
	default:
		return value
	}
}

func (m *model) writableRootsValue() string {
	field := m.settings.roots
	focused := m.focusedRow().key == sandboxRootsKey
	if !focused && len(field.text) == 0 {
		return "none"
	}
	text := make([]rune, len(field.text), len(field.text)+1)
	for i, r := range field.text {
		switch r {
		case 0:
			r = '│'
		case '\n':
			r = '↵'
		}
		text[i] = r
	}
	cursor := 0
	if focused {
		cursor = field.cursor
		text = slices.Insert(text, cursor, '▏')
	}
	window, _ := fieldWindow(&m.screen, text, cursor, panelBodyWidth(&m.screen)-settingsLabelCells)
	return window
}

func (m *model) settingLine(row settingRow, focused, changed bool) string {
	value := m.settingValue(row)
	rowTheme := m.screen.dockTheme()
	head := m.screen.pad(row.label, settingsLabelCells)
	if focused {
		head = rowTheme.paintBold(roleText, head)
	}
	colour := roleText
	if changed {
		colour = roleAccentText
	}
	if focused {
		return head + rowTheme.paintBold(colour, value)
	}
	if changed {
		return head + rowTheme.paint(colour, value)
	}
	return head + value
}

func (m *model) settingsDetail() []string {
	switch m.focusedRow().key {
	case "icons":
		return iconDetail()
	case "statusHide":
		return m.statusDetail()
	case "editReview":
		rows := make([]string, detailRows)
		rows[0] = "Sends each edit's masked diff to the decider model."
		return rows
	case "usage_reserve_pct":
		rows := make([]string, detailRows)
		rows[0] = "Reserve percentage of usage quota (0-100). Use ←/→ or digits 0-9."
		return rows
	}
	return make([]string, detailRows)
}

func iconDetail() []string {
	rows := []string{fmt.Sprintf("%-15s%-18s%s", "", "Unicode", "Nerd")}
	rows = append(rows,
		fmt.Sprintf("%-15s%-18s%s", "Effort", strings.Join(unicodeIcons.effort[:], " "), strings.Join(nerdIcons.effort[:], " ")),
		fmt.Sprintf("%-15s%-18s%s", "Approval", unicodeIcons.approval["ask"]+" "+unicodeIcons.approval["auto"]+" "+unicodeIcons.approval["yolo"], nerdIcons.approval["ask"]+" "+nerdIcons.approval["auto"]+" "+nerdIcons.approval["yolo"]),
		fmt.Sprintf("%-15s%-18s%s", "Sandbox", unicodeIcons.sandbox["read-only"]+" "+unicodeIcons.sandbox["workspace-write"]+" "+unicodeIcons.sandbox["off"], nerdIcons.sandbox["read-only"]+" "+nerdIcons.sandbox["workspace-write"]+" "+nerdIcons.sandbox["off"]),
		fmt.Sprintf("%-15s%-18s%s", "Folder", unicodeIcons.folder, nerdIcons.folder),
		fmt.Sprintf("%-15s%-18s%s", "Queue", unicodeIcons.queue+"N", nerdIcons.queue+" N"),
		fmt.Sprintf("%-15s%-18s%s", "Context", "25%", string(moonGlyphs[int(0.25*moonSteps+0.5)])+" 25%"),
	)
	return rows
}

func (m *model) statusDetail() []string {
	hidden := hiddenIDs(m.settings.preview["statusHide"])
	rows := make([]string, detailRows)
	for i, id := range statusItemIDs {
		mark := "[ ]"
		if slices.Contains(hidden, id) {
			mark = "[x]"
		}
		prefix := "  "
		if i == m.settings.statusItem {
			prefix = "> "
		}
		row := i % detailRows
		rows[row] = fmt.Sprintf("%-*s", statusColumnCells*(i/detailRows), rows[row]) + prefix + mark + " " + id
	}
	return rows
}
