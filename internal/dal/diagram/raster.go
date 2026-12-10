package diagram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/d2lang/d2/d2renderers/d2fonts"
	"github.com/d2lang/d2/d2renderers/d2svg"
	"github.com/d2lang/d2/d2target"
	"github.com/d2lang/d2/d2themes/d2themescatalog"
	mermaid "github.com/zkrebbekx/go-mermaid"

	"github.com/gosuda/dalgona/internal/dal/svgrender"
)

const (
	cellLogicalWidth  = 10.0
	cellLogicalHeight = 20.0
	cellPixelWidth    = 20.0
	cellPixelHeight   = 40.0
	maxRasterSide     = 3200.0
	minRasterScale    = 0.25
	maxRasterScale    = 2.0
	d2XHeight         = 0.486
)

type designPalette struct {
	dark       bool
	canvas     string
	surface    string
	tone       string
	line       string
	strong     string
	text       string
	dim        string
	faint      string
	accentText string
}

var designPalettes = map[string]designPalette{
	PaletteNight: {
		dark:       true,
		canvas:     "#111113",
		surface:    "#18191b",
		tone:       "#212225",
		line:       "#363a3f",
		strong:     "#696e77",
		text:       "#CECDC3",
		dim:        "#9F9D96",
		faint:      "#6F6E69",
		accentText: "#DA702C",
	},
	PaletteSoftNight: {
		dark:       true,
		canvas:     "#212225",
		surface:    "#272a2d",
		tone:       "#2e3135",
		line:       "#43484e",
		strong:     "#777b84",
		text:       "#CECDC3",
		dim:        "#9F9D96",
		faint:      "#6F6E69",
		accentText: "#EC8B49",
	},
	PaletteDay: {
		dark:       false,
		canvas:     "#FFFCF0",
		surface:    "#E6E4D9",
		tone:       "#CECDC3",
		line:       "#B7B5AC",
		strong:     "#6F6E69",
		text:       "#100F0F",
		dim:        "#403E3C",
		faint:      "#6F6E69",
		accentText: "#71320D",
	},
	PaletteSoftDay: {
		dark:       false,
		canvas:     "#E6E4D9",
		surface:    "#FFFCF0",
		tone:       "#CECDC3",
		line:       "#B7B5AC",
		strong:     "#6F6E69",
		text:       "#100F0F",
		dim:        "#403E3C",
		faint:      "#6F6E69",
		accentText: "#71320D",
	},
}

func resolveDesignPalette(req Request) (string, designPalette) {
	name, _ := normalizePalette(req.Palette, req.Dark)
	return name, designPalettes[name]
}

var bundledFaces = sync.OnceValues(loadBundledFaces)

func loadBundledFaces() (*svgrender.TextFaces, error) {
	sans, err := lookupD2Family(d2fonts.SourceSansPro)
	if err != nil {
		return nil, err
	}
	mono, err := lookupD2Family(d2fonts.SourceCodePro)
	if err != nil {
		return nil, err
	}
	return svgrender.NewTextFaces(svgrender.Fonts{Sans: sans, Mono: mono})
}

func lookupD2Family(family d2fonts.FontFamily) (map[int][]byte, error) {
	styles := []struct {
		weight int
		style  d2fonts.FontStyle
	}{
		{400, d2fonts.FONT_STYLE_REGULAR},
		{600, d2fonts.FONT_STYLE_SEMIBOLD},
		{700, d2fonts.FONT_STYLE_BOLD},
	}
	out := make(map[int][]byte, len(styles))
	for _, s := range styles {
		data, ok := d2fonts.LookupFace(family.Font(0, s.style))
		if !ok || len(data) == 0 {
			return nil, fmt.Errorf("missing bundled d2 font %s/%s", family, s.style)
		}
		out[s.weight] = data
	}
	return out, nil
}

func renderDiagramSVG(ctx context.Context, req Request, compiled *d2target.Diagram) ([]byte, svgrender.Profile, error) {
	paletteName, palette := resolveDesignPalette(req)
	switch req.Kind {
	case KindMermaid:
		svg, err := mermaid.Render(req.Source, mermaid.WithCustomTheme(paletteName, mermaidPalette(palette)), mermaid.WithPadding(16))
		return svg, svgrender.ProfileMermaid, err
	case KindD2:
		if compiled == nil {
			var err error
			if compiled, err = compileD2(ctx, req.Source); err != nil {
				return nil, 0, err
			}
		}
		svg, err := renderD2SVG(compiled, palette)
		return svg, svgrender.ProfileD2, err
	case KindSVG:
		return []byte(req.Source), svgrender.ProfileSVG, nil
	}
	return nil, 0, ErrUnsupported
}

func mermaidPalette(p designPalette) mermaid.Palette {
	return mermaid.Palette{
		Background: p.canvas,
		NodeFill:   p.surface,
		NodeStroke: p.strong,
		Text:       p.text,
		Edge:       p.accentText,
	}
}

func renderD2SVG(compiled *d2target.Diagram, p designPalette) ([]byte, error) {
	pad := int64(16)
	themeID := d2themescatalog.NeutralDefault.ID
	if p.dark {
		themeID = d2themescatalog.DarkFlagshipTerrastruct.ID
	}
	omit := true
	return d2svg.Render(compiled, &d2svg.RenderOpts{
		Pad:            &pad,
		ThemeID:        &themeID,
		ThemeOverrides: d2ThemeOverrides(p),
		NoXMLTag:       &omit,
		OmitVersion:    &omit,
	})
}

func d2ThemeOverrides(p designPalette) *d2target.ThemeOverrides {
	return &d2target.ThemeOverrides{
		N1:  &p.text,
		N2:  &p.dim,
		N3:  &p.faint,
		N4:  &p.strong,
		N5:  &p.line,
		N6:  &p.surface,
		N7:  &p.canvas,
		B1:  &p.strong,
		B2:  &p.accentText,
		B3:  &p.line,
		B4:  &p.tone,
		B5:  &p.surface,
		B6:  &p.surface,
		AA2: &p.accentText,
		AA4: &p.tone,
		AA5: &p.surface,
		AB4: &p.tone,
		AB5: &p.surface,
	}
}

type rasterized struct {
	png  []byte
	cols int
	rows int
}

func rasterizeSVG(svg []byte, profile svgrender.Profile, maxCols, maxRows int) (rasterized, error) {
	faces, err := bundledFaces()
	if err != nil {
		return rasterized{}, err
	}
	list, err := svgrender.DecodeSVG(svg, svgrender.DecodeOptions{
		Profile: profile,
		Scale:   1,
		XHeight: d2XHeight,
	})
	if err != nil {
		return rasterized{}, err
	}
	if list.Width <= 0 || list.Height <= 0 {
		return rasterized{}, errors.New("diagram has empty bounds")
	}
	cols, rows, scale := fitImageGrid(float64(list.Width), float64(list.Height), maxCols, maxRows)
	var buf bytes.Buffer
	if err := svgrender.WritePNG(&buf, list, faces, scale); err != nil {
		return rasterized{}, err
	}
	return rasterized{png: buf.Bytes(), cols: cols, rows: rows}, nil
}

func fitImageGrid(w, h float64, maxCols, maxRows int) (int, int, float32) {
	maxRows = min(max(maxRows, 1), maxKittyRows)
	maxCols = max(maxCols, 1)
	natCols := math.Ceil(w / cellLogicalWidth)
	natRows := math.Ceil(h / cellLogicalHeight)
	ratio := math.Min(1, math.Min(float64(maxCols)/natCols, float64(maxRows)/natRows))
	cols := clampInt(int(math.Round(natCols*ratio)), 1, maxCols)
	rows := clampInt(int(math.Round(natRows*ratio)), 1, maxRows)
	pxScale := math.Min((float64(cols)*cellPixelWidth)/w, (float64(rows)*cellPixelHeight)/h)
	pxScale = math.Min(pxScale, math.Min(maxRasterSide/w, maxRasterSide/h))
	pxScale = math.Max(minRasterScale, math.Min(maxRasterScale, pxScale))
	return cols, rows, float32(pxScale)
}

func clampInt(v, lo, hi int) int {
	return min(max(v, lo), hi)
}
