//go:build gui

package panel

import (
	"cmp"
	"image"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type deciderPicker struct {
	update     pending
	check      pending
	saving     bool
	data       rpc.DeciderListResponse
	choices    []Choice
	row        Choice
	change     Button
	retry      Button
	expanded   bool
	outcome    string
	checkError string
	message    string
}

func (p *presetPanel) loadDecider(s *scene) {
	p.decider.message = ""
	p.decider.update.start(s, request{endpoint: p.endpoint, method: rpc.MethodDeciderList, params: struct{}{}})
}

func (p *presetPanel) updateDecider(gtx layout.Context, s *scene) {
	d := &p.decider
	if d.retry.Clicked(gtx) {
		p.loadDecider(s)
	}
	if v, done := d.update.settle(s); done {
		p.applyDeciderList(s, v)
	}
	if d.data.Selected != "" || !d.update.running() {
		if v, done := d.check.settle(s); done {
			p.applyCheck(s, v)
		}
	}
	if d.change.Clicked(gtx) {
		d.expanded = !d.expanded
	}
	if d.row.Clicked(gtx) && !d.saving {
		p.activateDecider(s, d.current())
	}
	p.chooseDecider(gtx, s)
}

func (p *presetPanel) applyDeciderList(s *scene, v state.CallView) {
	d := &p.decider
	wasSave := d.saving
	d.saving = false
	data, err := decodeCall[rpc.DeciderListResponse](v)
	if err != nil {
		if d.data.Selected == "" {
			d.check.release(s.out)
		}
		d.message = err.Error()
		s.announce(platform.AnnounceFailure, d.message)
		return
	}
	if !wasSave && d.choices != nil {
		if data.Selected == d.data.Selected && data.Resolved == d.data.Resolved {
			return
		}
		d.check.release(s.out)
		d.outcome, d.checkError = "", ""
	}
	d.data = data
	if count := len(data.Candidates) + 1; len(d.choices) != count {
		d.choices = make([]Choice, count)
	}
	if wasSave {
		p.checkDecider(s)
	}
}

func (d *deciderPicker) current() rpc.DeciderCandidate {
	spec := cmp.Or(d.data.Selected, d.data.Resolved)
	for _, c := range d.data.Candidates {
		if c.Spec == spec {
			c.Spec = d.data.Selected
			return c
		}
	}
	return rpc.DeciderCandidate{Spec: d.data.Selected, Label: spec}
}

func (d *deciderPicker) candidate(i int) rpc.DeciderCandidate {
	if i == 0 {
		return rpc.DeciderCandidate{Label: "Automatic", Authenticated: true}
	}
	return d.data.Candidates[i-1]
}

func (p *presetPanel) chooseDecider(gtx layout.Context, s *scene) {
	d := &p.decider
	if !d.expanded {
		return
	}
	for i := range d.choices {
		if d.choices[i].Clicked(gtx) && !d.saving {
			p.activateDecider(s, d.candidate(i))
			return
		}
	}
}

func (p *presetPanel) activateDecider(s *scene, c rpc.DeciderCandidate) {
	d := &p.decider
	if !c.Authenticated && c.Provider != "" {
		thread := state.ThreadKey{Endpoint: p.endpoint, Thread: p.thread.Thread}
		s.env.Open(shell.Route{Panel: "login", Thread: thread, Context: c.Provider})
		return
	}
	if c.Spec == d.data.Selected {
		p.checkDecider(s)
		return
	}
	d.check.release(s.out)
	d.message = ""
	d.saving = true
	d.update.start(s, request{endpoint: p.endpoint, method: rpc.MethodDeciderSet, params: rpc.DeciderSetParams{Spec: c.Spec}})
}

func (p *presetPanel) checkDecider(s *scene) {
	d := &p.decider
	d.outcome, d.checkError = "", ""
	p.loadDecider(s)
	d.check.start(s, request{endpoint: p.endpoint, method: rpc.MethodDeciderCheck, params: rpc.DeciderCheckParams{Spec: d.data.Selected}})
}

func (p *presetPanel) applyCheck(s *scene, v state.CallView) {
	d := &p.decider
	result, err := decodeCall[rpc.DeciderCheckResponse](v)
	if err == nil && result.OK {
		d.outcome = "Ready"
		s.announce(platform.AnnounceCompletion, d.status(d.current()))
		return
	}
	d.outcome = "Unavailable"
	if err != nil {
		d.checkError = err.Error()
	} else if result.Error != nil {
		d.checkError = result.Error.Message
		if result.Error.Kind == "signin" {
			d.requireLogin()
		}
	}
	s.announce(platform.AnnounceFailure, cmp.Or(d.checkError, d.status(d.current())))
}

func (d *deciderPicker) requireLogin() {
	provider := d.current().Provider
	for i, c := range d.data.Candidates {
		if c.Provider == provider && provider != "" {
			d.data.Candidates[i].Authenticated = false
		}
	}
}

func (d *deciderPicker) status(c rpc.DeciderCandidate) string {
	if d.saving {
		return "Saving"
	}
	label := c.Label
	if d.data.Selected == "" {
		label = "Automatic · " + label
	}
	switch {
	case d.check.running():
		return label + " · Checking"
	case !c.Authenticated && c.Provider != "":
		return label + " · Sign in with /login " + c.Provider
	default:
		return label + " · " + cmp.Or(d.outcome, "Not checked")
	}
}

func (d *deciderPicker) rows(s *scene) []layout.Widget {
	if d.choices == nil {
		if d.message == "" {
			return []layout.Widget{s.note("Decider · Loading")}
		}
		return []layout.Widget{
			s.note("Decider · Unavailable"),
			s.alert("Could not load decider: " + d.message),
			func(gtx layout.Context) layout.Dimensions {
				return d.retry.Layout(gtx, s.frame, s.env, "Retry decider", Secondary)
			},
		}
	}
	out := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return d.summary(gtx, s) }}
	if d.message != "" {
		out = append(out, s.alert(d.message))
	}
	if d.expanded {
		for i := range d.choices {
			out = append(out, func(gtx layout.Context) layout.Dimensions {
				return d.choices[i].Layout(gtx, s.frame, s.env, d.option(i))
			})
		}
	}
	return out
}

func (d *deciderPicker) summary(gtx layout.Context, s *scene) layout.Dimensions {
	label := "Change decider"
	if d.expanded {
		label = "Hide choices"
	}
	c := d.current()
	o := Option{Label: "Decider · " + d.status(c), Description: "Check the model for all threads on this endpoint.", Disabled: d.saving}
	if !c.Authenticated && c.Provider != "" {
		o.Description = "Sign in to use this model on this endpoint."
	} else if d.checkError != "" && !o.Disabled {
		o.Description = d.checkError
	}
	start := len(s.frame.ring)
	child := gtx
	child.Constraints.Min = image.Point{}
	button, size := recordSize(child, func(gtx layout.Context) layout.Dimensions {
		return d.change.Layout(gtx, s.frame, s.env, label, Quiet)
	})
	split := len(s.frame.ring)
	gap := chrome.Dp(gtx, theme.Space2)
	width := gtx.Constraints.Max.X
	remaining := width - gap - size.X
	if remaining >= width/2 {
		child.Constraints.Max.X = remaining
	}
	row, status := recordSize(child, func(gtx layout.Context) layout.Dimensions {
		return d.row.Item(gtx, s.frame, s.env, o)
	})
	s.frame.footerLast(start, split)
	if remaining < width/2 {
		row.Add(gtx.Ops)
		chrome.Place(gtx, image.Pt(0, status.Y+gap), button)
		return layout.Dimensions{Size: image.Pt(width, status.Y+gap+size.Y)}
	}
	height := max(status.Y, size.Y)
	chrome.Place(gtx, image.Pt(0, (height-status.Y)/2), row)
	chrome.Place(gtx, image.Pt(width-size.X, (height-size.Y)/2), button)
	return layout.Dimensions{Size: image.Pt(width, height)}
}

func (d *deciderPicker) option(i int) Option {
	c := d.candidate(i)
	o := Option{Label: c.Label, Description: cmp.Or(c.Spec, "Use the default for this endpoint."), Selected: c.Spec == d.data.Selected, Disabled: d.saving}
	if !c.Authenticated && c.Provider != "" {
		o.Label += " · Sign in with /login " + c.Provider
	}
	if o.Selected {
		o.Description = "Selected · " + o.Description
	}
	return o
}
