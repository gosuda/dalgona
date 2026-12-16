//go:build gui

package transcript

import (
	"cmp"
	"image"

	"gioui.org/layout"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func (t *Transcript) toolHeader(gtx layout.Context, env shell.Env, p *pane, r *row) layout.Dimensions {
	narrow := gtx.Constraints.Max.X < gtx.Sp(unit.Sp(theme.SizeSmall*40))
	lead := []layout.FlexChild{layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
		return t.toolSubject(gtx, env, r)
	})}
	meta := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return t.toolMeta(gtx, env, r)
	})
	if !narrow {
		lead = append(lead, meta)
	}
	details := layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return t.toggleButton(gtx, p, r, "Details")
	})
	stack := gtx.Constraints.Max.X < gtx.Sp(unit.Sp(theme.SizeSmall*15))
	if !stack && !r.entry.privateAsk() {
		lead = append(lead, details)
	}
	lines := []layout.FlexChild{layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, lead...)
	})}
	if narrow {
		lines = append(lines, meta)
	}
	if stack && !r.entry.privateAsk() {
		lines = append(lines, details)
	}
	lines = t.toolNotes(env, r, lines)
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx, lines...)
}

func (t *Transcript) toolNotes(env shell.Env, r *row, lines []layout.FlexChild) []layout.FlexChild {
	if msg := r.sheet.diagnostic; msg != "" {
		st := mono(t.palette.FailedText)
		st.Tracking = theme.TrackingBody
		st.Weight, st.MaxLines = theme.WeightStrong, 2
		lines = append(lines, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, st, msg)
		}))
	}
	if r.entry.Kind == KindCommand && r.sheet.full {
		if cwd := metaText(r.entry.Item.Header, "cwd"); cwd != "" {
			lines = append(lines, layout.Rigid(t.caption(env, "Directory: "+summaryText(cwd), t.palette.Dim)))
		}
	}
	return lines
}

func (t *Transcript) toolSubject(gtx layout.Context, env shell.Env, r *row) layout.Dimensions {
	name := entryHeaderTitle(r)
	target := r.sheet.target
	if n := t.observed[r.id].questions; r.entry.privateAsk() && n > 0 {
		target = countLabel(n, "question", "questions")
	}
	st := mono(t.palette.Text)
	st.Tracking = theme.TrackingBody
	st.MaxLines = 2
	return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Inset{Right: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				nameStyle := st
				nameStyle.MaxLines = 1
				return chrome.DrawText(gtx, env.Shaper, nameStyle, name)
			})
		}),
		layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, st, target)
		}),
	)
}

func (t *Transcript) toolMeta(gtx layout.Context, env shell.Env, r *row) layout.Dimensions {
	e := r.entry
	status := cmp.Or(stateWord(t.displayStatus(e)), "Status unavailable")
	gap := chrome.Dp(gtx, theme.Space2)
	var at, size image.Point
	for i, word := range [...]string{status, exitWord(e), durationWord(e), r.sheet.progress} {
		if word == "" {
			continue
		}
		st := mono(t.palette.Dim)
		st.Tracking = theme.TrackingBody
		if i == 0 {
			st = caption(t.palette.Dim)
		}
		if i <= 1 && e.Failed() {
			st.Color, st.Weight = t.palette.FailedText, theme.WeightStrong
		}
		call, dims := chrome.Record(gtx, func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, env.Shaper, st, word)
		})
		if at.X+dims.Size.X > gtx.Constraints.Max.X {
			at = image.Pt(0, size.Y)
		}
		chrome.Place(gtx, at, call)
		at.X += dims.Size.X + gap
		size.X = min(gtx.Constraints.Max.X, max(size.X, at.X))
		size.Y = max(size.Y, at.Y+dims.Size.Y)
	}
	return layout.Dimensions{Size: size}
}
