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
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const findBarWidth = 460

type finder struct {
	field      *editor.Editor
	source     *platform.EditorInput
	open       bool
	focus      bool
	prev       widget.Clickable
	next       widget.Clickable
	close      widget.Clickable
	prevTip    chrome.Tooltip
	nextTip    chrome.Tooltip
	closeTip   chrome.Tooltip
	bar        struct{ _ byte }
	status     string
	matchAt    int
	matchTotal int
}

var (
	_ shell.FindOpener     = (*Transcript)(nil)
	_ shell.TextInputOwner = (*Transcript)(nil)
	_ shell.ModalOwner     = (*Transcript)(nil)
)

func (t *Transcript) TextInputFocused(gtx layout.Context) bool {
	if t.find.open && t.find.field != nil && gtx.Focused(t.find.field.Tag()) {
		return true
	}
	return t.review.active() && t.review.find != nil && gtx.Focused(t.review.find.Tag())
}

func (t *Transcript) ModalActive() bool {
	return t.review.active()
}

func (t *Transcript) OpenFind() {
	f := &t.find
	if f.field == nil {
		source := platform.NewEditorInput()
		field, err := editor.New(textinput.Policy{
			Lines: textinput.SingleLine,
			Limit: textinput.Limit{Unit: textinput.Bytes, Max: document.PageBytes},
		}, textinput.Draft{}, source)
		if err != nil {
			t.notice = "Find could not open: " + err.Error()
			return
		}
		f.field, f.source = field, source
	}
	f.open, f.focus = true, true
}

func (t *Transcript) closeFind(gtx layout.Context) {
	t.find.open, t.find.status = false, ""
	t.find.matchAt, t.find.matchTotal = 0, 0
	gtx.Execute(key.FocusCmd{Tag: &t.focus})
}

func (t *Transcript) layoutFind(gtx layout.Context, env shell.Env, p *pane) {
	f := &t.find
	if !f.open || !t.updateFind(gtx, env, p) {
		return
	}
	t.handleFindShortcuts(gtx, env, p)
	if f.prev.Clicked(gtx) {
		t.findStep(env, p, -1)
	}
	if f.next.Clicked(gtx) {
		t.findStep(env, p, 1)
	}
	if f.close.Clicked(gtx) {
		t.closeFind(gtx)
		return
	}
	f.claimFocus(gtx)
	margin := chrome.Dp(gtx, theme.Space4)
	child := gtx
	child.Constraints.Min = image.Point{}
	child.Constraints.Max.X = max(min(gtx.Constraints.Max.X-2*margin, chrome.Dp(gtx, findBarWidth)), 0)
	macro := op.Record(gtx.Ops)
	dims := t.findBar(child, env)
	call := macro.Stop()
	stack := op.Offset(image.Pt(gtx.Constraints.Max.X-dims.Size.X-margin, chrome.Dp(gtx, theme.Space2))).Push(gtx.Ops)
	call.Add(gtx.Ops)
	stack.Pop()
}

func (t *Transcript) handleFindShortcuts(gtx layout.Context, env shell.Env, p *pane) {
	for {
		ev, ok := gtx.Event(key.Filter{Name: "G", Required: key.ModShortcut, Optional: key.ModShift})
		if !ok {
			return
		}
		ke, ok := ev.(key.Event)
		if !ok || ke.State != key.Press {
			continue
		}
		if ke.Modifiers.Contain(key.ModShift) {
			t.findStep(env, p, -1)
		} else {
			t.findStep(env, p, 1)
		}
	}
}

func (f *finder) claimFocus(gtx layout.Context) {
	if f.focus {
		gtx.Execute(key.FocusCmd{Tag: f.field.Tag()})
		f.focus = false
	}
	filter := pointer.Filter{
		Target:  &f.bar,
		Kinds:   pointer.Press | pointer.Drag | pointer.Release | pointer.Scroll,
		ScrollX: pointer.ScrollRange{Min: -1 << 24, Max: 1 << 24},
		ScrollY: pointer.ScrollRange{Min: -1 << 24, Max: 1 << 24},
	}
	for {
		ev, ok := gtx.Event(filter)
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
	f.source.Clipboard, f.source.Wake = env.Clipboard, env.Wake
	for {
		ev, ok := f.field.Update(gtx)
		if !ok {
			return true
		}
		switch ev.Kind {
		case editor.Cancel:
			t.closeFind(gtx)
			return false
		case editor.Submit:
			if ev.Modifiers.Contain(key.ModShift) {
				t.findStep(env, p, -1)
			} else {
				t.findStep(env, p, 1)
			}
		case editor.Change:
			t.findStep(env, p, 0)
		case editor.Rejected:
			f.field.TakeRejected()
			f.status = ev.Err.Error()
		case editor.Key:
		}
	}
}

func (t *Transcript) findBar(gtx layout.Context, env shell.Env) layout.Dimensions {
	f := &t.find
	macro := op.Record(gtx.Ops)
	dims := layout.UniformInset(unit.Dp(theme.Space2)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.findBarTop(gtx, env)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if f.status == "" {
					return layout.Dimensions{}
				}
				return layout.Inset{Top: unit.Dp(theme.Space1)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return chrome.DrawText(gtx, env.Shaper, caption(t.palette.Dim), f.status)
				})
			}),
		)
	})
	call := macro.Stop()
	area := image.Rectangle{Max: dims.Size}
	radius := chrome.Dp(gtx, theme.RadiusCard)
	defer clip.UniformRRect(area, radius).Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, &f.bar)
	chrome.PaintCard(gtx, env.Theme, area, radius)
	call.Add(gtx.Ops)
	return dims
}

func (t *Transcript) findBarTop(gtx layout.Context, env shell.Env) layout.Dimensions {
	f := &t.find
	gap := layout.Inset{Left: unit.Dp(theme.Space1)}
	disabled := f.field.Draft().Text == "" || f.matchTotal == 0
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.findEditor(gtx, f.field, "transcript-find", "Find in transcript")
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return t.findCountPill(gtx, env)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return gap.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return t.ctrl.quietButton(gtx, quietButtonSpec{
					click:      &f.prev,
					label:      "Prev",
					semantic:   "Previous match",
					tooltip:    "Previous match",
					tip:        &f.prevTip,
					alignRight: true,
					disabled:   disabled,
				})
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return gap.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return t.ctrl.quietButton(gtx, quietButtonSpec{
					click:      &f.next,
					label:      "Next",
					semantic:   "Next match",
					tooltip:    "Next match",
					tip:        &f.nextTip,
					alignRight: true,
					disabled:   disabled,
				})
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return gap.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return t.ctrl.quietButton(gtx, quietButtonSpec{
					click:      &f.close,
					label:      "Close",
					semantic:   "Close find",
					tooltip:    "Close find",
					tip:        &f.closeTip,
					alignRight: true,
				})
			})
		}),
	)
}

func (t *Transcript) findCountPill(gtx layout.Context, env shell.Env) layout.Dimensions {
	f := &t.find
	if f.field.Draft().Text == "" {
		return layout.Dimensions{}
	}
	text := fmt.Sprintf("%d/%d", f.matchAt, f.matchTotal)
	ink := t.palette.Text
	if f.matchTotal == 0 {
		ink = t.palette.FailedText
	}
	return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		pad := layout.Inset{Left: unit.Dp(theme.Space2), Right: unit.Dp(theme.Space2), Top: unit.Dp(theme.Space1 / 2), Bottom: unit.Dp(theme.Space1 / 2)}
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return pad.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, env.Shaper, mono(ink), text)
			})
		})
		bounds := image.Rectangle{Max: dims.Size}
		radius := chrome.Dp(gtx, theme.RadiusEdit)
		chrome.FillRRect(gtx, t.palette.Tone, bounds, radius)
		chrome.StrokeRRect(gtx, t.palette.Line, bounds, radius, chrome.Dp(gtx, theme.BorderWidth))
		call.Add(gtx.Ops)
		return dims
	})
}

func (t *Transcript) findStep(env shell.Env, p *pane, dir int) {
	f := &t.find
	query := f.field.Draft().Text
	if query == "" {
		f.matchAt, f.matchTotal = 0, 0
		f.status = emptyFindStatus(dir)
		return
	}
	matches, err := p.scope.Find(context.Background(), query, residentPager{})
	if err != nil {
		f.matchAt, f.matchTotal = 0, 0
		f.status = "Find failed: " + err.Error()
		return
	}
	status := t.applyFindMatches(p, matches, dir)
	f.status = status
	env.Announce(platform.Announcement{Kind: platform.AnnounceCompletion, Text: status})
}

func emptyFindStatus(dir int) string {
	if dir != 0 {
		return "Type text to find."
	}
	return ""
}

func (t *Transcript) applyFindMatches(p *pane, matches document.Matches, dir int) string {
	f := &t.find
	scope := "in " + countLabel(matches.Documents, "transcript item", "transcript items")
	status := "No matches " + scope + "."
	f.matchAt, f.matchTotal = 0, matches.Count
	if len(matches.Results) > 0 {
		at := p.pickMatch(matches.Results, dir)
		f.matchAt = at + 1
		status = fmt.Sprintf("Match %d of %d %s.", at+1, matches.Count, scope)
		if matches.Count > len(matches.Results) {
			status += fmt.Sprintf(" Find moves through the first %d.", len(matches.Results))
		}
		p.reveal(matches.Results[at])
	}
	if n := p.partialRows(); n > 0 {
		status += " " + countLabel(n, "item is", "items are") + " only partly loaded here; open Full text to search all of its text."
	}
	return status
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

func (p *pane) pickMatch(results []document.Selection, dir int) int {
	if dir < 0 {
		return p.prevMatch(results)
	}
	return p.nextMatch(results, dir == 0)
}

func (p *pane) nextMatch(results []document.Selection, inclusive bool) int {
	start, ok := p.selectionStart()
	if !ok {
		return 0
	}
	includeEqual := inclusive || p.sel.Selection.Collapsed()
	for i, m := range results {
		if at, ok := p.spotOf(m.Anchor); ok && (start.before(at) || includeEqual && at == start) {
			return i
		}
	}
	return 0
}

func (p *pane) prevMatch(results []document.Selection) int {
	start, ok := p.selectionStart()
	if !ok {
		return len(results) - 1
	}
	for i := len(results) - 1; i >= 0; i-- {
		if at, ok := p.spotOf(results[i].Anchor); ok && at.before(start) {
			return i
		}
	}
	return len(results) - 1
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
