//go:build gui

package decision

import (
	"cmp"
	"slices"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type pending struct {
	view     *state.RequestView
	owner    *state.ThreadView
	link     client.Link
	child    string
	endpoint string
	deadline time.Time
	offer    *details
}

type scene struct {
	queue    []pending
	unknown  []pending
	resolved []state.ResolvedRequest
	covered  map[state.ThreadKey]bool
	offline  client.EndpointID
	link     client.Link
}

func sceneOf(v *state.View, open state.ThreadKey) scene {
	if v == nil {
		return scene{}
	}
	sc := scene{covered: map[state.ThreadKey]bool{}}
	if tv, ok := v.Thread(open); ok && tv.Offline {
		sc.offline = open.Endpoint
	}
	for _, key := range v.Threads() {
		sc.cover(v, open, key)
	}
	ep, _ := v.Endpoint(open.Endpoint)
	sc.link = ep.Link
	label := cmp.Or(ep.Label, string(open.Endpoint))
	for _, d := range v.PendingDecisions() {
		if !v.InBranch(open, d.Key.Thread) {
			continue
		}
		owner, _ := v.CurrentThread(d.Key.Thread)
		sc.place(d, open, owner, label)
	}
	return sc
}

func (sc *scene) cover(v *state.View, open, key state.ThreadKey) {
	if key.Endpoint != open.Endpoint {
		return
	}
	holder, ok := v.CurrentThread(key)
	if !ok {
		return
	}
	if v.InBranch(open, key) {
		sc.covered[key] = true
	}
	for _, child := range holder.Children {
		if _, present := v.Thread(child.Thread); !present && v.InBranch(open, child.Thread) {
			sc.covered[child.Thread] = true
		}
	}
	for _, r := range holder.Resolved {
		if v.InBranch(open, r.Key.Thread) {
			sc.resolved = append(sc.resolved, r)
		}
	}
}

func (sc *scene) place(d state.Decision, open state.ThreadKey, owner *state.ThreadView, label string) {
	p := pending{view: d.RequestView, owner: owner, link: d.Link, endpoint: label}
	if d.Key.Thread != open {
		p.child = d.Key.Thread.Thread
		if owner != nil {
			p.child = cmp.Or(owner.Thread.Name, p.child)
		}
	}
	if state.RequestWait(d.Method) == state.NoWait {
		sc.unknown = append(sc.unknown, p)
		return
	}
	sc.queue = append(sc.queue, p)
}

func (sc scene) resolution(key state.RequestKey) (state.ResolvedRequest, bool) {
	for i := len(sc.resolved) - 1; i >= 0; i-- {
		if sc.resolved[i].Key == key {
			return sc.resolved[i], true
		}
	}
	return state.ResolvedRequest{}, false
}

func (sc scene) finished(key state.RequestKey, link client.Link) (state.ResolvedRequest, bool) {
	if link != sc.link || sc.queued(key) {
		return state.ResolvedRequest{}, false
	}
	return sc.resolution(key)
}

func (sc scene) queued(key state.RequestKey) bool {
	return slices.ContainsFunc(sc.queue, func(p pending) bool { return p.view.Key == key })
}
