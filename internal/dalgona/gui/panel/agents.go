//go:build gui

package panel

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strings"
	"sync"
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
	topologyRenderingMsg          = "Rendering topology diagram…"
)

type compileTopologyFn func(context.Context, string, figure.Theme) (*figure.List, error)

type compileJob struct {
	key     string
	d2      string
	palette figure.Theme
	fn      compileTopologyFn
	wake    func()
}

type topologyCompiler struct {
	mu         sync.Mutex
	wg         sync.WaitGroup
	key        string
	gen        uint64
	cancel     context.CancelFunc
	compiling  bool
	resultKey  string
	resultList *figure.List
	resultErr  string
	hasResult  bool
}

func (c *topologyCompiler) cancelAll() {
	c.mu.Lock()
	c.gen++
	cancel := c.cancel
	c.cancel = nil
	c.key = ""
	c.compiling = false
	c.hasResult = false
	c.resultKey = ""
	c.resultList = nil
	c.resultErr = ""
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *topologyCompiler) pending() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	pending := c.compiling || c.hasResult
	c.mu.Unlock()
	return pending
}

func (c *topologyCompiler) takeResult(key string) (*figure.List, string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.hasResult || c.resultKey != key {
		return nil, "", false
	}
	list, errMsg := c.resultList, c.resultErr
	c.hasResult = false
	c.resultKey = ""
	c.resultList = nil
	c.resultErr = ""
	return list, errMsg, true
}

func (c *topologyCompiler) start(job compileJob) bool {
	c.mu.Lock()
	if c.compiling && c.key == job.key {
		c.mu.Unlock()
		return false
	}
	c.gen++
	gen := c.gen
	prevCancel := c.cancel
	ctx, cancel := context.WithTimeout(context.Background(), topologyCompileLimit)
	c.key = job.key
	c.cancel = cancel
	c.compiling = true
	c.hasResult = false
	c.resultKey = ""
	c.resultList = nil
	c.resultErr = ""
	c.wg.Add(1)
	c.mu.Unlock()
	if prevCancel != nil {
		prevCancel()
	}
	go c.run(ctx, cancel, gen, job)
	return true
}

func (c *topologyCompiler) run(ctx context.Context, cancel context.CancelFunc, gen uint64, job compileJob) {
	defer c.wg.Done()
	defer cancel()
	list, err := job.fn(ctx, job.d2, job.palette)
	c.finish(gen, job, list, err)
}

func (c *topologyCompiler) finish(gen uint64, job compileJob, list *figure.List, err error) {
	c.mu.Lock()
	if gen != c.gen {
		c.mu.Unlock()
		return
	}
	c.compiling = false
	c.cancel = nil
	c.hasResult = true
	c.resultKey = job.key
	if err != nil {
		c.resultErr = err.Error()
		c.resultList = nil
	} else {
		c.resultErr = ""
		c.resultList = list
	}
	c.mu.Unlock()
	if job.wake != nil {
		job.wake()
	}
}

type agentsPanel struct {
	thread     state.ThreadKey
	call       pending
	loaded     bool
	data       rpc.TopologyReadResult
	readErr    string
	compileErr string
	cacheKey   string
	viewer     figure.TopologyViewer
	compiler   *topologyCompiler
	compile    compileTopologyFn
	zoomInBtn  Button
	zoomOutBtn Button
	fitBtn     Button
	refreshBtn Button
	nodeClicks []Button
}

func (a *agentsPanel) cancelCompile() {
	if a.compiler == nil {
		return
	}
	a.compiler.cancelAll()
	a.compiler = nil
}

func (a *agentsPanel) open(r shell.Route) {
	a.cancelCompile()
	compile := a.compile
	*a = agentsPanel{thread: r.Thread, compile: compile}
}

func (a *agentsPanel) release(out *[]state.Intent) {
	a.call.release(out)
	a.cancelCompile()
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
		a.cancelCompile()
		a.cacheKey = ""
		a.compileErr = ""
		a.viewer.Set("", nil, s.env.Shaper, topologyFaces())
		return
	}
	key := string(s.env.Theme) + "\x00" + d2
	if a.drainCompileResult(s, key) {
		return
	}
	if key == a.cacheKey {
		return
	}
	a.startCompile(s, key, d2)
}

func (a *agentsPanel) drainCompileResult(s *scene, key string) bool {
	if a.compiler == nil {
		return false
	}
	list, errMsg, ok := a.compiler.takeResult(key)
	if !ok {
		return false
	}
	a.cacheKey = key
	if errMsg != "" {
		a.compileErr = errMsg
		a.viewer.Set("", nil, s.env.Shaper, topologyFaces())
		return true
	}
	a.compileErr = ""
	a.viewer.Set(key, list, s.env.Shaper, topologyFaces())
	return true
}

func (a *agentsPanel) startCompile(s *scene, key, d2 string) {
	if a.compiler == nil {
		a.compiler = &topologyCompiler{}
	}
	fn := a.compile
	if fn == nil {
		fn = figure.CompileTopologyD2
	}
	if a.compiler.start(compileJob{
		key:     key,
		d2:      d2,
		palette: figurePalette(s.env.Theme.Palette()),
		fn:      fn,
		wake:    s.env.Wake,
	}) {
		a.compileErr = ""
	}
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
	if !narrow && a.compiler.pending() {
		out = append(out, s.note(topologyRenderingMsg))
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
