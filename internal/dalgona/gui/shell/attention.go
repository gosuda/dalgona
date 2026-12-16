//go:build gui

package shell

import (
	"cmp"
	"context"
	"strings"
	"sync"

	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	tagSeparator = "\x1f"
	sendQueue    = 16
)

type Notifier interface {
	Permission() platform.NotificationPermission
	Request(ctx context.Context) (platform.NotificationPermission, error)
	Refresh(ctx context.Context) (platform.NotificationPermission, error)
	Send(ctx context.Context, n platform.Notification) error
	OpenSettings() error
}

type attentionJob struct {
	request  bool
	settings bool
	refresh  bool
	note     platform.Notification
}

type Attention struct {
	notifier   Notifier
	saved      func(bool)
	wake       func()
	jobs       chan attentionJob
	mu         sync.Mutex
	enabled    bool
	permission platform.NotificationPermission
	requesting bool
	refreshing bool
	problem    string

	observing sync.Mutex
	seen      map[attentionEvent]bool
	running   map[attentionTurn]bool
	requests  map[state.RequestKey]noticedRequest
}
type NotificationRow struct {
	attention *Attention
	allow     widget.Clickable
	toggle    widget.Clickable
	settings  widget.Clickable
}

func NewAttention(n Notifier, enabled bool, saved func(bool), wake func()) *Attention {
	a := &Attention{
		notifier: n, saved: saved, wake: wake, enabled: enabled, jobs: make(chan attentionJob, sendQueue),
		seen: make(map[attentionEvent]bool), running: make(map[attentionTurn]bool),
		requests: make(map[state.RequestKey]noticedRequest),
	}
	a.permission = platform.PermissionUnavailable
	if n != nil {
		a.permission = n.Permission()
	}
	return a
}

func ParseTag(tag string) (state.ThreadKey, bool) {
	endpoint, thread, ok := strings.Cut(tag, tagSeparator)
	if !ok || endpoint == "" || thread == "" {
		return state.ThreadKey{}, false
	}
	return state.ThreadKey{Endpoint: client.EndpointID(endpoint), Thread: thread}, true
}

func notificationTag(key state.ThreadKey) string {
	return string(key.Endpoint) + tagSeparator + key.Thread
}

func (a *Attention) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.jobs:
			a.perform(ctx, job)
		}
	}
}

func (a *Attention) perform(ctx context.Context, job attentionJob) {
	var err error
	switch {
	case job.request:
		var granted platform.NotificationPermission
		granted, err = a.notifier.Request(ctx)
		a.mu.Lock()
		a.permission, a.requesting = granted, false
		a.enabled = err == nil && granted == platform.PermissionGranted
		enabled := a.enabled
		a.mu.Unlock()
		if a.saved != nil {
			a.saved(enabled)
		}
	case job.refresh:
		var now platform.NotificationPermission
		now, err = a.notifier.Refresh(ctx)
		a.mu.Lock()
		a.permission, a.refreshing = now, false
		a.mu.Unlock()
	case job.settings:
		err = a.notifier.OpenSettings()
	default:
		err = a.notifier.Send(ctx, job.note)
	}
	a.mu.Lock()
	a.problem = ""
	if err != nil {
		a.problem = err.Error()
	}
	a.mu.Unlock()
	if a.wake != nil {
		a.wake()
	}
}

func (a *Attention) Refresh() {
	if a.notifier == nil {
		return
	}
	a.mu.Lock()
	if a.refreshing {
		a.mu.Unlock()
		return
	}
	a.refreshing = true
	a.mu.Unlock()
	if !a.queue(attentionJob{refresh: true}) {
		a.mu.Lock()
		a.refreshing = false
		a.mu.Unlock()
	}
}

func (a *Attention) queue(job attentionJob) bool {
	select {
	case a.jobs <- job:
		return true
	default:
		return false
	}
}

type attentionTurn struct {
	thread state.ThreadKey
	id     string
}

type attentionEvent struct {
	turn attentionTurn
	kind platform.TurnEvent
}

type noticedRequest struct {
	arrival uint64
	holder  state.ThreadKey
	sentOn  client.Link
	current bool
}

var outcomeEvents = map[string]platform.TurnEvent{
	"completed":   platform.TurnCompleted,
	"failed":      platform.TurnFailed,
	"interrupted": platform.TurnInterrupted,
}

func (a *Attention) Observe(v *state.View, visible func(state.ThreadKey) bool) {
	a.observing.Lock()
	defer a.observing.Unlock()
	a.markPendingRequests(v)
	families := v.WaitingFamilies()
	for i := range families {
		d := families[i].Head
		if !a.waitingNoticeDue(d) {
			continue
		}
		if a.notify(v, platform.TurnWaiting, d.Key.Thread, requestVisible(v, d.Key.Thread, visible)) {
			a.requests[d.Key] = noticedRequest{arrival: d.Arrival, holder: d.Holder, current: true}
		}
	}
	for _, key := range v.Threads() {
		if tv, ok := v.Thread(key); ok {
			a.observeTurns(v, tv, visible)
		}
	}
	a.prune(v)
}

func (a *Attention) waitingNoticeDue(d *state.Decision) bool {
	if d == nil || d.Answered || d.Loading || !d.Actionable {
		return false
	}
	previous := a.requests[d.Key]
	if !previous.current {
		return true
	}
	return previous.sentOn == d.Link && d.Warning != nil && (d.Warning.Field != "" || d.Warning.Reason != "")
}

func (a *Attention) markPendingRequests(v *state.View) {
	pending := v.PendingDecisions()
	for i := range pending {
		d := &pending[i]
		previous, seen := a.requests[d.Key]
		if !seen {
			continue
		}
		if previous.arrival != d.Arrival {
			delete(a.requests, d.Key)
			continue
		}
		if d.Answered {
			previous.sentOn = d.Link
		}
		previous.holder, previous.current = d.Holder, true
		a.requests[d.Key] = previous
	}
}

func requestVisible(v *state.View, source state.ThreadKey, visible func(state.ThreadKey) bool) bool {
	if visible == nil {
		return false
	}
	for key := source; key.Thread != ""; key = v.Parent(key) {
		if visible(key) {
			return true
		}
	}
	return false
}

func (a *Attention) observeTurns(v *state.View, tv *state.ThreadView, visible func(state.ThreadKey) bool) {
	for _, t := range tv.Turns {
		turn := attentionTurn{thread: tv.Key, id: t.ID}
		if t.Status == "inProgress" {
			a.running[turn] = true
			continue
		}
		kind, done := outcomeEvents[t.Status]
		ev := attentionEvent{turn: turn, kind: kind}
		if !done || !a.running[turn] || a.seen[ev] {
			continue
		}
		if a.notify(v, kind, tv.Key, visible != nil && visible(tv.Key)) {
			a.seen[ev] = true
			delete(a.running, turn)
		}
	}
}

func (a *Attention) prune(v *state.View) {
	for ev := range a.seen {
		if _, open := v.Thread(ev.turn.thread); !open {
			delete(a.seen, ev)
		}
	}
	for turn := range a.running {
		if _, open := v.Thread(turn.thread); !open {
			delete(a.running, turn)
		}
	}
	for key, r := range a.requests {
		if r.current {
			r.current = false
			a.requests[key] = r
		} else if !awaitingProjection(v, r.holder) && !awaitingProjection(v, key.Thread) {
			delete(a.requests, key)
		}
	}
}

func awaitingProjection(v *state.View, key state.ThreadKey) bool {
	if tv, current := v.CurrentThread(key); current {
		return tv.Opening
	}
	_, open := v.Thread(key)
	_, known := v.Endpoint(key.Endpoint)
	return open && known
}

func (a *Attention) notify(v *state.View, kind platform.TurnEvent, key state.ThreadKey, visible bool) bool {
	a.mu.Lock()
	st := platform.NotificationState{Permission: a.permission, Enabled: a.enabled, Focused: visible}
	a.mu.Unlock()
	var name string
	if kind == platform.TurnWaiting {
		if listed, ok := v.Summary(key); ok {
			name = listed.Name
		} else if tv, ok := v.CurrentThread(key); ok {
			name = tv.Thread.Name
		}
	} else if tv, ok := v.Thread(key); ok {
		name = tv.Thread.Name
	}
	ep, _ := v.Endpoint(key.Endpoint)
	body := cmp.Or(name, "Untitled thread") + " · " + cmp.Or(ep.Label, string(key.Endpoint))
	n, ok := st.Notice(kind, notificationTag(key), body)
	return !ok || a.queue(attentionJob{note: n})
}

type rowAction uint8

const (
	noAction rowAction = iota
	allowAction
	settingsAction
	toggleAction
)

type attentionRow struct {
	text    string
	action  rowAction
	label   string
	busy    bool
	problem string
}

func (a *Attention) row() attentionRow {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := attentionRow{busy: a.requesting, problem: a.problem}
	switch {
	case a.notifier == nil || a.permission == platform.PermissionUnavailable:
		r.text = "Desktop notifications are unavailable on this system"
	case a.permission == platform.PermissionDenied:
		r.text, r.action, r.label = "Desktop notifications are blocked in system settings", settingsAction, "Open settings"
	case a.permission == platform.PermissionGranted && a.enabled:
		r.text, r.action, r.label = "Desktop notifications are on", toggleAction, "Turn off"
	case a.permission == platform.PermissionGranted:
		r.text, r.action, r.label = "Desktop notifications are off", toggleAction, "Turn on"
	default:
		r.text, r.action, r.label = "Desktop notifications are off", allowAction, "Allow desktop notifications"
	}
	return r
}

func (a *Attention) requestPermission() {
	a.mu.Lock()
	start := !a.requesting && a.permission == platform.PermissionUndecided
	a.requesting = start
	a.mu.Unlock()
	if start && !a.queue(attentionJob{request: true}) {
		a.mu.Lock()
		a.requesting = false
		a.mu.Unlock()
	}
}

func (a *Attention) flip() {
	a.mu.Lock()
	a.enabled = !a.enabled
	enabled := a.enabled
	a.mu.Unlock()
	if a.saved != nil {
		a.saved(enabled)
	}
}

func (a *Attention) Row() *NotificationRow { return &NotificationRow{attention: a} }

func (r *NotificationRow) update(gtx layout.Context) {
	if r.allow.Clicked(gtx) {
		r.attention.requestPermission()
	}
	if r.settings.Clicked(gtx) {
		r.attention.queue(attentionJob{settings: true})
	}
	if r.toggle.Clicked(gtx) {
		r.attention.flip()
	}
}

func (r *NotificationRow) click(action rowAction) *widget.Clickable {
	switch action {
	case allowAction:
		return &r.allow
	case settingsAction:
		return &r.settings
	case toggleAction:
		return &r.toggle
	case noAction:
	}
	return nil
}

func (r *NotificationRow) Layout(gtx layout.Context, env Env) layout.Dimensions {
	r.update(gtx)
	row := r.attention.row()
	p := env.Theme.Palette()
	st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Leading: theme.LeadingCode, Tracking: theme.TrackingBody, Color: p.Dim}
	items := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, env.Shaper, st, row.text) }}
	if click := r.click(row.action); click != nil {
		items = append(items, func(gtx layout.Context) layout.Dimensions {
			return drawButton(gtx, env.Shaper, p, button{click: click, label: row.label, busy: row.busy, still: env.Still, note: busyNote(row.busy)})
		})
	}
	if row.problem != "" {
		bad := st
		bad.Color = p.FailedText
		items = append(items, func(gtx layout.Context) layout.Dimensions { return chrome.DrawText(gtx, env.Shaper, bad, row.problem) })
	}
	return wrapRow(gtx, theme.Space3, items...)
}
