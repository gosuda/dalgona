//go:build gui

package transcript

import (
	"context"
	"fmt"
	"image"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/giodraw"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const findBarWidth = 360

type finder struct {
	field  *platform.Editor
	open   bool
	focus  bool
	search widget.Clickable
	close  widget.Clickable
	bar    struct{ _ byte }
	status string
}

func (t *Transcript) openFind() {
	f := &t.find
	if f.field == nil {
		field, err := platform.NewEditor(textinput.Policy{
			Lines: textinput.SingleLine,
			Limit: textinput.Limit{Unit: textinput.Bytes, Max: document.PageBytes},
		}, textinput.Draft{})
		if err != nil {
			t.notice = "Find could not open: " + err.Error()
			return
		}
		f.field = field
	}
	f.open, f.focus = true, true
}

func (t *Transcript) closeFind(gtx layout.Context) {
	t.find.open, t.find.status = false, ""
	gtx.Execute(key.FocusCmd{Tag: &t.focus})
}

func (t *Transcript) layoutFind(gtx layout.Context, env shell.Env, p *pane) {
	f := &t.find
	if !f.open || !t.updateFind(gtx, env, p) {
		return
	}
	if f.search.Clicked(gtx) {
		t.findNext(env, p)
	}
	if f.close.Clicked(gtx) {
		t.closeFind(gtx)
		return
	}
	f.claimFocus(gtx)
	margin := dp(gtx, theme.Space4)
	child := gtx
	child.Constraints.Min = image.Point{}
	child.Constraints.Max.X = max(min(gtx.Constraints.Max.X-2*margin, dp(gtx, findBarWidth)), 0)
	macro := op.Record(gtx.Ops)
	dims := t.findBar(child, env)
	call := macro.Stop()
	stack := op.Offset(image.Pt(gtx.Constraints.Max.X-dims.Size.X-margin, dp(gtx, theme.Space2))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	stack.Pop()
}

func (f *finder) claimFocus(gtx layout.Context) {
	if f.focus {
		gtx.Execute(key.FocusCmd{Tag: f.field.Tag()})
		f.focus = false
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &f.bar, Kinds: pointer.Press | pointer.Release})
		if !ok {
			return
		}
		if e, ok := ev.(pointer.Event); ok && e.Kind == pointer.Press {
			gtx.Execute(key.FocusCmd{Tag: f.field.Tag()})
		}
	}
}

func (t *Transcript) updateFind(gtx layout.Context, env shell.Env, p *pane) bool {
	f := &t.find
	f.field.Clipboard, f.field.Wake = env.Clipboard, env.Wake
	for {
		ev, ok := f.field.Update(gtx)
		if !ok {
			return true
		}
		switch ev.Kind {
		case platform.EditorCancel:
			t.closeFind(gtx)
			return false
		case platform.EditorSubmit:
			t.findNext(env, p)
		case platform.EditorRejected:
			f.field.TakeRejected()
			f.status = ev.Err.Error()
		case platform.EditorChange, platform.EditorKey:
		}
	}
}

func (t *Transcript) findBar(gtx layout.Context, env shell.Env) layout.Dimensions {
	f := &t.find
	gap := layout.Inset{Left: unit.Dp(theme.Space2)}
	macro := op.Record(gtx.Ops)
	dims := layout.UniformInset(unit.Dp(theme.Space2)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return t.ctrl.findEditor(gtx, f.field, "transcript-find", "Find in transcript")
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return gap.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return t.ctrl.button(gtx, &f.search, "Find", false) })
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return gap.Layout(gtx, func(gtx layout.Context) layout.Dimensions { return t.ctrl.button(gtx, &f.close, "Close find", false) })
					}),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if f.status == "" {
					return layout.Dimensions{}
				}
				return layout.Inset{Top: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return label(gtx, env.Shaper, caption(t.palette.Dim), f.status)
				})
			}),
		)
	})
	call := macro.Stop()
	area := image.Rectangle{Max: dims.Size}
	radius := dp(gtx, theme.RadiusEdit)
	defer clip.UniformRRect(area, radius).Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &f.bar)
	paint.Fill(gtx.Ops, t.palette.Surface)
	giodraw.StrokeRRect(gtx, t.palette.Line, area, radius, dp(gtx, theme.BorderWidth))
	call.Add(gtx.Ops)
	return dims
}

func (t *Transcript) findNext(env shell.Env, p *pane) {
	f := &t.find
	query := f.field.Draft().Text
	if query == "" {
		f.status = "Type text to find."
		return
	}
	matches, err := p.scope.Find(context.Background(), query, residentPager{})
	if err != nil {
		f.status = "Find failed: " + err.Error()
		return
	}
	scope := "in " + countLabel(matches.Documents, "transcript item", "transcript items")
	status := "No matches " + scope + "."
	if len(matches.Results) > 0 {
		at := p.nextMatch(matches.Results)
		status = fmt.Sprintf("Match %d of %d %s.", at+1, matches.Count, scope)
		if matches.Count > len(matches.Results) {
			status += fmt.Sprintf(" Find moves through the first %d.", len(matches.Results))
		}
		p.reveal(matches.Results[at])
	}
	if n := p.partialRows(); n > 0 {
		status += " " + countLabel(n, "item is", "items are") + " only partly loaded here; open Full text to search all of its text."
	}
	f.status = status
	env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: status})
}

type findSpot struct{ entry, offset int }

func (s findSpot) before(o findSpot) bool {
	return s.entry < o.entry || s.entry == o.entry && s.offset < o.offset
}

func (p *pane) spotOf(pos document.Position) (findSpot, bool) {
	e, ok := p.scope.Index(pos.Document)
	return findSpot{entry: e, offset: pos.Offset}, ok
}

func (p *pane) selectionStart() (findSpot, bool) {
	if !p.sel.Selected {
		return findSpot{}, false
	}
	a, aOK := p.spotOf(p.sel.Selection.Anchor)
	f, fOK := p.spotOf(p.sel.Selection.Focus)
	if !aOK || !fOK {
		return findSpot{}, false
	}
	if f.before(a) {
		return f, true
	}
	return a, true
}

func (p *pane) nextMatch(results []document.Selection) int {
	start, ok := p.selectionStart()
	if !ok {
		return 0
	}
	caret := p.sel.Selection.Collapsed()
	for i, m := range results {
		if at, ok := p.spotOf(m.Anchor); ok && (start.before(at) || caret && at == start) {
			return i
		}
	}
	return 0
}

func (p *pane) reveal(m document.Selection) {
	if r, ok := p.rows[m.Anchor.Document]; ok {
		p.unfold(r, m.Anchor)
	}
	p.sel.Selection, p.sel.Selected = m, true
	p.goalSet, p.revealCaret = false, true
}

func (p *pane) partialRows() int {
	n := 0
	for _, r := range p.order {
		if !r.whole() {
			n++
		}
	}
	return n
}

func (r *row) whole() bool {
	if r.field != nil {
		return r.field.complete() && r.field.base == 0
	}
	for _, b := range r.sheet.sources {
		if !b.complete() || b.start != 0 {
			return false
		}
	}
	return true
}
