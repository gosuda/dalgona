//go:build gui

package panel

import (
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type btwPanel struct {
	thread   state.ThreadKey
	question field
	call     pending
	answer   string
	model    string
	askErr   string
	copied   bool
	askBtn   Button
	copyBtn  Button
	quoteBtn Button
}

func (b *btwPanel) open(r shell.Route) {
	*b = btwPanel{
		thread:   r.Thread,
		question: newField("Side question", linePolicy),
	}
}

func (b *btwPanel) release(out *[]state.Intent) {
	b.call.release(out)
}

func (b *btwPanel) textInputFocused(gtx layout.Context) bool {
	return b.question.editor != nil && gtx.Focused(b.question.editor.Tag())
}

func (b *btwPanel) ask(s *scene) {
	q := strings.TrimSpace(b.question.text())
	if q == "" {
		b.askErr = "Enter a question first."
		return
	}
	b.askErr, b.copied = "", false
	b.call.startCall(s, func(id state.CallID) state.Call {
		return state.BtwAskCall(id, b.thread.Endpoint, rpc.BtwAskParams{ThreadID: b.thread.Thread, Question: q})
	})
}

func (b *btwPanel) settle(s *scene) {
	v, done := b.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.BtwAskResult](v)
	if err != nil {
		b.askErr = err.Error()
		s.announce(platform.AnnounceFailure, b.askErr)
		return
	}
	b.answer, b.model = res.Answer, res.Model
	s.announce(platform.AnnounceCompletion, "Side question answered")
}

func (b *btwPanel) handleClicks(gtx layout.Context, s *scene) {
	ev := b.question.update(gtx, s.frame)
	if (ev.submit || b.askBtn.Clicked(gtx)) && !b.call.running() {
		b.ask(s)
	}
	b.handleAnswerClicks(gtx, s)
}

func (b *btwPanel) handleAnswerClicks(gtx layout.Context, s *scene) {
	if b.answer == "" {
		return
	}
	if b.copyBtn.Clicked(gtx) {
		if err := platform.WriteText(gtx.Source, b.answer); err != nil {
			b.askErr = err.Error()
		} else {
			b.copied = true
		}
	}
	if b.quoteBtn.Clicked(gtx) && s.env.Quote != nil {
		s.env.Quote(b.answer)
		s.close()
	}
}

func (b *btwPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if b.thread.Thread == "" {
		return noThread(gtx, s, "btw")
	}
	b.settle(s)
	b.handleClicks(gtx, s)
	content := b.body(s)
	n, row := rows(content)
	b.askBtn.Busy = ""
	if b.call.running() {
		b.askBtn.Busy = "Asking"
	}
	actions := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions { return b.askBtn.Layout(gtx, s.frame, s.env, "Ask", Point) },
	}
	if b.answer != "" {
		actions = append(actions,
			func(gtx layout.Context) layout.Dimensions {
				return b.copyBtn.Layout(gtx, s.frame, s.env, "Copy answer", Secondary)
			},
			func(gtx layout.Context) layout.Dimensions {
				b.quoteBtn.Disabled = s.env.Quote == nil
				return b.quoteBtn.Layout(gtx, s.frame, s.env, "Quote", Quiet)
			},
		)
	}
	return s.show(gtx, Content{
		Title:   titles["btw"],
		Context: ThreadContext(s.env.View, b.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (b *btwPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return chrome.FrostedBar(gtx, chrome.BarStyle{Theme: s.env.Theme, Edge: chrome.BarBottom}, func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: dpUnit(theme.Space2), Bottom: dpUnit(theme.Space2), Left: dpUnit(theme.Space3), Right: dpUnit(theme.Space3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return b.question.layout(gtx, s)
				})
			})
		},
		s.note("Answers stay outside the thread journal."),
	}
	if b.askErr != "" {
		out = append(out, s.alert(b.askErr))
	}
	if b.answer != "" {
		if b.model != "" {
			out = append(out, s.note("Answered by "+b.model))
		}
		out = append(out, s.para(b.answer))
		if b.copied {
			out = append(out, s.note("Copied answer to clipboard."))
		}
	}
	return out
}
