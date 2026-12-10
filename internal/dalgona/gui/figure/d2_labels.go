package figure

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/d2lang/d2/d2ast"
	"github.com/d2lang/d2/d2graph"
	"github.com/d2lang/d2/d2target"
	"github.com/d2lang/d2/d2themes"
	"github.com/d2lang/d2/lib/geo"
	"github.com/d2lang/d2/lib/label"
	d2shape "github.com/d2lang/d2/lib/shape"
	"github.com/d2lang/d2/lib/textmeasure"
	"github.com/go-text/typesetting/font/opentype"

	figmath "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
)

const (
	languageMarkdown = "markdown"
	languageLaTeX    = "latex"
)

type vec struct {
	x, y float64
}

type richLabel struct {
	latex    bool
	source   string
	size     float64
	markdown *markdownLayout
	formula  *figmath.Layout
	width    float64
	height   float64
	at       vec
	color    string
}

type richLabels struct {
	faces    *TextFaces
	spans    map[string]d2ast.Range
	formulas formulaSource
	byID     map[string]*richLabel
	measured []*d2target.MText
}

func newRichLabels(faces *TextFaces, spans map[string]d2ast.Range, formulas formulaSource) *richLabels {
	return &richLabels{faces: faces, spans: spans, formulas: formulas, byID: map[string]*richLabel{}}
}

func (r *richLabels) measure(g *d2graph.Graph) error {
	for _, obj := range g.Objects {
		if err := r.measureAttributes(obj.AbsID(), &obj.Attributes, obj.Text); err != nil {
			return err
		}
	}
	for _, edge := range g.Edges {
		if err := r.measureAttributes(edge.AbsID(), &edge.Attributes, edge.Text); err != nil {
			return err
		}
	}
	for _, t := range g.Texts() {
		if t.Language != languageMarkdown {
			r.measured = append(r.measured, measureD2Text(r.faces, t))
		}
	}
	r.appendSpanLabels(g)
	return nil
}

func (r *richLabels) appendSpanLabels(g *d2graph.Graph) {
	for _, obj := range g.Objects {
		if !isClearedSequenceSpan(obj) {
			continue
		}
		base := obj.Text()
		for _, text := range spanLabelCandidates(obj) {
			attrs := obj.Attributes
			attrs.Label.Value = text
			attrs.ApplyTextTransform()
			t := *base
			t.Text = attrs.Label.Value
			r.measured = append(r.measured, measureD2Text(r.faces, &t))
		}
	}
}

func isClearedSequenceSpan(obj *d2graph.Object) bool {
	sd := obj.OuterSequenceDiagram()
	return sd != nil && !sd.IsSequenceDiagramV2() && !obj.IsSequenceDiagramActor() && obj.Label.Value == ""
}

func referenceLabel(ref d2graph.Reference) string {
	if ref.MapKey == nil || ref.Key == nil || ref.KeyPathIndex != len(ref.Key.Path)-1 {
		return ""
	}
	if scalar := ref.MapKey.Primary.Unbox(); scalar != nil {
		return scalar.ScalarString()
	}
	if scalar := ref.MapKey.Value.ScalarBox().Unbox(); scalar != nil {
		return scalar.ScalarString()
	}
	return ""
}

func spanLabelCandidates(obj *d2graph.Object) []string {
	candidates := appendUniqueText(nil, obj.IDVal)
	for _, ref := range obj.References {
		candidates = appendUniqueText(candidates, referenceLabel(ref))
	}
	return candidates
}

func appendUniqueText(dst []string, text string) []string {
	if text == "" || slices.Contains(dst, text) {
		return dst
	}
	return append(dst, text)
}

func measureD2Text(faces *TextFaces, t *d2target.MText) *d2target.MText {
	weight := 400
	if t.IsBold && t.Language == "" && t.Shape != d2target.ShapeSQLTable {
		weight = 700
	}
	face := faces.Face(weight, t.Language != "" || t.Shape == d2target.ShapeClass)
	lines := strings.Split(t.Text, "\n")
	width, lineHeight := float32(0), float32(0)
	for _, line := range lines {
		m := face.MeasureText(line, float32(t.FontSize))
		width, lineHeight = max(width, m.Width), max(lineHeight, m.Ascent+m.Descent)
	}
	height := float64(len(lines)) * float64(lineHeight)
	if t.Language != "" {
		height = float64(len(lines)) * textmeasure.CODE_LINE_HEIGHT * float64(t.FontSize)
	}
	measured := *t
	measured.Dimensions = *d2target.NewTextDimensions(int(math.Ceil(float64(width))), int(math.Ceil(height)))
	return &measured
}

func (r *richLabels) measureAttributes(id string, attrs *d2graph.Attributes, text func() *d2target.MText) error {
	if attrs.Language != languageMarkdown && attrs.Language != languageLaTeX {
		return nil
	}
	attrs.ApplyTextTransform()
	t := text()
	l, err := r.layout(attrs.Language == languageLaTeX, t)
	if err != nil {
		return err
	}
	attrs.Language = languageMarkdown
	r.byID[id] = l
	r.measured = append(r.measured, &d2target.MText{
		Text: t.Text, FontSize: t.FontSize, IsBold: t.IsBold, IsItalic: t.IsItalic, Language: languageMarkdown,
		Dimensions: *d2target.NewTextDimensions(int(math.Ceil(l.width)), int(math.Ceil(l.height))),
	})
	return nil
}

func (r *richLabels) layout(latex bool, t *d2target.MText) (*richLabel, error) {
	l := &richLabel{latex: latex, source: t.Text, size: float64(t.FontSize)}
	if latex {
		formula, err := layoutFormula(t.Text, l.size, r.formulas)
		if err != nil {
			return nil, failAt(FailureInvalid, d2Span(r.spans[t.Text]), "D2 LaTeX label: %v", err)
		}
		l.formula, l.width, l.height = formula, float64(formula.Width), float64(formula.Ascent+formula.Descent)
		return l, nil
	}
	md, err := layoutMarkdown(t.Text, t.FontSize, r.faces)
	if err != nil {
		return nil, failAt(FailureInvalid, d2Span(r.spans[t.Text]), "D2 Markdown label: %v", err)
	}
	l.markdown, l.width, l.height = md, md.width, md.height
	return l, nil
}

func layoutFormula(source string, size float64, formulas formulaSource) (*figmath.Layout, error) {
	formula, err := figmath.Parse(source)
	if err != nil {
		return nil, err
	}
	if formulas == nil {
		return nil, errors.New("the figure renderer received no math font")
	}
	faces, err := formulas()
	if err != nil {
		return nil, err
	}
	return faces.font.Layout(formula, figmath.Options{Size: float32(size), Display: true, Text: faces.text})
}

func (r *richLabels) place(diagram *d2target.Diagram, theme d2themes.Theme) {
	for i := range diagram.Shapes {
		s := &diagram.Shapes[i]
		l, ok := r.byID[s.ID]
		if !ok {
			continue
		}
		l.at = shapeLabelOrigin(s)
		l.color = d2themes.ResolveThemeColor(theme, s.Color)
		if l.latex {
			l.color = d2themes.ResolveThemeColor(theme, s.Stroke)
		}
		s.Label, s.Language = "", ""
	}
	for i := range diagram.Connections {
		c := &diagram.Connections[i]
		l, ok := r.byID[c.ID]
		if !ok {
			continue
		}
		at := c.GetLabelTopLeft()
		l.at = vec{math.Round(at.X), math.Round(at.Y)}
		l.color = d2themes.ResolveThemeColor(theme, c.Color)
		c.Label, c.Language = "", ""
	}
}

func shapeLabelOrigin(s *d2target.Shape) vec {
	position := label.FromString(s.LabelPosition)
	if position == label.Unset {
		position = label.InsideMiddleCenter
	}
	outline := d2shape.NewShape(d2target.DSL_SHAPE_TO_SHAPE_TYPE[s.Type], geo.NewBox(geo.NewPoint(float64(s.Pos.X), float64(s.Pos.Y)), float64(s.Width), float64(s.Height)))
	if s.ContentAspectRatio != nil && s.Type == d2target.ShapeCloud {
		outline.SetInnerBoxAspectRatio(*s.ContentAspectRatio)
	}
	box := outline.GetInnerBox()
	if position.IsOutside() {
		box = outline.GetBox()
	}
	at := position.GetPointOnBox(box, label.PADDING, float64(s.LabelWidth), float64(s.LabelHeight))
	return vec{at.X, at.Y}
}

func escapeXMLText(text string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(text))
	return buf.String()
}

func (r *richLabels) overlays() map[string]Overlay {
	out := make(map[string]Overlay, len(r.byID))
	for id, l := range r.byID {
		var b strings.Builder
		if l.latex {
			l.writeFormula(&b)
		} else {
			l.markdown.write(&b, l.at, l.color)
		}
		out[base64.URLEncoding.EncodeToString([]byte(escapeXMLText(id)))] = Overlay{SVG: []byte(b.String()), Label: l.semanticLabel()}
	}
	return out
}

func (l *richLabel) semanticLabel() string {
	if l.latex {
		return strings.TrimSpace(l.source)
	}
	return ""
}

func (l *richLabel) writeFormula(b *strings.Builder) {
	_ = l.formula.Paths(func(path []figmath.Segment) error {
		b.WriteString(`<path d="`)
		writeSegments(b, path, l.at)
		fmt.Fprintf(b, `" fill="%s"/>`, escapeXMLText(l.color))
		return nil
	})
}

func writeSegments(b *strings.Builder, path []figmath.Segment, at vec) {
	point := func(p figmath.Point) string {
		return fmt.Sprintf("%.3f %.3f", float64(p.X)+at.x, float64(p.Y)+at.y)
	}
	for i, s := range path {
		switch s.Op {
		case opentype.SegmentOpMoveTo:
			if i > 0 {
				b.WriteString("Z ")
			}
			b.WriteString("M" + point(s.Points[0]) + " ")
		case opentype.SegmentOpLineTo:
			b.WriteString("L" + point(s.Points[0]) + " ")
		case opentype.SegmentOpQuadTo:
			b.WriteString("Q" + point(s.Points[0]) + " " + point(s.Points[1]) + " ")
		case opentype.SegmentOpCubeTo:
			b.WriteString("C" + point(s.Points[0]) + " " + point(s.Points[1]) + " " + point(s.Points[2]) + " ")
		}
	}
	b.WriteString("Z")
}
