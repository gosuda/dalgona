package diagram

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/coreequip/mermaidascii"
	"github.com/d2lang/d2/d2graph"
	"github.com/d2lang/d2/d2layouts/d2dagrelayout"
	"github.com/d2lang/d2/d2lib"
	"github.com/d2lang/d2/d2renderers/d2ascii"
	"github.com/d2lang/d2/d2renderers/d2ascii/charset"
	"github.com/d2lang/d2/d2target"
	"github.com/d2lang/d2/lib/log"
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

func silentD2Context(ctx context.Context) context.Context {
	return log.With(ctx, slog.New(slog.DiscardHandler))
}

func compileD2(ctx context.Context, source string) (*d2target.Diagram, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d2Mu.Lock()
	defer d2Mu.Unlock()
	ctx = silentD2Context(ctx)
	ruler, err := d2Ruler()
	if err != nil {
		return nil, err
	}
	compiled, _, err := d2lib.Compile(ctx, source, &d2lib.CompileOptions{
		Ruler: ruler,
		LayoutResolver: func(engine string) (d2graph.LayoutGraph, error) {
			if engine == "" || engine == "dagre" {
				return d2dagrelayout.DefaultLayout, nil
			}
			return nil, fmt.Errorf("d2 layout %q is not supported", engine)
		},
	}, nil)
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
	s := scale
	artist := d2ascii.NewASCIIartist()
	artist.SCALE = scale
	out, err := artist.Render(silentD2Context(ctx), compiled, &d2ascii.RenderOpts{
		Scale:    &s,
		Charset:  charset.Unicode,
		MaxCells: maxASCIICells,
	})
	if err != nil {
		return "", err
	}
	return trimBoxArt(string(out)), nil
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
