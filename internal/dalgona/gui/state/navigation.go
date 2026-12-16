package state

import (
	"cmp"
	"slices"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

type Decision struct {
	*RequestView
	Link   client.Link
	Holder ThreadKey
	Root   ThreadKey
}

type WaitingFamily struct {
	Root            ThreadKey
	Target          ThreadKey
	Head            *Decision
	Count           int
	ActionableCount int
}

type displayFacts struct {
	endpoints  map[client.EndpointID]int
	listed     map[ThreadKey]int
	rows       map[client.EndpointID][]ThreadSummary
	branches   map[ThreadKey]branch
	known      int
	childWait  map[ThreadKey]WaitReason
	pending    []Decision
	waiting    []WaitingFamily
	incomplete bool
}

func (v *View) Endpoint(id client.EndpointID) (EndpointView, bool) {
	i, ok := v.display.endpoints[id]
	if !ok {
		return EndpointView{}, false
	}
	return v.endpoints[i], true
}

func (v *View) Summary(key ThreadKey) (ThreadSummary, bool) {
	i, ok := v.display.listed[key]
	if !ok {
		return ThreadSummary{}, false
	}
	rows := v.display.rows[key.Endpoint]
	listed := rows[len(rows)-len(v.lanes[key.Endpoint].Rows):]
	return listed[i], true
}

func (v *View) Navigation(id client.EndpointID) []ThreadSummary { return v.display.rows[id] }

func (v *View) PendingDecisions() []Decision { return v.display.pending }

func (v *View) WaitingFamilies() []WaitingFamily { return v.display.waiting }

func (v *View) KnownRequests() int { return v.display.known }

func (v *View) Incomplete() bool { return v.display.incomplete }

func (v *View) Family(key ThreadKey) ThreadKey { return cmp.Or(v.display.branches[key].root, key) }

func (v *View) Parent(key ThreadKey) ThreadKey {
	b := v.display.branches[key]
	if b.root == key {
		return ThreadKey{}
	}
	return b.parent
}

func (v *View) InBranch(open, source ThreadKey) bool {
	if open == source {
		return true
	}
	a, b := v.display.branches[open], v.display.branches[source]
	return a.root.Thread != "" && a.root == b.root && a.start <= b.start && b.start < a.end
}

func (v *View) CurrentThread(key ThreadKey) (*ThreadView, bool) {
	t := v.threads[key]
	if !v.current(t) {
		return nil, false
	}
	return t, true
}

func (v *View) ChildWait(key ThreadKey) WaitReason { return v.display.childWait[key] }

func (lane LaneView) complete() bool {
	return lane.Loaded && !lane.More && lane.Err == nil && !lane.Loading
}

func (ep EndpointView) connected() bool {
	return ep.Live && !ep.Offline && ep.Phase == client.PhaseConnected
}

func (v *View) projectDisplay() {
	d := &v.display
	d.endpoints = make(map[client.EndpointID]int, len(v.endpoints))
	d.listed = make(map[ThreadKey]int)
	d.rows = make(map[client.EndpointID][]ThreadSummary, len(v.endpoints))
	d.incomplete = len(v.endpoints) == 0
	for i, ep := range v.endpoints {
		d.endpoints[ep.ID] = i
		lane := v.lanes[ep.ID]
		if !ep.connected() || !lane.complete() {
			d.incomplete = true
		}
	}
	for id, lane := range v.lanes {
		for j, row := range lane.Rows {
			d.listed[ThreadKey{Endpoint: id, Thread: row.ID}] = j
		}
	}
	v.navigationRows()
	v.orderWaiting()
}

func (v *View) navigationRows() {
	d := &v.display
	for _, key := range v.order {
		if _, listed := d.listed[key]; listed {
			continue
		}
		row := v.threads[key].Thread
		row.ID = key.Thread
		if ep, ok := v.Endpoint(key.Endpoint); ok && ep.connected() && !v.current(v.threads[key]) {
			row.Status = ThreadStatus{}
			row.ParentThreadID = ""
		}
		d.rows[key.Endpoint] = append(d.rows[key.Endpoint], row)
	}
	for id, lane := range v.lanes {
		d.rows[id] = v.mergeLane(id, d.rows[id], lane.Rows)
	}
}

func (v *View) mergeLane(id client.EndpointID, open, listed []ThreadSummary) []ThreadSummary {
	rows := open
	copied := len(rows) != 0
	if copied {
		rows = append(rows, listed...)
	} else {
		rows = listed
	}
	ep, _ := v.Endpoint(id)
	for i, row := range listed {
		live := v.threads[ThreadKey{Endpoint: id, Thread: row.ID}]
		if live == nil || live.Thread.ID == "" || ep.connected() && !v.current(live) {
			continue
		}
		if !copied {
			rows = slices.Clone(listed)
			copied = true
		}
		rows[len(open)+i] = mergeSummary(row, live.Thread)
	}
	return rows
}

func mergeSummary(listed, live ThreadSummary) ThreadSummary {
	listed.ParentThreadID = cmp.Or(live.ParentThreadID, listed.ParentThreadID)
	listed.Name = cmp.Or(live.Name, listed.Name)
	listed.Preview = cmp.Or(listed.Preview, live.Preview)
	listed.Model = cmp.Or(live.Model, listed.Model)
	listed.Cwd = cmp.Or(live.Cwd, listed.Cwd)
	listed.UpdatedAt = max(listed.UpdatedAt, live.UpdatedAt)
	if live.Status.Type != "" {
		listed.Status = live.Status
	}
	return listed
}
