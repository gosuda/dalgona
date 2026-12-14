//go:build gui

package composer

import (
	json "encoding/json/v2"
	"fmt"
	"path"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"

	ranker "github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	fileRowLimit   = 20
	symbolRowLimit = 8
)

type fileRequest struct {
	key     state.DraftKey
	cwd     string
	query   string
	spec    mentionSpec
	span    textinput.Range
	textGen uint64
	ticket  uint64
}

type completionItem struct {
	match     ranker.Match
	primary   string
	secondary string
	insert    string
	model     bool
}

type roleSnapshot struct {
	link     client.Link
	settings *rpc.Setting
	live     bool
}

func currentRoles(env frame) roleSnapshot {
	ep, _ := activeEndpoint(env)
	snapshot := roleSnapshot{link: ep.Link, live: ep.Live}
	if len(ep.Settings) > 0 {
		snapshot.settings = &ep.Settings[0]
	}
	return snapshot
}

type completion struct {
	request    fileRequest
	due        time.Time
	active     int
	closed     bool
	shown      []completionItem
	symbolCall state.CallID
	symbols    []rpc.SymbolMatch
	roleCall   state.CallID
	roleSource roleSnapshot
	roleState  state.CallState
	roles      []ranker.Candidate
	rows       choiceList
}

func (c *completion) cancelSymbols(env frame) {
	if c.symbolCall == "" {
		return
	}
	env.Submit(state.CancelCall{ID: c.symbolCall})
	c.symbolCall = ""
}

func (c *completion) clearRoles(env frame) {
	if c.roleCall != "" {
		env.Submit(state.CancelCall{ID: c.roleCall})
	}
	c.roleCall, c.roles, c.roleState, c.roleSource = "", nil, state.CallRunning, roleSnapshot{}
}

func (c *completion) reset(env frame) {
	c.clearRoles(env)
	c.cancelSymbols(env)
	c.request, c.due, c.active, c.closed, c.shown, c.symbols = fileRequest{}, time.Time{}, 0, false, nil, nil
}

func (c *completion) dismiss(env frame) {
	c.clearRoles(env)
	c.cancelSymbols(env)
	c.closed, c.shown, c.symbols = true, nil, nil
}

func (c *completion) requested() bool {
	return !c.closed && c.request.query != "" && (c.request.cwd != "" || c.request.spec.modelsOnly || len(c.shown) > 0)
}

func (d *Dock) mention(env frame) (mention, string, bool) {
	tv, ok := threadOf(env)
	if !ok || d.editor.Composing() {
		return mention{}, "", false
	}
	current := d.editor.Draft()
	if parseEntry(current.Text).kind == entryCommand || current.Selection.Start != current.Selection.End {
		return mention{}, "", false
	}
	m, found := mentionAt(current.Text, current.Selection.End)
	return m, tv.Thread.Cwd, found && m.query != ""
}

func (spec mentionSpec) acceptsRoles() bool {
	return spec.modelsOnly && !strings.Contains(spec.modelQuery, ":")
}

func (c *completion) advance(gtx layout.Context, d *Dock, env frame) {
	m, cwd, ok := d.mention(env)
	if !ok {
		c.reset(env)
		return
	}
	spec := parseMentionQuery(m.query)
	next := fileRequest{key: d.key, cwd: cwd, query: m.query, spec: spec, span: m.span, textGen: d.draft.textGen}
	cur := fileRequest{key: c.request.key, cwd: c.request.cwd, query: c.request.query, spec: c.request.spec, span: c.request.span, textGen: c.request.textGen}
	wantRoles := spec.acceptsRoles()
	if next != cur {
		if cur.key != next.key || !wantRoles {
			c.clearRoles(env)
		}
		c.cancelSymbols(env)
		c.request, c.active, c.closed, c.shown, c.symbols = next, 0, false, nil, nil
		c.due = gtx.Now.Add(settleDelay)
	}
	if c.closed {
		return
	}
	if wantRoles {
		c.loadRoles(d, env)
	} else if !spec.modelsOnly && cwd != "" {
		c.submit(gtx, d, env)
		c.settleSymbols(env)
	}
	c.shown = c.items(env)
}

func completionID(kind string, key state.DraftKey, ticket uint64) state.CallID {
	return state.CallID(fmt.Sprintf("composer/%s/%q/%q/%q/%d", kind, key.Window, key.Endpoint, key.Thread, ticket))
}

func (c *completion) loadRoles(d *Dock, env frame) {
	if source := currentRoles(env); source != c.roleSource {
		c.clearRoles(env)
		c.roleSource = source
		c.active = 0
	}
	if c.roleState != state.CallRunning {
		return
	}
	if c.roleCall == "" {
		c.roleCall = completionID("roles", draftKey(env), d.nextTicket())
		env.Submit(state.PresetListCall(c.roleCall, env.Thread.Endpoint, rpc.PresetListParams{ThreadID: env.Thread.Thread}))
		return
	}
	cv, ok := env.view.Call(c.roleCall)
	if !ok || cv.State == state.CallRunning {
		return
	}
	env.Submit(state.CancelCall{ID: c.roleCall})
	c.roleCall = ""
	c.receiveRoles(cv)
}

func (c *completion) receiveRoles(cv state.CallView) {
	c.roleState = state.CallFailed
	if cv.State != state.CallSucceeded {
		return
	}
	result, err := state.DecodePresetListResult(cv.Result)
	if err != nil {
		return
	}
	c.roleState = state.CallSucceeded
	for _, role := range []string{rpc.PresetRoleSmol, rpc.PresetRoleSlow, rpc.PresetRoleDefault, rpc.PresetRoleAdvisor} {
		if id := result.Roles[role].Model; id != "" {
			c.roles = append(c.roles, modelCandidate(role, id))
		}
	}
}

func (c *completion) submit(gtx layout.Context, d *Dock, env frame) {
	if c.request.ticket != 0 {
		return
	}
	if gtx.Now.Before(c.due) {
		gtx.Execute(op.InvalidateCmd{At: c.due})
		return
	}
	c.request.ticket = d.nextTicket()
	env.Submit(state.SearchFiles{Key: c.request.key, Query: c.request.spec.fileQuery, Ticket: c.request.ticket})
	if c.request.spec.wantSymbols {
		id := completionID("symbols", c.request.key, c.request.ticket)
		c.symbolCall = id
		env.Submit(state.SymbolSearchCall(id, c.request.key.Endpoint, rpc.SymbolSearchParams{
			Cwd:   c.request.cwd,
			Query: c.request.spec.fileQuery,
			Limit: symbolRowLimit,
		}))
	}
}

func (c *completion) settleSymbols(env frame) {
	if c.symbolCall == "" {
		return
	}
	cv, ok := env.view.Call(c.symbolCall)
	if !ok || cv.State == state.CallRunning {
		return
	}
	c.cancelSymbols(env)
	if cv.State != state.CallSucceeded || len(cv.Result) == 0 {
		return
	}
	var res rpc.SymbolSearchResult
	if json.Unmarshal(cv.Result, &res) == nil {
		c.symbols = res.Symbols
	}
}

func (c *completion) result(env frame) (state.FileSearch, bool) {
	if c.request.ticket == 0 || c.closed {
		return state.FileSearch{}, false
	}
	fs := env.view.FileSearch(c.request.key)
	return fs, fs.Ticket == c.request.ticket && fs.Query == c.request.spec.fileQuery
}

func (c *completion) items(env frame) []completionItem {
	out := c.shown[:0]
	spec := c.request.spec
	if spec.modelsOnly {
		if c.roleSource.live && c.roleState != state.CallSucceeded {
			return out
		}
		return c.appendModelCompletionItems(out, env, spec)
	}
	var reserved [modelRowLimit]completionItem
	models := c.appendModelCompletionItems(reserved[:0], env, spec)
	if fs, ok := c.result(env); ok && fs.Phase == state.SearchDone {
		out = appendFileCompletionItems(out, fs.Paths, spec, fileRowLimit-len(models))
	}
	out = append(out, models...)
	if spec.wantSymbols {
		out = appendSymbolCompletionItems(out, c.symbols, spec.fileQuery)
	}
	return out
}

func appendFileCompletionItems(out []completionItem, paths []string, spec mentionSpec, limit int) []completionItem {
	if spec.folderOnly {
		out = append(out, matchingFolders(paths, spec.fileQuery, limit)...)
	}
	for _, p := range paths {
		if len(out) >= limit {
			break
		}
		base := path.Base(strings.ReplaceAll(p, `\`, "/"))
		target := p + spec.lineSuffix
		out = append(out, completionItem{
			match:     ranker.FileMatch(spec.fileQuery, base, p),
			primary:   base + spec.lineSuffix,
			secondary: target,
			insert:    target,
		})
	}
	return out
}

func matchingFolders(paths []string, query string, limit int) []completionItem {
	var dirs []ranker.Candidate
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		dir := path.Dir(strings.ReplaceAll(p, `\`, "/"))
		if dir == "." || dir == "/" || seen[dir] {
			continue
		}
		seen[dir] = true
		dir += "/"
		dirs = append(dirs, ranker.Candidate{ID: dir, Fields: []string{dir}})
	}
	matches := ranker.Rank(query, dirs, limit)
	out := make([]completionItem, len(matches))
	for i, match := range matches {
		dir := dirs[match.Index].ID
		out[i] = completionItem{primary: dir, secondary: "folder", insert: dir, match: match}
	}
	return out
}

func appendSymbolCompletionItems(out []completionItem, symbols []rpc.SymbolMatch, query string) []completionItem {
	for _, sym := range symbols {
		if len(out) >= fileRowLimit {
			break
		}
		out = append(out, completionItem{
			match:     ranker.FileMatch(query, sym.Name, ""),
			primary:   sym.Name,
			secondary: formatSymbolSecondary(sym),
			insert:    formatSymbolInsert(sym),
		})
	}
	return out
}

func formatSymbolSecondary(sym rpc.SymbolMatch) string {
	loc := formatSymbolInsert(sym)
	if sym.Kind == "" {
		return loc
	}
	return sym.Kind + " · " + loc
}

func formatSymbolInsert(sym rpc.SymbolMatch) string {
	if sym.Path == "" {
		return sym.Name
	}
	if sym.Line <= 0 {
		return sym.Path
	}
	if sym.EndLine > sym.Line {
		return fmt.Sprintf("%s:L%d-L%d", sym.Path, sym.Line, sym.EndLine)
	}
	return fmt.Sprintf("%s:L%d", sym.Path, sym.Line)
}

func (c *completion) open(d *Dock) bool {
	return !d.palette.open(d) && len(c.shown) > 0
}

func (c *completion) pending(env frame) bool {
	if !c.requested() || len(c.shown) > 0 {
		return false
	}
	if c.request.spec.modelsOnly {
		return c.roleCall != "" || c.roleState == state.CallFailed
	}
	fs, ok := c.result(env)
	return !ok || fs.Phase == state.SearchAuthorizing || fs.Phase == state.SearchSearching
}

func (c *completion) move(step int) {
	count := len(c.shown)
	if count == 0 {
		return
	}
	c.active = (min(c.active, count-1) + step + count) % count
}

func (c *completion) insert(d *Dock, env frame) {
	if len(c.shown) == 0 {
		return
	}
	if c.request.spec.acceptsRoles() && c.roleSource != currentRoles(env) {
		return
	}
	chosen := c.shown[min(c.active, len(c.shown)-1)]
	if !c.boundTo(d) {
		d.notice.fail("The text changed before the file was chosen; choose it again.")
		return
	}
	if err := d.editor.Replace(c.request.span, insertedPath(chosen.insert)); err != nil {
		d.notice.reject(rejectionText(err), d.editor.TakeRejected())
		return
	}
	c.reset(env)
}

func (c *completion) boundTo(d *Dock) bool {
	current := d.editor.Draft()
	m, ok := mentionAt(current.Text, current.Selection.End)
	return ok && !d.editor.Composing() && c.request.key == d.key && c.request.textGen == d.draft.textGen && m.span == c.request.span
}

func completionRows(items []completionItem) []listRow {
	rows := make([]listRow, len(items))
	for i, it := range items {
		rows[i] = listRow{primary: it.primary, secondary: it.secondary, match: it.match}
	}
	return rows
}

func (c *completion) status(env frame) string {
	if !c.requested() {
		return ""
	}
	if c.request.spec.modelsOnly {
		return c.modelStatus()
	}
	fs, ok := c.result(env)
	if !ok {
		if len(c.shown) > 0 {
			return ""
		}
		return "Searching files…"
	}
	if fs.Phase == state.SearchDone && len(c.shown) > 0 && !fs.Incomplete {
		return ""
	}
	return searchStatus(fs, c.request.query)
}

func (c *completion) modelStatus() string {
	switch {
	case c.roleState == state.CallFailed:
		return "Could not load roles. Press Escape and edit the mention to retry."
	case c.roleCall != "" && len(c.shown) == 0:
		return "Loading roles…"
	case len(c.shown) == 0:
		return "No matching models"
	default:
		return ""
	}
}

func searchStatus(fs state.FileSearch, query string) string {
	switch fs.Phase {
	case state.SearchAuthorizing:
		return "Waiting for read access to the workspace"
	case state.SearchDeclined:
		return "Read access to the workspace was declined; file completion is off for this thread"
	case state.SearchNoDirectory:
		return "This thread has no known directory; file completion is off"
	case state.SearchSearching:
		return "Searching files…"
	case state.SearchFailed:
		return fmt.Sprintf("File search failed: %v. Type the file path instead.", fs.Err)
	case state.SearchDone:
	}
	return resultStatus(fs, query)
}

func resultStatus(fs state.FileSearch, query string) string {
	switch {
	case len(fs.Paths) == 0 && fs.Incomplete:
		return fmt.Sprintf("No files match @%s so far; the search stopped before checking every file", query)
	case len(fs.Paths) == 0:
		return fmt.Sprintf("No files match @%s in %s", query, fs.Root)
	case fs.Incomplete:
		return "Partial results; the search stopped before checking every file"
	}
	return ""
}
