//go:build gui

package shell

import (
	"cmp"
	"fmt"
	"image"
	"maps"
	"slices"
	"time"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	noticeLimit       = 5
	noticeAutoDismiss = 4 * time.Second
	errorsLabel       = "Errors"
	statusLabel       = "Status"
	openThreadAct     = "Open thread"
)

type noticeAction uint8

const (
	actDismiss noticeAction = iota
	actRetry
	actReconnect
	actCheck
	actRestore
	actOpen
	actReread
	actionCount
)

var actionLabels = [actionCount]string{
	actDismiss:   "Dismiss",
	actRetry:     "Retry",
	actReconnect: "Reconnect",
	actCheck:     "Check",
	actRestore:   "Restore message",
	actOpen:      openThreadAct,
	actReread:    retryLabel,
}

type noticeEntry struct {
	id       string
	text     string
	failure  bool
	actions  []noticeAction
	notice   uint64
	op       string
	endpoint client.EndpointID
	thread   state.ThreadKey
	reread   state.Intent
	local    uint64
}

type localNotice struct {
	id      uint64
	text    string
	failure bool
	expires time.Time
}

type noticeStack struct {
	locals    []localNotice
	serial    uint64
	dismissed map[string]bool
	clicks    map[string]*[actionCount]widget.Clickable
	announced map[string]bool
	arrived   map[string]uint64
	entries   []noticeEntry
}

func newNoticeStack() noticeStack {
	return noticeStack{
		dismissed: map[string]bool{},
		clicks:    map[string]*[actionCount]widget.Clickable{},
		announced: map[string]bool{},
		arrived:   map[string]uint64{},
	}
}

func (n *noticeStack) local(text string, tone state.NoticeTone) {
	n.addLocal(text, tone == state.NoticeError, time.Time{})
}

func (n *noticeStack) transient(text string, now time.Time) {
	expires := time.Time{}
	if !now.IsZero() {
		expires = now.Add(noticeAutoDismiss)
	}
	n.addLocal(text, false, expires)
}

func (n *noticeStack) addLocal(text string, failure bool, expires time.Time) {
	n.serial++
	n.locals = slices.DeleteFunc(n.locals, func(l localNotice) bool { return l.text == text })
	n.locals = append(n.locals, localNotice{id: n.serial, text: text, failure: failure, expires: expires})
	if over := len(n.locals) - noticeLimit; over > 0 {
		n.locals = slices.Delete(n.locals, 0, over)
	}
}

func (n *noticeStack) prune(now time.Time, s *Shell, v *state.View) {
	emptyStale := v.Incomplete() || len(v.WaitingFamilies()) != 0
	if emptyStale && s.channels.status == noWaitingText {
		s.channels.status = ""
	}
	n.locals = slices.DeleteFunc(n.locals, func(l localNotice) bool {
		return emptyStale && l.text == noWaitingText || !l.expires.IsZero() && !now.Before(l.expires)
	})
}

func (n *noticeStack) nextExpiry() time.Time {
	var soonest time.Time
	for _, l := range n.locals {
		if !l.expires.IsZero() && (soonest.IsZero() || l.expires.Before(soonest)) {
			soonest = l.expires
		}
	}
	return soonest
}

func (s *Shell) buildNotices(f frame) []noticeEntry {
	var out []noticeEntry
	out = append(out, waitingEntry(s, f)...)
	out = append(out, s.openFailureEntry(f)...)
	out = append(out, s.olderFailureEntry(f)...)
	out = append(out, connectionEntries(f.view, s.notices.dismissed)...)
	out = append(out, mutationEntries(f.view, s.window)...)
	for _, n := range f.view.Notices() {
		out = append(out, noticeEntry{id: fmt.Sprintf("notice:%d", n.ID), text: n.Text, failure: n.Tone == state.NoticeError, actions: []noticeAction{actDismiss}, notice: n.ID})
	}
	for _, l := range s.notices.locals {
		out = append(out, noticeEntry{id: fmt.Sprintf("local:%d", l.id), text: l.text, failure: l.failure, actions: []noticeAction{actDismiss}, local: l.id})
	}
	out = boundNotices(s.notices.byArrival(out))
	for i := range out {
		out[i].text = textinput.Escaped(out[i].text)
	}
	return out
}

func (n *noticeStack) byArrival(entries []noticeEntry) []noticeEntry {
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		present[e.id] = true
		if _, ok := n.arrived[e.id]; !ok {
			n.serial++
			n.arrived[e.id] = n.serial
		}
	}
	maps.DeleteFunc(n.arrived, func(id string, _ uint64) bool { return !present[id] })
	slices.SortStableFunc(entries, func(a, b noticeEntry) int { return cmp.Compare(n.arrived[a.id], n.arrived[b.id]) })
	return entries
}

func boundNotices(entries []noticeEntry) []noticeEntry {
	var kept []noticeEntry
	for i, e := range entries {
		later := slices.ContainsFunc(entries[i+1:], func(o noticeEntry) bool { return o.text == e.text })
		if !later {
			kept = append(kept, e)
		}
	}
	if over := len(kept) - noticeLimit; over > 0 {
		kept = kept[over:]
	}
	return kept
}

func waitingEntry(s *Shell, f frame) []noticeEntry {
	families := f.view.WaitingFamilies()
	var first *state.WaitingFamily
	count := 0
	for i := range families {
		family := &families[i]
		if family.Head == nil {
			break
		}
		if f.view.InBranch(s.open, family.Head.Key.Thread) || family.Head.Answered || !family.Head.Actionable {
			continue
		}
		if first == nil {
			first = family
		}
		count += family.ActionableCount
	}
	if first == nil {
		return nil
	}
	ep, _ := f.view.Endpoint(first.Target.Endpoint)
	where := threadName(f.view, first.Target) + " on " + cmp.Or(ep.Label, string(ep.ID))
	text := fmt.Sprintf("%s waiting on another thread: %s.", requestPhrase(count), where)
	head := first.Head
	id := fmt.Sprintf("waiting:%q:%q:%d:%q:%q:%d", first.Target.Endpoint, first.Target.Thread,
		head.Link.Generation, head.Key.Thread.Thread, head.Key.Request, head.Arrival)
	return []noticeEntry{{id: id, text: text, actions: []noticeAction{actOpen}, thread: first.Target}}
}

func (s *Shell) openFailureEntry(f frame) []noticeEntry {
	if !stalled(f.open) {
		return nil
	}
	retry := choose(f.endpoint.Phase == client.PhaseConnected, actReread, actReconnect)
	return []noticeEntry{{id: "open:" + string(s.open.Endpoint) + ":" + s.open.Thread, text: s.openFailure(f, f.open), failure: true, actions: []noticeAction{retry}, endpoint: s.open.Endpoint, thread: s.open, reread: state.Refresh{Thread: s.open}}}
}

func (s *Shell) olderFailureEntry(f frame) []noticeEntry {
	if f.open == nil || f.open.OlderErr == nil || stalled(f.open) {
		return nil
	}
	retry := choose(f.endpoint.Phase == client.PhaseConnected, actReread, actReconnect)
	text := fmt.Sprintf("Could not load older history of %s on %s: %v", s.openTitle(f), cmp.Or(f.endpoint.Label, string(s.open.Endpoint)), f.open.OlderErr)
	return []noticeEntry{{id: "older:" + string(s.open.Endpoint) + ":" + s.open.Thread, text: text, failure: true, actions: []noticeAction{retry}, endpoint: s.open.Endpoint, thread: s.open, reread: state.LoadOlder{Thread: s.open}}}
}

func requestPhrase(n int) string {
	if n == 1 {
		return "1 request"
	}
	return fmt.Sprintf("%d requests", n)
}

func connectionEntries(v *state.View, dismissed map[string]bool) []noticeEntry {
	var out []noticeEntry
	for _, ep := range v.Endpoints() {
		text, ok := connectionText(ep)
		id := fmt.Sprintf("connection:%s:%d:%d", ep.ID, ep.Link.Generation, ep.Phase)
		if !ok || dismissed[id] {
			continue
		}
		e := noticeEntry{id: id, text: text, failure: true, endpoint: ep.ID}
		if reconnectable(ep.Phase) {
			e.actions = append(e.actions, actReconnect)
		}
		e.actions = append(e.actions, actDismiss)
		out = append(out, e)
	}
	return out
}

func connectionText(ep state.EndpointView) (string, bool) {
	label := cmp.Or(ep.Label, string(ep.ID))
	cause := "no cause was reported"
	if ep.Err != nil {
		cause = ep.Err.Error()
	}
	switch ep.Phase {
	case client.PhaseOffline:
		return label + " is offline after its reconnect attempts. Reconnect to load its threads and send to it.", true
	case client.PhaseFailed:
		return "Could not connect to " + label + ": " + cause, true
	case client.PhaseIncompatible:
		return label + " cannot serve this desktop: " + cause, true
	case client.PhaseIdle, client.PhaseConnecting, client.PhaseConnected, client.PhaseReconnecting:
		return "", false
	}
	return "", false
}

var mutationActions = map[string]string{
	"turn/start":     "send the message",
	"turn/steer":     "steer the turn",
	"turn/interrupt": "interrupt the turn",
}

func mutationEntries(v *state.View, window state.WindowID) []noticeEntry {
	var out []noticeEntry
	for _, mu := range v.Mutations() {
		if mu.Key.Window != window {
			continue
		}
		ep, _ := endpointOf(v, mu.Key.Endpoint)
		if e, ok := mutationEntry(mu, ep); ok {
			out = append(out, e)
		}
	}
	return out
}

func mutationEntry(mu state.MutationView, ep state.EndpointView) (noticeEntry, bool) {
	action := cmp.Or(mutationActions[mu.Method], mu.Method)
	label := cmp.Or(ep.Label, string(ep.ID))
	live := ep.Phase == client.PhaseConnected
	e := noticeEntry{id: "op:" + mu.OperationID, op: mu.OperationID, endpoint: mu.Key.Endpoint, failure: true}
	switch mu.State {
	case state.MutationFailed:
		if mu.Method == "turn/interrupt" {
			e.text = fmt.Sprintf("Interrupt failed: %v", mu.Err)
		} else {
			e.text = fmt.Sprintf("Could not %s on %s: %v", action, label, mu.Err)
		}
		e.actions = append(e.actions, choose(live, actRetry, actReconnect))
	case state.MutationUnknown:
		e.text, e.actions = unknownEntry(mu, action, label, live)
	case state.MutationReconciling:
		e.text, e.failure = fmt.Sprintf("Checking whether %s reached %s…", action, label), false
		return e, true
	case state.MutationWaiting:
		if live {
			return e, false
		}
		e.text, e.failure = fmt.Sprintf("Waiting for %s to connect to %s.", label, action), false
		e.actions = append(e.actions, actReconnect)
	case state.MutationDispatched:
		return e, false
	default:
		return e, false
	}
	e.actions = appendRestoreAction(e.actions, mu)
	e.actions = append(e.actions, actDismiss)
	return e, true
}

func appendRestoreAction(actions []noticeAction, mu state.MutationView) []noticeAction {
	if mu.State != state.MutationUnknown && (mu.Payload.Text != "" || len(mu.Payload.Attachments) > 0) {
		return append(actions, actRestore)
	}
	return actions
}

func unknownEntry(mu state.MutationView, action, label string, live bool) (string, []noticeAction) {
	text := fmt.Sprintf("%s lost the connection before confirming whether it could %s.", label, action)
	if !mu.Receipt {
		return text + " Check the thread before sending it again.", nil
	}
	return text + " Check its receipt before sending again.", []noticeAction{choose(live, actCheck, actReconnect)}
}

func choose(cond bool, yes, no noticeAction) noticeAction {
	if cond {
		return yes
	}
	return no
}

func (n *noticeStack) controls(id string) *[actionCount]widget.Clickable {
	c, ok := n.clicks[id]
	if !ok {
		c = new([actionCount]widget.Clickable)
		n.clicks[id] = c
	}
	return c
}

func (n *noticeStack) update(gtx layout.Context, s *Shell, f frame) {
	n.prune(gtx.Now, s, f.view)
	n.entries = s.buildNotices(f)
	live := map[string]bool{}
	for _, e := range n.entries {
		live[e.id] = true
		live[e.id+"\x00"+e.text] = true
		c := n.controls(e.id)
		for _, a := range e.actions {
			if c[a].Clicked(gtx) {
				s.act(e, a)
			}
		}
		n.announce(s, e)
	}
	n.retireControls(gtx, live)
	for id := range n.announced {
		if !live[id] {
			delete(n.announced, id)
		}
	}
}

func (n *noticeStack) retireControls(gtx layout.Context, live map[string]bool) {
	for id, buttons := range n.clicks {
		if live[id] {
			continue
		}
		if open := &buttons[actOpen]; open.Clicked(gtx) || open.Pressed() {
			n.transient(waitingMovedText, gtx.Now)
			gtx.Execute(op.InvalidateCmd{})
		}
		delete(n.clicks, id)
	}
}

func (n *noticeStack) announce(s *Shell, e noticeEntry) {
	key := e.id + "\x00" + e.text
	if n.announced[key] {
		return
	}
	n.announced[key] = true
	kind := platform.AnnounceProgress
	switch {
	case e.failure:
		kind = platform.AnnounceFailure
	case slices.Contains(e.actions, actOpen):
		kind = platform.AnnounceDecision
	}
	s.announce(platform.Announcement{Kind: kind, Text: e.text})
}

func (s *Shell) act(e noticeEntry, a noticeAction) {
	switch a {
	case actRetry:
		s.submit(state.Retry{OperationID: e.op})
	case actReread:
		s.submit(e.reread)
	case actReconnect:
		s.submit(state.Connect{Endpoint: e.endpoint})
	case actCheck:
		s.submit(state.Check{OperationID: e.op})
	case actRestore:
		s.submit(state.Restore{OperationID: e.op})
		s.focus.request(s.restoreTarget())
	case actOpen:
		s.navigate(e.thread, false)
	case actDismiss:
		s.dismiss(e)
	case actionCount:
		return
	}
}

func (s *Shell) dismiss(e noticeEntry) {
	switch {
	case e.notice != 0:
		s.submit(state.DismissNotice{ID: e.notice})
	case e.op != "":
		s.submit(state.Dismiss{OperationID: e.op})
	case e.local != 0:
		s.notices.locals = slices.DeleteFunc(s.notices.locals, func(l localNotice) bool { return l.id == e.local })
	default:
		s.notices.dismissed[e.id] = true
	}
	s.focus.request(s.restoreTarget())
}

func (n *noticeStack) layout(gtx layout.Context, s *Shell, f frame) layout.Dimensions {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return n.channel(gtx, s, f, true) }),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions { return n.channel(gtx, s, f, false) }),
	)
}

func (n *noticeStack) channel(gtx layout.Context, s *Shell, f frame, failures bool) layout.Dimensions {
	label, latest := statusLabel, s.channels.status
	if failures {
		label, latest = errorsLabel, s.channels.alert
	}
	if latest != "" {
		label += ": " + latest
	}
	gtx.Constraints.Min = image.Pt(gtx.Constraints.Max.X, 0)
	return labelled(gtx, label, func(gtx layout.Context) layout.Dimensions {
		var children []layout.FlexChild
		for _, e := range n.entries {
			if e.failure == failures {
				children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions { return n.row(gtx, s, f, e) }))
			}
		}
		dims := layout.Flex{Axis: layout.Vertical}.Layout(gtx, children...)
		dims.Size = image.Pt(gtx.Constraints.Max.X, max(dims.Size.Y, 1))
		return dims
	})
}

func (n *noticeStack) row(gtx layout.Context, s *Shell, f frame, e noticeEntry) layout.Dimensions {
	p := f.palette
	st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Text}
	edge := p.Line
	if e.failure {
		st.Color = p.FailedText
		edge = p.FailedText
	}
	c := n.controls(e.id)
	items := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Max.X = min(gtx.Constraints.Max.X, chrome.Dp(gtx, theme.TranscriptMaxWidth))
		return chrome.DrawText(gtx, s.shaper, st, e.text)
	}}
	for _, a := range e.actions {
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return s.control(gtx, p, button{click: &c[a], label: actionLabels[a]})
		})
	}
	outer := layout.Inset{Bottom: logical(theme.Space2)}
	return outer.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			pad := layout.Inset{Top: logical(theme.Space2), Bottom: logical(theme.Space2), Left: logical(theme.Space3), Right: logical(theme.Space3)}
			return pad.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return wrapRow(gtx, theme.Space3, items...)
			})
		})
		size := image.Pt(gtx.Constraints.Max.X, dims.Size.Y)
		box := image.Rectangle{Max: size}
		radius := chrome.Dp(gtx, theme.RadiusControl)
		chrome.FillRRect(gtx, p.Surface, box, radius)
		chrome.StrokeRRect(gtx, edge, box, radius, chrome.Dp(gtx, theme.BorderWidth))
		call.Add(gtx.Ops)
		return layout.Dimensions{Size: size}
	})
}
