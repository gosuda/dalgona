package state

import (
	"cmp"
	"slices"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func (v *View) orderWaiting() {
	d := &v.display
	d.branches = indexBranches(v.parents())
	d.childWait = make(map[ThreadKey]WaitReason)
	d.pending = v.currentDecisions()
	groups := make(map[ThreadKey]int)
	for i := range d.pending {
		v.placeDecision(groups, &d.pending[i])
	}
	for _, ep := range v.endpoints {
		if !ep.connected() {
			continue
		}
		for _, row := range d.rows[ep.ID] {
			v.placeSummary(groups, ep.ID, row)
		}
	}
}

func (v *View) parents() map[ThreadKey]ThreadKey {
	parents := make(map[ThreadKey]ThreadKey)
	for _, ep := range v.endpoints {
		for _, row := range v.Navigation(ep.ID) {
			if parent := row.ParentThreadID; parent != "" && parent != row.ID {
				parents[ThreadKey{Endpoint: ep.ID, Thread: row.ID}] = ThreadKey{Endpoint: ep.ID, Thread: parent}
			}
		}
	}
	for _, key := range v.order {
		t := v.threads[key]
		if !v.current(t) {
			continue
		}
		for _, child := range t.Children {
			addParent(parents, child.Thread, key)
		}
		for _, request := range t.Requests {
			addParent(parents, request.Key.Thread, key)
		}
	}
	return parents
}

func addParent(parents map[ThreadKey]ThreadKey, child, parent ThreadKey) {
	if child.Endpoint == parent.Endpoint && child.Thread != "" && child != parent && parents[child].Thread == "" {
		parents[child] = parent
	}
}

type branch struct {
	root   ThreadKey
	parent ThreadKey
	start  int
	end    int
}

func indexBranches(parents map[ThreadKey]ThreadKey) map[ThreadKey]branch {
	roots := familyRoots(parents)
	children := make(map[ThreadKey][]ThreadKey)
	for child, parent := range parents {
		if roots[child] != child {
			children[parent] = append(children[parent], child)
		}
	}
	index := make(map[ThreadKey]branch, len(parents))
	for _, root := range roots {
		if _, done := index[root]; !done {
			numberBranch(root, parents, children, index)
		}
	}
	return index
}

func numberBranch(root ThreadKey, parents map[ThreadKey]ThreadKey, children map[ThreadKey][]ThreadKey, index map[ThreadKey]branch) {
	key := root
	for {
		node, visited := index[key]
		if !visited {
			node = branch{root: root, parent: parents[key], start: len(index)}
			index[key] = node
		}
		if left := children[key]; len(left) != 0 {
			children[key] = left[1:]
			key = left[0]
			continue
		}
		node.end = len(index)
		index[key] = node
		if key == root {
			return
		}
		key = parents[key]
	}
}

func familyRoots(parents map[ThreadKey]ThreadKey) map[ThreadKey]ThreadKey {
	roots := make(map[ThreadKey]ThreadKey, len(parents))
	var path []ThreadKey
	for child := range parents {
		path = path[:0]
		var key ThreadKey
		key, path = followParents(child, parents, roots, path)
		for _, member := range path {
			roots[member] = cmp.Or(roots[member], key)
		}
	}
	return roots
}

func followParents(key ThreadKey, parents, roots map[ThreadKey]ThreadKey, path []ThreadKey) (ThreadKey, []ThreadKey) {
	for parents[key].Thread != "" {
		if root, seen := roots[key]; seen {
			if root.Thread == "" {
				separateCycle(key, parents, roots)
				return key, path
			}
			return root, path
		}
		roots[key] = ThreadKey{}
		path = append(path, key)
		key = parents[key]
	}
	return key, path
}

func separateCycle(first ThreadKey, parents, roots map[ThreadKey]ThreadKey) {
	key := first
	for {
		roots[key] = key
		key = parents[key]
		if key == first {
			return
		}
	}
}

func (v *View) current(t *ThreadView) bool {
	if t == nil || !t.Live || t.Offline || t.Link.Endpoint != t.Key.Endpoint {
		return false
	}
	ep, ok := v.Endpoint(t.Key.Endpoint)
	return ok && ep.connected() && ep.Link == t.Link
}

func (v *View) currentDecisions() []Decision {
	var out []Decision
	seen := make(map[RequestKey]int)
	for _, key := range v.order {
		t := v.threads[key]
		if len(t.Requests) == 0 || !v.current(t) {
			continue
		}
		for i := range t.Requests {
			r := &t.Requests[i]
			if r.Key.Thread.Endpoint != key.Endpoint || r.Key.Thread.Thread == "" || r.Key.Request == "" {
				continue
			}
			d := Decision{RequestView: r, Link: t.Link, Holder: key, Root: v.Family(r.Key.Thread)}
			out = recordDecision(out, seen, d)
		}
	}
	slices.SortStableFunc(out, func(a, b Decision) int { return cmp.Compare(a.Arrival, b.Arrival) })
	return out
}

func recordDecision(out []Decision, seen map[RequestKey]int, d Decision) []Decision {
	at, present := seen[d.Key]
	if !present {
		seen[d.Key] = len(out)
		return append(out, d)
	}
	if d.precedes(out[at]) {
		out[at] = d
	}
	return out
}

func (d Decision) precedes(old Decision) bool {
	switch {
	case d.Arrival != old.Arrival:
		return d.Arrival < old.Arrival
	case d.corrected() != old.corrected():
		return d.corrected()
	case d.Answered != old.Answered:
		return d.Answered
	default:
		return d.Holder == d.Key.Thread
	}
}

func (d Decision) corrected() bool {
	return d.Warning != nil && d.Actionable && !d.Answered
}

func (v *View) placeDecision(groups map[ThreadKey]int, d *Decision) {
	why := RequestWait(d.Method)
	if why == NoWait {
		v.display.incomplete = true
		return
	}
	v.display.known++
	if !d.Answered {
		v.markParents(d.Key.Thread, why)
	}
	i, known := groups[d.Root]
	if !known {
		target := d.Holder
		if v.current(v.threads[d.Root]) {
			target = d.Root
		}
		i = len(v.display.waiting)
		groups[d.Root] = i
		v.display.waiting = append(v.display.waiting, WaitingFamily{Root: d.Root, Target: target, Head: d})
	}
	v.display.waiting[i].include(d)
}

func (family *WaitingFamily) include(d *Decision) {
	family.Count++
	if family.Head.Answered && d.Actionable {
		blocked := *d.RequestView
		blocked.Actionable = false
		d.RequestView = &blocked
	}
	if d.Actionable && !d.Answered {
		family.ActionableCount++
	}
}

func (v *View) placeSummary(groups map[ThreadKey]int, id client.EndpointID, row ThreadSummary) {
	if row.Status.Type != "active" || row.Status.Wait == NoWait {
		return
	}
	key := ThreadKey{Endpoint: id, Thread: row.ID}
	root := v.Family(key)
	v.markParents(key, row.Status.Wait)
	if _, known := groups[root]; known {
		return
	}
	groups[root] = len(v.display.waiting)
	v.display.incomplete = true
	v.display.waiting = append(v.display.waiting, WaitingFamily{Root: root, Target: key})
}

func (v *View) markParents(source ThreadKey, reason WaitReason) {
	for key := v.Parent(source); key.Thread != ""; key = v.Parent(key) {
		if v.display.childWait[key] != NoWait {
			return
		}
		v.display.childWait[key] = reason
	}
}
