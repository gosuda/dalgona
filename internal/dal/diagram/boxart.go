package diagram

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/coreequip/mermaidascii"
	"github.com/d2lang/d2/d2layouts/d2dagrelayout"
	"github.com/d2lang/d2/d2lib"
	"github.com/d2lang/d2/d2renderers/d2ascii"
	"github.com/d2lang/d2/d2target"
	"github.com/d2lang/d2/lib/geo"
	"github.com/d2lang/d2/lib/textmeasure"
)

const (
	maxASCIICells = 250_000
	minD2Scale    = 0.15
	d2SearchSteps = 6
)

var (
	d2Mu    sync.Mutex
	d2Ruler = sync.OnceValues(textmeasure.NewRuler)
)

func compileD2(ctx context.Context, source string) (*d2target.Diagram, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d2Mu.Lock()
	defer d2Mu.Unlock()
	ruler, err := d2Ruler()
	if err != nil {
		return nil, err
	}
	compiled, _, err := d2lib.Compile(ctx, source, &d2lib.CompileOptions{
		Logger:     slog.New(slog.DiscardHandler),
		Ruler:      ruler,
		LayoutFunc: d2dagrelayout.DefaultLayout,
	})
	if err != nil {
		return nil, err
	}
	return compiled, nil
}

func renderMermaidBoxArt(source string, maxCols int) (string, error) {
	var opts []mermaidascii.Option
	if maxCols > 0 {
		opts = append(opts, mermaidascii.WithMaxWidth(maxCols))
	}
	raw, err := mermaidascii.Render(source, opts...)
	if err != nil {
		return "", err
	}
	art := trimBoxArt(raw)
	if maxCols > 0 && MaxLineWidth(art) > maxCols {
		return "", ErrTooWide
	}
	return art, nil
}

func renderD2AtScale(ctx context.Context, compiled *d2target.Diagram, scale float64) (string, error) {
	out, err := d2ascii.Render(ctx, scaleD2Diagram(compiled, scale), &d2ascii.RenderOpts{
		Charset:  d2ascii.Unicode,
		MaxCells: maxASCIICells,
	})
	if err != nil {
		return "", err
	}
	return trimBoxArt(string(out)), nil
}

func scaleD2Coord(v int, scale float64) int {
	return int(math.Round(float64(v) * scale))
}

func scaleD2Diagram(src *d2target.Diagram, scale float64) *d2target.Diagram {
	if src == nil || scale == 1.0 {
		return src
	}
	out := *src
	out.Shapes = scaleD2Shapes(src.Shapes, scale)
	out.Connections = scaleD2Connections(src.Connections, scale)
	if src.Canvas != nil {
		c := *src.Canvas
		c.X = scaleD2Coord(c.X, scale)
		c.Y = scaleD2Coord(c.Y, scale)
		c.Width = scaleD2Coord(c.Width, scale)
		c.Height = scaleD2Coord(c.Height, scale)
		out.Canvas = &c
	}
	out.Layers = scaleD2Boards(src.Layers, scale)
	out.Scenarios = scaleD2Boards(src.Scenarios, scale)
	out.Steps = scaleD2Boards(src.Steps, scale)
	out.TweenFrames = scaleD2Boards(src.TweenFrames, scale)
	return &out
}

func scaleD2Boards(boards []*d2target.Diagram, scale float64) []*d2target.Diagram {
	if len(boards) == 0 {
		return nil
	}
	out := make([]*d2target.Diagram, len(boards))
	for i, b := range boards {
		out[i] = scaleD2Diagram(b, scale)
	}
	return out
}

func scaleD2Shapes(shapes []d2target.Shape, scale float64) []d2target.Shape {
	out := slices.Clone(shapes)
	for i := range out {
		s := &out[i]
		s.Pos.X = scaleD2Coord(s.Pos.X, scale)
		s.Pos.Y = scaleD2Coord(s.Pos.Y, scale)
		s.Width = scaleD2Coord(s.Width, scale)
		s.Height = scaleD2Coord(s.Height, scale)
		s.LabelWidth = scaleD2Coord(s.LabelWidth, scale)
		s.LabelHeight = scaleD2Coord(s.LabelHeight, scale)
	}
	return out
}

func scaleD2Connections(conns []d2target.Connection, scale float64) []d2target.Connection {
	out := slices.Clone(conns)
	for i := range out {
		c := &out[i]
		c.LabelWidth = scaleD2Coord(c.LabelWidth, scale)
		c.LabelHeight = scaleD2Coord(c.LabelHeight, scale)
		c.SrcLabel = scaleD2Text(c.SrcLabel, scale)
		c.DstLabel = scaleD2Text(c.DstLabel, scale)
		if len(c.Route) > 0 {
			route := make([]*geo.Point, len(c.Route))
			for j, pt := range c.Route {
				route[j] = geo.NewPoint(pt.X*scale, pt.Y*scale)
			}
			c.Route = route
		}
	}
	return out
}

func scaleD2Text(t *d2target.Text, scale float64) *d2target.Text {
	if t == nil {
		return nil
	}
	cp := *t
	cp.LabelWidth = scaleD2Coord(cp.LabelWidth, scale)
	cp.LabelHeight = scaleD2Coord(cp.LabelHeight, scale)
	return &cp
}

func renderD2BoxArt(ctx context.Context, compiled *d2target.Diagram, maxCols int) (string, error) {
	art, err := renderD2AtScale(ctx, compiled, 1.0)
	if err != nil {
		return "", err
	}
	gotW := MaxLineWidth(art)
	if maxCols <= 0 || gotW <= maxCols {
		return art, nil
	}
	return fitD2BoxArt(ctx, compiled, maxCols, gotW)
}

func fitD2BoxArt(ctx context.Context, compiled *d2target.Diagram, maxCols, initialWidth int) (string, error) {
	lo, hi := minD2Scale, 1.0
	best := ""
	probe := math.Max(minD2Scale, math.Min(0.95, float64(maxCols)/float64(max(1, initialWidth))))
	for step := range d2SearchSteps {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if step > 0 {
			probe = (lo + hi) / 2
		}
		art, err := renderD2AtScale(ctx, compiled, probe)
		if err == nil && MaxLineWidth(art) <= maxCols {
			best, lo = art, probe
		} else {
			hi = probe
		}
	}
	if best != "" {
		return best, nil
	}
	art, err := renderD2AtScale(ctx, compiled, minD2Scale)
	if err != nil {
		return "", err
	}
	if MaxLineWidth(art) > maxCols {
		return "", ErrTooWide
	}
	return art, nil
}

func trimBoxArt(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

func MaxLineWidth(text string) int {
	width := 0
	for line := range strings.SplitSeq(text, "\n") {
		if w := ansi.StringWidth(line); w > width {
			width = w
		}
	}
	return width
}
