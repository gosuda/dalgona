//go:build gui

package panel

import (
	"cmp"
	"strconv"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type presetPanel struct {
	thread   state.ThreadKey
	endpoint client.EndpointID
	list     pending
	save     pending
	loaded   bool
	active   string
	selected string
	presets  []rpc.PresetItem
	choices  []Choice
	applyBtn Button
	retryBtn Button
	readErr  string
	saveErr  string
}

func (p *presetPanel) open(r shell.Route) {
	*p = presetPanel{thread: r.Thread}
}

func (p *presetPanel) release(out *[]state.Intent) {
	p.list.release(out)
	p.save.release(out)
}

func (p *presetPanel) load(s *scene) {
	p.readErr = ""
	p.endpoint = defaultEndpoint(s.env, p.thread.Endpoint)
	p.list.startCall(s, func(id state.CallID) state.Call {
		return state.PresetListCall(id, p.endpoint, rpc.PresetListParams{ThreadID: p.thread.Thread})
	})
}

func (p *presetPanel) settle(s *scene) {
	if v, done := p.list.settle(s); done {
		res, err := decodeCall[rpc.PresetListResult](v)
		if err != nil {
			p.readErr = err.Error()
		} else {
			p.loaded = true
			p.active = res.Active
			p.presets = res.Presets
			p.choices = make([]Choice, len(res.Presets))
			p.selected = cmp.Or(p.selected, res.Active)
		}
	}
	if v, done := p.save.settle(s); done {
		if v.State != state.CallSucceeded {
			p.saveErr = failure(v)
			s.announce(platform.AnnounceFailure, p.saveErr)
			return
		}
		p.active = p.selected
		p.saveErr = ""
		s.env.Submit(state.RefreshEndpoint{Endpoint: p.endpoint})
		s.announce(platform.AnnounceCompletion, "Preset set to "+p.selected)
		s.close()
	}
}

func (p *presetPanel) handleClicks(gtx layout.Context, s *scene) {
	if p.retryBtn.Clicked(gtx) {
		p.load(s)
	}
	for i := range min(len(p.choices), len(p.presets)) {
		if p.choices[i].Clicked(gtx) {
			p.selected = p.presets[i].Name
			p.saveErr = ""
		}
	}
	if p.applyBtn.Clicked(gtx) && p.selected != "" && !p.save.running() {
		p.saveErr = ""
		p.save.startCall(s, func(id state.CallID) state.Call {
			return state.PresetSetCall(id, p.endpoint, rpc.PresetSetParams{ThreadID: p.thread.Thread, Name: p.selected})
		})
	}
}

func (p *presetPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if !p.loaded && p.readErr == "" && !p.list.running() {
		p.load(s)
	}
	p.settle(s)
	p.handleClicks(gtx, s)
	content := p.body(s)
	if p.saveErr != "" {
		content = append(content, s.alert("Could not switch preset: "+p.saveErr))
	}
	p.applyBtn.Disabled = !p.loaded || p.selected == "" || p.selected == p.active
	p.applyBtn.Busy = ""
	if p.save.running() {
		p.applyBtn.Busy = "Applying"
	}
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return p.applyBtn.Layout(gtx, s.frame, s.env, "Apply preset", Point)
	}}
	n, row := rows(content)
	return s.show(gtx, Content{
		Title:   titles["preset"],
		Context: presetContext(s, p.thread, p.endpoint),
		Rows:    n,
		Row:     row,
		Actions: actions,
	})
}

func (p *presetPanel) body(s *scene) []layout.Widget {
	if p.readErr != "" {
		return []layout.Widget{
			s.alert("Could not load presets: " + p.readErr),
			func(gtx layout.Context) layout.Dimensions {
				return p.retryBtn.Layout(gtx, s.frame, s.env, "Try again", Secondary)
			},
		}
	}
	if !p.loaded {
		return []layout.Widget{s.note("Loading presets…")}
	}
	if len(p.presets) == 0 {
		return []layout.Widget{s.para("No presets are configured on this endpoint.")}
	}
	out := make([]layout.Widget, 0, len(p.presets)+1)
	if p.active != "" {
		out = append(out, s.note("Active preset: "+p.active))
	}
	for i := range p.presets {
		idx := i
		item := p.presets[idx]
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return p.choices[idx].Layout(gtx, s.frame, s.env, Option{
				Label:       item.Name,
				Description: presetDescription(item),
				Marker:      presetMarker(item, p.active),
				Selected:    item.Name == p.selected,
			})
		})
	}
	return out
}

func presetContext(s *scene, thread state.ThreadKey, ep client.EndpointID) string {
	if thread.Thread != "" {
		return ThreadContext(s.env.View, thread)
	}
	return EndpointContext(s.env.View, ep)
}

func presetDescription(item rpc.PresetItem) string {
	var parts []string
	if item.Default != "" {
		parts = append(parts, "default "+item.Default)
	}
	if item.Slow != "" {
		parts = append(parts, "slow "+item.Slow)
	}
	if item.Smol != "" {
		parts = append(parts, "smol "+item.Smol)
	}
	if len(item.Roles) > 0 {
		parts = append(parts, strconv.Itoa(len(item.Roles))+" roles")
	}
	return strings.Join(parts, " · ")
}

func presetMarker(item rpc.PresetItem, active string) string {
	if item.Name == active || item.Active {
		return "Active"
	}
	if item.Builtin {
		return "Built-in"
	}
	return ""
}
