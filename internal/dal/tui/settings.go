package tui

import (
	"cmp"
	"errors"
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
	sandboxUnavailableLabel = "Sandbox unavailable"
	settingsLabelCells      = len(sandboxUnavailableLabel) + 2
	settingsHint            = "↑/↓ row · ←/→ value · Space toggle · Enter save · Esc close"
	detailRows              = 7
	sandboxRootsKey         = "sandbox.writable_roots"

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
	{key: "sandbox.on_unavailable", label: sandboxUnavailableLabel, options: []string{"adaptive", "ask", "prompt-each", "allow", "fail"}},
	{key: "tool_mode", label: "Tool mode", options: []string{"normal", "eval-first", "eval-only"}},
	{key: "edit_style", label: "Edit style", options: []string{"anchor", "magic", "hashline"}},
	{key: "shell_env", label: "Shell env", options: []string{"snapshot", "inherit"}},
	{key: "usage_reserve_pct", label: "Usage reserve"},
	{key: "verbosity", label: "Verbosity", options: []string{"low", "medium", "high"}},
	{key: "theme", label: "Theme", options: []string{"auto", "auto-soft", "day", "soft-day", "night", "soft-night"}},
	{key: "icons", label: "Icons", options: []string{"auto", "unicode", "nerd", "ascii"}},
	{key: "statusHide", label: "Status"},
	{key: "editReview", label: "Edit review", options: []string{"off", "on"}},
	{key: "memory.enabled", label: "Memory", options: []string{"on", "off"}},
	{key: "lsp.enabled", label: "LSP", options: []string{"off", "on"}},
	{key: "notifications", label: "Notifications", options: []string{"on", "off"}},
	{key: "reduce_motion", label: "Reduce motion", options: []string{"off", "on"}},
}

type settingsLoad uint8

const (
	settingsReady settingsLoad = iota
	settingsQueued
	settingsReading
	settingsReadFailed
)

var statusItemIDs = []string{"effort", "approval", "sandbox", "folder", "queue", "cost", "context", "mark"}

type settingsPanel struct {
	rows           []settingRow
	focus          int
	statusItem     int
	roots          textField
	reserveEditing bool
	saved          map[string]string
	startup        map[string]string
	preview        map[string]string
	submitted      map[string]string
	version        string
	load           settingsLoad
	conflict       bool
	saveErr        string
	saveErrPrinted bool
}

type settingEdit struct {
	KeyPath       string `json:"keyPath"`
	Value         any    `json:"value"`
	MergeStrategy string `json:"mergeStrategy"`
}

type settingsBatch struct {
	Edits           []settingEdit `json:"edits"`
	ExpectedVersion string        `json:"expectedVersion,omitzero"`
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
	case "editReview", "memory.enabled", "lsp.enabled", "notifications", "reduce_motion":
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
		"reduce_motion":     flagText(m.screen.reduceMotion),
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
		roots: textField{text: roots, cursor: len(roots)}, load: settingsQueued,
	}
}

type panelSettingsReply struct {
	Settings []settingValue `json:"settings"`
	Version  string         `json:"version"`
	panel    *settingsPanel
}

func (m *model) syncSettings() tea.Cmd {
	p := m.settings
	if p != nil && m.conn.link.Endpoint != "" && m.conn.client == nil {
		p.load, p.version = settingsQueued, ""
		return nil
	}
	if p == nil || p.load != settingsQueued || m.saving != nil {
		return nil
	}
	p.load = settingsReading
	return m.call("settings", "dalgona/settings/read", struct{}{}, &panelSettingsReply{panel: p}, "")
}

func (m *model) applySettingValues(settings []settingValue) {
	for _, setting := range settings {
		m.applySetting(setting)
		m.applyNotifications(setting)
	}
}

func (m *model) refreshSettings(reply *panelSettingsReply) {
	m.applySettingValues(reply.Settings)
	p := reply.panel
	values := m.savedSettings()
	for _, setting := range reply.Settings {
		if text, ok := values[setting.Key]; ok {
			p.rebase(setting.Key, text)
			delete(p.startup, setting.Key)
		}
	}
	for key, text := range p.startup {
		p.rebase(key, text)
	}
	p.startup = nil
	m.showPreview(p)
	p.load, p.version = settingsReady, reply.Version
	if p.conflict {
		p.conflict = false
		m.settingsError("Settings changed elsewhere. Review your edits and save again.")
		return
	}
	p.saveErr, p.saveErrPrinted = "", false
}

func (p *settingsPanel) rebase(key, text string) {
	if p.preview[key] == p.saved[key] && p.preview[key] != text {
		p.preview[key] = text
		if key == sandboxRootsKey {
			p.roots.text = []rune(text)
			p.roots.cursor = len(p.roots.text)
		}
	}
	p.saved[key] = text
}

func (m *model) showSetting(key, text string) {
	switch key {
	case "theme":
		m.screen.themeSetting = text
		m.screen.setTheme()
	case "verbosity":
		m.screen.verbosity = text
	case "icons":
		m.screen.iconsSetting = text
	case "reduce_motion":
		m.screen.reduceMotion = text == "on"
	case "statusHide":
		m.screen.statusHide = hiddenIDs(text)
	}
}

func (m *model) showSettings(values map[string]string) {
	for key, text := range values {
		m.showSetting(key, text)
	}
}

func (m *model) showPreview(p *settingsPanel) {
	for key, text := range p.preview {
		if text != p.saved[key] {
			m.showSetting(key, text)
		}
	}
}

func (m *model) closeSettings() {
	if m.settings != nil {
		values := m.settings.saved
		if m.settings.startup != nil {
			values = m.settings.startup
		}
		m.showSettings(values)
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
	return m.requestKittyFont()
}

func (m *model) editSetting(msg tea.KeyPressMsg) {
	if m.focusedRow().key == sandboxRootsKey {
		m.editSettingField(msg.String(), msg.Text)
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

func (m *model) pasteSettingField(text string) bool {
	if m.settings == nil || m.focusedRow().key != sandboxRootsKey || m.review != nil || m.confirm != nil || len(m.approvals) != 0 {
		return false
	}
	m.editSettingField("", text)
	return true
}

func (m *model) editSettingField(key, text string) {
	field := &m.settings.roots
	switch key {
	case "tab":
		text = "\n"
	case "space":
		text = " "
	case "ctrl+u":
		*field = textField{}
		text = ""
	default:
		if text == "" && !field.edit(key) {
			return
		}
	}
	if text != "" {
		if err := insertSettingText(field, text); err != nil {
			m.noticef("%s", pasteRefusal(err))
			return
		}
	}
	m.settings.preview[sandboxRootsKey] = strings.Trim(field.value(), "\x00")
}

func insertSettingText(field *textField, text string) error {
	policy := textinput.Policy{Lines: textinput.MultiLine, Limit: fieldPolicy.Limit}
	draft, err := field.draft().Replace(policy, text)
	if err != nil {
		return err
	}
	start := field.cursor
	field.apply(draft)
	for i := start; i < field.cursor; i++ {
		if field.text[i] == '\n' {
			field.text[i] = 0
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
	p := m.settings
	if p.load == settingsReadFailed {
		p.load = settingsQueued
		return nil
	}
	if m.saving != nil || p.load != settingsReady {
		return nil
	}
	edits := p.edits()
	if len(edits) == 0 {
		m.closeSettings()
		return nil
	}
	p.submitted = make(map[string]string, len(edits))
	for _, edit := range edits {
		p.submitted[edit.KeyPath] = p.preview[edit.KeyPath]
	}
	m.saving = p
	batch := settingsBatch{Edits: edits, ExpectedVersion: p.version}
	return m.call("settingsSave", "config/batchWrite", batch, new(rpc.ConfigWriteResponse), "")
}

func (m *model) applySettingsSaved(msg resultMsg) tea.Cmd {
	saved := m.saving
	m.saving = nil
	if saved == nil {
		return nil
	}
	response, ok := msg.value.(*rpc.ConfigWriteResponse)
	if !ok {
		return m.unexpectedResult("settingsSave")
	}
	m.prefsSeq++
	for key, text := range saved.submitted {
		m.commitSetting(saved, key, text)
	}
	m.reportSettingsSave(saved.submitted, response.FilePath)
	saved.submitted = nil
	saved.saveErr, saved.saveErrPrinted = "", false
	if saved.version != "" {
		saved.version = response.Version
	}
	if m.settings == saved && maps.Equal(saved.preview, saved.saved) {
		m.settings = nil
	}
	return m.requestKittyFont()
}

func (m *model) reportSettingsSave(submitted map[string]string, path string) {
	notice := "settings saved"
	if path != "" {
		notice += " to " + path
	}
	var consequence string
	for key := range submitted {
		if key == "approval" || strings.HasPrefix(key, "sandbox.") {
			consequence = "; open threads keep their approval and sandbox"
			break
		}
	}
	m.noticef("%s%s", notice, consequence)
}

func (m *model) commitSetting(saved *settingsPanel, key, text string) {
	p := m.settings
	if p == saved {
		p.saved[key] = text
	} else if p != nil {
		p.rebase(key, text)
	}
	switch key {
	case "theme", "verbosity", "icons", "statusHide", "reduce_motion":
		if p != nil {
			text = p.preview[key]
		}
		m.showSetting(key, text)
	default:
		m.setPref(key, text)
		if key == "notifications" {
			m.screen.notifications = text == "on"
		}
	}
}

func (m *model) settingsFailed(msg resultMsg) bool {
	switch msg.op {
	case "settings":
		m.settingsReadError(msg)
	case "settingsSave":
		m.settingsSaveError(msg.err)
	default:
		return false
	}
	return true
}

func (m *model) settingsReadError(msg resultMsg) {
	reply, ok := msg.value.(*panelSettingsReply)
	text := sanitizeText(fmt.Sprintf("Could not load settings: %s", failureCause(msg.err)))
	if !ok {
		m.errorf("%s; run /settings to try again", text)
		return
	}
	if reply.panel == m.settings {
		m.settings.load = settingsReadFailed
		m.settingsError(text + "; press Enter to reload")
	}
}

func (m *model) settingsSaveError(err error) {
	saved := m.saving
	m.saving = nil
	text := sanitizeText(fmt.Sprintf("Could not save settings: %s", failureCause(err)))
	if m.settings == nil {
		m.errorf("%s; run /settings and save again", text)
		return
	}
	if saved != m.settings {
		m.errorf("%s; re-enter the previous edits", text)
		return
	}
	saved.submitted = nil
	if rejection, ok := errors.AsType[*rpc.RPCError](err); ok {
		switch rejection.Code {
		case rpc.CodeInvalidRequest:
			saved.conflict, saved.load = true, settingsQueued
			return
		case rpc.CodeInvalidParams:
			m.settingsError(text + "; check your edits before saving again")
			return
		}
	}
	m.settingsError(text + "; press Enter to try again")
}

func (m *model) settingsError(text string) {
	p := m.settings
	if text != p.saveErr {
		p.saveErr, p.saveErrPrinted = text, false
	}
	if !p.saveErrPrinted {
		p.saveErrPrinted = m.commitOverflow(text, text, true)
	}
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
	return panelView{kind: "settings", layout: panelSettings, title: "Settings", body: body, preview: preview, actions: []string{m.iconSet().hint(hint)}, cursor: p.focus}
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
	divider, newline, caret := '│', '↵', '▏'
	if m.iconSet().ascii {
		divider, newline, caret = '|', '+', '_'
	}
	text := make([]rune, len(field.text), len(field.text)+1)
	for i, r := range field.text {
		switch r {
		case 0:
			r = divider
		case '\n':
			r = newline
		}
		text[i] = r
	}
	cursor := 0
	if focused {
		cursor = field.cursor
		text = slices.Insert(text, cursor, caret)
	}
	window, _ := fieldWindow(&m.screen, text, cursor, panelBodyWidth(&m.screen)-settingsLabelCells)
	return window
}

func (m *model) settingLine(row settingRow, focused, changed bool) string {
	value := m.settingValue(row)
	rowTheme := m.screen.dockTheme()
	if changed {
		row.label += "*"
	}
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
		return m.screen.iconDetail()
	case "statusHide":
		return m.statusDetail()
	case "editReview":
		return []string{"Sends each edit's masked diff to the decider model."}
	case "usage_reserve_pct":
		return []string{m.iconSet().hint("Reserve percentage of usage quota (0-100). Use ←/→ or digits 0-9.")}
	}
	return nil
}

func (s *screenState) iconDetail() []string {
	rows := []string{"", "Effort", "Approval", "Sandbox", "Folder", "Queue", "Context"}
	if !s.iconSet().ascii {
		s.addIconColumn(rows, "Unicode", unicodeIcons)
		s.addIconColumn(rows, "Nerd", nerdIcons)
	}
	s.addIconColumn(rows, "ASCII", asciiIcons)
	return rows
}

func (s *screenState) addIconColumn(rows []string, name string, icons *iconSet) {
	start := 0
	for _, row := range rows {
		start = max(start, s.cells(row)+1)
	}
	queue, context := icons.queue+"N", "25%"
	if icons.nerd {
		queue, context = icons.queue+" N", icons.context(0.25)+" 25%"
	}
	examples := [detailRows]string{
		name, strings.Join(icons.effort[:], " "),
		icons.approval["ask"] + " " + icons.approval["auto"] + " " + icons.approval["yolo"],
		icons.sandbox["read-only"] + " " + icons.sandbox["workspace-write"] + " " + icons.sandbox["off"],
		icons.folder, queue, context,
	}
	for i, value := range examples {
		rows[i] = s.pad(rows[i], start) + value
	}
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
