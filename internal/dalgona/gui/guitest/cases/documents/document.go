//go:build gui

package documents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const (
	guideURL = "https://example.org/design/spacing"
	richText = "## Layout · 간격\n\nRead the [guide](" + guideURL + ") and [local notes](file:///notes).\n\n" +
		"| Surface | Width |\n| --- | ---: |\n| Nav | 240 |\n\n![workspace](https://example.org/workspace.png)"
	diagram     = "```mermaid\nflowchart LR\n  A[Input] --> B[Output]\n```"
	unsupported = "```svg\n<svg xmlns=\"http://www.w3.org/2000/svg\">\n<script>ignored</script>\n</svg>\n```"
)

func documents() []cases.Case {
	prose := message(richText)
	prose.ConfigureTranscript = func(t testing.TB, d *transcript.Deps) {
		var opened atomic.Int32
		d.OpenLink = func(target string) error {
			if target != guideURL {
				return fmt.Errorf("unexpected link target: %q", target)
			}
			opened.Add(1)
			return nil
		}
		t.Cleanup(func() {
			if got := opened.Load(); got != 1 {
				t.Errorf("expected one guide link activation, got %d", got)
			}
		})
	}
	flow := message(diagram)
	flow.ConfigureTranscript = diagramRenderer
	invalid := message(unsupported)
	invalid.ConfigureTranscript = renderer
	photo := guitest.Scene{Setup: recordedImage, ConfigureTranscript: renderer}
	return []cases.Case{
		{Component: 17, Route: "document", State: "markdown", Step: "activate-link", Scene: prose, Exercise: openLink},
		{Component: 17, Route: "document", State: "formula", Step: "render", Scene: message(`$$\frac{x}{2}$$`), Exercise: formula},
		{Component: 17, Route: "document", State: "image", Step: "preview", Scene: photo, Exercise: imagePreview},
		{Component: 17, Route: "document", State: "diagram", Step: "render", Scene: flow, Exercise: rendered},
		{Component: 17, Route: "document", State: "diagram", Step: "show-source", Scene: flow, Exercise: source},
		{Component: 17, Route: "document", State: "renderer-unavailable", Step: "retain-source", Scene: message(diagram), Exercise: fallback},
		{Component: 17, Route: "document", State: "unsupported", Step: "explain-source", Scene: invalid, Exercise: rejected},
	}
}

func FigureFonts() (figure.Fonts, error) {
	math, err := platform.MathFontData()
	if err != nil {
		return figure.Fonts{}, err
	}
	sans, mono, hangul := platform.FigureFaces()
	return figure.Fonts{Math: math, Sans: sans, Mono: mono, Hangul: hangul}, nil
}

func supervisor(t testing.TB) *figure.Supervisor {
	fonts, err := FigureFonts()
	require(t, err)
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{Fonts: fonts})
	require(t, err)
	t.Cleanup(sup.Close)
	return sup
}

func renderer(t testing.TB, d *transcript.Deps) {
	d.Figures = figure.NewHub(supervisor(t), d.Wake)
}

func diagramRenderer(t testing.TB, d *transcript.Deps) {
	sup := supervisor(t)
	job, _, err := sup.Render(figure.Request{
		Document: "gallery-startup",
		Revision: 1,
		Kind:     figure.KindMermaid,
		Source:   []byte("graph TD\nStart-->Ready"),
		Scale:    1,
		Viewport: [2]float64{640, 480},
		Visible:  true,
	})
	require(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	select {
	case result := <-sup.Outcomes():
		if result.Job != job || result.Err != nil || result.List == nil {
			t.Fatalf("diagram worker startup: got job %d, want %d, failure %v", result.Job, job, result.Err)
		}
	case <-ctx.Done():
		t.Fatalf("diagram worker startup: %v", ctx.Err())
	}
	d.Figures = figure.NewHub(sup, d.Wake)
}

func openLink(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("image: workspace"))
	heading := r.Access.Find(t, "Layout · 간격", platform.RoleHeading)
	cell := r.Access.Find(t, "240", platform.RoleCell)
	if heading.Level != 4 || cell.Value != "240" {
		t.Fatalf("rich document lost its structure: heading level %d, cell %q", heading.Level, cell.Value)
	}
	link := guideLink(t, r)
	r.Access.Request(t, link, platform.ActionActivate)
	require(t, r.Wait("Opened "+guideURL))
}

func guideLink(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	t.Helper()
	link := r.Access.Find(t, "guide", platform.RoleLink)
	if link.Description != guideURL || link.Disabled || link.Action != "open" {
		t.Fatalf("invalid guide link: %+v", link)
	}
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleLink && n.Name == "local notes" && !n.Disabled {
			t.Fatal("a file URL was exposed as an active link")
		}
	}
	return link
}

func formula(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("Copy TeX"))
	math := r.Access.Find(t, "Formula", platform.RoleMath)
	if !strings.Contains(math.Description, "fraction") {
		t.Fatalf("fraction not announced: %q", math.Description)
	}
	for _, n := range r.Access.Nodes {
		if n.Parent == math.ID && n.Value == `\frac{x}{2}` {
			return
		}
	}
	t.Fatal("formula lost its accessible TeX source")
}

func recordedImage(f *guitest.Fixture) error {
	img := image.NewRGBA(image.Rect(0, 0, 180, 72))
	for i, c := range []color.RGBA{{R: 38, G: 62, B: 95, A: 255}, {R: 65, G: 156, B: 145, A: 255}, {R: 240, G: 186, B: 86, A: 255}} {
		draw.Draw(img, image.Rect(60*i, 0, 60*(i+1), 72), image.NewUniform(c), image.Point{}, draw.Src)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		return err
	}
	meta := map[string]any{"type": "image", "url": "dalgona-blob:swatches", "mime": "image/png", "bytes": data.Len(), "name": "palette.png", "altText": "Navy, teal and gold swatches"}
	item, err := f.Item("palette", rpc.KindUser, map[string]any{"content": []any{meta}}, guitest.Field{Name: "text", Data: "Compare these colours."})
	if err != nil {
		return err
	}
	f.Turns = []rpc.HistoryTurn{turn("turn-1", item)}
	f.Handlers["dalgona/item/image/read"] = func(_ context.Context, raw jsontext.Value) (any, error) {
		return palettePreview(data.Bytes(), raw)
	}
	return nil
}

func palettePreview(data []byte, raw jsontext.Value) (any, error) {
	var req struct {
		Thread string `json:"threadId"`
		Turn   string `json:"turnId"`
		Item   string `json:"itemId"`
		Index  int    `json:"imageIndex"`
		Offset string `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.Thread != guitest.ThreadID || req.Turn != "turn-1" || req.Item != "palette" || req.Index != 0 || req.Offset != "0" || req.Limit < len(data) {
		return nil, fmt.Errorf("unexpected preview request: %+v", req)
	}
	digest := sha256.Sum256(data)
	total := strconv.Itoa(len(data))
	return map[string]string{
		"mimeType": "image/png", "digest": hex.EncodeToString(digest[:]), "total": total, "offset": "0", "next": total,
		"dataBase64": base64.StdEncoding.EncodeToString(data),
	}, nil
}

func imagePreview(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("180 × 72 pixels", "View full size for palette.png"))
	img := r.Access.Find(t, "palette.png", platform.RoleImage)
	button := r.Access.Find(t, "Hide preview for palette.png", platform.RoleButton)
	if img.Description != "Navy, teal and gold swatches" || button.Parent != img.ID || button.Disabled {
		t.Fatalf("preview action not associated with the supplied image: %+v, %+v", img, button)
	}
}

func rendered(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait("Show source", "Copy source"))
	toggle := r.Access.Find(t, "Show source", platform.RoleButton)
	fig, ok := r.Access.Tree.Snapshot().Node(toggle.Parent)
	if !ok || fig.Role != platform.RoleFigure || toggle.Disabled {
		t.Fatalf("source control missing its rendered diagram: %+v", toggle)
	}
}

func source(t *testing.T, r *guitest.Rig) {
	rendered(t, r)
	toggle := r.Access.Find(t, "Show source", platform.RoleButton)
	r.Access.Request(t, toggle, platform.ActionActivate)
	require(t, r.Wait("Show figure", "A[Input] --> B[Output]"))
	if r.Access.Find(t, "Show figure", platform.RoleButton).ID != toggle.ID {
		t.Fatal("switching to source replaced the figure control")
	}
}

func fallback(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("flowchart LR", "A[Input] --> B[Output]"))
	r.Access.Find(t, "mermaid figure", platform.RoleFigure)
	if r.HasLabel("Show source") || r.HasLabel("Rendering the mermaid figure") {
		t.Fatal("unavailable renderer claimed a rendered or pending diagram")
	}
}

func rejected(t *testing.T, r *guitest.Rig) {
	focusTranscript(t, r)
	require(t, r.Key(key.NameHome, 0))
	require(t, r.Wait("The svg figure did not render:", "line 2, column 1", "scripts", "Retry"))
	if retry, ok := r.Button("Retry"); !ok || retry.Desc.Disabled || r.HasLabel("Show source") {
		t.Fatal("unsupported SVG did not retain a retryable source view")
	}
	for _, n := range r.Access.Nodes {
		if n.Name == "Source" && strings.TrimSpace(n.Value) == "<script>ignored</script>" {
			return
		}
	}
	t.Fatal("failed SVG lost the offending source line")
}
