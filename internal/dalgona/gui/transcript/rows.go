//go:build gui

package transcript

import (
	"slices"
	"strings"
	"unicode/utf8"
	"weak"

	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type synth uint8

const (
	synthNone synth = iota
	synthHistory
	synthOutcome
	synthReview
	synthPlan
	synthChildren
	synthField
)

const (
	synthTurn       = "\x00thread"
	itemHistory     = "\x00history"
	itemOutcome     = "\x00outcome"
	itemReview      = "\x00review"
	itemPlanPanel   = "\x00plan"
	itemChildren    = "\x00children"
	outcomeWorking  = "Working · new output appears here"
	outcomeStopped  = "Turn interrupted. Send a message to continue."
	historyIdle     = "Earlier turns are not loaded."
	historyLoading  = "Loading earlier turns"
	turnFailedLatch = ". Send your message again to retry, or start a new thread."
)

type childLink struct {
	key   state.ThreadKey
	title string
	state string
	open  widget.Clickable
}

type row struct {
	id             document.Identity
	synth          synth
	entry          Entry
	pres           Presentation
	sheet          sheet
	doc            *document.Document
	parse          *document.Job
	sourceEvicted  bool
	patchProjected bool
	turn           state.TurnView
	latest         bool
	children       []*childLink
	field          *viewField
	open           widget.Clickable
	openTip        chrome.Tooltip
	retry          widget.Clickable
	toggle         widget.Clickable
	fresh          widget.Clickable
	older          widget.Clickable
	hoverTag       struct{ _ byte }
	hoverFrame     uint64
	hovered        bool
	turnAct        turnActions
	sourceActions  sourceActions
	diffActions    diffActions
	folds          foldCache
	images         []*userImage
	highlights     map[document.Key]*codeHighlight
	tableCols      map[tableColKey][]float32
	used           uint64
	touched        []*body
	prep           prepState
	current        bool
}

type tableColKey struct {
	block       document.Key
	fingerprint uint64
	width       int
	scale       float32
	textScale   float32
}

func (r *row) detachFrameSources() {
	r.turn.Items = nil
	r.entry.Item.Tail, r.entry.Item.Changes = nil, nil
	if r.entry.Kind == KindGroup {
		for i := range r.entry.Members {
			it := &r.entry.Members[i].Item
			it.Tail, it.Changes = nil, nil
		}
	}
}

func identity(thread state.ThreadKey, turn, item string) document.Identity {
	if turn == "" {
		turn = synthTurn
	}
	return document.Identity{Endpoint: string(thread.Endpoint), Thread: thread.Thread, Turn: turn, Item: item}
}

func (p *pane) row(id document.Identity, kind synth) *row {
	r, ok := p.rows[id]
	if !ok {
		r = &row{id: id}
		p.rows[id] = r
	}
	r.synth, r.used = kind, p.frame
	return r
}

func (t *Transcript) desired(tv *state.ThreadView, p *pane, v *state.View) []*row {
	var out []*row
	key := tv.Key
	if !tv.HistoryComplete && len(tv.Turns) > 0 {
		out = append(out, p.row(identity(key, synthTurn, itemHistory), synthHistory))
	}
	last := len(tv.Turns) - 1
	for ti, turn := range tv.Turns {
		out = t.turnRows(out, p, key, turn, ti == last)
	}
	if len(tv.Children) > 0 {
		r := p.row(identity(key, synthTurn, itemChildren), synthChildren)
		r.children = childLinks(r.children, tv.Children, v)
		out = append(out, r)
	}
	for id, r := range p.rows {
		if r.used != p.frame {
			t.releaseImages(r)
			r.stopParse()
			delete(p.rows, id)
		}
	}
	return out
}

func groupRowItem(first string) string {
	return "\x00group:" + first
}

func (t *Transcript) routineTool(e Entry) bool {
	return toolKind(e.Kind) && e.Facts.status == rpc.StatusCompleted && !e.Failed() && !e.Live() && e.Item.Review == nil && !t.awaiting(e) && !t.expired(e)
}

func memberPresentation(m Entry, level Level) Presentation {
	if level == LevelLow {
		return present(m, LevelMedium)
	}
	return present(m, level)
}

func rowExpanded(p *pane, r *row) bool {
	if expanded, set := p.expanded[r.id]; set {
		return expanded
	}
	return r.entry.Kind == KindThinking && r.pres.Mode == ModeFull && r.entry.Live()
}

func (t *Transcript) turnRows(out []*row, p *pane, key state.ThreadKey, turn state.TurnView, latest bool) []*row {
	entries := orderTurn(key, turn, t.factsOf)
	switch t.level {
	case LevelLow:
		entries = groupTools(entries)
	case LevelMedium:
		entries = groupRoutineTools(entries, t.routineTool)
	case LevelHigh:
	}
	for _, e := range entries {
		out = t.appendEntryRows(out, p, turn, latest, e)
	}
	for _, kind := range []synth{synthOutcome, synthReview, synthPlan} {
		if !turnShows(kind, turn, latest) {
			continue
		}
		r := p.row(identity(key, turn.ID, synthItems[kind]), kind)
		r.turn, r.latest = turn, latest
		out = append(out, r)
	}
	return out
}

func (t *Transcript) appendEntryRows(out []*row, p *pane, turn state.TurnView, latest bool, e Entry) []*row {
	if e.Kind == KindGroup {
		gid := identity(e.Thread, turn.ID, groupRowItem(e.Item.Key.Item))
		r := p.row(gid, synthNone)
		r.entry, r.pres, r.turn, r.latest = e, Presentation{Mode: ModeLine}, turn, latest
		out = append(out, r)
		if p.expanded[gid] {
			out = t.appendGroupMembers(out, p, turn, latest, e.Members)
		}
		return out
	}
	pres := present(e, t.level)
	if pres.Mode == ModeHidden {
		return out
	}
	r := p.row(identity(e.Thread, turn.ID, e.Item.Key.Item), synthNone)
	r.entry, r.pres, r.turn, r.latest = e, pres, turn, latest
	return append(out, r)
}

func (t *Transcript) appendGroupMembers(out []*row, p *pane, turn state.TurnView, latest bool, members []Entry) []*row {
	for _, m := range members {
		m.Nested = true
		r := p.row(identity(m.Thread, turn.ID, m.Item.Key.Item), synthNone)
		r.entry, r.pres, r.turn, r.latest = m, memberPresentation(m, t.level), turn, latest
		out = append(out, r)
	}
	return out
}

var synthItems = map[synth]string{synthOutcome: itemOutcome, synthReview: itemReview, synthPlan: itemPlanPanel}

func turnShows(kind synth, turn state.TurnView, latest bool) bool {
	switch kind {
	case synthOutcome:
		return outcomeText(turn, latest) != ""
	case synthReview:
		return latest && turn.Review != nil
	case synthPlan:
		return latest && len(turn.Plan) > 0
	case synthNone, synthHistory, synthChildren, synthField:
	}
	return false
}

func outcomeText(turn state.TurnView, latest bool) string {
	switch turn.Status {
	case rpc.StatusInProgress:
		if turn.RetryError != nil {
			return "Retrying after an error: " + turn.RetryError.Message
		}
		if latest {
			return outcomeWorking
		}
	case rpc.StatusFailed:
		return failureText(turn, latest)
	case "interrupted":
		return outcomeStopped
	case rpc.StatusCompleted:
	}
	return ""
}

func failureText(turn state.TurnView, latest bool) string {
	message := "The turn failed"
	if turn.Error != nil {
		message += ": " + turn.Error.Message
	}
	if latest {
		return message + turnFailedLatch
	}
	if turn.Error == nil {
		return message + "."
	}
	return message
}

func childLinks(prev []*childLink, children []state.Child, v *state.View) []*childLink {
	known := make(map[state.ThreadKey]*childLink, len(prev))
	for _, c := range prev {
		known[c.key] = c
	}
	out := make([]*childLink, 0, len(children))
	for _, child := range children {
		link, ok := known[child.Thread]
		if !ok {
			link = &childLink{key: child.Thread}
		}
		link.title, link.state = child.Thread.Thread, "Ready"
		if summary, found := childSummary(v, child.Thread); found {
			link.title, link.state = threadTitle(summary), threadState(summary.Status)
		}
		out = append(out, link)
	}
	return out
}

func childSummary(v *state.View, key state.ThreadKey) (rpc.Thread, bool) {
	if tv, ok := v.Thread(key); ok && tv.Thread.ID != "" {
		return tv.Thread, true
	}
	return v.Summary(key)
}

func threadTitle(t rpc.Thread) string {
	switch {
	case t.Name != "":
		return t.Name
	case t.Preview != "":
		return t.Preview
	}
	return "Untitled thread"
}

func threadState(s rpc.ThreadStatus) string {
	for _, flag := range s.ActiveFlags {
		if s.Type == "active" && (flag == "waitingOnApproval" || flag == "waitingOnUserInput") {
			return "Waiting"
		}
	}
	return stateWord(s.Type)
}

func (t *Transcript) sheetFor(p *pane, r *row) sheet {
	switch r.synth {
	case synthHistory:
		return sheet{format: document.FormatNotice, source: historyIdle}
	case synthOutcome:
		return outcomeSheet(r)
	case synthReview:
		return reviewSheet(r.turn.Review)
	case synthPlan:
		return planSheet(r.turn.Plan)
	case synthChildren:
		return childrenSheet(r.children)
	case synthNone, synthField:
	}
	return t.entrySheet(p, r)
}

func (t *Transcript) entrySheet(p *pane, r *row) sheet {
	read := reader{loader: t.loader, thread: r.entry.Thread, item: r.entry.Item, touched: &r.touched}
	if r.entry.Kind == KindGroup {
		return groupSheet(t, r.entry)
	}
	return buildSheet(sheetInput{
		entry: r.entry, pres: r.pres, read: read, expanded: rowExpanded(p, r),
		diffSplit: r.diffActions.split, diffFull: r.diffActions.full,
	})
}

func groupSheet(t *Transcript, e Entry) sheet {
	summary := groupSummary(e.Members, func(m Entry) int {
		return fileCount(sheetInput{entry: m, read: reader{loader: t.loader, thread: m.Thread, item: m.Item}})
	})
	return sheet{format: document.FormatNotice, groupSummary: summary, groupDuration: groupDuration(e.Members), full: true}
}

func outcomeSheet(r *row) sheet {
	text := outcomeText(r.turn, r.latest)
	role := roleDim
	if r.turn.Status == rpc.StatusFailed {
		role = roleFailed
	}
	return sheet{format: document.FormatNotice, source: text, roles: []lineRole{role}}
}

var verdictRoles = map[string]lineRole{"flagged": roleWarning, "error": roleFailed}

func reviewSheet(review *state.Review) sheet {
	role, ok := verdictRoles[review.Verdict]
	if !ok {
		role = roleDim
	}
	return sheet{format: document.FormatNotice, source: review.Summary, roles: repeatRole(review.Summary, role)}
}

func planSheet(steps []rpc.TurnPlanStep) sheet {
	lines := make([]string, 0, len(steps))
	roles := make([]lineRole, 0, len(steps))
	for _, step := range steps {
		lines = append(lines, planWord(step.Status)+" · "+singleLine(step.Step))
		switch step.Status {
		case "inProgress":
			roles = append(roles, roleCurrent)
		case "completed":
			roles = append(roles, roleDim)
		default:
			roles = append(roles, roleText)
		}
	}
	return sheet{format: document.FormatNotice, source: strings.Join(lines, "\n"), roles: roles}
}

func singleLine(s string) string {
	return strings.ReplaceAll(s, "\n", " ")
}

func childrenSheet(children []*childLink) sheet {
	lines := make([]string, 0, len(children))
	for _, c := range children {
		lines = append(lines, singleLine(c.title)+" · "+c.state)
	}
	return sheet{format: document.FormatNotice, source: strings.Join(lines, "\n")}
}

func clean(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func (r *row) refresh(st *document.State, wake func()) (fresh bool, changed bool) {
	s := r.sheet
	s.source = clean(s.source)
	if r.doc == nil || r.doc.Format() != s.format || r.patchProjected != s.patchProjection || (!r.doc.Open() && s.open) {
		r.stopParse()
		doc, job, err := document.Build(document.Header{Identity: r.id, Format: s.format, Open: s.open, PatchProjection: s.patchProjection}, s.source, wake)
		if err != nil {
			return false, false
		}
		r.doc, r.parse = doc, job
		r.patchProjected = s.patchProjection
		return true, true
	}
	return r.refreshSheet(st, s, wake)
}

func (r *row) refreshSheet(st *document.State, s sheet, wake func()) (fresh bool, changed bool) {
	for {
		res, pending := r.next(s, wake)
		if pending || res.Err != nil || res.Doc == nil {
			return false, changed
		}
		if r.install(st, res) {
			return true, true
		}
		changed = true
	}
}

func (r *row) next(s sheet, wake func()) (document.Parsed, bool) {
	if r.parse == nil {
		now, job := r.doc.Advance(s.source, s.open, wake)
		r.parse = job
		return now, false
	}
	res, done := r.parse.Result()
	if !done && !r.doc.InFrame(s.source, s.open) {
		return document.Parsed{}, true
	}
	current := r.parse.Base() == r.doc
	r.stopParse()
	if !done || !current {
		return r.next(s, wake)
	}
	return res, false
}

func (r *row) install(st *document.State, res document.Parsed) bool {
	r.doc = res.Doc
	return st.Publish(res.Change, res.Doc) != nil
}

func (r *row) stopParse() {
	if r.parse != nil {
		r.parse.Stop()
		r.parse = nil
	}
}

type bodyState struct {
	body   *body
	gen    uint64
	next   uint64
	total  uint64
	start  uint64
	full   bool
	failed bool
}

func (b *body) state() bodyState {
	return bodyState{body: b, gen: b.generation, next: b.next, total: b.total, start: b.start, full: b.full, failed: b.err != nil}
}

type prepInputs struct {
	revision    string
	field       string
	kind        Kind
	live        bool
	provisional bool
	pres        Presentation
	level       Level
	expanded    bool
	split       bool
	full        bool
	tail        weak.Pointer[byte]
	tailLen     int
	changes     weak.Pointer[rpc.FileChange]
	changesLen  int
}

type prepState struct {
	inputs    prepInputs
	contents  []rpc.ContentReference
	bodies    []bodyState
	skippable bool
}

func (r *row) inputsFor(t *Transcript, p *pane) prepInputs {
	e := r.entry
	in := prepInputs{
		revision: e.Item.Header.ItemRevision, field: e.Item.Field, kind: e.Kind,
		live: e.Live(), provisional: e.Item.Provisional, pres: r.pres, level: t.level,
		expanded: rowExpanded(p, r), split: r.diffActions.split, full: r.diffActions.full,
		tailLen: len(e.Item.Tail), changesLen: len(e.Item.Changes),
	}
	if len(e.Item.Tail) > 0 {
		in.tail = weak.Make(&e.Item.Tail[0])
	}
	if len(e.Item.Changes) > 0 {
		in.changes = weak.Make(&e.Item.Changes[0])
	}
	return in
}

func (r *row) snapshotBodies() []bodyState {
	out := make([]bodyState, 0, len(r.touched))
	for _, b := range r.touched {
		out = append(out, b.state())
	}
	return out
}

func (r *row) bodiesUnchanged() bool {
	if len(r.touched) != len(r.prep.bodies) {
		return false
	}
	for i, b := range r.touched {
		if b.state() != r.prep.bodies[i] {
			return false
		}
	}
	return true
}

func (r *row) eligible(expanded bool) bool {
	return r.synth == synthNone && r.entry.Kind != KindGroup && r.entry.Item.Header.ItemRevision != "" && (!r.sheet.args || !expanded)
}

func (t *Transcript) prepareRow(p *pane, r *row) {
	in := r.inputsFor(t, p)
	contents := r.entry.Item.Header.Contents
	if r.current && r.prep.skippable && r.prep.inputs == in && slices.Equal(r.prep.contents, contents) && r.bodiesUnchanged() {
		for _, b := range r.touched {
			t.loader.touch(b)
		}
		return
	}
	r.current = false
	clear(r.touched)
	r.touched = r.touched[:0]
	r.sheet = t.sheetFor(p, r)
	r.prep = prepState{inputs: in, contents: slices.Clone(contents), bodies: r.snapshotBodies(), skippable: r.eligible(in.expanded)}
	if r.prep.skippable {
		t.eligiblePrepares++
	}
}

func (r *row) settle() {
	r.current = r.prep.skippable && !r.sourceEvicted && r.parse == nil && r.doc != nil && !r.doc.Placeholder() &&
		r.doc.Format() == r.sheet.format && r.doc.Open() == r.sheet.open &&
		r.patchProjected == r.sheet.patchProjection && r.doc.Source() == clean(r.sheet.source)
}
