//go:build gui

package decision

import (
	"encoding/json/jsontext"
	"slices"
	"strconv"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type cardNotice struct {
	answered bool
	warning  *state.AnswerWarning
}

type Dock struct {
	cards      map[state.RequestKey]*card
	recent     []state.RequestKey
	serial     uint64
	queued     []pending
	shownID    state.RequestKey
	wantFocus  bool
	showing    bool
	held       bool
	released   bool
	details    layout.List
	detailsBar chrome.Scrollbar
	outer      layout.List
	outerBar   chrome.Scrollbar
	enter      chrome.EnterMotion
	viewport   int
	items      int
}

func NewDock() *Dock {
	return &Dock{
		cards:   map[state.RequestKey]*card{},
		details: layout.List{Axis: layout.Vertical},
		outer:   layout.List{Axis: layout.Vertical},
	}
}

var _ shell.TextInputOwner = (*Dock)(nil)

func (d *Dock) Showing() bool { return d.showing }

func (d *Dock) TextInputFocused(gtx layout.Context) bool {
	if !d.showing {
		return false
	}
	for _, c := range d.cards {
		if c.textInputFocused(gtx) {
			return true
		}
	}
	return false
}

func (d *Dock) FocusReleased() bool {
	released := d.released
	d.released = false
	return released
}

func (d *Dock) Layout(gtx layout.Context, env shell.Env) layout.Dimensions {
	return d.layoutScene(gtx, env, sceneOf(env.View, env.Thread))
}

func (d *Dock) layoutScene(gtx layout.Context, env shell.Env, sc scene) layout.Dimensions {
	d.announceResolved(env, sc)
	d.setQueue(sc.queue)
	d.prune(sc)
	if len(sc.queue) == 0 {
		d.hide()
		return d.layoutUnsupported(gtx, env, sc.unknown)
	}
	p := d.active(sc.queue)
	c, fresh := d.cardFor(gtx, env, p)
	c.refresh(p)
	d.trim(p.view.Key)
	d.lock(c)
	if p.view.Key != d.shownID || fresh {
		d.shownID, d.wantFocus = p.view.Key, !env.TextInputFocused
		d.details.Position, d.outer.Position = layout.Position{}, layout.Position{}
		d.enter.Trigger()
	}
	if fresh || c.hasNewNotice(p) {
		c.announceArrival(env, p)
	}
	ps := paints{shaper: env.Shaper, theme: env.Theme, palette: env.Theme.Palette(), point: env.Theme.Point(env.Thread.Thread), still: env.Still}
	if c.ask != nil {
		return d.layoutAsk(gtx, env, ps, frame{pending: p, card: c, total: len(sc.queue), unknown: sc.unknown, focus: !env.Modal})
	}
	c.updateAnswers(gtx, env, p)
	d.updateDecline(gtx, env, p, c)
	acts := c.actions(p)
	d.handle(gtx, env, p, c, acts)
	f := frame{pending: p, card: c, actions: c.actions(p), total: len(sc.queue), unknown: sc.unknown, focus: !env.Modal, warning: c.warningNote(p)}
	dims := d.semanticCard(gtx, ps, f)
	d.showing, d.held = true, c.holds(gtx)
	return dims
}

func (d *Dock) semanticCard(gtx layout.Context, ps paints, f frame) layout.Dimensions {
	k := f.pending.view.Key
	id := access.Path("decision", string(k.Thread.Endpoint), k.Thread.Thread, k.Request, strconv.FormatUint(f.card.serial, 10))
	n := platform.SemanticNode{ID: platform.NodeID(id), Role: platform.RoleDialog, Name: f.card.details.title()}
	return access.Group(gtx, n, access.Actions{}, func(gtx layout.Context) layout.Dimensions { return d.layoutCard(gtx, ps, f) })
}

func (d *Dock) announceResolved(env shell.Env, sc scene) {
	if len(sc.resolved) == 0 {
		return
	}
	for _, key := range d.recent {
		c := d.cards[key]
		if r, ok := sc.finished(key, c.link); ok {
			label := resolutionLabel{endpoint: c.endpoint, neutral: c.params == nil || c.ask != nil}
			env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: label.text(r)})
		}
	}
	for _, p := range d.queued {
		if d.cards[p.view.Key] != nil {
			continue
		}
		if r, ok := sc.finished(p.view.Key, p.link); ok {
			env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: p.resolutionLabel().text(r)})
		}
	}
}

func (d *Dock) prune(sc scene) {
	for key, c := range d.cards {
		if c.ask != nil && sc.offline == key.Thread.Endpoint && sc.offline != "" {
			d.drop(key)
			continue
		}
		if sc.queued(key) {
			continue
		}
		if _, resolved := sc.resolution(key); resolved || sc.covered[key.Thread] {
			d.drop(key)
		}
	}
}

func (d *Dock) drop(key state.RequestKey) {
	delete(d.cards, key)
	d.recent = slices.DeleteFunc(d.recent, func(k state.RequestKey) bool { return k == key })
}

func (d *Dock) cardFor(gtx layout.Context, env shell.Env, p pending) (*card, bool) {
	keyID := p.view.Key
	d.recent = slices.DeleteFunc(d.recent, func(k state.RequestKey) bool { return k == keyID })
	d.recent = append(d.recent, keyID)
	old := d.cards[keyID]
	if old != nil && old.link == p.link && old.arrival == p.view.Arrival {
		return old, false
	}
	d.serial++
	c := &card{key: keyID, link: p.link, arrival: p.view.Arrival, serial: d.serial}
	d.cards[keyID] = c
	if old != nil && keyID == d.shownID && !env.Modal && (!env.TextInputFocused || old.textInputFocused(gtx)) {
		gtx.Execute(key.FocusCmd{Tag: &c.title})
	}
	return c, true
}

func (d *Dock) active(queue []pending) pending {
	if !queue[0].view.Answered && d.shownID != (state.RequestKey{}) {
		for _, p := range queue {
			if p.view.Key == d.shownID {
				return p
			}
		}
	}
	return queue[0]
}

func (d *Dock) hide() {
	if d.showing && d.held {
		d.released = true
	}
	d.showing, d.held, d.shownID, d.wantFocus = false, false, state.RequestKey{}, false
}

func (c *card) hasNewNotice(p pending) bool {
	if p.view.Answered {
		return !c.announced.answered
	}
	return c.open(p) && (c.announced.answered || p.view.Warning != c.announced.warning)
}

func (c *card) announceArrival(env shell.Env, p pending) {
	c.announced = cardNotice{answered: p.view.Answered, warning: p.view.Warning}
	if p.view.Answered {
		env.Announce(platform.Announcement{Kind: platform.AnnounceProgress, Text: p.endpoint + ": " + c.sentStatus()})
		return
	}
	if c.ask != nil && p.view.Warning != nil {
		return
	}
	env.Announce(platform.Announcement{Kind: platform.AnnounceDecision, Text: c.details.kicker() + " on " + p.endpoint})
}

func (d *Dock) handle(gtx layout.Context, env shell.Env, p pending, c *card, acts []action) {
	if c.retry.Clicked(gtx) && p.view.Err != nil {
		env.Submit(state.RetryDetails{Request: p.view.Key})
	}
	for i, a := range acts {
		if c.clicks[i].Clicked(gtx) && a.reason == "" {
			d.act(env, p, c, a)
		}
	}
	d.fieldActions(env, p, c, acts)
	d.keys(gtx, env, p, c, acts)
}

func (d *Dock) fieldActions(env shell.Env, p pending, c *card, acts []action) {
	for _, t := range c.triggers {
		for _, a := range acts {
			if a.trigger == t && a.reason == "" {
				d.act(env, p, c, a)
			}
		}
	}
}

func (d *Dock) keys(gtx layout.Context, env shell.Env, p pending, c *card, acts []action) {
	d.globalApproveKey(gtx, env, p, c, acts)
	filters := c.keyFilters(acts)
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return
		}
		if e, isKey := ev.(key.Event); isKey && e.State == key.Press && !d.wantFocus {
			d.press(gtx, env, p, c, e.Name)
		}
	}
}

func (d *Dock) globalApproveKey(gtx layout.Context, env shell.Env, p pending, c *card, acts []action) {
	if !canGlobalApprove(gtx, env, p, c, acts) {
		return
	}
	for {
		ev, ok := gtx.Event(
			key.Filter{Name: key.NameReturn, Required: key.ModShortcut},
			key.Filter{Name: key.NameEnter, Required: key.ModShortcut},
		)
		if !ok {
			return
		}
		if e, isKey := ev.(key.Event); isKey && e.State == key.Press && !d.wantFocus {
			d.act(env, p, c, acts[0])
			return
		}
	}
}

func canGlobalApprove(gtx layout.Context, env shell.Env, p pending, c *card, acts []action) bool {
	if env.Modal || env.TextInputFocused || !c.open(p) || c.declineFieldFocused(gtx) {
		return false
	}
	return c.details.kind != kindQuestion && len(acts) > 0 && acts[0].reason == ""
}

func (d *Dock) act(env shell.Env, p pending, c *card, a action) {
	if !c.open(p) {
		return
	}
	c.send(env, p, a.reply(c))
	if a.label == "Decline" {
		d.steerDeclineNote(env, p, c)
	}
}

func (c *card) send(env shell.Env, p pending, payload jsontext.Value) {
	env.Submit(state.Answer{Link: c.link, Request: c.key, Arrival: c.arrival, Result: payload})
	c.sent, c.sentWarning = true, p.view.Warning
}

func (d *Dock) press(gtx layout.Context, env shell.Env, p pending, c *card, name key.Name) {
	if d.scroll(gtx, name) {
		return
	}
	for _, a := range c.actions(p) {
		if a.key.name == name && a.reason == "" {
			d.act(env, p, c, a)
			return
		}
	}
}

var scrollKeys = [...]key.Name{key.NameUpArrow, key.NameDownArrow, key.NamePageUp, key.NamePageDown, key.NameHome, key.NameEnd}

type scrollStep struct {
	lines, pages int
}

var scrollSteps = map[key.Name]scrollStep{
	key.NameUpArrow: {lines: -1}, key.NameDownArrow: {lines: 1}, key.NamePageUp: {pages: -1}, key.NamePageDown: {pages: 1},
}

func (d *Dock) scroll(gtx layout.Context, name key.Name) bool {
	if name == key.NameHome {
		d.details.Position = layout.Position{}
		return true
	}
	if name == key.NameEnd {
		d.details.Position = layout.Position{First: d.items}
		return true
	}
	s, ok := scrollSteps[name]
	if !ok {
		return false
	}
	line := chrome.Dp(gtx, theme.RequestScrollStep)
	d.details.Position.Offset += s.lines*line + s.pages*max(line, d.viewport-line)
	return true
}

func (c *card) keyFilters(acts []action) []event.Filter {
	owners := c.owners(len(acts))
	names := append([]key.Name(nil), scrollKeys[:]...)
	for _, a := range acts {
		if a.key.name != "" {
			names = append(names, a.key.name)
		}
	}
	filters := make([]event.Filter, 0, len(owners)*len(names)+len(c.answers))
	for _, o := range owners {
		for _, n := range names {
			filters = append(filters, key.Filter{Focus: o, Name: n})
		}
	}
	for _, tag := range c.fields() {
		filters = append(filters, key.Filter{Focus: tag, Name: key.NameEscape})
	}
	return filters
}

func (c *card) owners(actions int) []event.Tag {
	owners := []event.Tag{&c.title, &c.retry, &c.declineToggle, &c.declineSend}
	for i := range actions {
		owners = append(owners, &c.clicks[i])
	}
	for i := range c.answers {
		a := &c.answers[i]
		owners = append(owners, &a.copy)
		for j := range a.picks {
			owners = append(owners, &a.picks[j])
		}
	}
	return owners
}

func (c *card) fields() []event.Tag {
	tags := make([]event.Tag, 0, len(c.answers)+1)
	if c.declineOpen && c.declineEd != nil {
		tags = append(tags, c.declineEd.Tag())
	}
	for i := range c.answers {
		if c.answers[i].field != nil {
			tags = append(tags, c.answers[i].field.Tag())
		}
	}
	return tags
}

func (c *card) textInputFocused(gtx layout.Context) bool {
	if c.ask != nil {
		return c.ask.editorFocused(gtx)
	}
	if c.declineFieldFocused(gtx) {
		return true
	}
	for i := range c.answers {
		if c.answers[i].field != nil && gtx.Focused(c.answers[i].field.Tag()) {
			return true
		}
	}
	return false
}

func (c *card) holds(gtx layout.Context) bool {
	if c.ask != nil {
		return c.ask.focused(gtx) != nil
	}
	return slices.ContainsFunc(c.owners(len(c.clicks)), gtx.Focused) || slices.ContainsFunc(c.fields(), gtx.Focused)
}
