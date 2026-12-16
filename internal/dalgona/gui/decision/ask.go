//go:build gui

package decision

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gioui.org/io/event"
	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/editor"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const askWaiting = "Waiting for dalgona"

type askPages struct {
	page                                             int
	dirty, confirming, waiting                       bool
	message                                          string
	warning                                          *state.AnswerWarning
	back, skip, dismiss, keep, confirm, next, submit widget.Clickable
	target                                           event.Tag
	controls                                         []askControl
	preview                                          layout.List
	previewBar                                       chrome.Scrollbar
	selection                                        widget.Selectable
}

func (a *answer) prepareAsk(q rpc.ToolRequestUserInputQuestion) {
	a.optionNotes = make([]entry, len(q.Options))
	for i, option := range q.Options {
		a.picked[i] = slices.Contains(q.Default.Picks, option.ID)
		if a.picked[i] {
			a.previewIndex = i
		}
	}
	if fieldShown(q) {
		a.prepareAskField(q.Default.Text, q.IsSecret)
	}
	a.note.prepareAskField("", q.IsSecret)
}

func (a *answer) pick(q rpc.ToolRequestUserInputQuestion, i int) {
	a.changed, a.skipped, a.previewIndex = true, false, i
	if !q.MultiSelect {
		clear(a.picked)
		a.useOther = false
	}
	a.picked[i] = !a.picked[i]
}

func (a *answer) recordEdit(q rpc.ToolRequestUserInputQuestion, e *entry) {
	e.fault, e.rejected, e.last = "", "", e.text()
	if e != &a.entry {
		return
	}
	a.changed, a.skipped = true, false
	a.useOther = q.IsOther && e.last != ""
	if a.useOther && !q.MultiSelect {
		clear(a.picked)
	}
}

func (a *answer) decision(q rpc.ToolRequestUserInputQuestion) rpc.StructuredAnswer {
	out := rpc.StructuredAnswer{Note: a.note.text()}
	if a.skipped {
		return out
	}
	if len(q.Options) == 0 {
		out.Text = a.text()
	}
	if a.useOther {
		out.Other = a.text()
	}
	for i, option := range q.Options {
		if !a.picked[i] {
			continue
		}
		out.Picks = append(out.Picks, option.ID)
		if note := a.optionNotes[i].text(); note != "" {
			if out.OptionNotes == nil {
				out.OptionNotes = make(map[string]string)
			}
			out.OptionNotes[option.ID] = note
		}
	}
	return out
}

func (a *answer) invalid(q rpc.ToolRequestUserInputQuestion) string {
	if a.skipped || slices.Contains(a.picked, true) || a.useOther {
		return ""
	}
	if a.text() == "" || len(q.Options) > 0 {
		return "Answer this question or choose Skip."
	}
	switch q.Input {
	case "number", "range":
		return numberProblem(q, a.text())
	case "date":
		if _, err := time.Parse(time.DateOnly, a.text()); err != nil {
			return "Enter a calendar date as YYYY-MM-DD."
		}
	}
	return ""
}

func numberProblem(q rpc.ToolRequestUserInputQuestion, text string) string {
	raw := jsontext.Value(text)
	n, err := strconv.ParseFloat(text, 64)
	if err != nil || raw.Kind() != jsontext.KindNumber || !raw.IsValid() {
		return "Enter a finite JSON number."
	}
	if q.Min != nil && n < *q.Min || q.Max != nil && n > *q.Max {
		return "Enter a number within the displayed bounds."
	}
	return ""
}

func (c *card) askTitle() string {
	s := c.ask
	switch {
	case c.sent:
		return "Answer sent"
	case s.confirming:
		return "Dismiss questions?"
	case s.page == len(c.answers):
		return "Review"
	default:
		return c.answers[s.page].shown.header
	}
}

func (c *card) showPage(env shell.Env, page int) {
	s := c.ask
	s.page, s.target, s.message = page, &c.title, ""
	s.preview.Position = layout.Position{}
	env.Announce(platform.Announcement{Kind: platform.AnnounceDecision, Text: c.askTitle()})
}

func (c *card) advance(env shell.Env) {
	s := c.ask
	if s.confirming || s.page == len(c.answers) || c.locked != "" {
		return
	}
	a := &c.answers[s.page]
	if problem := a.invalid(c.asked[s.page]); problem != "" {
		if a.field != nil && len(a.picks) == 0 {
			a.fault, s.target = problem, a.field.Tag()
		} else {
			s.message, s.target = problem, &c.title
		}
		env.Announce(platform.Announcement{Kind: platform.AnnounceFailure, Text: problem})
		return
	}
	c.showPage(env, s.page+1)
}

func (c *card) requestDismiss(env shell.Env, p pending) {
	if c.ask.dirty {
		c.ask.confirming = true
		c.showPage(env, c.ask.page)
		return
	}
	c.sendAsk(env, p, rpc.StructuredAnswers{})
}

func (c *card) backPage(env shell.Env, p pending) {
	s := c.ask
	switch {
	case s.confirming:
		s.confirming = false
		c.showPage(env, s.page)
	case s.page > 0:
		c.showPage(env, s.page-1)
	default:
		c.requestDismiss(env, p)
	}
}

func (c *card) submitReview(env shell.Env, p pending) {
	answers := make(rpc.StructuredAnswers, len(c.asked))
	for i, q := range c.asked {
		if problem := c.answers[i].invalid(q); problem != "" {
			c.showPage(env, i)
			c.ask.message = problem
			return
		}
		answers[q.ID] = c.answers[i].decision(q)
	}
	c.sendAsk(env, p, answers)
}

func (c *card) sendAsk(env shell.Env, p pending, answers rpc.StructuredAnswers) {
	payload, err := rpc.Marshal(answers)
	if err != nil {
		c.ask.message = "The answer could not be encoded. Check the entries and try again."
		c.ask.target = &c.title
		env.Announce(platform.Announcement{Kind: platform.AnnounceFailure, Text: c.ask.message})
		return
	}
	c.send(env, p, payload)
	c.ask.confirming = false
	c.showPage(env, c.ask.page)
}

func (c *card) correct(env shell.Env, w *state.AnswerWarning) {
	s := c.ask
	s.warning, s.confirming, s.target = w, false, &c.title
	s.page = len(c.asked)
	s.message = cmp.Or(textinput.DisplayLine(w.Message), correctionText(w.Reason))
	env.Announce(platform.Announcement{Kind: platform.AnnounceFailure, Text: s.message})
	path, ok := strings.CutPrefix(w.Field, "answers.")
	if !ok {
		return
	}
	id, field, _ := strings.Cut(path, ".")
	for i, q := range c.asked {
		if q.ID != id {
			continue
		}
		s.page = i
		if e := c.answers[i].correctionEntry(q, field); e != nil && e.field != nil {
			e.fault, s.message, s.target = s.message, "", e.field.Tag()
		}
		return
	}
}

func (a *answer) correctionEntry(q rpc.ToolRequestUserInputQuestion, field string) *entry {
	switch field {
	case "text", "other":
		return &a.entry
	case "note":
		return &a.note
	}
	id, ok := strings.CutPrefix(field, "optionNotes.")
	if !ok {
		return nil
	}
	for i, o := range q.Options {
		if o.ID == id && a.picked[i] {
			return &a.optionNotes[i]
		}
	}
	return nil
}

func (a *answer) review(q rpc.ToolRequestUserInputQuestion) string {
	var lines []string
	switch {
	case a.skipped:
		lines = append(lines, "Skipped")
	case a.changed:
		lines = append(lines, "Edited")
	default:
		lines = append(lines, "Recommendation")
	}
	if !a.skipped {
		lines = append(lines, a.reviewValues(q)...)
	}
	if note := a.note.text(); note != "" {
		lines = append(lines, "Note: "+reviewText(q, note))
	}
	return strings.Join(lines, "\n")
}

func (a *answer) reviewValues(q rpc.ToolRequestUserInputQuestion) []string {
	if len(q.Options) == 0 {
		return []string{reviewText(q, a.text())}
	}
	var lines []string
	for i, selected := range a.picked {
		if !selected {
			continue
		}
		lines = append(lines, a.shown.labels[i])
		if note := a.optionNotes[i].text(); note != "" {
			lines = append(lines, "Note: "+reviewText(q, note))
		}
	}
	if a.useOther {
		lines = append(lines, "Other: "+reviewText(q, a.text()))
	}
	return lines
}

func reviewText(q rpc.ToolRequestUserInputQuestion, value string) string {
	if q.IsSecret {
		return "Hidden"
	}
	return textinput.Escaped(value)
}

func (c *card) progress(p pending) string {
	s := c.ask
	switch {
	case c.sent || p.view.Answered:
		return "Answer sent"
	case s.waiting:
		return askWaiting
	case s.confirming:
		return "Dismiss"
	case s.page == len(c.asked):
		return "Review"
	default:
		return fmt.Sprintf("%d of %d", s.page+1, len(c.asked))
	}
}

func (e *entry) update(gtx layout.Context, env shell.Env, f frame) {
	if e.copy.Clicked(gtx) {
		e.copyRejected(gtx)
	}
	e.connect(env)
	for {
		ev, ok := e.field.Update(gtx)
		if !ok {
			return
		}
		e.applyEdit(ev, f.card)
	}
}

func (e *entry) applyEdit(ev editor.Event, c *card) {
	s := c.ask
	a, q := &c.answers[s.page], c.asked[s.page]
	switch ev.Kind {
	case editor.Change:
		if e.last != e.text() {
			a.recordEdit(q, e)
			s.dirty, s.message = true, ""
		}
	case editor.Rejected:
		e.rejected = e.field.TakeRejected()
		e.fault = rejectionText(ev.Err, e.rejected)
		s.dirty = true
	case editor.Cancel:
		s.target = &c.title
	case editor.Key:
		s.traverse(e.field.Tag(), ev.Modifiers)
	case editor.Submit:
		if ev.Modifiers == 0 {
			e.newline(q, a)
		}
	}
}

func (e *entry) newline(q rpc.ToolRequestUserInputQuestion, a *answer) {
	if q.Input != "textarea" && e == &a.entry {
		return
	}
	if err := e.field.Replace(e.field.Draft().Selection, "\n"); err != nil {
		e.rejected = e.field.TakeRejected()
		e.fault = rejectionText(err, e.rejected)
	}
}
