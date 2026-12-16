//go:build gui

package decision

import (
	"slices"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

type askControl struct {
	tag    event.Tag
	row    int
	editor *entry
}

func (s *askPages) focused(gtx layout.Context) event.Tag {
	for _, control := range s.controls {
		if gtx.Focused(control.tag) {
			return control.tag
		}
	}
	return nil
}

func (s *askPages) editorFocused(gtx layout.Context) bool {
	for _, control := range s.controls {
		if control.editor != nil && gtx.Focused(control.tag) {
			return true
		}
	}
	return false
}

func (s *askPages) traverse(from event.Tag, mods key.Modifiers) {
	i := slices.IndexFunc(s.controls, func(control askControl) bool { return control.tag == from })
	delta := 1
	if mods.Contain(key.ModShift) {
		delta = -1
	}
	n := len(s.controls)
	s.target = s.controls[(i+delta+n)%n].tag
}

func (d *Dock) layoutAsk(gtx layout.Context, env shell.Env, ps paints, f frame) layout.Dimensions {
	c := f.card
	s := c.ask
	canFocus := f.focus && (!env.TextInputFocused || s.editorFocused(gtx))
	if d.wantFocus && canFocus {
		s.target = &c.title
	}
	d.wantFocus = false
	d.updateAsk(gtx, env, f)
	dims := d.semanticCard(gtx, ps, f)
	requested := canFocus && s.target != nil
	if requested {
		gtx.Execute(key.FocusCmd{Tag: s.target})
		gtx.Execute(op.InvalidateCmd{})
	}
	s.target = nil
	d.showing, d.held = true, requested || f.focus && c.holds(gtx)
	return dims
}

func (d *Dock) updateAsk(gtx layout.Context, env shell.Env, f frame) {
	c, s := f.card, f.card.ask
	open := c.open(f.pending)
	deadline := f.pending.deadline
	s.waiting = open && !deadline.IsZero() && !gtx.Now.Before(deadline)
	if !open || s.waiting {
		s.confirming = false
		s.retainFocus(gtx, &c.title)
		return
	}
	if w := f.pending.view.Warning; w != nil && w != s.warning {
		c.correct(env, w)
		return
	}
	if f.focus {
		d.askInput(gtx, env, f)
	}
}

func (s *askPages) retainFocus(gtx layout.Context, heading event.Tag) {
	if tag := s.focused(gtx); tag != nil && tag != heading {
		s.target = heading
	}
}

func (d *Dock) askInput(gtx layout.Context, env shell.Env, f frame) {
	c := f.card
	s := c.ask
	if s.updateFields(gtx, env, f) {
		return
	}
	if !s.editorFocused(gtx) && d.askKeys(gtx, env, f) {
		return
	}
	switch {
	case s.confirming:
		c.confirmInput(gtx, env, f.pending)
	case s.back.Clicked(gtx):
		c.backPage(env, f.pending)
	case s.dismiss.Clicked(gtx):
		c.requestDismiss(env, f.pending)
	case s.page == len(c.asked):
		c.reviewInput(gtx, env, f.pending)
	default:
		c.questionInput(gtx, env, f.pending)
	}
}

func (s *askPages) updateFields(gtx layout.Context, env shell.Env, f frame) bool {
	if !f.card.editable(f.pending) {
		return false
	}
	composing := false
	for _, control := range s.controls {
		if control.editor == nil {
			continue
		}
		control.editor.update(gtx, env, f)
		composing = composing || control.editor.field.Composing()
	}
	return composing || s.target != nil
}

func (c *card) confirmInput(gtx layout.Context, env shell.Env, p pending) {
	s := c.ask
	if s.keep.Clicked(gtx) {
		c.backPage(env, p)
	} else if s.confirm.Clicked(gtx) {
		c.sendAsk(env, p, rpc.StructuredAnswers{})
	}
}

func (c *card) reviewInput(gtx layout.Context, env shell.Env, p pending) {
	for i := range c.answers {
		if c.answers[i].edit.Clicked(gtx) {
			c.showPage(env, i)
			return
		}
	}
	if c.ask.submit.Clicked(gtx) {
		c.submitReview(env, p)
	}
}

func (c *card) questionInput(gtx layout.Context, env shell.Env, p pending) {
	s := c.ask
	a := &c.answers[s.page]
	for i := range a.picks {
		click := &a.picks[i]
		if click.Clicked(gtx) && c.editable(p) {
			a.pick(c.asked[s.page], i)
			s.dirty, s.message = true, ""
			s.preview.Position = layout.Position{}
			return
		}
		if gtx.Focused(click) && a.previewIndex != i {
			a.previewIndex = i
			s.preview.Position = layout.Position{}
		}
	}
	switch {
	case s.skip.Clicked(gtx):
		a.skipped, s.dirty = true, c.locked == ""
		c.showPage(env, s.page+1)
	case s.next.Clicked(gtx):
		c.advance(env)
	}
}

func (d *Dock) askKeys(gtx layout.Context, env shell.Env, f frame) bool {
	c := f.card
	tag := c.ask.focused(gtx)
	if tag == nil {
		return false
	}
	filters := []event.Filter{
		key.Filter{Focus: tag, Name: key.NameTab, Optional: key.ModShift},
		key.Filter{Focus: tag, Name: key.NameEscape},
	}
	for _, name := range scrollKeys {
		filters = append(filters, key.Filter{Focus: tag, Name: name})
	}
	if tag == &c.title {
		filters = append(filters, key.Filter{Focus: tag, Name: key.NameReturn}, key.Filter{Focus: tag, Name: key.NameEnter})
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			return false
		}
		if k, ok := ev.(key.Event); ok && k.State == key.Press {
			d.askKey(env, f, k, gtx)
			return true
		}
	}
}

func (d *Dock) askKey(env shell.Env, f frame, k key.Event, gtx layout.Context) {
	c := f.card
	if k.Name == key.NameEscape {
		c.backPage(env, f.pending)
		return
	}
	if k.Name == key.NameTab {
		c.ask.traverse(c.ask.focused(gtx), k.Modifiers)
		return
	}
	if k.Name == key.NameReturn || k.Name == key.NameEnter {
		c.advance(env)
		return
	}
	if !c.arrowOption(gtx, k.Name) {
		d.scroll(gtx, k.Name)
	}
}

func (c *card) arrowOption(gtx layout.Context, name key.Name) bool {
	s := c.ask
	if s.confirming || s.page == len(c.answers) || c.locked != "" {
		return false
	}
	if name != key.NameDownArrow && name != key.NameUpArrow {
		return false
	}
	a := &c.answers[s.page]
	if len(a.picks) == 0 {
		return false
	}
	s.target = a.movePreview(gtx, name)
	s.preview.Position = layout.Position{}
	return true
}

func (a *answer) movePreview(gtx layout.Context, name key.Name) event.Tag {
	at := -1
	for i := range a.picks {
		if gtx.Focused(&a.picks[i]) {
			at = i
		}
	}
	if name == key.NameUpArrow {
		at = max(0, at-1)
	} else {
		at = min(len(a.picks)-1, at+1)
	}
	a.previewIndex = at
	return &a.picks[at]
}
