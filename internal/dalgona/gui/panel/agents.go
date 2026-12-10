//go:build gui

package panel

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strings"
	"time"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	topologyNarrowCutoff theme.Dp = 480
	topologyCanvasHeight theme.Dp = 280
	topologyCompileLimit          = 2 * time.Second
)

type agentsPanel struct {
	thread     state.ThreadKey
	call       pending
	loaded     bool
	data       rpc.TopologyReadResult
	readErr    string
	compileErr string
	cacheKey   string
	compiled   *figure.List
	viewer     figure.TopologyViewer
	zoomInBtn  Button
	zoomOutBtn Button
	fitBtn     Button
	refreshBtn Button
	nodeClicks []Button
}

func (a *agentsPanel) open(r shell.Route) {
	*a = agentsPanel{thread: r.Thread}
}

func (a *agentsPanel) release(out *[]state.Intent) {
	a.call.release(out)
}

func (a *agentsPanel) load(s *scene) {
	a.readErr = ""
	a.call.startCall(s, func(id state.CallID) state.Call {
		return state.TopologyReadCall(id, a.thread.Endpoint, rpc.TopologyReadParams{ThreadID: a.thread.Thread})
	})
}

func (a *agentsPanel) settle(s *scene) {
	v, done := a.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.TopologyReadResult](v)
	if err != nil {
		a.readErr = err.Error()
		return
	}
	a.loaded = true
	a.data = res
	a.cacheKey = ""
	a.nodeClicks = make([]Button, len(res.Nodes))
}

func (a *agentsPanel) ensureCompiled(s *scene) {
	if !a.loaded {
		return
	}
	d2 := figure.TopologyD2(a.data)
	if d2 == "" {
		a.compiled, a.compileErr = nil, ""
		a.viewer.Set("", nil, s.env.Shaper, topologyFaces())
		return
	}
	key := string(s.env.Theme) + "\x00" + d2
	if key == a.cacheKey {
		return
	}
	a.cacheKey = key
	ctx, cancel := context.WithTimeout(context.Background(), topologyCompileLimit)
	defer cancel()
	list, err := figure.CompileTopologyD2(ctx, d2, figurePalette(s.env.Theme.Palette()))
	if err != nil {
		a.compiled, a.compileErr = nil, err.Error()
		a.viewer.Set("", nil, s.env.Shaper, topologyFaces())
		return
	}
	a.compiled, a.compileErr = list, ""
	a.viewer.Set(key, list, s.env.Shaper, topologyFaces())
}

func (a *agentsPanel) handleClicks(gtx layout.Context, s *scene) {
	if a.refreshBtn.Clicked(gtx) && !a.call.running() {
		a.load(s)
	}
	if a.zoomInBtn.Clicked(gtx) {
		a.viewer.ZoomIn()
	}
	if a.zoomOutBtn.Clicked(gtx) {
		a.viewer.ZoomOut()
	}
	if a.fitBtn.Clicked(gtx) {
		a.viewer.ResetView()
	}
	for i := range min(len(a.nodeClicks), len(a.data.Nodes)) {
		if a.nodeClicks[i].Clicked(gtx) && s.env.Navigate != nil {
			s.env.Navigate(state.ThreadKey{Endpoint: a.thread.Endpoint, Thread: a.data.Nodes[i].ID})
			s.close()
			return
		}
	}
}

func (a *agentsPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if a.thread.Thread == "" {
		return noThread(gtx, s, "agents")
	}
	if !a.loaded && a.readErr == "" && !a.call.running() {
		a.load(s)
	}
	a.settle(s)
	a.ensureCompiled(s)
	a.handleClicks(gtx, s)
	a.refreshBtn.Busy = ""
	if a.call.running() {
		a.refreshBtn.Busy = "Refreshing"
	}
	content := a.body(gtx, s)
	n, row := rows(content)
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return a.refreshBtn.Layout(gtx, s.frame, s.env, "Refresh", Secondary)
	}}
	return s.show(gtx, Content{
		Title:   titles["agents"],
		Context: ThreadContext(s.env.View, a.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (a *agentsPanel) body(gtx layout.Context, s *scene) []layout.Widget {
	if a.readErr != "" {
		return []layout.Widget{s.alert("Could not load agent topology: " + a.readErr)}
	}
	if !a.loaded {
		return []layout.Widget{s.note("Loading subagent topology…")}
	}
	head := fmt.Sprintf("Working %d · Done %d · Failed %d", a.data.ActiveCount, a.data.DoneCount, a.data.FailedCount)
	if a.data.Recipe != "" {
		head = "Recipe: " + a.data.Recipe + " · " + head
	}
	out := []layout.Widget{s.legend(head)}
	narrow := gtx.Constraints.Max.X < chrome.Dp(gtx, topologyNarrowCutoff)
	if !narrow && a.viewer.Ready() {
		out = append(out, a.toolbarWidget(s), a.canvasWidget(s))
	} else if a.compileErr != "" {
		out = append(out, s.note("Topology diagram fallback active: "+a.compileErr))
	}
	out = append(out, a.treeWidgets(s)...)
	return out
}

func (a *agentsPanel) toolbarWidget(s *scene) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		zoomLabel := fmt.Sprintf("%.0f%%", a.viewer.Zoom()*100)
		return flow(gtx, []layout.Widget{
			func(gtx layout.Context) layout.Dimensions {
				return a.zoomOutBtn.Layout(gtx, s.frame, s.env, "Zoom out", Quiet)
			},
			func(gtx layout.Context) layout.Dimensions {
				return a.zoomInBtn.Layout(gtx, s.frame, s.env, "Zoom in", Quiet)
			},
			func(gtx layout.Context) layout.Dimensions { return a.fitBtn.Layout(gtx, s.frame, s.env, "Fit", Quiet) },
			s.note("Zoom " + zoomLabel + " · Drag to pan"),
		})
	}
}

func (a *agentsPanel) canvasWidget(s *scene) layout.Widget {
	p := s.env.Theme.Palette()
	return func(gtx layout.Context) layout.Dimensions {
		h := chrome.Dp(gtx, topologyCanvasHeight)
		box := gtx
		box.Constraints = layout.Exact(image.Pt(gtx.Constraints.Max.X, h))
		return a.viewer.Layout(box, p.Canvas, p.Line)
	}
}

func (a *agentsPanel) treeWidgets(s *scene) []layout.Widget {
	lines := figure.TopologyTextLines(a.data)
	if len(lines) == 0 {
		return []layout.Widget{s.note("No subagents are running in this thread.")}
	}
	out := []layout.Widget{s.legend("Agent lanes")}
	for i := range lines {
		idx := i
		line := lines[idx]
		node := a.data.Nodes[idx]
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			children := []layout.FlexChild{layout.Flexed(1, s.code(line))}
			if node.ID != "" && s.env.Navigate != nil && strings.HasPrefix(node.ID, "thread") {
				children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return a.nodeClicks[idx].Layout(gtx, s.frame, s.env, "Open", Quiet)
				}))
			}
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
		})
	}
	return out
}

func topologyFaces() figure.Faces {
	return figure.Faces{Sans: platform.ProseFace, Mono: platform.CodeFace}
}

func figurePalette(p theme.Palette) figure.Theme {
	conv := func(c color.NRGBA) figure.Color { return figure.Color{R: c.R, G: c.G, B: c.B, A: c.A} }
	return figure.Theme{
		Canvas:  conv(p.Canvas),
		Surface: conv(p.Surface),
		Tone:    conv(p.Tone),
		Line:    conv(p.Line),
		Strong:  conv(p.Strong),
		Text:    conv(p.Text),
		Dim:     conv(p.Dim),
		Accent:  conv(p.AccentText),
	}
}
