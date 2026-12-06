package figure

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

const (
	inventoryPath      = "testdata/engine-inventory.txt"
	inventoryUpdateEnv = "DALGONA_FIGURE_INVENTORY"
)

var d2Corpus = []string{
	"direction: right\na: Rect\nb: {shape: square}\nc: {shape: page}\nd: {shape: parallelogram}\ne: {shape: document}\nf: {shape: cylinder}\ng: {shape: queue}\nh: {shape: package}\ni: {shape: step}\nj: {shape: callout}\nk: {shape: stored_data}\nl: {shape: person}\nm: {shape: diamond}\nn: {shape: oval}\no: {shape: circle}\np: {shape: hexagon}\nq: {shape: cloud}\nr: {shape: text}\ns: |go\n  func main() {}\n|\na -> b -> c\n",
	"a: Styled 꾸밈 {style: {opacity: 0.5; stroke-dash: 3; shadow: true; fill: \"#aabbcc\"; stroke: red; stroke-width: 4; border-radius: 8; font-color: blue; bold: true; italic: true; font-size: 20; text-transform: uppercase; font: mono}}\nb: {style.multiple: true}\nc: {style.double-border: true}\nd: {style.3d: true}\no: {shape: circle; style.double-border: true}\nh: {shape: hexagon; style.3d: true}\ng: {style.fill: \"linear-gradient(#f69d3c, #3f87a6)\"}\nr: {style.fill: \"radial-gradient(#f69d3c, #3f87a6)\"}\na -> b: labelled {style.stroke-dash: 5; source-arrowhead: {shape: diamond}; target-arrowhead: {shape: circle; style.filled: true}}\nb <-> c: {source-arrowhead: 1 {shape: cf-one}; target-arrowhead: many {shape: cf-many-required}}\nc -- d: {style.stroke-width: 6}\nd -> o: {target-arrowhead: {shape: arrow}}\no -> h: {source-arrowhead: {shape: cf-one-required}; target-arrowhead: {shape: cf-many}}\nh -> g: {target-arrowhead: {shape: diamond; style.filled: true}}\ng -> r: labelled {target-arrowhead: {shape: box}; style: {opacity: 0.4; font-size: 30; bold: true; italic: true; font-color: red}}\na -> a\np: {shape: c4-person; width: 300; height: 180; label.near: bottom-center}\ns: {class: accent; style.stroke: \"linear-gradient(#f69d3c, #3f87a6)\"}\nclasses: {accent: {style.fill: red}}\nm: {shape: oval; style.multiple: true}\n",
	"group: Group 그룹 {\n  inner: {\n    x -> y\n  }\n}\nt: {\n  shape: sql_table\n  id: int {constraint: primary_key}\n  name: varchar\n}\ncls: {\n  shape: class\n  +field: int\n  -method(): void\n}\nmd: |md\n  # Title\n  - item\n  **bold** *em* `code`\n|\ntex: |latex\n  \\frac{a}{b}\n|\ntitle: Title {near: top-center}\ngrid: {\n  grid-rows: 2\n  a\n  b\n  c\n  d\n}\ngroup.inner.x -> t.id\n",
	"shape: sequence_diagram\nalice -> bob: hello 안녕\nbob -> alice: hi {style.stroke-dash: 3}\nretry: {\n  alice -> bob: again\n}\nalice.work -> bob.work: span\nalice -> alice: self\nbob.\"a note\"\n",
}

var nomnomlCorpus = []string{
	"#direction: right\n#.box: fill=#ff0000 dashed bold\n[<frame>Frame 틀|[A]->[B]]\n[Shop|name: string|buy()]-:>[<abstract>Abs]\n[<database>DB]<->[<actor>User]\n[<box>Styled]\n[<note>Note]--[<package>Pkg]\n[<start>s]->[<state>St]\n[St]->[<choice>ch]\n[ch]->[<end>e]\n[<usecase>Use]+->[<instance>Inst]\n[<reference>Ref]o->[<hidden>Hid]\n[<label>Lab]-/-[<table>T|a|b||c|d]\n[<input>In]--:>[<sender>Snd]\n[<receiver>Rcv]<:-[<transceiver>Trx]\n[<sync>sync]-->[<socket>sock]\n[<lollipop>lol]-o)[<pipe>pipe]\n[Whole]+-[Part]\n[Owner]o-[Item]\n[Up]->o[Port]\n[Port]o<-)[Wire]\n",
	"#direction: down\n#font: Calibri\n#fontSize: 10\n#lineWidth: 2\n#padding: 10\n#spacing: 30\n#edges: rounded\n#title: ignored\n[A|x;y]->[B]\n[B]-[C]\n",
}

func mermaidCorpus() []string {
	out := make([]string, 0, len(mermaidConformance))
	for _, f := range mermaidConformance {
		out = append(out, f.source)
	}
	return out
}

func withoutComments(css string) string {
	for {
		open := strings.Index(css, "/*")
		if open < 0 {
			break
		}
		end := strings.Index(css[open:], "*/")
		if end < 0 {
			css = css[:open]
			break
		}
		css = css[:open] + css[open+end+2:]
	}
	return css
}

func styleFeatures(css string, add func(kind, name string)) {
	for _, field := range strings.FieldsFunc(withoutComments(css), func(r rune) bool { return r == '{' || r == '}' || r == ';' }) {
		field = strings.TrimSpace(field)
		if rest, ok := strings.CutPrefix(field, "@"); ok {
			name, _, _ := strings.Cut(rest, " ")
			add("at-rule", name)
			continue
		}
		name, _, ok := strings.Cut(field, ":")
		if name = strings.TrimSpace(name); ok && name != "" && !strings.ContainsAny(name, " .#>,[(\"'") {
			add("style", name)
		}
	}
}

func startFeatures(el xml.StartElement, stack []string, add func(kind, name string)) {
	kind := "element"
	if slices.Contains(stack, "filter") {
		kind = "filter"
	}
	add(kind, el.Name.Local)
	for _, a := range el.Attr {
		if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
			continue
		}
		add("attribute", a.Name.Local)
		if a.Name.Local == "style" {
			styleFeatures(a.Value, add)
		}
	}
}

func engineFeatures(svg []byte, add func(kind, name string)) error {
	dec := xml.NewDecoder(bytes.NewReader(svg))
	dec.Strict = false
	var stack []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			startFeatures(el, stack, add)
			stack = append(stack, el.Name.Local)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 && stack[len(stack)-1] == "style" {
				styleFeatures(string(el), add)
			}
		}
	}
}

func corpusOutput(t *testing.T, e *engines, kind Kind, i int, source string) (engineOutput, Profile) {
	t.Helper()
	if kind == KindMermaid {
		return mermaidOutput(t, source, testTheme), ProfileMermaid
	}
	out, profile, err := e.engineSVG(context.Background(), figureRequest{kind: kind, source: source, theme: testTheme, scale: 1})
	if err != nil {
		t.Fatalf("%s corpus %d did not render: %v", kind, i, err)
	}
	return out, profile
}

func emittedInventory(t *testing.T) []string {
	t.Helper()
	e := newEngines(testFonts())
	defer e.close()
	seen := map[string]bool{}
	corpora := []struct {
		kind    Kind
		sources []string
	}{{KindMermaid, mermaidCorpus()}, {KindD2, d2Corpus}, {KindNomnoml, nomnomlCorpus}}
	for _, c := range corpora {
		for i, source := range c.sources {
			out, profile := corpusOutput(t, e, c.kind, i, source)
			err := engineFeatures(out.svg, func(kind, name string) { seen[c.kind.String()+" "+kind+" "+name] = true })
			if err != nil {
				t.Fatalf("%s corpus %d is not well-formed XML: %v", c.kind, i, err)
			}
			if _, err := DecodeSVG(out.svg, DecodeOptions{Profile: profile, Scale: 1, XHeight: labelXHeight, overlays: out.overlays}); err != nil {
				t.Errorf("the decoder rejects %s corpus %d: %v", c.kind, i, err)
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func TestEngineOutputInventoryListsEveryEmittedFeature(t *testing.T) {
	emitted := emittedInventory(t)
	if os.Getenv(inventoryUpdateEnv) == "update" {
		if err := os.WriteFile(inventoryPath, []byte(strings.Join(emitted, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(inventoryPath)
	if err != nil {
		t.Fatal(err)
	}
	listed := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	for _, feature := range emitted {
		if !slices.Contains(listed, feature) {
			t.Errorf("an engine emits %q, which %s does not list; cover it in the decoder and add it with %s=update", feature, inventoryPath, inventoryUpdateEnv)
		}
	}
	for _, feature := range listed {
		if !slices.Contains(emitted, feature) {
			t.Errorf("%s lists %q, which no corpus fixture emits; add a fixture for it", inventoryPath, feature)
		}
	}
}
