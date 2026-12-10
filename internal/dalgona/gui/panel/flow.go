//go:build gui

package panel

import (
	"fmt"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type flowPanel struct {
	thread      state.ThreadKey
	filter      field
	pathFilter  string
	call        pending
	loaded      bool
	data        rpc.FlowQueryResult
	readErr     string
	refreshBtn  Button
	quoteClicks []Button
}

func (f *flowPanel) open(r shell.Route) {
	*f = flowPanel{
		thread:     r.Thread,
		pathFilter: r.Context,
		filter:     newField("Symbol filter", linePolicy),
	}
}

func (f *flowPanel) release(out *[]state.Intent) {
	f.call.release(out)
}

func (f *flowPanel) textInputFocused(gtx layout.Context) bool {
	return f.filter.editor != nil && gtx.Focused(f.filter.editor.Tag())
}

func (f *flowPanel) load(s *scene) {
	f.readErr = ""
	params := rpc.FlowQueryParams{
		ThreadID: f.thread.Thread,
		Symbol:   strings.TrimSpace(f.filter.text()),
		Path:     f.pathFilter,
	}
	f.call.startCall(s, func(id state.CallID) state.Call {
		return state.FlowQueryCall(id, f.thread.Endpoint, params)
	})
}

func (f *flowPanel) settle(s *scene) {
	v, done := f.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.FlowQueryResult](v)
	if err != nil {
		f.readErr = err.Error()
		return
	}
	f.loaded = true
	f.data = res
	f.quoteClicks = make([]Button, len(res.Untouched))
}

func (f *flowPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if f.thread.Thread == "" {
		return noThread(gtx, s, "flow")
	}
	if !f.loaded && f.readErr == "" && !f.call.running() {
		f.load(s)
	}
	f.settle(s)
	ev := f.filter.update(gtx, s.frame)
	if (ev.submit || f.refreshBtn.Clicked(gtx)) && !f.call.running() {
		f.load(s)
	}
	f.handleQuotes(gtx, s)
	f.refreshBtn.Busy = ""
	if f.call.running() {
		f.refreshBtn.Busy = "Checking"
	}
	content := f.body(s)
	n, row := rows(content)
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return f.refreshBtn.Layout(gtx, s.frame, s.env, "Refresh", Secondary)
	}}
	return s.show(gtx, Content{
		Title:   titles["flow"],
		Context: ThreadContext(s.env.View, f.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (f *flowPanel) handleQuotes(gtx layout.Context, s *scene) {
	if s.env.Quote == nil {
		return
	}
	for i := range min(len(f.quoteClicks), len(f.data.Untouched)) {
		if f.quoteClicks[i].Clicked(gtx) {
			c := f.data.Untouched[i]
			s.env.Quote(fmt.Sprintf("@%s:%d inspect untouched caller of %s", c.Path, c.Line, c.Symbol))
			s.close()
			return
		}
	}
}

func (f *flowPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{func(gtx layout.Context) layout.Dimensions { return f.filter.layout(gtx, s) }}
	if f.pathFilter != "" {
		out = append(out, s.note("Scoped to "+f.pathFilter))
	}
	if f.readErr != "" {
		return append(out, s.alert("Could not inspect callers: "+f.readErr))
	}
	if !f.loaded {
		return append(out, s.note("Inspecting callers across the workspace…"))
	}
	if len(f.data.Symbols) > 0 {
		out = append(out, s.note("Changed symbols: "+strings.Join(f.data.Symbols, ", ")))
	}
	out = append(out, f.untouchedWidgets(s)...)
	out = append(out, f.updatedWidgets(s)...)
	return out
}

func (f *flowPanel) untouchedWidgets(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend(fmt.Sprintf("Untouched callers (%d)", len(f.data.Untouched)))}
	if len(f.data.Untouched) == 0 {
		return append(out, s.note("No untouched callers found."))
	}
	for i := range f.data.Untouched {
		idx := i
		c := f.data.Untouched[idx]
		out = append(out, f.callerRow(s, c, &f.quoteClicks[idx]))
	}
	return out
}

func (f *flowPanel) updatedWidgets(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend(fmt.Sprintf("Updated callers (%d)", len(f.data.Updated)))}
	if len(f.data.Updated) == 0 {
		return append(out, s.note("No updated callers found."))
	}
	for _, c := range f.data.Updated {
		out = append(out, f.callerRow(s, c, nil))
	}
	return out
}

func (f *flowPanel) callerRow(s *scene, c rpc.FlowCaller, quoteBtn *Button) layout.Widget {
	status := "Untouched"
	if c.Updated {
		status = "Updated"
	}
	head := fmt.Sprintf("%s:%d · %s · %s", c.Path, c.Line, c.Symbol, status)
	return func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				if c.Snippet == "" {
					return s.code(head)(gtx)
				}
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(s.code(head)),
					layout.Rigid(s.note(strings.TrimSpace(c.Snippet))),
				)
			}),
		}
		if quoteBtn != nil && s.env.Quote != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return quoteBtn.Layout(gtx, s.frame, s.env, "Quote", Quiet)
			}))
		}
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
	}
}
