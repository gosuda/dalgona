package state

import (
	"encoding/json/jsontext"
	"slices"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

const (
	methodThreadList = "thread/list"
	lanePageLimit    = 100
)

type (
	LoadThreads struct{ Endpoint client.EndpointID }
	LaneView    struct {
		Rows    []ThreadSummary
		More    bool
		Loading bool
		Loaded  bool
		Err     error
	}
	laneState struct {
		rows     []ThreadSummary
		archived map[string]ThreadSummary
		cursor   string
		more     bool
		loaded   bool
		pages    int
		ticket   uint64
		request  string
		err      error
		check    laneCheck
	}
	laneCheck struct {
		active bool
		at     int
		left   int
	}
	laneCall struct {
		link   client.Link
		cursor string
		check  bool
	}
)

var laneUpdates = map[string]func(*laneState, jsontext.Value) bool{
	"thread/started": func(l *laneState, raw jsontext.Value) bool {
		note, err := decode[rpc.ThreadStartedNotification](raw)
		return err == nil && l.insert(Summarize(note.Thread))
	},
	methodStatus: func(l *laneState, raw jsontext.Value) bool {
		note, err := decode[rpc.ThreadStatusChangedNotification](raw)
		return err == nil && l.edit(note.ThreadID, func(t *ThreadSummary) { t.Status = statusOf(note.Status) })
	},
	"thread/name/updated": func(l *laneState, raw jsontext.Value) bool {
		note, err := decode[rpc.ThreadNameUpdatedNotification](raw)
		return err == nil && l.edit(note.ThreadID, func(t *ThreadSummary) { t.Name = note.ThreadName })
	},
	"thread/archived": func(l *laneState, raw jsontext.Value) bool {
		note, err := decode[rpc.ThreadArchivedNotification](raw)
		return err == nil && l.archive(note.ThreadID)
	},
	"thread/unarchived": func(l *laneState, raw jsontext.Value) bool {
		note, err := decode[rpc.ThreadUnarchivedNotification](raw)
		return err == nil && l.unarchive(note.ThreadID)
	},
}

func (i LoadThreads) apply(m *machine) {
	ep := m.endpoint(i.Endpoint)
	if ep.lane.ticket != 0 {
		return
	}
	m.use(ep)
	if ep.live {
		m.loadLane(ep, false)
	}
}

func (m *machine) loadLane(ep *endpointState, reload bool) {
	lane := &ep.lane
	switch {
	case reload:
		lane.check, lane.err = laneCheck{}, nil
		m.listThreads(ep, "", false)
	case lane.err != nil:
		m.listThreads(ep, lane.request, lane.check.active)
	case !lane.loaded:
		m.listThreads(ep, "", false)
	case lane.more:
		m.listThreads(ep, lane.cursor, false)
	}
}

func (m *machine) listThreads(ep *endpointState, cursor string, check bool) {
	ep.lane.err, ep.lane.request = nil, cursor
	params := rpc.ThreadListParams{Cursor: cursor, Limit: lanePageLimit}
	ep.lane.ticket = m.call(ep, laneCall{link: ep.link, cursor: cursor, check: check}, methodThreadList, params)
	m.touchEndpoint(ep)
}

func (c laneCall) resume(m *machine, r resultMsg) {
	ep, ok := m.endpoints[c.link.Endpoint]
	if !ok || !ep.live || ep.link != c.link || ep.lane.ticket != r.ticket {
		return
	}
	lane := &ep.lane
	lane.ticket = 0
	m.touchEndpoint(ep)
	page, err := decodeResult[rpc.ThreadListResponse](r)
	if err != nil {
		lane.err = err
		return
	}
	fresh := make([]ThreadSummary, len(page.Data))
	for i := range page.Data {
		fresh[i] = Summarize(page.Data[i])
	}
	if c.check {
		m.checkedPage(ep, fresh, page.NextCursor)
		return
	}
	if c.cursor == "" {
		lane.rows, lane.pages = fresh, 1
	} else {
		m.appendedPage(ep, fresh, page.NextCursor)
	}
	lane.loaded, lane.cursor, lane.more = true, page.NextCursor, page.NextCursor != ""
}

func decodeResult[T any](r resultMsg) (T, error) {
	if r.err != nil {
		var zero T
		return zero, r.err
	}
	return decode[T](r.raw)
}

func (m *machine) appendedPage(ep *endpointState, fresh []ThreadSummary, next string) {
	lane := &ep.lane
	overlap := lane.merge(len(lane.rows), fresh) < len(fresh)
	lane.pages++
	if (overlap || next == "") && lane.pages > 1 {
		lane.check = laneCheck{active: true, left: lane.pages - 1}
		m.listThreads(ep, "", true)
	}
}

func (m *machine) checkedPage(ep *endpointState, fresh []ThreadSummary, next string) {
	lane := &ep.lane
	if lane.matches(lane.check.at, fresh) {
		lane.check = laneCheck{}
		return
	}
	kept := lane.merge(lane.check.at, fresh)
	lane.check.at += kept
	lane.check.left--
	if lane.check.left > 0 && next != "" {
		m.listThreads(ep, next, true)
		return
	}
	lane.check = laneCheck{}
}

func (l *laneState) matches(at int, fresh []ThreadSummary) bool {
	if at+len(fresh) > len(l.rows) {
		return false
	}
	for i := range fresh {
		if l.rows[at+i].ID != fresh[i].ID || l.rows[at+i].UpdatedAt != fresh[i].UpdatedAt {
			return false
		}
	}
	return true
}

func (l *laneState) merge(at int, fresh []ThreadSummary) int {
	at = min(at, len(l.rows))
	first := make(map[string]int, len(fresh))
	for i := range slices.Backward(fresh) {
		first[fresh[i].ID] = i
	}
	for i := range l.rows[:at] {
		delete(first, l.rows[i].ID)
	}
	rows := slices.Grow(slices.Clip(l.rows[:at]), len(l.rows)-at+len(first))
	for i := range fresh {
		if index, ok := first[fresh[i].ID]; ok && index == i {
			rows = append(rows, fresh[i])
		}
	}
	for i := at; i < len(l.rows); i++ {
		if _, replaced := first[l.rows[i].ID]; !replaced {
			rows = append(rows, l.rows[i])
		}
	}
	l.rows = rows
	return len(first)
}

func (l *laneState) index(id string) int {
	return slices.IndexFunc(l.rows, func(t ThreadSummary) bool { return t.ID == id })
}

func (l *laneState) insert(row ThreadSummary) bool {
	rows := slices.Clone(l.rows)
	if at := l.index(row.ID); at >= 0 {
		rows = slices.Delete(rows, at, at+1)
	}
	at := slices.IndexFunc(rows, func(t ThreadSummary) bool { return t.UpdatedAt < row.UpdatedAt })
	if at < 0 {
		at = len(rows)
	}
	l.rows = slices.Insert(rows, at, row)
	return true
}

func (l *laneState) edit(id string, change func(*ThreadSummary)) bool {
	at := l.index(id)
	if at < 0 {
		return false
	}
	rows := slices.Clone(l.rows)
	change(&rows[at])
	l.rows = rows
	return true
}

func (l *laneState) archive(id string) bool {
	at := l.index(id)
	if at < 0 {
		return false
	}
	if l.archived == nil {
		l.archived = map[string]ThreadSummary{}
	}
	l.archived[id] = l.rows[at]
	l.rows = slices.Delete(slices.Clone(l.rows), at, at+1)
	return true
}

func (l *laneState) unarchive(id string) bool {
	row, ok := l.archived[id]
	if !ok {
		return false
	}
	delete(l.archived, id)
	return l.insert(row)
}

func (m *machine) updateLane(ep *endpointState, e envelope) {
	update, ok := laneUpdates[e.method]
	if ok && e.request == nil && e.params != nil && update(&ep.lane, e.params) {
		m.touchEndpoint(ep)
	}
}

func (m *machine) insertRow(ep *endpointState, row rpc.Thread) {
	ep.lane.insert(Summarize(row))
	m.touchEndpoint(ep)
}

func (l *laneState) view() LaneView {
	return LaneView{Rows: l.rows, More: l.more, Loading: l.ticket != 0, Loaded: l.loaded, Err: l.err}
}
