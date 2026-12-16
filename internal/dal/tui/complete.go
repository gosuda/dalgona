package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	popupItems      = 8
	popupCommand    = "command"
	popupFile       = "file"
	fileDebounce    = 120 * time.Millisecond
	fileSearchGone  = "File search is unavailable on this server. Type the path instead."
	noCommand       = "No matching command: try /help."
	fileRPCNotFound = -32601

	modelMentionPrefix = "m:"
	mentionModelFloor  = 30000
	mentionModelRows   = 4
	localPrefixFloor   = 40000
)

type completion struct {
	kind    string
	items   []listItem
	cursor  int
	query   string
	span    [2]int
	seq     int
	notice  string
	search  searchResultMsg
	roles   []rpc.Model
	roleSeq int
}

type fileHit struct {
	Path string `json:"path"`
}

type fileSearchParams struct {
	Query string   `json:"query"`
	Roots []string `json:"roots"`
}

type fileSearchReply struct {
	Files []fileHit `json:"files"`
}

func newCompletion(query string, machines bool) *completion {
	return &completion{kind: popupCommand, query: query, items: commandItems(query, machines)}
}

func newFileCompletion(query string, seq int) *completion {
	return &completion{kind: popupFile, query: query, seq: seq}
}

func (c *completion) refilter(query string, machines bool) {
	c.query = query
	c.items = commandItems(query, machines)
	c.cursor = min(c.cursor, max(0, len(c.items)-1))
}

func (m *model) popupHint() string {
	c := m.input.popup
	switch {
	case len(c.items) != 0 || c.notice != "":
		return c.notice
	case c.kind == popupCommand:
		return noCommand
	case strings.HasPrefix(c.query, modelMentionPrefix):
		if len(m.thread.models) == 0 && len(c.roles) == 0 {
			return "Sign in with /login or use /preset."
		}
		return "Try another model name."
	case c.search.seq == 0:
		return "Type a file or symbol name."
	default:
		return "Try another file or symbol name."
	}
}

func (c *completion) move(delta int) {
	c.cursor = min(max(c.cursor+delta, 0), max(0, len(c.items)-1))
}

func (c *completion) selected() string {
	return c.items[c.cursor].id
}

var machineCommands, localCommands = commandCandidates()

func commandCandidates() ([]ranker.Candidate, []ranker.Candidate) {
	all := make([]ranker.Candidate, 0, len(commands))
	local := make([]ranker.Candidate, 0, len(commands))
	for _, c := range commands {
		candidate := ranker.Candidate{ID: c.name, Fields: []string{c.name}}
		all = append(all, candidate)
		if c.name != "machines" {
			local = append(local, candidate)
		}
	}
	return all, local
}

func commandItems(query string, machines bool) []listItem {
	candidates := localCommands
	if machines {
		candidates = machineCommands
	}
	matches := ranker.Rank(query, candidates, popupItems)
	items := make([]listItem, len(matches))
	for i, match := range matches {
		c := commandNamed(candidates[match.Index].ID)
		items[i] = listItem{id: c.name, label: commandLabel(c), detail: c.summary, match: match, matchOffset: 1}
	}
	return items
}

func commandLabel(c command) string {
	if c.args == "" {
		return "/" + c.name
	}
	return "/" + c.name + " " + c.args
}

func commandNamed(name string) command {
	return commands[slices.IndexFunc(commands, func(c command) bool { return c.name == name })]
}

func (c editor) slashEnd(start int) int {
	for i, r := range c.text[start:] {
		if r == ' ' || c.hasChipsAt(start+i) {
			return start + i
		}
	}
	return len(c.text)
}

func (m *model) commandQuery() (string, bool) {
	e := &m.input.composer
	start := e.slashStart()
	if m.panelOpen() || m.review != nil || m.textMode() != inputPrompt || !e.readsSlash() {
		return "", false
	}
	end := e.slashEnd(start)
	if e.cursor < start || e.cursor > end || e.lead > 0 {
		return "", false
	}
	query := string(e.text[start+1 : end])
	return query, !strings.HasPrefix(query, "/")
}

func (c editor) tokenAt() (start, end int) {
	start, end = c.cursor, c.cursor
	blocked := c.lead > 0
	for start > 0 && !blocked && !textinput.IsWhiteSpace(c.text[start-1]) {
		start--
		blocked = c.hasChipsAt(start)
	}
	blocked = c.lead < c.chipsAt(c.cursor)
	for end < len(c.text) && !blocked && !textinput.IsWhiteSpace(c.text[end]) {
		end++
		blocked = c.hasChipsAt(end)
	}
	return start, end
}

func (m *model) fileQuery() (string, bool) {
	if m.panelOpen() || m.review != nil || m.textMode() != inputPrompt {
		return "", false
	}
	start, end := m.input.composer.tokenAt()
	if start == end || m.input.composer.text[start] != '@' {
		return "", false
	}
	return string(m.input.composer.text[start+1 : end]), true
}

func (m *model) popupToken(kind string) (string, [2]int, bool) {
	e := &m.input.composer
	if kind == popupCommand {
		query, ok := m.commandQuery()
		start := e.slashStart()
		return query, [2]int{start, e.slashEnd(start)}, ok
	}
	query, ok := m.fileQuery()
	start, end := e.tokenAt()
	return query, [2]int{start, end}, ok
}

func (m *model) popupFresh() bool {
	popup := m.input.popup
	query, span, ok := m.popupToken(popup.kind)
	return ok && query == popup.query && span == popup.span
}

func (m *model) syncPopup(typed bool) tea.Cmd {
	command := m.matchPopup(typed)
	if popup := m.input.popup; popup != nil {
		_, popup.span, _ = m.popupToken(popup.kind)
	}
	return command
}

func (m *model) matchPopup(typed bool) tea.Cmd {
	if query, ok := m.commandQuery(); ok {
		switch {
		case m.input.popup != nil && m.input.popup.kind == popupCommand:
			m.input.popup.refilter(query, m.conn.machine != "")
		case typed:
			m.input.popup = newCompletion(query, m.conn.machine != "")
		default:
			m.input.popup = nil
		}
		return nil
	}
	if query, ok := m.fileQuery(); ok {
		if typed {
			return m.openFilePopup(query)
		}
		return m.refreshFilePopup(query)
	}
	m.input.popup = nil
	return nil
}

func (m *model) openFilePopup(query string) tea.Cmd {
	m.input.fileSeq++
	m.input.popup = newFileCompletion(query, m.input.fileSeq)
	return m.lookupMention(m.input.popup)
}

func (m *model) refreshThreadMentions() tea.Cmd {
	popup := m.input.popup
	if popup == nil || popup.kind != popupFile || !strings.HasPrefix(popup.query, modelMentionPrefix) {
		return nil
	}
	return m.syncPopup(true)
}

func (m *model) lookupMention(popup *completion) tea.Cmd {
	if strings.HasPrefix(popup.query, modelMentionPrefix) {
		popup.refreshMentions(m.thread.models)
		if popup.roleSeq == 0 && m.thread.id != "" {
			popup.roleSeq = popup.seq
			return m.callRPC(rpc.MethodPresetList, rpc.PresetListParams{ThreadID: m.thread.id}, resultMsg{op: "mentionRoles", text: m.thread.id, seq: popup.seq, value: new(rpc.PresetListResult)})
		}
		return nil
	}
	popup.roleSeq, popup.roles = 0, nil
	return m.debounceFile(popup.seq)
}

func mentionEffortModels(models []rpc.Model, query string) []rpc.Model {
	base, prefix, ok := strings.CutLast(query, ":")
	if !ok {
		return models
	}
	index := slices.IndexFunc(models, func(m rpc.Model) bool { return m.ID == base })
	if index < 0 {
		return models
	}
	var choices []rpc.Model
	for _, m := range models {
		if strings.HasPrefix(m.ID, query) {
			choices = append(choices, m)
		}
	}
	prefix = strings.ToLower(prefix)
	for _, option := range models[index].SupportedReasoningEfforts {
		effort := option.ReasoningEffort
		if !strings.HasPrefix(effort, prefix) || !slices.Contains([]string{"auto", "low", "medium", "high", "xhigh", "max"}, effort) {
			continue
		}
		id := base + ":" + effort
		if !slices.ContainsFunc(models, func(other rpc.Model) bool { return other.ID == id }) {
			choices = append(choices, rpc.Model{ID: id, DisplayName: models[index].DisplayName})
		}
	}
	return choices
}

func modelMentionItems(models []rpc.Model, query string, floor, limit int) []listItem {
	models = mentionEffortModels(models, query)
	candidates := make([]ranker.Candidate, len(models))
	for i, item := range models {
		candidates[i] = ranker.Candidate{ID: item.ID, Fields: []string{sanitizeText(item.ID), sanitizeText(item.DisplayName)}}
	}
	var items []listItem
	for _, match := range ranker.Rank(query, candidates, 0) {
		if match.Score < floor || len(items) == limit {
			break
		}
		item := candidates[match.Index]
		if (textinput.Field{Name: "path"}).Check(item.ID) != nil {
			continue
		}
		lead, detail := modelMentionDetail(item.Fields[0], item.Fields[1])
		items = append(items, listItem{id: item.ID, label: item.Fields[0], lead: lead, detail: detail, match: match})
	}
	return items
}

func modelMentionDetail(label, name string) (lead, detail string) {
	if name == "" || name == label {
		return "", "model"
	}
	return "model", name
}

func (m *model) refreshFilePopup(query string) tea.Cmd {
	popup := m.input.popup
	if popup == nil || popup.kind != popupFile {
		m.input.popup = nil
		return nil
	}
	if popup.query == query {
		return nil
	}
	m.input.fileSeq++
	popup.query, popup.seq = query, m.input.fileSeq
	popup.items, popup.cursor = nil, 0
	popup.search, popup.notice = searchResultMsg{}, ""
	return m.lookupMention(popup)
}

func (m *model) debounceFile(seq int) tea.Cmd {
	return m.conn.link.scope(tea.Tick(fileDebounce, func(time.Time) tea.Msg { return debounceMsg{seq: seq} }))
}

func (m *model) applyDebounce(msg debounceMsg) tea.Cmd {
	popup := m.input.popup
	if popup == nil || popup.kind != popupFile || popup.seq != msg.seq || popup.query == "" {
		return nil
	}
	return m.searchFiles(msg.seq, popup.query)
}

func (m *model) searchFiles(seq int, query string) tea.Cmd {
	client, done, cwd := m.conn.client, m.conn.done, m.workDir()
	base, suffix := splitAtRange(query)
	params := fileSearchParams{Query: base, Roots: []string{cwd}}
	return m.conn.link.scope(func() tea.Msg {
		dirs := localDirEntries(cwd, base)
		if client == nil {
			return offlineSearchResult(seq, dirs, suffix)
		}
		ctx, cancel := requestContext(done)
		defer cancel()
		var reply fileSearchReply
		err := client.Call(ctx, "fuzzyFileSearch", params, &reply)
		symbols := querySymbolMatches(ctx, client, cwd, base, suffix)
		if err != nil && (len(dirs) > 0 || len(symbols) > 0) {
			err = nil
		}
		return searchResultMsg{seq: seq, files: reply.Files, dirs: dirs, symbols: symbols, suffix: suffix, err: err}
	})
}

func offlineSearchResult(seq int, dirs []string, suffix string) tea.Msg {
	if len(dirs) > 0 {
		return searchResultMsg{seq: seq, dirs: dirs, suffix: suffix}
	}
	return searchResultMsg{seq: seq, err: errors.New("rpc client is not connected")}
}

func querySymbolMatches(ctx context.Context, client caller, cwd, base, suffix string) []rpc.SymbolMatch {
	if base == "" || suffix != "" || strings.HasSuffix(base, "/") {
		return nil
	}
	var symReply rpc.SymbolSearchResult
	if err := client.Call(ctx, rpc.MethodSymbolSearch, rpc.SymbolSearchParams{Cwd: cwd, Query: base, Limit: popupItems}, &symReply); err != nil {
		return nil
	}
	return symReply.Symbols
}

func splitAtRange(query string) (string, string) {
	idx := strings.IndexByte(query, ':')
	if idx <= 0 {
		return query, ""
	}
	tail := query[idx+1:]
	if !isLineRangeToken(tail) {
		return query, ""
	}
	return query[:idx], query[idx:]
}

func isLineRangeToken(text string) bool {
	if text == "" {
		return true
	}
	for i := 0; i < len(text); i++ {
		if !isLineRangeByte(text[i]) {
			return false
		}
	}
	return true
}

func isLineRangeByte(ch byte) bool {
	return (ch >= '0' && ch <= '9') || ch == 'L' || ch == 'l' || ch == '-'
}

func localDirEntries(cwd, base string) []string {
	dirRel, prefix, entries := readLocalDirQuery(cwd, base)
	var rels []string
	var candidates []ranker.Candidate
	for _, entry := range entries {
		if rel, ok := matchLocalDirEntry(dirRel, prefix, entry); ok {
			rels = append(rels, rel)
			candidates = append(candidates, ranker.Candidate{ID: rel, Fields: []string{entry.Name()}})
		}
	}
	var out []string
	for _, match := range ranker.Rank(prefix, candidates, popupItems) {
		if prefix != "" && match.Score < localPrefixFloor {
			break
		}
		out = append(out, rels[match.Index])
	}
	return out
}

func readLocalDirQuery(cwd, base string) (string, string, []os.DirEntry) {
	if cwd == "" || base == "" || filepath.IsAbs(base) {
		return "", "", nil
	}
	dirRel, prefix := splitDirQuery(base)
	if dirRel == "" && !strings.HasSuffix(base, "/") {
		return "", "", nil
	}
	clean := filepath.Clean(dirRel)
	if strings.HasPrefix(clean, "..") {
		return "", "", nil
	}
	entries, err := os.ReadDir(filepath.Join(cwd, clean))
	if err != nil {
		return "", "", nil
	}
	return dirRel, prefix, entries
}

func matchLocalDirEntry(dirRel, prefix string, entry os.DirEntry) (string, bool) {
	name := entry.Name()
	if strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".") {
		return "", false
	}
	rel := dirRel + name
	if entry.IsDir() {
		rel += "/"
	}
	return rel, true
}

func splitDirQuery(base string) (string, string) {
	slash := strings.LastIndexByte(base, '/')
	if slash < 0 {
		return "", base
	}
	return base[:slash+1], base[slash+1:]
}

func (m *model) applySearch(msg searchResultMsg) {
	popup := m.input.popup
	if popup == nil || popup.kind != popupFile || popup.seq != msg.seq {
		return
	}
	if msg.err != nil {
		m.fileSearchFailed(popup, msg.err)
		msg = searchResultMsg{}
	}
	popup.search = msg
	popup.refreshMentions(m.thread.models)
	if popup.notice != "" && len(popup.items) >= panelRows(panelPopup, m.screen.height) {
		m.noticef("%s", popup.notice)
		popup.notice = ""
	}
}

func (m *model) applyMentionRoles(msg resultMsg) {
	popup := m.input.popup
	if msg.text != m.thread.id || popup == nil || popup.roleSeq != msg.seq {
		return
	}
	if msg.err != nil {
		m.errorf("Roles unavailable. Reopen @m: (%s)", failureCause(msg.err))
		return
	}
	result, ok := msg.value.(*rpc.PresetListResult)
	if !ok {
		return
	}
	for _, role := range []string{rpc.PresetRoleSmol, rpc.PresetRoleSlow, rpc.PresetRoleDefault, rpc.PresetRoleAdvisor} {
		if id := result.Roles[role].Model; id != "" {
			popup.roles = append(popup.roles, rpc.Model{ID: role, DisplayName: id})
		}
	}
	popup.refreshMentions(m.thread.models)
}

func (c *completion) refreshMentions(models []rpc.Model) {
	if rest, ok := strings.CutPrefix(c.query, modelMentionPrefix); ok {
		if len(c.roles) > 0 {
			models = slices.Concat(c.roles, models)
		}
		c.items = modelMentionItems(models, rest, 0, popupItems)
	} else {
		matches := modelMentionItems(models, c.query, mentionModelFloor, mentionModelRows)
		c.items = buildSearchPopupItems(c.search, matches, c.query)
	}
	c.cursor = min(c.cursor, max(0, len(c.items)-1))
}

func buildSearchPopupItems(msg searchResultMsg, models []listItem, query string) []listItem {
	items := make([]listItem, 0, popupItems)
	seen := make(map[string]struct{}, popupItems)
	limit := popupItems - len(models)
	add := func(item listItem) {
		if len(items) >= limit {
			return
		}
		if _, dup := seen[item.id]; dup {
			return
		}
		seen[item.id] = struct{}{}
		items = append(items, item)
	}
	appendDirItems(msg.dirs, add)
	appendFileItems(msg.files, msg.suffix, add)
	for i := range items {
		items[i].matchPath(query, msg.suffix)
	}
	limit = popupItems
	for _, item := range models {
		add(item)
	}
	appendSymbolItems(msg.symbols, query, add)
	return items
}

func appendDirItems(dirs []string, add func(listItem)) {
	for _, dir := range dirs {
		if (textinput.Field{Name: "path"}).Check(dir) != nil {
			continue
		}
		detail := ""
		if strings.HasSuffix(dir, "/") {
			detail = "folder"
		}
		add(listItem{id: dir, label: sanitizeText(dir), detail: detail})
	}
}

func appendFileItems(files []fileHit, suffix string, add func(listItem)) {
	for _, hit := range files {
		if (textinput.Field{Name: "path"}).Check(hit.Path) != nil {
			continue
		}
		target := hit.Path + suffix
		add(listItem{id: target, label: sanitizeText(target)})
	}
}

func appendSymbolItems(symbols []rpc.SymbolMatch, query string, add func(listItem)) {
	for _, sym := range symbols {
		if sym.Name == "" || (textinput.Field{Name: "symbol"}).Check(sym.Name) != nil {
			continue
		}
		label := sanitizeText(sym.Name)
		lead, detail := symbolHitDetail(sym)
		add(listItem{id: sym.Name, label: label, lead: lead, detail: detail, match: ranker.FileMatch(query, label, "")})
	}
}

func symbolHitDetail(sym rpc.SymbolMatch) (lead, detail string) {
	loc := sanitizeText(sym.Path)
	if sym.Line > 0 {
		if sym.EndLine > sym.Line {
			loc = fmt.Sprintf("%s:L%d-%d", loc, sym.Line, sym.EndLine)
		} else {
			loc = fmt.Sprintf("%s:L%d", loc, sym.Line)
		}
	}
	if sym.Kind != "" && loc != "" {
		return sanitizeText(sym.Kind), loc
	}
	return "", cmp.Or(sanitizeText(sym.Kind), loc)
}

func (m *model) fileSearchFailed(popup *completion, err error) {
	rpcErr, ok := errors.AsType[*rpc.RPCError](err)
	if !ok || rpcErr.Code != fileRPCNotFound || m.input.fileMissing {
		return
	}
	m.input.fileMissing = true
	popup.notice = fileSearchGone
}

func (m *model) popupShown() bool {
	return m.input.popup != nil && !m.panelOpen() && m.review == nil
}

func (m *model) popupKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if !m.popupShown() {
		return nil, false
	}
	popup := m.input.popup
	key := msg.String()
	switch key {
	case "esc":
		m.input.popup = nil
		return nil, true
	case "up", "down":
		if len(popup.items) == 0 {
			return nil, false
		}
		popup.move(map[string]int{"up": -1, "down": 1}[key])
		return nil, true
	case "tab", "enter":
		return m.popupAccept(key, popup)
	}
	return nil, false
}

func (m *model) popupAccept(key string, popup *completion) (tea.Cmd, bool) {
	if !m.popupFresh() {
		m.input.popup = nil
		return nil, false
	}
	if key == "enter" {
		return m.popupEnter(popup)
	}
	if len(popup.items) == 0 {
		return nil, false
	}
	m.completePopup()
	return nil, true
}

func (m *model) popupEnter(popup *completion) (tea.Cmd, bool) {
	if len(popup.items) == 0 {
		return nil, popup.kind == popupFile
	}
	return m.runPopup(), true
}

func (m *model) completePopup() {
	if m.input.popup.kind == popupFile {
		m.completeFile()
		return
	}
	name := m.input.popup.selected()
	m.input.popup = nil
	e := &m.input.composer
	before := e.state()
	defer func() { e.commit(before, false) }()
	end := e.slashEnd(e.slashStart())
	head := []rune("/" + name + " ")
	tail := e.text[end:]
	if len(tail) > 0 && tail[0] == ' ' && !e.hasChipsAt(end) {
		tail = tail[1:]
	}
	shift := len(head) + len(tail) - len(e.text)
	for i := range e.chips {
		e.chips[i].at = max(e.chips[i].at+shift, len(head))
	}

	e.text = slices.Concat(head, tail)
	e.cursor, e.lead = len(head), 0
	e.verbatimText = nil
	e.repairCaret()
}

func (m *model) completeFile() {
	popup := m.input.popup
	m.input.popup = nil
	e := &m.input.composer
	before := e.state()
	defer func() { e.commit(before, false) }()
	start, end := e.tokenAt()
	chosen := popup.selected()
	tail := " "
	if strings.HasSuffix(chosen, "/") {
		tail = ""
	}
	insert := []rune("@" + chosen + tail)
	first := e.chipIndex(end)
	for i := range e.chips[first:] {
		e.chips[first+i].at += len(insert) - (end - start)
	}
	e.text = slices.Concat(e.text[:start], insert, e.text[end:])
	e.cursor, e.lead = start+len(insert), 0
	e.repairCaret()
}

func (m *model) runPopup() tea.Cmd {
	if m.input.popup.kind == popupFile {
		m.completeFile()
		return nil
	}
	name := m.input.popup.selected()
	if exactCommands[name] && m.input.popup.query == name {
		m.input.popup = nil
		return m.submitPrompt()
	}
	e := &m.input.composer
	if exactCommands[name] || strings.HasPrefix(commandNamed(name).args, "<") || e.slashEnd(e.slashStart()) < len(e.text) || len(e.chips) > 0 {
		m.completePopup()
		return nil
	}
	m.input.popup = nil
	m.input.composer.SetValue("/" + name)
	return m.submitPrompt()
}

func (m *model) popupLabelCells() int {
	if m.screen.width <= compactPanelColumns {
		return 0
	}
	cells := 0
	for _, item := range m.input.popup.items {
		cells = max(cells, m.screen.cells(item.label))
	}
	return min(cells, panelBodyWidth(&m.screen)/2)
}

func (m *model) popupFooter(rows int) (preview, actions []string) {
	if rows < 2 || m.screen.width > compactPanelColumns {
		return nil, nil
	}
	popup := m.input.popup
	if len(popup.items) == 0 {
		return nil, []string{"Esc close"}
	}
	item := popup.items[popup.cursor]
	if item.detail != "" && rows >= 3 {
		preview = []string{m.screen.dockTheme().popupDetail(item, m.iconSet().separator)}
	}
	return preview, []string{m.screen.compactHint("Esc close · ↑/↓ move · Tab complete")}
}

func (m *model) popupLines() []string {
	popup := m.input.popup
	rows := panelRows(panelPopup, m.screen.height)
	width := panelRowWidth(&m.screen)
	preview, actions := m.popupFooter(rows)
	items := rows - len(preview) - len(actions)
	first := max(0, popup.cursor+1-items)
	var cue []string
	if len(actions) > 0 && items > 1 && first+items < len(popup.items) {
		items--
		first = max(0, popup.cursor+1-items)
		cue = []string{fmt.Sprintf("%s %d more", m.iconSet().overflow, len(popup.items)-first-items)}
	}
	labelCells := m.popupLabelCells()
	lines := make([]string, 0, rows)
	for row := range items {
		lines = append(lines, m.popupRow(row, first+row, labelCells, width))
	}
	lines = m.screen.appendPanelCue(lines, cue, width)
	return m.screen.appendPanelFooter(lines, preview, actions, width)
}

func (m *model) popupRow(row, i, labelCells, width int) string {
	popup := m.input.popup
	th := m.screen.dockTheme()
	if i >= len(popup.items) {
		line := ""
		if i == len(popup.items) {
			line = th.paint(roleDim, m.screen.fit(m.popupHint(), panelBodyWidth(&m.screen)))
		}
		return m.screen.fit(panelRowPrefix(&m.screen, false)+line, width)
	}
	if h := m.screen.hits; h != nil {
		h.item(row, i)
	}
	item := popup.items[i]
	selected := i == popup.cursor
	label := th.popupText(item, selected)
	if labelCells > 0 && item.detail != "" {
		label = m.screen.pad(m.screen.fit(label, labelCells), labelCells) + "  " + th.popupDetail(item, m.iconSet().separator)
	}
	return m.screen.fit(panelRowPrefix(&m.screen, selected)+label, width)
}

func typedText(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return msg.Text != ""
	case tea.PasteMsg:
		return msg.Content != ""
	}
	return false
}
