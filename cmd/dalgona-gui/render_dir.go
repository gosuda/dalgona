//go:build gui

package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gioui.org/f32"
	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/composer"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	gmath "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const (
	renderEndpointID client.EndpointID = "local"
	renderWindowID   state.WindowID    = "render-window"
	renderThreadID                     = "thread-gui-polish"
	renderStreamID                     = "render-stream-1"
	renderHistoryID                    = "render-history-1"
	renderPathRev                      = "render-path-1"
	renderRequestID                    = "req-approve-1"
	renderBaseUnix   int64             = 1_790_000_000
	renderSettleMax                    = 40
	renderWakeWait                     = 25 * time.Millisecond
)

type renderScene struct {
	name          string
	width         int
	height        int
	theme         theme.Name
	modal         bool
	decision      bool
	paletteQuery  string
	drawer        string
	panel         string
	panelLabel    string
	narrowSidebar bool
}

func defaultRenderScenes() []renderScene {
	return []renderScene{
		{name: "wide-dark.png", width: 1280, height: 820, theme: theme.Night},
		{name: "wide-light.png", width: 1280, height: 820, theme: theme.Day},
		{name: "narrow-dark.png", width: 640, height: 820, theme: theme.Night},
		{name: "modal-panel-dark.png", width: 1280, height: 820, theme: theme.Night, modal: true},
		{name: "decision-dark.png", width: 1280, height: 820, theme: theme.Night, decision: true},
		{name: "wide-dark-reduced-transparency.png", width: 1280, height: 820, theme: theme.Night.WithHighContrast()},
		{name: "palette-dark.png", width: 1280, height: 820, theme: theme.Night, paletteQuery: "se"},
		{name: "drawer-dark.png", width: 1280, height: 820, theme: theme.Night, drawer: "changes"},
		{name: "narrow-drawer-dark.png", width: 640, height: 820, theme: theme.Night, narrowSidebar: true},
		{name: "login-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "login", panelLabel: "Signed in"},
		{name: "preset-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "preset", panelLabel: "This thread"},
		{name: "usage-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "usage", panelLabel: "Provider quotas (4)"},
		{name: "agents-topology-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "agents", panelLabel: "Wave 1 (2)"},
		{name: "btw-dark.png", width: 1280, height: 820, theme: theme.Night, panel: "btw", panelLabel: "Answers stay outside the thread journal."},
	}
}

func configureHeadlessEnv() {
	if runtime.GOOS != "linux" {
		return
	}
	if os.Getenv("EGL_PLATFORM") != "" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return
	}
	_ = os.Setenv("EGL_PLATFORM", "surfaceless")
	if os.Getenv("LIBGL_ALWAYS_SOFTWARE") == "" {
		_ = os.Setenv("LIBGL_ALWAYS_SOFTWARE", "1")
	}
}

type renderAssets struct {
	shaper     *text.Shaper
	mathFont   *gmath.Font
	mathText   gmath.TextFace
	figureText *figure.TextFaces
}

func loadRenderAssets() (renderAssets, error) {
	shaper, err := platform.NewShaper()
	if err != nil {
		return renderAssets{}, fmt.Errorf("load bundled shaper: %w", err)
	}
	mathFont, mathText, err := loadMath()
	if err != nil {
		return renderAssets{}, err
	}
	fonts, err := bundledFigureFonts()
	if err != nil {
		return renderAssets{}, err
	}
	figureText, err := figure.NewTextFaces(fonts)
	if err != nil {
		return renderAssets{}, fmt.Errorf("parse bundled figure faces: %w", err)
	}
	return renderAssets{shaper: shaper, mathFont: mathFont, mathText: mathText, figureText: figureText}, nil
}

func renderScenesToDir(dir string) ([]string, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create render directory: %w", err)
	}
	configureHeadlessEnv()
	assets, err := loadRenderAssets()
	if err != nil {
		return nil, err
	}
	scenes := defaultRenderScenes()
	written := make([]string, 0, len(scenes))
	for _, sc := range scenes {
		path := filepath.Join(dir, sc.name)
		if err := renderSceneToFile(assets, sc, path); err != nil {
			return nil, fmt.Errorf("render %s: %w", sc.name, err)
		}
		written = append(written, path)
	}
	return written, nil
}

func renderSceneToFile(assets renderAssets, sc renderScene, path string) error {
	rig, err := newRenderRig(assets, sc)
	if err != nil {
		return err
	}
	defer rig.close()
	if err = rig.prepare(sc); err != nil {
		return err
	}
	ops := rig.layoutFrame()
	img, err := captureHeadless(sc.width, sc.height, ops)
	if err != nil {
		return err
	}
	return writePNG(path, img)
}

func captureHeadless(width, height int, ops *op.Ops) (*image.RGBA, error) {
	w, err := headless.NewWindow(width, height)
	if err != nil {
		return nil, fmt.Errorf("open headless window: %w", err)
	}
	defer w.Release()
	if err := w.Frame(ops); err != nil {
		return nil, fmt.Errorf("render headless frame: %w", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if err := w.Screenshot(img); err != nil {
		return nil, fmt.Errorf("capture headless screenshot: %w", err)
	}
	return img, nil
}

func writePNG(path string, img image.Image) (retErr error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create png %s: %w", path, err)
	}
	defer func() {
		if closeErr := f.Close(); retErr == nil && closeErr != nil {
			retErr = fmt.Errorf("close png %s: %w", path, closeErr)
		}
	}()
	if err := png.Encode(f, img); err != nil {
		return fmt.Errorf("encode png %s: %w", path, err)
	}
	return nil
}

type renderRig struct {
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	stateDir string
	port     *renderPort
	owner    *state.Owner
	frame    *shell.Shell
	views    *transcript.Transcript
	dock     *composer.Dock
	panels   *panel.Panels
	router   *input.Router
	wake     chan struct{}
	now      time.Time
	size     image.Point
	theme    theme.Name
	nodes    []input.SemanticNode
}

func newRenderRig(assets renderAssets, sc renderScene) (*renderRig, error) {
	stateDir, err := os.MkdirTemp("", "dalgona-gui-render-*")
	if err != nil {
		return nil, err
	}
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	port, err := newRenderPort(sc.decision)
	if err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, err
	}
	owner := state.New(signal, stateDir)
	port.owner = owner
	dock, err := composer.New(composer.Host{Wake: signal})
	if err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, err
	}
	views := transcript.New(transcript.Deps{
		Math: assets.mathFont, MathText: assets.mathText, FigureText: assets.figureText, Wake: signal,
	})
	panels := panel.New(nil, nil)
	sh := shell.New(shell.Config{
		Shaper: assets.shaper, Window: renderWindowID, Submit: owner.Submit, Wake: signal,
		Announce: func(platform.Announcement) {},
		Parts: shell.Parts{
			Transcript: views, Composer: dock, Request: decision.NewDock(),
			Panels: renderPanelRoutes(panels), Settlers: []shell.Settler{panels},
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = owner.Run(ctx, port)
	}()
	return &renderRig{
		ctx: ctx, cancel: cancel, done: done, stateDir: stateDir, port: port, owner: owner,
		frame: sh, views: views, dock: dock, panels: panels, router: new(input.Router),
		wake: wake, now: time.Unix(renderBaseUnix, 0).UTC(), size: image.Pt(sc.width, sc.height), theme: sc.theme,
	}, nil
}

func renderPanelRoutes(p *panel.Panels) map[string]shell.Panel {
	routes := map[string]shell.Panel{
		"changes": panel.NewChanges(),
	}
	for _, name := range panel.RouteNames() {
		routes[name] = p
	}
	return routes
}

func (r *renderRig) close() {
	r.cancel()
	<-r.done
	r.port.wait()
	r.dock.Close()
	r.views.Close()
	_ = os.RemoveAll(r.stateDir)
}

func (r *renderRig) prepare(sc renderScene) error {
	if err := r.prepareBase(sc); err != nil {
		return err
	}
	if sc.decision {
		return r.prepareDecision()
	}
	if sc.modal {
		return r.prepareModal()
	}
	if sc.paletteQuery != "" {
		return r.preparePalette(sc.paletteQuery)
	}
	if sc.drawer != "" {
		return r.prepareDrawer(sc.drawer)
	}
	if sc.panel != "" {
		return r.preparePanel(sc.panel, sc.panelLabel)
	}
	if sc.narrowSidebar {
		return r.prepareNarrowSidebar()
	}
	r.settleIdle()
	return nil
}

func (r *renderRig) prepareBase(sc renderScene) error {
	key := state.ThreadKey{Endpoint: renderEndpointID, Thread: renderThreadID}
	r.frame.Adopt(key)
	r.owner.Submit(state.Connect{Endpoint: renderEndpointID})
	r.owner.Submit(state.LoadThreads{Endpoint: renderEndpointID})
	r.owner.Submit(state.OpenView{Window: renderWindowID, Thread: key})
	if !sc.decision {
		r.owner.Submit(state.PutDraft{
			Key:   state.DraftKey{Endpoint: renderEndpointID, Window: renderWindowID, Thread: renderThreadID},
			Draft: state.Draft{Text: "Add macOS and Windows PR triggers to .github/workflows/ci.yml", Revision: 1},
		})
	}
	if !r.settleUntil(func() bool {
		return r.hasLabel("Offscreen chrome verification") && r.hasLabel("claude-sonnet-4")
	}) {
		return errors.New("base scene did not finish settling")
	}
	if err := r.port.emitAnnotations(); err != nil {
		return err
	}
	if !r.settleUntil(func() bool { return r.hasLabel("Context 34% used") }) {
		return errors.New("thread annotations did not settle")
	}
	return nil
}

func (r *renderRig) preparePalette(query string) error {
	r.frame.OpenPalette(query)
	if !r.settleUntil(func() bool { return r.hasLabel("Command palette") && r.hasLabel("Settings") }) {
		return errors.New("command palette did not settle")
	}
	r.settleIdle()
	return nil
}

func (r *renderRig) prepareDrawer(tab string) error {
	r.frame.OpenDrawer(tab)
	if !r.settleUntil(func() bool {
		return r.hasLabel("Inspection drawer") && r.hasLabel("internal/dalgona/gui/chrome/surface.go") && r.hasLabel("Quote")
	}) {
		return errors.New("inspection drawer did not settle")
	}
	r.settleIdle()
	return nil
}

func (r *renderRig) prepareNarrowSidebar() error {
	r.frame.ToggleSidebar()
	if !r.settleUntil(func() bool {
		return r.hasLabel("Hide sidebar") && r.hasLabel("Enable macOS and Windows PR CI")
	}) {
		return errors.New("narrow sidebar drawer did not settle")
	}
	r.settleIdle()
	return nil
}

func (r *renderRig) prepareDecision() error {
	if err := r.port.sendApprovalRequest(r.ctx); err != nil {
		return err
	}
	if !r.settleUntil(func() bool { return r.buttonEnabled("Accept") }) {
		return errors.New("approval decision dock did not settle")
	}
	r.settleIdle()
	return nil
}

func (r *renderRig) prepareModal() error {
	if err := r.clickButton("claude-sonnet-4"); err != nil {
		return err
	}
	if !r.settleUntil(func() bool { return r.hasLabel("Claude Sonnet 4") && !r.hasLabel("Loading models…") }) {
		return errors.New("model modal did not finish loading")
	}
	r.settleIdle()
	return nil
}

func (r *renderRig) preparePanel(name, wantLabel string) error {
	key := state.ThreadKey{Endpoint: renderEndpointID, Thread: renderThreadID}
	r.frame.OpenPanel(shell.Route{Panel: name, Thread: key})
	if !r.settleUntil(func() bool { return r.hasLabel(wantLabel) }) {
		return fmt.Errorf("%s panel did not settle with label %q", name, wantLabel)
	}
	r.settleIdle()
	return nil
}

func (r *renderRig) layoutFrame() *op.Ops {
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(r.size),
		Source:      r.router.Source(),
	}
	r.frame.Layout(gtx, shell.Frame{Theme: r.theme, View: r.owner.View(), Still: true})
	r.router.Frame(ops)
	r.nodes = r.router.AppendSemantics(nil)
	return ops
}

func (r *renderRig) waitWake() {
	select {
	case <-r.wake:
	case <-time.After(renderWakeWait):
	}
}

func (r *renderRig) settleUntil(ready func() bool) bool {
	for range renderSettleMax {
		r.layoutFrame()
		if ready() {
			return true
		}
		r.waitWake()
	}
	return false
}

func (r *renderRig) settleIdle() {
	for range 4 {
		r.layoutFrame()
		select {
		case <-r.wake:
		case <-time.After(5 * time.Millisecond):
			return
		}
	}
}

func (r *renderRig) hasLabel(fragment string) bool {
	return slices.ContainsFunc(r.nodes, func(n input.SemanticNode) bool {
		return strings.Contains(n.Desc.Label, fragment)
	})
}

func (r *renderRig) button(label string) (input.SemanticNode, bool) {
	for _, n := range r.nodes {
		if n.Desc.Class == semantic.Button && n.Desc.Label == label {
			return n, true
		}
	}
	return input.SemanticNode{}, false
}

func (r *renderRig) buttonEnabled(label string) bool {
	n, ok := r.button(label)
	return ok && !n.Desc.Disabled
}

func (r *renderRig) clickButton(label string) error {
	n, ok := r.button(label)
	if !ok {
		return fmt.Errorf("button %q not found", label)
	}
	b := n.Desc.Bounds
	at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	r.router.Queue(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
	)
	r.layoutFrame()
	return nil
}

type renderPort struct {
	mu       sync.Mutex
	wg       sync.WaitGroup
	owner    *state.Owner
	gen      client.Generation
	ordinal  uint64
	threads  []rpc.Thread
	turns    []rpc.HistoryTurn
	contents map[string][]byte
}

func newRenderPort(decisionScene bool) (*renderPort, error) {
	p := &renderPort{contents: map[string][]byte{}}
	p.threads = fixtureThreads(decisionScene)
	turns, err := p.fixtureTurns()
	if err != nil {
		return nil, err
	}
	p.turns = turns
	return p, nil
}

func (p *renderPort) wait() { p.wg.Wait() }

func fixtureThreads(decisionScene bool) []rpc.Thread {
	activeStatus := rpc.ThreadStatus{Type: "idle"}
	if decisionScene {
		activeStatus = rpc.ThreadStatus{Type: "active", ActiveFlags: []string{"waitingOnApproval"}}
	}
	return []rpc.Thread{
		{
			ID: renderThreadID, SessionID: "sess-1", Name: "Polish desktop chrome surfaces",
			Preview: "Verify translucent frosted chrome contrast and offscreen rendering",
			Model:   "claude-sonnet-4", ModelProvider: "anthropic", Cwd: "/workspace/dalgona",
			CreatedAt: renderBaseUnix - 3600, UpdatedAt: renderBaseUnix, Status: activeStatus,
		},
		{
			ID: "thread-ci-matrix", SessionID: "sess-2", Name: "Enable macOS and Windows PR CI",
			Preview: "Add pull_request and merge_group triggers to desktop lanes",
			Model:   "claude-sonnet-4", ModelProvider: "anthropic", Cwd: "/workspace/dalgona",
			CreatedAt: renderBaseUnix - 7200, UpdatedAt: renderBaseUnix - 900,
			Status: rpc.ThreadStatus{Type: "active"},
		},
		{
			ID: "thread-auth-flow", SessionID: "sess-3", Name: "Unify token refresh in daemon",
			Preview: "Share credential lock across GUI and CLI reconnects",
			Model:   "gpt-5.4", ModelProvider: "openai", Cwd: "/workspace/dalgona",
			CreatedAt: renderBaseUnix - 10800, UpdatedAt: renderBaseUnix - 4200,
			Status: rpc.ThreadStatus{Type: "idle"},
		},
	}
}

func (p *renderPort) fixtureTurns() ([]rpc.HistoryTurn, error) {
	earlier, err := p.fixtureEarlierTurn()
	if err != nil {
		return nil, err
	}
	latest, err := p.fixtureLatestTurn()
	if err != nil {
		return nil, err
	}
	return []rpc.HistoryTurn{latest, earlier}, nil
}

func (p *renderPort) fixtureEarlierTurn() (rpc.HistoryTurn, error) {
	userItem, err := p.makeItem("item-u0", rpc.KindUser, nil, renderField{
		name: "text",
		data: "Audit chrome surface tokens across Night and Day palettes before running offscreen renders.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	agentItem, err := p.makeItem("item-a0", rpc.KindAgent, nil, renderField{
		name: "text",
		data: "### Palette audit\n\nVerified WCAG AA contrast across Night, SoftNight, Day, and SoftDay with opaque high-contrast fallbacks.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	items := []rpc.ItemHeader{userItem, agentItem}
	return rpc.HistoryTurn{
		TurnID: "turn-0", TurnRevision: "rev-turn-0", Status: rpc.StatusCompleted,
		StartedAt: renderBaseUnix - 95, CompletedAt: renderBaseUnix - 70, DurationMs: 25_000,
		FirstItemIndex: 0, NextItemIndex: len(items), ItemsComplete: true, Items: items,
	}, nil
}

func (p *renderPort) fixtureLatestTurn() (rpc.HistoryTurn, error) {
	userItem, err := p.makeItem("item-u1", rpc.KindUser, nil, renderField{
		name: "text",
		data: "Verify translucent frosted chrome contrast and add deterministic offscreen headless rendering tests for the desktop client.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	thinkingItem, err := p.makeItem("item-r1", rpc.KindReasoning, map[string]any{
		"durationMs": 1400,
		"summary":    []string{"Checked chrome opacity tokens across all four palettes.", "Verified Mesa surfaceless EGL capture under nox11,novulkan."},
	}, renderField{
		name: "content",
		data: "Checked chrome opacity tokens across all four palettes.\nVerified Mesa surfaceless EGL capture under nox11,novulkan.",
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	tools, err := p.fixtureRoutineTools()
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	agentItem, err := p.makeItem("item-a1", rpc.KindAgent, nil, renderField{
		name: "text",
		data: fixtureAssistantMarkdown,
	})
	if err != nil {
		return rpc.HistoryTurn{}, err
	}
	items := append([]rpc.ItemHeader{userItem, thinkingItem}, tools...)
	items = append(items, agentItem)
	return rpc.HistoryTurn{
		TurnID: "turn-1", TurnRevision: "rev-turn-1", Status: rpc.StatusCompleted,
		StartedAt: renderBaseUnix - 45, CompletedAt: renderBaseUnix - 12, DurationMs: 33_000,
		FirstItemIndex: 0, NextItemIndex: len(items), ItemsComplete: true, Items: items,
	}, nil
}

func (p *renderPort) fixtureRoutineTools() ([]rpc.ItemHeader, error) {
	readItem, err := p.makeItem("item-m1", rpc.KindMCP, map[string]any{
		"tool":       "read_file",
		"status":     rpc.StatusCompleted,
		"durationMs": 90,
	}, renderField{
		name: "result",
		data: "internal/dalgona/gui/chrome/surface.go",
	})
	if err != nil {
		return nil, err
	}
	cmdItem, err := p.makeItem("item-c1", rpc.KindCommand, map[string]any{
		"cwd":        "/workspace/dalgona",
		"status":     rpc.StatusCompleted,
		"exitCode":   0,
		"durationMs": 420,
	}, renderField{
		name: "command",
		data: "go test -tags gui,nox11,novulkan ./internal/dalgona/gui/chrome/...",
	}, renderField{
		name: "aggregatedOutput",
		data: "ok  \tgithub.com/gosuda/dalgona/internal/dalgona/gui/chrome\t0.420s\nPASS: WCAG AA >= 4.5:1 across Night, SoftNight, Day, SoftDay\n",
	})
	if err != nil {
		return nil, err
	}
	diffItem, err := p.makeDiffItem()
	if err != nil {
		return nil, err
	}
	return []rpc.ItemHeader{readItem, cmdItem, diffItem}, nil
}

const fixtureAssistantMarkdown = "## Offscreen chrome verification\n\n" +
	"All four theme palettes keep text contrast above **4.5:1** under `ChromeOpacity = 0.95`.\n\n" +
	"| Surface | Contrast | Idle FPS |\n" +
	"| :--- | :---: | ---: |\n" +
	"| Night | 13.4:1 | 0 |\n" +
	"| Day | 14.1:1 | 0 |\n\n" +
	"```go\n" +
	"func captureHeadless(width, height int, ops *op.Ops) (*image.RGBA, error) {\n" +
	"\tw, err := headless.NewWindow(width, height)\n" +
	"\tdefer w.Release()\n" +
	"\timg := image.NewRGBA(image.Rect(0, 0, width, height))\n" +
	"\treturn img, cmp.Or(err, w.Frame(ops), w.Screenshot(img))\n" +
	"}\n" +
	"```\n"

func (p *renderPort) makeDiffItem() (rpc.ItemHeader, error) {
	patch := "--- a/internal/dalgona/gui/chrome/surface.go\n" +
		"+++ b/internal/dalgona/gui/chrome/surface.go\n" +
		"@@ -124,4 +124,7 @@\n" +
		" func barSheenY(edge BarEdge, border int) int {\n" +
		"-\treturn 0\n" +
		"+\tif edge == BarTop {\n" +
		"+\t\treturn border\n" +
		"+\t}\n" +
		"+\treturn 0\n" +
		" }\n"
	changes := []map[string]any{{
		"path":      "internal/dalgona/gui/chrome/surface.go",
		"kind":      map[string]string{"type": "update"},
		"additions": 4,
		"deletions": 1,
		"diff":      patch,
		"astSummary": rpc.ASTDiffSummary{
			Path:         "internal/dalgona/gui/chrome/surface.go",
			Language:     "go",
			ChangedLines: 5,
			Symbols:      []rpc.ASTSymbolDelta{{Kind: "func", Name: "barSheenY", Change: "signature", Line: 124}},
		},
	}}
	raw, err := json.Marshal(changes)
	if err != nil {
		return rpc.ItemHeader{}, err
	}
	return p.makeItem("item-f1", rpc.KindFileChange, map[string]any{"status": rpc.StatusCompleted}, renderField{
		name: "changes",
		data: string(raw),
		json: true,
	})
}

type renderField struct {
	name string
	data string
	json bool
}

func (p *renderPort) makeItem(id, kind string, meta map[string]any, fields ...renderField) (rpc.ItemHeader, error) {
	metadata := map[string]jsontext.Value{}
	for name, value := range meta {
		raw, err := json.Marshal(value)
		if err != nil {
			return rpc.ItemHeader{}, err
		}
		metadata[name] = raw
	}
	h := rpc.ItemHeader{ID: id, Type: kind, ItemRevision: id + "-" + kind, Metadata: metadata, Contents: []rpc.ContentReference{}}
	for _, f := range fields {
		enc := "utf8"
		if f.json {
			enc = "json"
		}
		cid := id + "." + f.name + "." + strconv.Itoa(len(p.contents))
		data := []byte(f.data)
		p.contents[cid] = data
		sum := sha256.Sum256(data)
		h.Contents = append(h.Contents, rpc.ContentReference{
			Source:    rpc.ContentSource{Kind: "snapshot", HistoryID: renderHistoryID},
			ContentID: cid, Field: f.name, Encoding: enc,
			Total: rpc.FormatDecimal(uint64(len(data))), Digest: hex.EncodeToString(sum[:]),
		})
	}
	return h, nil
}

func (p *renderPort) Endpoints() []client.EndpointStatus {
	return []client.EndpointStatus{{ID: renderEndpointID, Label: "Local", Kind: client.EndpointLocal}}
}

func (p *renderPort) Connect(id client.EndpointID) error {
	p.mu.Lock()
	p.gen++
	link := client.Link{Endpoint: id, Generation: p.gen}
	p.mu.Unlock()
	p.owner.PhaseChanged(client.PhaseChange{
		Link: link, Phase: client.PhaseConnected, Native: rpc.NativeSession{StreamID: renderStreamID},
	})
	return nil
}

func (p *renderPort) Disconnect(client.EndpointID) error { return nil }

func (p *renderPort) Attach(client.EndpointID) (func(), error) { return func() {}, nil }

func (p *renderPort) Respond(context.Context, client.Link, string, any) error { return nil }

func (p *renderPort) CallOperation(context.Context, client.Link, rpc.Operation, any, any) error {
	return rpc.NativeKind(rpc.ErrorUnavailable)
}

func (p *renderPort) Call(_ context.Context, _ client.Link, method string, params, result any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var in map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		if err = json.Unmarshal(raw, &in); err != nil {
			return err
		}
	}
	value, err := p.answer(method, in)
	if err != nil {
		return err
	}
	out, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(out, result)
}

func (p *renderPort) answer(method string, in map[string]any) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ans, ok := p.answerCore(method); ok {
		return ans, nil
	}
	if method == "dalgona/history/content/read" {
		return p.readChunk(in)
	}
	if method == "dalgona/request/details/read" {
		in["contentId"] = in["requestId"]
		return p.readChunk(in)
	}
	if ans, ok := fixtureHumaneAnswer(method); ok {
		return ans, nil
	}
	return map[string]string{}, nil
}

func (p *renderPort) answerCore(method string) (any, bool) {
	switch method {
	case "thread/list":
		return rpc.ThreadListResponse{Data: slices.Clone(p.threads)}, true
	case "model/list":
		return rpc.ModelListResponse{Data: fixtureModels()}, true
	case "config/read":
		return rpc.ConfigReadResponse{Config: fixtureConfig()}, true
	case "dalgona/history/open":
		return rpc.HistorySnapshot{
			HistoryID: renderHistoryID, Thread: p.threads[0], PathRevision: renderPathRev,
			StreamID: renderStreamID, CutOrdinal: "0",
		}, true
	case "dalgona/history/page":
		return rpc.HistoryPage{Turns: slices.Clone(p.turns), PathRevision: renderPathRev}, true
	}
	return nil, false
}

func fixtureHumaneAnswer(method string) (any, bool) {
	answers := map[string]any{
		rpc.MethodAuthProviders: fixtureAuthProvidersResponse(),
		rpc.MethodPresetList:    fixturePresetListResult(),
		rpc.MethodPresetSet:     fixturePresetListResult(),
		rpc.MethodRoleSet: rpc.RoleSetResult{
			Scope: rpc.PresetScopeThread, ThreadID: renderThreadID, Role: rpc.PresetRoleAdvisor,
			Model: "claude-opus-4", Effort: "high", Inherited: false, Active: "deep",
		},
		rpc.MethodUsageRead: fixtureUsageResult(),
		rpc.MethodFlowQuery: rpc.FlowQueryResult{
			Symbols:   []string{"barSheenY"},
			Updated:   []rpc.FlowCaller{{Path: "internal/dalgona/gui/chrome/surface.go", Line: 92, Symbol: "barSheenY", Updated: true, Snippet: "y := barSheenY(style.Edge, border)"}},
			Untouched: []rpc.FlowCaller{{Path: "internal/dalgona/gui/shell/shell.go", Line: 451, Symbol: "FrostedBar", Updated: false, Snippet: "chrome.FrostedBar(gtx, style, fn)"}},
		},
		rpc.MethodTopologyRead: fixtureTopologyResult(),
		rpc.MethodRecipeRun: rpc.RecipeRunResult{
			RunID: "run-render-1", ThreadID: renderThreadID, Target: "boost", Status: rpc.RecipeRunStatusStarted,
		},
		rpc.MethodBtwAsk:        rpc.BtwAskResult{Answer: "FrostedBar blends Surface at 95% opacity over the canvas.", Model: "claude-sonnet-4"},
		rpc.MethodUndoFiles:     rpc.UndoFilesResult{TurnID: "turn-1", Files: []rpc.UndoFileEntry{{Path: "internal/dalgona/gui/chrome/surface.go", RestoredSHA: "b0c531dc68da"}}},
		rpc.MethodBugBundle:     rpc.BugBundleResult{BundlePath: "/tmp/dalgona-bug-bundle.json", IssueURL: "https://github.com/gosuda/dalgona/issues/new", RedactedCount: 2},
		rpc.MethodThreadExport:  rpc.ThreadExportResult{Content: "# Thread export\n", Filename: "thread-gui-polish.md"},
		"dalgona/keywords/list": []rpc.Keyword{{Word: "verify", Hue: [2]int{30, 50}}},
	}
	ans, ok := answers[method]
	return ans, ok
}

func fixtureAuthProvidersResponse() rpc.AuthProvidersResponse {
	return rpc.AuthProvidersResponse{
		Targets: []rpc.AuthDescriptor{
			{
				Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "anthropic"},
				DisplayName:  "Anthropic",
				SignedIn:     true,
				AccountLabel: "team@dalgona.dev",
				Flows:        []string{rpc.AuthFlowBrowserCallback, rpc.AuthFlowAPIKey},
				Group:        rpc.AuthGroupSignedIn,
				Order:        1,
				Aliases:      []string{"claude", "claudesub"},
				Slots: []rpc.AuthSlotSummary{
					{ID: "slot-1", Index: 0, Label: "team@dalgona.dev", Kind: "oauth", Source: "store", Status: "active", Active: true},
					{ID: "slot-2", Index: 1, Label: "ci-key", Kind: "apiKey", Source: "store", Status: "ready"},
				},
			},
			{
				Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "openai"},
				DisplayName:  "OpenAI",
				SignedIn:     true,
				AccountLabel: "ops@dalgona.dev",
				Flows:        []string{rpc.AuthFlowAPIKey},
				Group:        rpc.AuthGroupSignedIn,
				Order:        2,
				Aliases:      []string{"gpt", "codex"},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cursor"},
				DisplayName: "Cursor",
				Flows:       []string{rpc.AuthFlowCursorDeepLink},
				Group:       rpc.AuthGroupProviders,
				Order:       10,
				Aliases:     []string{"cursor-ide"},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "deepseek"},
				DisplayName: "DeepSeek",
				Flows:       []string{rpc.AuthFlowAPIKey},
				Group:       rpc.AuthGroupProviders,
				Order:       20,
				Aliases:     []string{"ds"},
			},
			{
				Target:      rpc.AuthTarget{Kind: rpc.AuthKindMCP, ID: "github-mcp", Name: "GitHub MCP"},
				DisplayName: "GitHub MCP",
				Flows:       []string{rpc.AuthFlowDeviceCode},
				Group:       rpc.AuthGroupRunners,
				Order:       30,
				Aliases:     []string{"gh"},
			},
		},
	}
}

func fixturePresetListResult() rpc.PresetListResult {
	return rpc.PresetListResult{
		Active:          "deep",
		Scope:           rpc.PresetScopeThread,
		GlobalActive:    "balanced",
		ThreadPreset:    "deep",
		PresetInherited: false,
		Advisor:         "claude-opus-4",
		Presets: []rpc.PresetItem{
			{
				Name: "balanced", Default: "claude-sonnet-4", Slow: "gpt-5.4", Smol: "claude-haiku-4",
				Advisor: "claude-sonnet-4", Builtin: true,
				Roles: map[string]rpc.PresetRoleSpec{
					rpc.PresetRoleDefault: {Model: "claude-sonnet-4", Effort: "medium"},
					rpc.PresetRoleSlow:    {Model: "gpt-5.4", Effort: "high"},
					rpc.PresetRoleSmol:    {Model: "claude-haiku-4", Effort: "low"},
					rpc.PresetRoleAdvisor: {Model: "claude-sonnet-4", Effort: "high"},
				},
			},
			{
				Name: "deep", Default: "claude-opus-4", Slow: "gpt-5.4", Smol: "claude-sonnet-4",
				Advisor: "claude-opus-4", Active: true, Builtin: true,
				Roles: map[string]rpc.PresetRoleSpec{
					rpc.PresetRoleDefault: {Model: "claude-opus-4", Effort: "high"},
					rpc.PresetRoleSlow:    {Model: "gpt-5.4", Effort: "high"},
					rpc.PresetRoleSmol:    {Model: "claude-sonnet-4", Effort: "medium"},
					rpc.PresetRoleAdvisor: {Model: "claude-opus-4", Effort: "high"},
				},
			},
		},
		Roles: map[string]rpc.RoleOverrideState{
			rpc.PresetRoleDefault: {Role: rpc.PresetRoleDefault, Model: "claude-opus-4", Effort: "high", Inherited: false, Scope: rpc.PresetScopeThread},
			rpc.PresetRoleSlow:    {Role: rpc.PresetRoleSlow, Model: "gpt-5.4", Effort: "high", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleSmol:    {Role: rpc.PresetRoleSmol, Model: "claude-sonnet-4", Effort: "medium", Inherited: true, Scope: rpc.PresetScopeGlobal},
			rpc.PresetRoleAdvisor: {Role: rpc.PresetRoleAdvisor, Model: "claude-opus-4", Effort: "high", Inherited: false, Scope: rpc.PresetScopeThread},
		},
	}
}

func fixtureUsageResult() rpc.UsageReadResult {
	resetSoon := time.Unix(renderBaseUnix+7200, 0).UTC().Format(time.RFC3339)
	resetWeek := time.Unix(renderBaseUnix+3*86400, 0).UTC().Format(time.RFC3339)
	return rpc.UsageReadResult{
		ReservePct:    24,
		TotalCostUSD:  "2.18",
		ThreadCostUSD: "0.42",
		Models: []rpc.ModelSpendRow{
			{Provider: "anthropic", Model: "claude-sonnet-4", InputTokens: 48200, OutputTokens: 6100, CachedTokens: 19400, CostUSD: "0.42"},
			{Provider: "openai", Model: "gpt-5.4", InputTokens: 12000, OutputTokens: 1800, CachedTokens: 4000, CostUSD: "0.19"},
		},
		Quotas: []rpc.ProviderQuotaSnapshot{
			{
				Provider: "anthropic", Account: "team@dalgona.dev", Kind: rpc.QuotaKindWindows,
				Status: "ok", Plan: "Pro", UsedPct: 62, ResetsAt: resetSoon,
				Windows: []rpc.QuotaWindow{
					{ID: "5h", Label: "5h", UsedPct: 38, HasUsedPct: true, ResetsAt: resetSoon},
					{ID: "7d", Label: "7d", UsedPct: 62, HasUsedPct: true, ResetsAt: resetWeek},
				},
			},
			{
				Provider: "openrouter", Account: "ops", Kind: rpc.QuotaKindBalance,
				Status: "ok",
				Balance: &rpc.QuotaBalance{
					Amount: 18.40, Used: 6.60, Limit: 25.00, HasLimit: true, Currency: "USD", Formatted: "$18.40",
				},
			},
			{
				Provider: "deepseek", Kind: rpc.QuotaKindLocalOnly, Status: "ok",
			},
			{
				Provider: "google", Kind: rpc.QuotaKindUnavailable, Status: "unavailable",
			},
		},
	}
}

func fixtureTopologyResult() rpc.TopologyReadResult {
	return rpc.TopologyReadResult{
		Recipe:      "diamond",
		ActiveCount: 2,
		DoneCount:   2,
		FailedCount: 1,
		D2Source:    "direction: right\nplan: \"Planner [done]\"\nresearch: \"Researcher [done]\"\nbuild: \"Builder [working]\"\nreview: \"Reviewer [waiting]\"\nverify: \"Verifier [failed]\"\nplan -> build: needs\nresearch -> build: needs\nplan -> review: needs\nbuild -> verify: checks\nreview -> verify: checks\n",
		Nodes: []rpc.TopologyNode{
			{ID: "plan", Label: "Planner", Role: "slow", State: "done", Model: "claude-sonnet-4", DurationMs: 1400, Summary: "Scoped module interfaces"},
			{ID: "research", Label: "Researcher", Role: "smol", State: "done", Model: "claude-haiku-4", DurationMs: 920, Summary: "Checked RPC schema contracts"},
			{ID: "build", Label: "Builder", Role: "default", State: "working", Model: "gpt-5.4", Needs: []string{"plan", "research"}, Writes: []string{"internal/dalgona/gui/**"}, DurationMs: 3200, Summary: "Rebuilding fixed-slot dock capsule"},
			{ID: "review", Label: "Reviewer", Role: "advisor", State: "waiting", Model: "claude-opus-4", Needs: []string{"plan"}, Summary: "Waiting on approval"},
			{ID: "verify", Label: "Verifier", Role: "default", State: "failed", Model: "claude-sonnet-4", Needs: []string{"build", "review"}, DurationMs: 640, Summary: "Static contrast gate failed"},
		},
		Edges: []rpc.TopologyEdge{
			{From: "plan", To: "build", Kind: "needs"},
			{From: "research", To: "build", Kind: "needs"},
			{From: "plan", To: "review", Kind: "needs"},
			{From: "build", To: "verify", Kind: "checks"},
			{From: "review", To: "verify", Kind: "checks"},
		},
	}
}

func (p *renderPort) readChunk(in map[string]any) (rpc.ContentChunk, error) {
	id, _ := in["contentId"].(string)
	offsetText, _ := in["offset"].(string)
	offset, err := strconv.ParseUint(cmp.Or(offsetText, "0"), 10, 64)
	if err != nil {
		return rpc.ContentChunk{}, err
	}
	data, ok := p.contents[id]
	if !ok {
		return rpc.ContentChunk{}, rpc.NativeKind(rpc.ErrorNotFound)
	}
	limit := uint64(256 << 10)
	if l, ok := in["limit"].(float64); ok && l > 0 {
		limit = uint64(l)
	}
	end := min(offset+limit, uint64(len(data)))
	sum := sha256.Sum256(data)
	return rpc.ContentChunk{
		DataBase64: base64.StdEncoding.EncodeToString(data[offset:end]),
		Offset:     rpc.FormatDecimal(offset),
		Next:       rpc.FormatDecimal(end),
		Total:      rpc.FormatDecimal(uint64(len(data))),
		Digest:     hex.EncodeToString(sum[:]),
	}, nil
}

func (p *renderPort) emitAnnotations() error {
	if err := p.emitEvent("dalgona/sandbox/chosen", rpc.SandboxChosenNotification{
		ThreadID: renderThreadID, Cause: "default", Choice: "workspace-write",
	}); err != nil {
		return err
	}
	used := 68_000
	return p.emitEvent("thread/tokenUsage/updated", rpc.ThreadTokenUsageUpdatedNotification{
		ThreadID: renderThreadID,
		TurnID:   "turn-1",
		TokenUsage: rpc.ThreadTokenUsage{
			ModelContextWindow:     200_000,
			EstimatedContextTokens: &used,
		},
	})
}

func (p *renderPort) emitEvent(method string, payload any) error {
	p.mu.Lock()
	p.ordinal++
	ord := rpc.FormatDecimal(p.ordinal)
	link := client.Link{Endpoint: renderEndpointID, Generation: p.gen}
	p.mu.Unlock()
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	env, err := json.Marshal(rpc.EventParams{
		StreamID: renderStreamID, FirstOrdinal: ord, LastOrdinal: ord,
		ThreadID: renderThreadID, Method: method, Params: raw,
	})
	if err != nil {
		return err
	}
	p.owner.Notified(link, rpc.MethodEvent, env)
	return nil
}

func (p *renderPort) sendApprovalRequest(ctx context.Context) error {
	details, err := json.Marshal(rpc.CommandExecutionRequestApprovalParams{
		ThreadID:    renderThreadID,
		TurnID:      "turn-2",
		ItemID:      "item-cmd-approve",
		StartedAtMs: renderBaseUnix * 1000,
		Command:     "just desktop-check-static && just desktop-build",
		Cwd:         "/workspace/dalgona",
		Reason:      "Verify static desktop checks and native build before enabling macOS and Windows PR triggers.",
	})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(details)
	p.mu.Lock()
	p.contents[renderRequestID] = details
	p.ordinal++
	ord := rpc.FormatDecimal(p.ordinal)
	link := client.Link{Endpoint: renderEndpointID, Generation: p.gen}
	p.mu.Unlock()
	reqParams, err := json.Marshal(rpc.RequestParams{
		Method: "item/commandExecution/requestApproval",
		Details: rpc.RequestDetails{
			RequestID: renderRequestID,
			Total:     rpc.FormatDecimal(uint64(len(details))),
			Digest:    hex.EncodeToString(sum[:]),
		},
		DalgonaEvent: rpc.EventPosition{
			StreamID: renderStreamID,
			Ordinal:  ord,
			ThreadID: renderThreadID,
		},
	})
	if err != nil {
		return err
	}
	p.wg.Go(func() {
		_, _ = p.owner.Requested(ctx, link, rpc.MethodRequest, reqParams)
	})
	return nil
}

func fixtureModels() []rpc.Model {
	efforts := []rpc.ReasoningEffortOption{
		{ReasoningEffort: "low", Description: "Fast responses for routine edits"},
		{ReasoningEffort: "medium", Description: "Balanced reasoning depth"},
		{ReasoningEffort: "high", Description: "Deep analysis for complex changes"},
	}
	return []rpc.Model{
		{
			ID: "claude-sonnet-4", Model: "claude-sonnet-4", DisplayName: "Claude Sonnet 4",
			Description: "Balanced coding and interface engineering model", IsDefault: true,
			DefaultReasoningEffort: "high", SupportedReasoningEfforts: efforts,
			ContextWindow: 200_000, Provider: "anthropic", Presets: []string{"default"},
			InputModalities: []string{"text", "image"},
		},
		{
			ID: "gpt-5.4", Model: "gpt-5.4", DisplayName: "GPT-5.4",
			Description:            "High-precision synthesis and code review",
			DefaultReasoningEffort: "medium", SupportedReasoningEfforts: efforts,
			ContextWindow: 200_000, Provider: "openai", Presets: []string{"slow"},
			InputModalities: []string{"text", "image"},
		},
	}
}

func fixtureConfig() rpc.ConfigValues {
	return rpc.ConfigValues{
		Model:                "claude-sonnet-4",
		ModelProvider:        "anthropic",
		ApprovalPolicy:       "ask",
		SandboxMode:          "workspace-write",
		ModelReasoningEffort: "high",
	}
}
