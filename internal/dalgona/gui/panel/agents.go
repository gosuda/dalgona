//go:build gui

package panel

import (
	"cmp"
	"context"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strconv"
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
	"github.com/gosuda/dalgona/internal/uilanguage"
)

const (
	topologyNarrowCutoff theme.Dp = 480
	topologyCanvasHeight theme.Dp = 280
	topologyCompileLimit          = 2 * time.Second
	topologyRenderingMsg          = "Rendering topology diagram…"
)

type agentsTab uint8

const (
	agentsTabCards agentsTab = iota
	agentsTabGraph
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
	thread      state.ThreadKey
	call        pending
	loaded      bool
	data        rpc.TopologyReadResult
	readErr     string
	compileErr  string
	cacheKey    string
	tab         agentsTab
	viewer      figure.TopologyViewer
	compiler    *topologyCompiler
	compile     compileTopologyFn
	cardsTabBtn Button
	graphTabBtn Button
	zoomInBtn   Button
	zoomOutBtn  Button
	fitBtn      Button
	refreshBtn  Button
	nodeClicks  []Button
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
	*a = agentsPanel{thread: r.Thread, compile: compile, tab: agentsTabCards}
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

func (a *agentsPanel) ensureCompiled(gtx layout.Context, s *scene) {
	narrow := gtx.Constraints.Max.X < chrome.Dp(gtx, topologyNarrowCutoff)
	if !a.loaded || a.tab != agentsTabGraph || narrow {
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
	key := strconv.Itoa(int(s.env.Theme)) + "\x00" + d2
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
	a.handleTabClicks(gtx)
	a.handleViewerClicks(gtx)
	a.handleNodeClicks(gtx, s)
}

func (a *agentsPanel) handleTabClicks(gtx layout.Context) {
	if a.cardsTabBtn.Clicked(gtx) {
		a.tab = agentsTabCards
		a.cancelCompile()
	}
	if a.graphTabBtn.Clicked(gtx) {
		a.tab = agentsTabGraph
	}
}

func (a *agentsPanel) handleViewerClicks(gtx layout.Context) {
	if a.zoomInBtn.Clicked(gtx) {
		a.viewer.ZoomIn()
	}
	if a.zoomOutBtn.Clicked(gtx) {
		a.viewer.ZoomOut()
	}
	if a.fitBtn.Clicked(gtx) {
		a.viewer.ResetView()
	}
}

func (a *agentsPanel) handleNodeClicks(gtx layout.Context, s *scene) {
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
	a.handleClicks(gtx, s)
	a.ensureCompiled(gtx, s)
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
	head := fmt.Sprintf("%s %d · %s %d · %s %d",
		uilanguage.Working.Label().Word, a.data.ActiveCount,
		uilanguage.Done.Label().Word, a.data.DoneCount,
		uilanguage.Failed.Label().Word, a.data.FailedCount,
	)
	if a.data.Recipe != "" {
		head = "Recipe: " + a.data.Recipe + " · " + head
	}
	out := []layout.Widget{s.legend(head), a.tabBarWidget(s)}
	if a.tab == agentsTabGraph {
		return append(out, a.graphBody(gtx, s)...)
	}
	return append(out, a.waveCardsWidgets(s)...)
}

func (a *agentsPanel) tabBarWidget(s *scene) layout.Widget {
	cardsKind, graphKind := Secondary, Quiet
	if a.tab == agentsTabGraph {
		cardsKind, graphKind = Quiet, Secondary
	}
	return func(gtx layout.Context) layout.Dimensions {
		return flow(gtx, []layout.Widget{
			func(gtx layout.Context) layout.Dimensions {
				return a.cardsTabBtn.Layout(gtx, s.frame, s.env, "Cards", cardsKind)
			},
			func(gtx layout.Context) layout.Dimensions {
				return a.graphTabBtn.Layout(gtx, s.frame, s.env, "Graph", graphKind)
			},
		})
	}
}

func (a *agentsPanel) graphBody(gtx layout.Context, s *scene) []layout.Widget {
	narrow := gtx.Constraints.Max.X < chrome.Dp(gtx, topologyNarrowCutoff)
	if narrow {
		out := []layout.Widget{s.note("Graph view requires at least 480dp width; showing wave lanes.")}
		return append(out, a.waveLaneWidgets(s)...)
	}
	var out []layout.Widget
	if a.viewer.Ready() {
		out = append(out, a.toolbarWidget(s), a.canvasWidget(s))
	} else if a.compileErr != "" {
		out = append(out, s.note("Topology diagram fallback active: "+a.compileErr))
		out = append(out, a.waveLaneWidgets(s)...)
	}
	if a.compiler.pending() {
		out = append(out, s.note(topologyRenderingMsg))
	}
	if len(out) == 0 {
		out = append(out, a.waveLaneWidgets(s)...)
	}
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

type waveNode struct {
	index int
	node  rpc.TopologyNode
}

type agentWave struct {
	wave  int
	nodes []waveNode
}

func computeAgentWaves(res rpc.TopologyReadResult) []agentWave {
	if len(res.Nodes) == 0 {
		return nil
	}
	deps := collectWaveDeps(res)
	memo := make(map[string]int, len(res.Nodes))
	visiting := make(map[string]bool, len(res.Nodes))
	byWave := map[int][]waveNode{}
	for i, n := range res.Nodes {
		if n.Role == "root" {
			continue
		}
		w := nodeWave(n.ID, deps, memo, visiting)
		byWave[w] = append(byWave[w], waveNode{index: i, node: n})
	}
	keys := make([]int, 0, len(byWave))
	for w := range byWave {
		keys = append(keys, w)
	}
	slices.Sort(keys)
	out := make([]agentWave, 0, len(keys))
	for _, w := range keys {
		out = append(out, agentWave{wave: w, nodes: byWave[w]})
	}
	return out
}

func collectWaveDeps(res rpc.TopologyReadResult) map[string][]string {
	known := make(map[string]bool, len(res.Nodes))
	deps := make(map[string][]string, len(res.Nodes))
	for _, n := range res.Nodes {
		if n.Role == "root" {
			continue
		}
		known[n.ID] = true
	}
	for _, n := range res.Nodes {
		if !known[n.ID] {
			continue
		}
		for _, dep := range n.Needs {
			addWaveDep(deps, known, n.ID, dep)
		}
	}
	for _, e := range res.Edges {
		if e.Kind == "mail" {
			continue
		}
		addWaveDep(deps, known, e.To, e.From)
	}
	return deps
}

func addWaveDep(deps map[string][]string, known map[string]bool, to, from string) {
	if known[from] && known[to] && from != to && !slices.Contains(deps[to], from) {
		deps[to] = append(deps[to], from)
	}
}

func nodeWave(id string, deps map[string][]string, memo map[string]int, visiting map[string]bool) int {
	if w, ok := memo[id]; ok {
		return w
	}
	if visiting[id] {
		return 1
	}
	visiting[id] = true
	maxDep := 0
	for _, dep := range deps[id] {
		maxDep = max(maxDep, nodeWave(dep, deps, memo, visiting))
	}
	delete(visiting, id)
	w := maxDep + 1
	memo[id] = w
	return w
}

func (a *agentsPanel) waveCardsWidgets(s *scene) []layout.Widget {
	waves := computeAgentWaves(a.data)
	if len(waves) == 0 {
		return []layout.Widget{s.note("No subagents are running in this thread.")}
	}
	var out []layout.Widget
	for _, w := range waves {
		out = append(out, s.legend(fmt.Sprintf("Wave %d (%d)", w.wave, len(w.nodes))))
		for _, wn := range w.nodes {
			out = append(out, a.agentCardWidget(s, wn))
		}
	}
	return out
}

func (a *agentsPanel) agentCardWidget(s *scene, wn waveNode) layout.Widget {
	n := wn.node
	idx := wn.index
	status, stateWord := topologyState(n.State)
	title := cmp.Or(n.Label, n.ID)
	dur := formatTopologyDuration(n.DurationMs)
	spec := formatNodeSpecLine(n)
	scope := formatNodeScopeLine(n)
	summary := cmp.Or(n.Summary, defaultNodeSummary(status, stateWord))
	p := s.env.Theme.Palette()
	return func(gtx layout.Context) layout.Dimensions {
		return chrome.Card(gtx, s.env.Theme, theme.RadiusCard, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(dpUnit(theme.Space3)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Baseline}.Layout(gtx,
							layout.Flexed(1, s.text(legendText(p), title)),
							layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
							layout.Rigid(s.text(agentStateStyle(p, status), agentHeaderMeta(stateWord, dur))),
						)
					}),
					layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout),
					layout.Rigid(s.note(spec)),
					layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout),
					layout.Rigid(s.code(scope)),
					layout.Rigid(layout.Spacer{Height: dpUnit(theme.Space1)}.Layout),
					layout.Rigid(a.cardFooterLine(s, idx, n, summary)),
				)
			})
		})
	}
}

func (a *agentsPanel) cardFooterLine(s *scene, idx int, n rpc.TopologyNode, summary string) layout.Widget {
	if !a.canOpenNode(s, n) {
		return s.note(summary)
	}
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, s.note(summary)),
			layout.Rigid(layout.Spacer{Width: dpUnit(theme.Space2)}.Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return a.nodeClicks[idx].Layout(gtx, s.frame, s.env, "Open", Quiet)
			}),
		)
	}
}

func (a *agentsPanel) canOpenNode(s *scene, n rpc.TopologyNode) bool {
	if n.ID == "" || s.env.Navigate == nil || s.env.View == nil {
		return false
	}
	key := state.ThreadKey{Endpoint: a.thread.Endpoint, Thread: n.ID}
	if _, ok := s.env.View.Thread(key); ok {
		return true
	}
	_, ok := s.env.View.Summary(key)
	return ok
}

func (a *agentsPanel) waveLaneWidgets(s *scene) []layout.Widget {
	waves := computeAgentWaves(a.data)
	if len(waves) == 0 {
		return []layout.Widget{s.note("No subagents are running in this thread.")}
	}
	out := []layout.Widget{s.legend("Wave lanes")}
	for _, w := range waves {
		for i, wn := range w.nodes {
			branch := "├─ "
			if i == len(w.nodes)-1 {
				branch = "└─ "
			}
			line := formatWaveLaneLine(w.wave, branch, wn.node)
			idx, node := wn.index, wn.node
			out = append(out, func(gtx layout.Context) layout.Dimensions {
				children := []layout.FlexChild{layout.Flexed(1, s.code(line))}
				if a.canOpenNode(s, node) {
					children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return a.nodeClicks[idx].Layout(gtx, s.frame, s.env, "Open", Quiet)
					}))
				}
				return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx, children...)
			})
		}
	}
	return out
}

func formatWaveLaneLine(wave int, branch string, n rpc.TopologyNode) string {
	title := cmp.Or(n.Label, n.ID)
	_, word := topologyState(n.State)
	parts := []string{fmt.Sprintf("W%d %s[%s] %s", wave, branch, word, title)}
	if n.Model != "" {
		parts = append(parts, n.Model)
	}
	if dur := formatTopologyDuration(n.DurationMs); dur != "" {
		parts = append(parts, dur)
	}
	if len(n.Needs) > 0 {
		parts = append(parts, "needs "+strings.Join(n.Needs, ", "))
	}
	return strings.Join(parts, " · ")
}

func agentHeaderMeta(stateWord, dur string) string {
	if dur == "" {
		return stateWord
	}
	return stateWord + " · " + dur
}

func agentStateStyle(p theme.Palette, status uilanguage.State) chrome.TextStyle {
	st := noteText(p)
	switch status {
	case uilanguage.Failed:
		st.Color = p.FailedText
		st.Weight = theme.WeightStrong
	case uilanguage.Working:
		st.Color = p.AccentText
		st.Weight = theme.WeightTitle
	case uilanguage.Offline:
		st.Color = p.WarningText
	case uilanguage.Unknown, uilanguage.Waiting, uilanguage.Done, uilanguage.Declined, uilanguage.TimedOut, uilanguage.Ready, uilanguage.Stopped:
	}
	return st
}

func formatNodeSpecLine(n rpc.TopologyNode) string {
	var parts []string
	if n.Role != "" {
		parts = append(parts, n.Role)
	}
	if n.Model != "" {
		parts = append(parts, n.Model)
	}
	if len(parts) == 0 {
		return "role unassigned"
	}
	return strings.Join(parts, " · ")
}

func formatNodeScopeLine(n rpc.TopologyNode) string {
	var parts []string
	if len(n.Needs) > 0 {
		parts = append(parts, "needs "+strings.Join(n.Needs, ", "))
	} else {
		parts = append(parts, "no dependencies")
	}
	if len(n.Writes) > 0 {
		parts = append(parts, "writes "+strings.Join(n.Writes, ", "))
	} else {
		parts = append(parts, "read-only")
	}
	return strings.Join(parts, " · ")
}

func defaultNodeSummary(status uilanguage.State, stateWord string) string {
	if status == uilanguage.Waiting {
		return "Waiting on dependencies."
	}
	if status == uilanguage.Done {
		return "Completed."
	}
	return stateWord
}

func topologyState(raw string) (uilanguage.State, string) {
	status := uilanguage.Topology(strings.ToLower(strings.TrimSpace(raw)))
	return status, cmp.Or(status.Label().Word, "Unknown")
}

func formatTopologyDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	switch {
	case ms < 1000:
		return fmt.Sprintf("%d ms", ms)
	case ms < 60_000:
		return fmt.Sprintf("%ds", ms/1000)
	case ms < 3_600_000:
		return fmt.Sprintf("%dm %02ds", ms/60_000, ms/1000%60)
	default:
		return fmt.Sprintf("%dh %02dm", ms/3_600_000, ms/60_000%60)
	}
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
