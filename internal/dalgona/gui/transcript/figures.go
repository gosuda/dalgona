//go:build gui

package transcript

import (
	"context"
	"errors"
	"image"
	"image/color"
	"io"
	"strconv"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/clipboardimage"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	gmath "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const formulaCacheLimit = 1024

const figureStateLimit = 64

const figureTextureLimit = 64 << 20

const zoomLevelLimit = 3

const (
	figureReserveDefaultHeight theme.Dp = 180
	figureReserveMinHeight     theme.Dp = 64
	figureReserveMaxHeight     theme.Dp = 480
)

type Deps struct {
	Figures    *figure.Hub
	Math       *gmath.Font
	MathText   gmath.TextFace
	FigureText *figure.TextFaces
	Save       func(context.Context, platform.DialogRequest) (platform.DialogResult, error)
	CopyImage  func() (clipboardimage.Offer, error)
	OpenLink   func(string) error
	Wake       func()
}

type figureState struct {
	key            string
	job            uint64
	err            error
	canvas         *figure.Canvas
	source         bool
	waiting        bool
	seen           uint64
	reservedHeight int
	toggle         widget.Clickable
	copy           widget.Clickable
	svg            widget.Clickable
	png            widget.Clickable
	save           widget.Clickable
	retry          widget.Clickable
	resume         widget.Clickable
	image          widget.Clickable
	zoom           zoomView
	formula        *gmath.Layout
}

type zoomView struct {
	level int
	pan   int
	over  int
	in    widget.Clickable
	out   widget.Clickable
	fit   widget.Clickable
	left  widget.Clickable
	right widget.Clickable
}

type formulaKey struct {
	tex  string
	size float32
}

func (t *Transcript) special(f *frame, b document.Block) (layout.Dimensions, bool) {
	switch b.Kind {
	case document.KindFigure:
		return t.figure(f, b)
	case document.KindMath:
		return t.formula(f, b)
	case document.KindParagraph, document.KindHeading, document.KindCode, document.KindTable, document.KindRule, document.KindHTML, document.KindNotice, document.KindDiff:
	}
	return layout.Dimensions{}, false
}

func (t *Transcript) figureState(b document.Block) *figureState {
	if t.figures == nil {
		t.figures = map[document.Key]*figureState{}
	}
	s, ok := t.figures[b.Key]
	if !ok {
		s = &figureState{}
		t.figures[b.Key] = s
	}
	return s
}

func figureTheme(p theme.Palette) figure.Theme {
	c := func(n color.NRGBA) figure.Color { return figure.Color{R: n.R, G: n.G, B: n.B, A: n.A} }
	return figure.Theme{Canvas: c(p.Canvas), Surface: c(p.Surface), Tone: c(p.Tone), Line: c(p.Line), Strong: c(p.Strong), Text: c(p.Text), Dim: c(p.Dim), Accent: c(p.AccentText)}
}

func (s *figureState) showSource() bool {
	return s.source || s.err != nil || s.waiting
}

func (t *Transcript) figure(f *frame, b document.Block) (layout.Dimensions, bool) {
	kind, known := figure.ParseKind(strings.ToLower(b.Language))
	if !known || b.Key.Provisional || t.deps.Figures == nil {
		return layout.Dimensions{}, false
	}
	s := t.figureState(b)
	source := b.Projection.Text[b.Body.Start:b.Body.End]
	if f.ref.Row > 0 {
		return layout.Dimensions{}, !s.showSource()
	}
	t.renderFigure(f, s, kind, source, false)
	if s.canvas != nil && !s.source {
		dims := t.drawFigure(f, s, kind, source)
		s.reservedHeight = dims.Size.Y
		return dims, true
	}
	if s.showSource() {
		t.figureStatus(f, s, kind, source)
		return layout.Dimensions{}, false
	}
	return t.drawFigurePlaceholder(f, s, kind, source), true
}

func (t *Transcript) drawFigurePlaceholder(f *frame, s *figureState, kind figure.Kind, source string) layout.Dimensions {
	height := t.figureReserveHeight(f, s, kind, source)
	size := image.Pt(f.column, height)
	box := image.Rectangle{Max: size}
	radius := chrome.Dp(f.gtx, theme.RadiusCard)
	pad := chrome.Dp(f.gtx, theme.Space3)
	stack := op.Offset(image.Pt(0, f.y)).Push(f.gtx.Ops)
	chrome.FillRRect(f.gtx, t.palette.Surface, box, radius)
	chrome.StrokeRRect(f.gtx, t.palette.Line, box, radius, chrome.Dp(f.gtx, theme.BorderWidth))
	textGtx := f.gtx
	textGtx.Constraints = layout.Constraints{Max: image.Pt(max(0, f.column-2*pad), max(0, height-2*pad))}
	textStack := op.Offset(image.Pt(pad, pad)).Push(f.gtx.Ops)
	chrome.DrawText(textGtx, f.env.Shaper, caption(t.palette.Dim), "Rendering the "+kind.String()+" figure")
	textStack.Pop()
	stack.Pop()
	return layout.Dimensions{Size: size}
}

func (t *Transcript) figureReserveHeight(f *frame, s *figureState, kind figure.Kind, source string) int {
	if s.reservedHeight > 0 {
		return s.reservedHeight
	}
	minH := chrome.Dp(f.gtx, figureReserveMinHeight)
	maxH := chrome.Dp(f.gtx, figureReserveMaxHeight)
	if kind == figure.KindSVG {
		if h, ok := svgReserveHeight(f, source); ok {
			return min(max(h, minH), maxH)
		}
	}
	return chrome.Dp(f.gtx, figureReserveDefaultHeight)
}

func svgReserveHeight(f *frame, source string) (int, bool) {
	w, h, ok := parseSVGDimensions(source)
	if !ok || h <= 0 {
		return 0, false
	}
	pxPerDp := max(f.gtx.Metric.PxPerDp, 1)
	naturalW := w * pxPerDp
	scale := pxPerDp
	if naturalW > float32(f.column) && naturalW > 0 {
		scale *= float32(f.column) / naturalW
	}
	actions := chrome.Dp(f.gtx, theme.TargetMin) * 2
	return int(h*scale+0.5) + actions, true
}

func parseSVGDimensions(source string) (float32, float32, bool) {
	start := strings.Index(source, "<svg")
	if start < 0 {
		return 0, 0, false
	}
	rest := source[start:]
	end := strings.IndexByte(rest, '>')
	if end < 0 {
		return 0, 0, false
	}
	tag := rest[:end]
	w, okW := parseSVGAttrFloat(tag, "width")
	h, okH := parseSVGAttrFloat(tag, "height")
	if okW && okH {
		return w, h, true
	}
	return parseSVGViewBox(tag)
}

func parseSVGAttrFloat(tag, name string) (float32, bool) {
	for _, quote := range []byte{'"', '\''} {
		prefix := name + "=" + string(quote)
		idx := strings.Index(tag, prefix)
		if idx < 0 {
			continue
		}
		val := tag[idx+len(prefix):]
		stop := strings.IndexByte(val, quote)
		if stop <= 0 {
			continue
		}
		raw := strings.TrimSuffix(strings.TrimSpace(val[:stop]), "px")
		if v, err := strconv.ParseFloat(raw, 32); err == nil && v > 0 {
			return float32(v), true
		}
	}
	return 0, false
}

func parseSVGViewBox(tag string) (float32, float32, bool) {
	raw, ok := parseQuotedAttr(tag, "viewBox")
	if !ok {
		return 0, 0, false
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
	if len(fields) != 4 {
		return 0, 0, false
	}
	return parsePositivePair(fields[2], fields[3])
}

func parseQuotedAttr(tag, name string) (string, bool) {
	for _, quote := range []byte{'"', '\''} {
		prefix := name + "=" + string(quote)
		idx := strings.Index(tag, prefix)
		if idx < 0 {
			continue
		}
		val := tag[idx+len(prefix):]
		if stop := strings.IndexByte(val, quote); stop > 0 {
			return val[:stop], true
		}
	}
	return "", false
}

func parsePositivePair(ws, hs string) (float32, float32, bool) {
	w, errW := strconv.ParseFloat(ws, 32)
	h, errH := strconv.ParseFloat(hs, 32)
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return float32(w), float32(h), true
}

func (t *Transcript) renderFigure(f *frame, s *figureState, kind figure.Kind, source string, retry bool) {
	hub := t.deps.Figures
	s.seen = t.figureClock
	width := float64(f.column) / float64(f.gtx.Metric.PxPerDp)
	req := figure.Request{
		Document: f.row.id.Item, Revision: uint64(f.row.doc.Revision()), Kind: kind, Source: []byte(source),
		Theme: figureTheme(t.palette), Scale: float64(f.gtx.Metric.PxPerDp), Viewport: [2]float64{width, width}, Visible: f.visible(), Retry: retry,
	}
	t.rekeyFigure(s, req)
	if s.canvas != nil || s.err != nil {
		return
	}
	if !retry && t.loadFigureOutcome(f, s) {
		return
	}
	if retry && s.job != 0 {
		hub.Supervisor.Cancel(s.job)
		s.job = 0
	}
	id, _, err := hub.Supervisor.Render(req)
	if s.waiting = errors.Is(err, figure.ErrWaiting); s.waiting {
		return
	}
	s.job, s.err = id, err
}

func (t *Transcript) rekeyFigure(s *figureState, req figure.Request) {
	hub := t.deps.Figures
	if key := hub.Supervisor.ContentKey(req); key != s.key {
		hub.Supervisor.Cancel(s.job)
		s.key, s.job, s.canvas, s.err, s.waiting = key, 0, nil, nil, false
	}
	if s.textureBytes() > 0 && !hub.Holds(s.key) {
		s.drop()
	}
}

func (t *Transcript) loadFigureOutcome(f *frame, s *figureState) bool {
	if o, ok := t.deps.Figures.Result(s.key); ok && s.adopts(o) {
		s.accept(o, f)
	}
	return s.canvas != nil || s.err != nil || s.job != 0
}

func (s *figureState) adopts(o figure.Outcome) bool {
	return s.job == 0 || o.Job == s.job
}

func (s *figureState) accept(o figure.Outcome, f *frame) {
	if o.Err != nil {
		s.err = o.Err
		return
	}
	if o.List != nil {
		s.canvas = figure.NewCanvas(o.List, f.env.Shaper, figure.Faces{Sans: platform.ProseFace, Mono: platform.FigureCodeFace})
	}
}

func (t *Transcript) sweepFigures() {
	if t.deps.Figures == nil {
		return
	}
	for _, s := range t.figures {
		t.sweepFigure(s)
	}
	t.trimTextures(figureTextureLimit)
	for len(t.figures) > figureStateLimit {
		oldest, s := t.oldestFigure()
		if s.job != 0 {
			t.deps.Figures.Supervisor.Cancel(s.job)
		}
		delete(t.figures, oldest)
	}
}

func (t *Transcript) sweepFigure(s *figureState) {
	if s.seen == t.figureClock {
		return
	}
	if s.job != 0 && s.canvas == nil && s.err == nil {
		t.deps.Figures.Supervisor.Cancel(s.job)
		s.job = 0
	}
	if s.textureBytes() > 0 {
		if _, held := t.deps.Figures.Result(s.key); !held {
			s.drop()
		}
	}
}

func (s *figureState) textureBytes() int {
	if s.canvas == nil {
		return 0
	}
	return s.canvas.List.TileBytes()
}

func (s *figureState) drop() { s.canvas, s.job = nil, 0 }

func (t *Transcript) trimTextures(limit int) {
	total := 0
	for _, s := range t.figures {
		total += s.textureBytes()
	}
	for total > limit {
		var oldest *figureState
		for _, s := range t.figures {
			if s.textureBytes() > 0 && (oldest == nil || s.seen < oldest.seen) {
				oldest = s
			}
		}
		total -= oldest.textureBytes()
		oldest.drop()
	}
}

func (t *Transcript) oldestFigure() (document.Key, *figureState) {
	var key document.Key
	var oldest *figureState
	for k, s := range t.figures {
		if oldest == nil || s.seen < oldest.seen {
			key, oldest = k, s
		}
	}
	return key, oldest
}

func (t *Transcript) figureStatus(f *frame, s *figureState, kind figure.Kind, source string) layout.Dimensions {
	text := "Rendering the " + kind.String() + " figure"
	failed := s.err != nil
	switch {
	case failed:
		text = "The " + kind.String() + " figure did not render: " + s.err.Error()
	case s.waiting && s.canvas == nil:
		text = "Waiting to render"
	}
	t.figureStatusClicks(f, s, kind, source)
	return f.stack(func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			c := t.palette.Dim
			if failed {
				c = t.palette.FailedText
			}
			return chrome.DrawText(gtx, f.env.Shaper, caption(c), text)
		})}
		if s.canvas != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.toggle, "Show figure", func() { s.source = false })
			}))
		}
		if failed {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if t.deps.Figures.Supervisor.Paused() {
					return t.ctrl.button(gtx, &s.resume, "Resume rendering", false)
				}
				return t.ctrl.button(gtx, &s.retry, "Retry", false)
			}))
		}
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
	})
}

func (t *Transcript) figureStatusClicks(f *frame, s *figureState, kind figure.Kind, source string) {
	if s.retry.Clicked(f.gtx) {
		s.err, s.canvas = nil, nil
		t.renderFigure(f, s, kind, source, true)
	}
	if s.resume.Clicked(f.gtx) {
		t.deps.Figures.Supervisor.Resume()
		s.err = nil
		t.renderFigure(f, s, kind, source, true)
	}
}

func (t *Transcript) figureButton(gtx layout.Context, s *figureState, click *widget.Clickable, name string, act func()) layout.Dimensions {
	if click.Clicked(gtx) {
		act()
	}
	return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		if click != &s.toggle {
			return t.ctrl.button(gtx, click, name, false)
		}
		dims := t.ctrl.button(access.Hide(gtx), click, name, false)
		access.Place(gtx, image.Rectangle{Max: dims.Size}, click)
		return dims
	})
}

func (t *Transcript) drawFigure(f *frame, s *figureState, kind figure.Kind, source string) layout.Dimensions {
	gtx := f.gtx
	natural := s.canvas.List.Width * gtx.Metric.PxPerDp
	fit := float32(1)
	if natural > float32(f.column) && natural > 0 {
		fit = float32(f.column) / natural
	}
	s.canvas.Zoom = fit * float32(s.zoom.factor())
	stack := op.Offset(image.Pt(0, f.y)).Push(gtx.Ops)
	dims := s.zoom.clipped(gtx, f.column, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp(kind.String() + " figure").Add(gtx.Ops)
		semantic.DescriptionOp(firstLine(source)).Add(gtx.Ops)
		return s.canvas.Layout(gtx)
	})
	stack.Pop()
	actions := f.stackAt(dims.Size.Y, func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return chrome.DrawText(gtx, f.env.Shaper, caption(t.palette.Dim), kind.String())
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.toggle, "Show source", func() { s.source = true })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.copy, "Copy source", func() { t.copySource(gtx, f, kind.String()+" source") })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.save, "Save source", func() { t.saveSource(f, kind.String()+" source", "figure."+kind.String()) })
			}),
		}
		if t.deps.CopyImage != nil {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if s.image.Clicked(gtx) && t.pendingImageCopy == nil {
					t.startFigureCopy(s, gtx.Metric.PxPerDp)
				}
				return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return t.ctrl.button(gtx, &s.image, "Copy image", t.pendingImageCopy != nil)
				})
			}))
		}
		children = append(children,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.svg, "Save SVG", func() { t.saveDiagram(s.canvas.List, ".svg", 0) })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.png, "Save PNG", func() { t.saveDiagram(s.canvas.List, ".png", gtx.Metric.PxPerDp) })
			}),
		)
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return t.zoomControls(gtx, &s.zoom, "", true) }),
		)
	})
	return layout.Dimensions{Size: image.Pt(f.column, dims.Size.Y+actions)}
}

func (z *zoomView) factor() int { return 1 << z.level }

func (z *zoomView) clipped(gtx layout.Context, column int, w layout.Widget) layout.Dimensions {
	macro := op.Record(gtx.Ops)
	dims := w(gtx)
	call := macro.Stop()
	z.over = max(dims.Size.X-column, 0)
	z.pan = min(max(z.pan, 0), z.over)
	dims.Size.X = min(dims.Size.X, column)
	defer clip.Rect{Max: dims.Size}.Push(gtx.Ops).Pop()
	defer op.Offset(image.Pt(-z.pan, 0)).Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return dims
}

func (t *Transcript) zoomControls(gtx layout.Context, z *zoomView, what string, more bool) layout.Dimensions {
	children := []layout.FlexChild{
		t.zoomButton(&z.in, "Zoom in"+what, !more || z.level >= zoomLevelLimit, func() { z.level++ }),
		t.zoomButton(&z.out, "Zoom out"+what, z.level == 0, func() { z.level-- }),
		t.zoomButton(&z.fit, "Fit"+what, z.level == 0, func() { z.level, z.pan = 0, 0 }),
	}
	return layout.Flex{}.Layout(gtx, append(children, t.panButtons(gtx, z, what)...)...)
}

func (t *Transcript) panButtons(gtx layout.Context, z *zoomView, what string) []layout.FlexChild {
	if z.over == 0 {
		return nil
	}
	step := max(gtx.Constraints.Max.X*3/4, 1)
	return []layout.FlexChild{
		t.zoomButton(&z.left, "Pan left"+what, z.pan <= 0, func() { z.pan = max(z.pan-step, 0) }),
		t.zoomButton(&z.right, "Pan right"+what, z.pan >= z.over, func() { z.pan = min(z.pan+step, z.over) }),
	}
}

func (t *Transcript) zoomButton(click *widget.Clickable, name string, disabled bool, act func()) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		if click.Clicked(gtx) && !disabled {
			act()
			gtx.Execute(op.InvalidateCmd{})
		}
		if disabled {
			gtx = gtx.Disabled()
		}
		return layout.Inset{Left: unit.Dp(theme.Space2)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return t.ctrl.button(gtx, click, name, disabled)
		})
	})
}

func (t *Transcript) copySource(gtx layout.Context, f *frame, what string) {
	if err := f.row.doc.CopySource(gtx.Source, f.ref.Block); err != nil {
		t.notice = "Copy failed: " + err.Error()
		return
	}
	t.notice = "Copied the " + what + "."
}

func (t *Transcript) saveSource(f *frame, what, name string) {
	var source strings.Builder
	if err := f.row.doc.WriteSource(f.ref.Block, &source); err != nil {
		t.notice = "Export failed: " + err.Error()
		return
	}
	text := source.String()
	t.startSave(what, name, func(w io.Writer) error {
		_, err := io.WriteString(w, text)
		return err
	})
}

func (f *frame) visible() bool {
	if f.pane == nil {
		return true
	}
	vp := f.pane.vp
	top := vp.Offset()
	bottom := top + float64(f.gtx.Constraints.Max.Y)/float64(f.pane.pxPerDp)
	for i := vp.RowAt(top); i < vp.Rows() && vp.RowTop(i) < bottom; i++ {
		if vp.Row(i) == f.ref {
			return true
		}
	}
	return false
}

func (f *frame) stackAt(top int, w layout.Widget) int {
	gtx := f.gtx
	gtx.Constraints = layout.Constraints{Max: image.Pt(f.column, infinite)}
	stack := op.Offset(image.Pt(0, f.y+top)).Push(gtx.Ops)
	dims := w(gtx)
	stack.Pop()
	return dims.Size.Y
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func (t *Transcript) formula(f *frame, b document.Block) (layout.Dimensions, bool) {
	if !t.mathReady() || b.Key.Provisional {
		return layout.Dimensions{}, false
	}
	s := t.figureState(b)
	if f.ref.Row > 0 {
		return layout.Dimensions{}, s.formula != nil
	}
	source := b.Projection.Text
	if s.formula == nil && s.err == nil {
		s.formula, s.err = t.mathLayout(source, displaySize(f.gtx), true)
	}
	if s.err != nil {
		f.stack(func(gtx layout.Context) layout.Dimensions {
			return chrome.DrawText(gtx, f.env.Shaper, caption(t.palette.FailedText), "The formula did not render: "+s.err.Error())
		})
		return layout.Dimensions{}, false
	}
	gtx := f.gtx
	size := image.Pt(int(s.formula.Width+0.5), int(s.formula.Ascent+s.formula.Descent+0.5))
	stack := op.Offset(image.Pt(0, f.y)).Push(gtx.Ops)
	s.zoom.clipped(gtx, f.column, func(gtx layout.Context) layout.Dimensions {
		semantic.LabelOp("formula: " + source).Add(gtx.Ops)
		s.formula.Draw(gtx.Ops, t.palette.Text)
		return layout.Dimensions{Size: size}
	})
	stack.Pop()
	actions := f.stackAt(size.Y, func(gtx layout.Context) layout.Dimensions {
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.copy, "Copy TeX", func() { t.copySource(gtx, f, "TeX source") })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.save, "Save source", func() { t.saveSource(f, "TeX source", "formula.tex") })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.svg, "Save SVG", func() { t.saveFormula(source, ".svg", 0) })
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return t.figureButton(gtx, s, &s.png, "Save PNG", func() { t.saveFormula(source, ".png", gtx.Metric.PxPerDp) })
			}),
		}
		return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions { return layout.Flex{}.Layout(gtx, children...) }),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Flex{}.Layout(gtx, t.panButtons(gtx, &s.zoom, " formula")...)
			}),
		)
	})
	return layout.Dimensions{Size: image.Pt(f.column, size.Y+actions)}, true
}

func (t *Transcript) mathReady() bool {
	return t.deps.Math != nil && t.deps.MathText != nil
}

func displaySize(gtx layout.Context) float32 {
	return float32(gtx.Sp(unit.Sp(theme.SizeBody))) * 1.2
}

func (t *Transcript) mathLayout(source string, size float32, display bool) (*gmath.Layout, error) {
	parsed, err := gmath.Parse(source)
	if err != nil {
		return nil, err
	}
	return t.deps.Math.Layout(parsed, gmath.Options{Size: size, Display: display, Text: t.deps.MathText})
}

func inlineSize(gtx layout.Context, b document.Block) float32 {
	typo := typography(1)
	size := typo.Size
	if b.Kind == document.KindHeading && b.Level >= 1 && b.Level <= len(typo.Headings) {
		size = typo.Headings[b.Level-1]
	}
	return float32(gtx.Sp(size))
}

func (t *Transcript) inlineFormula(gtx layout.Context, b document.Block, run document.Run) (*gmath.Layout, bool) {
	key := formulaKey{tex: b.Projection.Text[run.Text.Start:run.Text.End], size: inlineSize(gtx, b)}
	if l, ok := t.formulas[key]; ok {
		return l, l != nil
	}
	if t.formulas == nil || len(t.formulas) >= formulaCacheLimit {
		t.formulas = map[formulaKey]*gmath.Layout{}
	}
	key.tex = strings.Clone(key.tex)
	l, err := t.mathLayout(key.tex, key.size, false)
	if err != nil {
		l = nil
	}
	t.formulas[key] = l
	return l, l != nil
}

func (t *Transcript) inlineBox(gtx layout.Context) func(document.Block, document.Run) (document.InlineBox, bool) {
	return func(b document.Block, run document.Run) (document.InlineBox, bool) {
		l, ok := t.inlineFormula(gtx, b, run)
		if !ok {
			return document.InlineBox{}, false
		}
		return document.InlineBox{Width: l.Width, Ascent: l.Ascent, Descent: l.Descent}, true
	}
}

func formulaBoxes(inline func(document.Block, document.Run) (document.InlineBox, bool), b document.Block, span document.Span) string {
	var out []byte
	for _, run := range b.Projection.Runs {
		if run.Style&document.InlineMath == 0 || run.Text.End <= span.Start || run.Text.Start >= span.End {
			continue
		}
		box, ok := inline(b, run)
		if !ok {
			out = append(out, "-;"...)
			continue
		}
		for _, v := range [...]float32{box.Width, box.Ascent, box.Descent} {
			out = append(strconv.AppendFloat(out, float64(v), 'g', -1, 32), ',')
		}
		out = append(out, ';')
	}
	return string(out)
}

func (t *Transcript) paintFormulas(gtx layout.Context, b document.Block, rl *document.RowLayout, ink color.NRGBA) {
	for _, object := range rl.Objects() {
		run, ok := runAt(b.Projection, object.Text.Start)
		if !ok {
			continue
		}
		l, ok := t.inlineFormula(gtx, b, run)
		if !ok {
			continue
		}
		stack := op.Affine(f32.AffineId().Offset(f32.Pt(object.Rect.X0, object.Rect.Y0))).Push(gtx.Ops)
		l.Draw(gtx.Ops, ink)
		stack.Pop()
	}
}
