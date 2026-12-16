package tui

import (
	"cmp"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const (
	helpHint           = "↑/↓ scroll · PgUp/PgDn page · Esc close"
	helpPage           = 12
	helpKeyCells       = 19
	helpActionMinCells = 20
	helpStackCells     = 4
)

type keyHelp struct {
	group, keys, action string
}

var keyTable = []keyHelp{
	{"Compose", "Enter", "sends the prompt, runs a shell line, or activates the highlighted panel row"},
	{"Compose", "Shift+Enter, Ctrl+J", "inserts a newline"},
	{"Compose", "\\ then Enter", "replaces the backslash with a newline"},
	{"Compose", "Alt+Enter", "queues a follow-up. Typed /clear and /exit are never queued"},
	{"Compose", "Up, Down", "move between wrapped rows; on the first or last line, recall history"},
	{"Compose", "Ctrl+R", "opens the prompt history search"},
	{"Compose", "Alt+Up", "moves the newest queued text back into an empty editor"},
	{"Compose", "Alt+Left, Alt+Right", "move by word"},
	{"Compose", "Ctrl+W, Ctrl+K, Ctrl+U", "delete a word back, kill to line end, kill to line start"},
	{"Compose", "Ctrl+-, Ctrl+^", "undo and redo an edit of the draft"},
	{"Compose", "Home, End", "move to the line start or end"},
	{"Compose", "Tab", "accepts the highlighted command or @ mention"},
	{"Compose", "Backspace, Delete", "remove a whole paste or shell chip"},
	{"Compose", "Ctrl+V", "pastes an image from the clipboard"},
	{"Compose", "Ctrl+G", "opens the draft in $EDITOR"},
	{"Compose", "Shift+Tab", "cycles thinking effort or approval mode"},
	{"Compose", "!, !!", "on an empty prompt, starts shell mode (! attaches output; !! excludes context); Esc leaves it"},
	{"Compose", "/, //", "opens the slash palette; //text sends text that starts with /"},
	{"Compose", "@", "ranks paths, symbols, and models. @m: lists active preset roles first, then models in catalog order"},
	{"Compose", "?", "on an empty prompt, opens this help panel"},
	{"Turn", "Esc", "while working or waiting: the first press shows Esc again to interrupt; the second interrupts"},
	{"Turn", "Esc", "one press in a rate-limit wait interrupts"},
	{"Turn", "Esc", "on an empty idle prompt: the first press shows Esc again to rewind; the second opens the rewind list"},
	{"Turn", "Ctrl+C", "clears a draft into history; otherwise the first press shows Ctrl+C again to exit and the second quits"},
	{"Turn", "Ctrl+Z", "suspends the client"},
	{"Turn", "DAL_NO_MOTION=1", "stops the live dot, not the clock. Use Reduce motion or set DAL_NO_MOTION or NO_MOTION to any nonempty value"},
	{"Turn", "Ctrl+O", "opens full output and diffs in review"},
	{"Turn", "Alt+Q", "opens the queued follow-ups panel"},
	{"Panels", "Up, Ctrl+P, Down, Ctrl+N", "move the list cursor"},
	{"Panels", "F6", "toggles mouse capture. Turn it off for terminal selection and scrollback"},
	{"Panels", "PgUp, PgDn", "move by a page"},
	{"Panels", "Enter", "activates the highlighted row or confirms"},
	{"Panels", "/", "closes a plain panel and starts a command."},
	{"Panels", "/exit", "In a text field, type exactly /exit and press Enter to quit."},
	{"Panels", "Ctrl+C", "At a decision prompt, use Ctrl+C twice"},
	{"Panels", "Esc", "clears the filter, then closes the list; dismisses a confirmation; closes the help panel"},
	{"Panels", "Left, Right", "change the highlighted model's fixed effort"},
	{"Panels", "Ctrl+T", "toggles auto and the last fixed effort when available"},
	{"Panels", "y, a, n", "accept, accept for this thread, decline (approval card)"},
	{"Panels", "Up, Down", "scroll the approval card, settings rows and help lines; move the popup highlight"},
	{"Panels", "Left, Right, Space", "settings: cycle a value, move between status items, toggle"},
	{"Review", "Up, k, Down, j", "scroll one line"},
	{"Review", "PgUp, PgDn", "scroll a page"},
	{"Review", "Home, g, End, G", "go to the top or bottom"},
	{"Review", "[, ]", "previous or next entry"},
	{"Review", "Esc, q, Ctrl+O", "close the review"},
}

type helpPanel struct {
	scroll int
}

func (m *model) openHelp() {
	m.help = &helpPanel{}
}

func (m *model) questionKey(msg tea.KeyPressMsg, key string) tea.Cmd {
	if m.input.mode == inputPrompt && m.input.composer.empty() {
		m.openHelp()
		return nil
	}
	return m.composerKey(msg, key)
}

func (m *model) helpKey(key string) {
	if key == "esc" || key == "?" {
		m.help = nil
		return
	}
	view := m.helpView()
	rows := m.screen.fitPanelBody(&view, panelRows(view.layout, m.screen.height))
	page := max(1, rows-1)
	step := panelScrollStep(key)
	switch key {
	case "pgup":
		step = -page
	case "pgdown":
		step = page
	}
	last := max(0, len(view.body)-rows)
	m.help.scroll = min(max(min(view.scroll, last)+step, 0), last)
}

func (m *model) helpView() panelView {
	return panelView{kind: "help", layout: panelHelp, title: "Keys", body: m.helpBody(), actions: []string{m.iconSet().hint(helpHint)}, cursor: -1, scroll: m.help.scroll}
}

func (m *model) helpBody() []string {
	th := m.screen.dockTheme()
	body := make([]string, 0, len(keyTable)+helpPage)
	group := ""
	for _, row := range keyTable {
		if row.group != group {
			if group != "" {
				body = append(body, "")
			}
			body = append(body, th.paint(roleDim, row.group))
			group = row.group
		}
		body = append(body, m.helpEntry(row)...)
	}
	body = append(body, "", th.paint(roleDim, "Commands"))
	for _, cmd := range commands {
		switch cmd.name {
		case confirmClear, "exit":
			body = append(body, m.helpEntry(keyHelp{keys: "/" + cmd.name, action: cmd.summary})...)
		case "preset":
			body = append(body, m.helpEntry(keyHelp{keys: "/" + cmd.name, action: "Choose a preset or open Decider to select a decision model"})...)
		}
	}
	if m.conn.machine != "" {
		body = append(body, "", th.paint(roleDim, "Machines"))
		body = append(body, m.helpEntry(keyHelp{keys: "Ctrl+G", action: "opens Machines, even during a pending decision"})...)
	}
	body = append(body, "", th.paint(roleDim, "Status"))
	return append(body, m.statusLegend()...)
}

func (m *model) helpEntry(row keyHelp) []string {
	th := m.screen.dockTheme()
	room := panelBodyWidth(&m.screen)
	indent := helpKeyCells + 3
	if room-indent < helpActionMinCells {
		indent = helpStackCells
	}
	wrapped := m.screen.wrap(row.action, max(1, room-indent))
	lines := make([]string, 0, len(wrapped)+1)
	if indent == helpStackCells || m.screen.cells(row.keys) > helpKeyCells {
		lines = append(lines, th.paint(roleDim, "  "+row.keys))
	} else {
		lines = append(lines, th.paint(roleDim, "  "+m.screen.pad(row.keys, helpKeyCells)+" ")+th.paint(roleText, wrapped[0]))
		wrapped = wrapped[1:]
	}
	for _, line := range wrapped {
		lines = append(lines, strings.Repeat(" ", indent)+th.paint(roleText, line))
	}
	return lines
}

func (m *model) statusLegend() []string {
	left, right := m.bandSegments()
	lines := make([]string, 0, len(left)+len(right))
	for _, seg := range slices.Concat(left, right) {
		if seg.text == "" {
			continue
		}
		lines = append(lines, m.screen.dockTheme().paint(roleDim, m.legendLine(seg)))
	}
	return lines
}

func (m *model) legendLine(seg segment) string {
	icon, value := m.legendIconValue(seg)
	return strings.Join(nonEmpty(icon, seg.id, value), " ")
}

func (m *model) legendIconValue(seg segment) (string, string) {
	icons := m.iconSet()
	switch seg.id {
	case "machine", "model", "mark", "cost":
		return "", strings.TrimSpace(seg.text)
	case "effort":
		effort, _ := m.effectiveEffort()
		return seg.text, cmp.Or(effort, seg.text)
	case "approval":
		return seg.text, m.thread.approvalMode
	case "sandbox":
		return seg.text, m.legendSandboxValue()
	case "folder":
		return icons.folder, filepath.Base(m.workDir())
	case "queue":
		return icons.queue, strconv.Itoa(len(m.queue))
	case "context":
		if icons.nerd {
			return legendNerdContext(seg.text)
		}
		return "", legendLastField(seg.text)
	}
	return "", ""
}

func (m *model) legendSandboxValue() string {
	mode := m.sandboxStatus()
	if detail := sandboxFallbackDetail(m.thread.sandboxFallback); detail != "" {
		return mode + " (fallback: " + detail + ")"
	}
	return mode
}

func legendNerdContext(text string) (string, string) {
	fields := strings.Fields(text)
	return fields[0], fields[len(fields)-1]
}

func legendLastField(text string) string {
	fields := strings.Fields(text)
	return fields[len(fields)-1]
}

func nonEmpty(parts ...string) []string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
