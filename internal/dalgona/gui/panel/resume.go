//go:build gui

package panel

import (
	"fmt"
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/completion"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	searchDelay  = 300 * time.Millisecond
	searchLimit  = 50
	openingText  = "Opening thread"
	noMentions   = "No thread mentions this text. Clear the filter to see all threads."
	untitledText = "Untitled thread"
)

type laneSearch struct {
	call  pending
	hits  []rpc.ThreadSearchRow
	err   string
	done  bool
	retry Button
	items []Choice
}

type resumePanel struct {
	filter   field
	query    string
	changed  time.Time
	searches map[client.EndpointID]*laneSearch
	rows     map[client.EndpointID][]Choice
	more     map[client.EndpointID]*Button
	asked    map[client.EndpointID]bool
	opening  state.ThreadKey
	deferred state.ThreadKey
	seen     uint64
	openErr  string
}

func (r *resumePanel) open(shell.Route) {
	*r = resumePanel{
		filter:   newField("Filter threads", linePolicy),
		searches: map[client.EndpointID]*laneSearch{}, rows: map[client.EndpointID][]Choice{},
		more: map[client.EndpointID]*Button{}, asked: map[client.EndpointID]bool{},
	}
}

func (r *resumePanel) release(out *[]state.Intent) {
	for _, ls := range r.searches {
		ls.call.release(out)
	}
}

func (r *resumePanel) restart(out *[]state.Intent) {
	r.release(out)
	r.searches = map[client.EndpointID]*laneSearch{}
}

func connected(ep state.EndpointView) bool {
	return ep.Phase == client.PhaseConnected
}

func (r *resumePanel) search(s *scene, id client.EndpointID) {
	ls := r.searches[id]
	if ls == nil {
		ls = &laneSearch{}
		r.searches[id] = ls
	}
	ls.hits, ls.err, ls.done = nil, "", false
	ls.call.start(s, request{endpoint: id, method: "dalgona/thread/search", params: rpc.ThreadSearchParams{Query: r.query, Limit: searchLimit}})
}

func (r *resumePanel) update(gtx layout.Context, s *scene) {
	r.filter.update(gtx, s.frame)
	if text := r.filter.text(); text != r.query {
		r.query, r.changed = text, gtx.Now
		r.restart(s.out)
	}
	r.page(gtx, s)
	if textinput.Searchable(r.query) {
		r.fire(gtx, s)
	}
	r.settleSearches(gtx, s)
	r.watchOpening(s)
	r.choose(gtx, s)
}

func (r *resumePanel) fire(gtx layout.Context, s *scene) {
	due := r.changed.Add(searchDelay)
	if gtx.Now.Before(due) {
		gtx.Execute(op.InvalidateCmd{At: due})
		return
	}
	for _, ep := range s.env.View.Endpoints() {
		if connected(ep) && r.searches[ep.ID] == nil {
			r.search(s, ep.ID)
		}
	}
}

func (r *resumePanel) settleSearches(gtx layout.Context, s *scene) {
	for id, ls := range r.searches {
		if ls.retry.Clicked(gtx) && !ls.call.running() {
			r.search(s, id)
		}
		v, done := ls.call.settle(s)
		if !done {
			continue
		}
		reply, err := decodeCall[rpc.ThreadSearchResponse](v)
		ls.done = true
		if err != nil {
			ls.err = err.Error()
			continue
		}
		ls.hits = reply.Data
	}
}

func (r *resumePanel) page(gtx layout.Context, s *scene) {
	for _, ep := range s.env.View.Endpoints() {
		lane := s.env.View.Lane(ep.ID)
		if b := r.more[ep.ID]; b != nil && b.Clicked(gtx) && !lane.Loading {
			s.env.Submit(state.LoadThreads{Endpoint: ep.ID})
		}
		if !lane.Loaded && !lane.Loading && lane.Err == nil && !r.asked[ep.ID] {
			r.asked[ep.ID] = true
			s.env.Submit(state.LoadThreads{Endpoint: ep.ID})
		}
	}
}

func (r *resumePanel) choose(gtx layout.Context, s *scene) {
	if r.opening.Thread != "" {
		return
	}
	for _, ep := range s.env.View.Endpoints() {
		rows := r.shown(s, ep)
		choices := r.rows[ep.ID]
		for i := range min(len(choices), len(rows)) {
			if choices[i].Clicked(gtx) {
				r.pick(s, state.ThreadKey{Endpoint: ep.ID, Thread: rows[i].ID})
			}
		}
	}
	for id, ls := range r.searches {
		for i := range min(len(ls.items), len(ls.hits)) {
			if ls.items[i].Clicked(gtx) {
				r.pick(s, state.ThreadKey{Endpoint: id, Thread: ls.hits[i].ThreadID})
			}
		}
	}
}

func (r *resumePanel) pick(s *scene, key state.ThreadKey) {
	r.opening, r.deferred, r.openErr, r.seen = key, state.ThreadKey{}, "", newestNotice(s.env.View)
	s.announce(platform.AnnounceProgress, openingText)
	if s.env.Navigate != nil {
		s.env.Navigate(key)
	}
}

func newestNotice(v *state.View) uint64 {
	var id uint64
	for _, n := range v.Notices() {
		id = max(id, n.ID)
	}
	return id
}

func (r *resumePanel) refusal(v *state.View) (state.Notice, bool) {
	for _, n := range v.Notices() {
		if n.ID > r.seen && n.Endpoint == r.opening.Endpoint && n.Thread == r.opening.Thread {
			return n, true
		}
	}
	return state.Notice{}, false
}

func unreachable(p client.Phase) bool {
	return p == client.PhaseOffline || p == client.PhaseFailed || p == client.PhaseIncompatible
}

func (r *resumePanel) followShell(open state.ThreadKey) bool {
	if r.deferred.Thread != "" && open == r.deferred {
		r.opening, r.deferred = r.deferred, state.ThreadKey{}
	}
	if r.opening.Thread != "" && open != r.opening {
		r.deferred, r.opening = r.opening, state.ThreadKey{}
	}
	return r.opening.Thread != ""
}

func (r *resumePanel) watchOpening(s *scene) {
	if !r.followShell(s.env.Thread) {
		return
	}
	name := endpointName(s.env.View, r.opening.Endpoint)
	if n, refused := r.refusal(s.env.View); refused {
		s.env.Submit(state.DismissNotice{ID: n.ID})
		r.failOpen(name, n.Text)
		return
	}
	t, ok := s.env.View.Thread(r.opening)
	if !ok || t.Opening {
		return
	}
	switch {
	case failedOpen(t):
		r.failOpen(name, openFailure(t))
	case opened(t):
		r.opening = state.ThreadKey{}
		s.close()
	default:
		r.failUnreachable(s.env.View, name)
	}
}

func failedOpen(t *state.ThreadView) bool { return t.Err != nil || t.Missing }

func opened(t *state.ThreadView) bool { return t.HistoryID != "" || t.Thread.ID != "" }

func (r *resumePanel) failUnreachable(v *state.View, name string) {
	if ep, _ := endpointView(v, r.opening.Endpoint); unreachable(ep.Phase) {
		r.failOpen(name, name+" is "+strings.ToLower(phaseWord(ep.Phase))+". Connect it in Endpoints, then open the thread again.")
	}
}

func (r *resumePanel) failOpen(name, cause string) {
	r.openErr = "Unable to open the thread on " + name + ": " + cause
	r.opening = state.ThreadKey{}
}

func openFailure(t *state.ThreadView) string {
	if t.Err != nil {
		return t.Err.Error()
	}
	return "the thread no longer exists"
}

func threadName(t rpc.Thread) string {
	switch {
	case t.Name != "":
		return t.Name
	case t.Preview != "":
		return t.Preview
	}
	return untitledText
}

func (r *resumePanel) shown(s *scene, ep state.EndpointView) []rpc.Thread {
	rows := s.env.View.Lane(ep.ID).Rows
	if strings.TrimSpace(r.query) == "" {
		return rows
	}
	label := endpointName(s.env.View, ep.ID)
	candidates := make([]completion.Candidate, len(rows))
	for i, t := range rows {
		candidates[i] = completion.Candidate{ID: t.ID, Fields: []string{threadName(t), t.Preview, t.ID, label}}
	}
	matches := completion.Rank(r.query, candidates, 0)
	out := make([]rpc.Thread, len(matches))
	for i, match := range matches {
		out[i] = rows[match.Index]
	}
	return out
}

func (r *resumePanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	r.update(gtx, s)
	content := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return r.filter.layout(gtx, s) }}
	if r.opening.Thread != "" {
		content = append(content, s.para(endpointName(s.env.View, r.opening.Endpoint)+" · "+openingText+"…"))
	}
	if r.openErr != "" {
		content = append(content, s.alert(r.openErr))
	}
	for _, ep := range s.env.View.Endpoints() {
		content = append(content, r.laneRows(s, ep)...)
	}
	if textinput.Searchable(r.query) {
		content = append(content, r.searchRows(s)...)
	}
	n, row := rows(content)
	return s.show(gtx, Content{Title: titles["resume"], Context: resumeContext(s.env.View), Rows: n, Row: row})
}

func resumeContext(v *state.View) string {
	eps := v.Endpoints()
	if len(eps) == 1 {
		return EndpointContext(v, eps[0].ID)
	}
	return "All endpoints"
}

func (r *resumePanel) laneRows(s *scene, ep state.EndpointView) []layout.Widget {
	lane := s.env.View.Lane(ep.ID)
	name := endpointName(s.env.View, ep.ID)
	out := []layout.Widget{s.legend(name + " · " + phaseWord(ep.Phase))}
	shown := r.shown(s, ep)
	for len(r.rows[ep.ID]) < len(shown) {
		r.rows[ep.ID] = append(r.rows[ep.ID], Choice{})
	}
	choices := r.rows[ep.ID]
	for i, t := range shown {
		o := Option{Label: threadName(t), Description: name, Disabled: r.opening.Thread != ""}
		out = append(out, func(gtx layout.Context) layout.Dimensions { return choices[i].Item(gtx, s.frame, s.env, o) })
	}
	return append(out, r.laneStatus(s, ep, lane, len(shown))...)
}

func (r *resumePanel) laneStatus(s *scene, ep state.EndpointView, lane state.LaneView, shown int) []layout.Widget {
	var out []layout.Widget
	switch {
	case lane.Err != nil:
		out = append(out, s.alert("Unable to list threads: "+lane.Err.Error()))
	case lane.Loading:
		out = append(out, s.note("Loading threads…"))
	case lane.Loaded && len(lane.Rows) == 0:
		out = append(out, s.note("No threads yet."))
	case lane.Loaded && shown == 0:
		out = append(out, s.note("No threads match this filter."))
	}
	if lane.More || lane.Err != nil {
		out = append(out, r.moreButton(s, ep.ID, lane))
	}
	return out
}

func (r *resumePanel) moreButton(s *scene, id client.EndpointID, lane state.LaneView) layout.Widget {
	b := r.more[id]
	if b == nil {
		b = &Button{}
		r.more[id] = b
	}
	label := "Load more threads"
	if lane.Err != nil {
		label = "Try again"
	}
	b.Busy = ""
	if lane.Loading {
		b.Busy = "Loading"
	}
	return func(gtx layout.Context) layout.Dimensions { return b.Layout(gtx, s.frame, s.env, label, Quiet) }
}

type searchTally struct {
	pending, failed bool
	hits            int
}

func (r *resumePanel) searchRows(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend("Matches in threads")}
	var tally searchTally
	for _, ep := range s.env.View.Endpoints() {
		out = append(out, r.endpointMatches(s, ep, &tally)...)
	}
	switch {
	case tally.pending:
		out = append(out, s.note("Searching threads…"))
	case !tally.failed && tally.hits == 0:
		out = append(out, s.para(noMentions))
	}
	return out
}

func (r *resumePanel) endpointMatches(s *scene, ep state.EndpointView, tally *searchTally) []layout.Widget {
	ls := r.searches[ep.ID]
	name := endpointName(s.env.View, ep.ID)
	switch {
	case ls == nil && !connected(ep):
		return []layout.Widget{s.note(fmt.Sprintf("%s is %s. Search will include its threads once connected.", name, strings.ToLower(phaseWord(ep.Phase))))}
	case ls == nil || !ls.done:
		tally.pending = true
		return nil
	case ls.err != "":
		tally.failed = true
		return r.failedRows(s, name, ls)
	}
	tally.hits += len(ls.hits)
	return r.hitRows(s, name, ls)
}

func (r *resumePanel) failedRows(s *scene, name string, ls *laneSearch) []layout.Widget {
	return []layout.Widget{
		s.alert(fmt.Sprintf("%s · Search failed: %s.", name, ls.err)),
		func(gtx layout.Context) layout.Dimensions {
			return ls.retry.Layout(gtx, s.frame, s.env, "Try again", Quiet)
		},
	}
}

func (r *resumePanel) hitRows(s *scene, name string, ls *laneSearch) []layout.Widget {
	for len(ls.items) < len(ls.hits) {
		ls.items = append(ls.items, Choice{})
	}
	out := make([]layout.Widget, 0, len(ls.hits))
	for i, hit := range ls.hits {
		title := hit.Name
		if title == "" {
			title = hit.Preview
		}
		if title == "" {
			title = untitledText
		}
		o := Option{Label: title, Description: name + " · " + hit.Snippet, Disabled: r.opening.Thread != ""}
		out = append(out, func(gtx layout.Context) layout.Dimensions { return ls.items[i].Item(gtx, s.frame, s.env, o) })
	}
	return out
}
