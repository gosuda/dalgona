package figure

import (
	"context"
	"strings"
	"sync"
	"testing"
)

type flow uint8

const (
	flowNone flow = iota
	flowDown
	flowUp
	flowRight
	flowLeft
)

const edgeMark = `class="edge" `

type mermaidFixture struct {
	name   string
	source string
	labels []string
	marks  map[string]int
	from   string
	to     string
	flow   flow
}

var mermaidConformance = []mermaidFixture{
	{
		name:   "flowchart/nested subgraphs and every edge style",
		source: "graph TD\n  subgraph Outer [Outer 바깥]\n    subgraph Inner [Inner 안]\n      A[Alpha] --> B[Beta]\n    end\n    B --- C[Gamma]\n  end\n  C -.->|dotted| D[Delta]\n  D ==>|thick| E[Eps]\n  A <--> E",
		labels: []string{"Alpha", "Beta", "Gamma", "Delta", "Eps", "Outer 바깥", "Inner 안", "dotted", "thick"},
		marks: map[string]int{
			`class="subgraph"`: 2, `class="node"`: 5, edgeMark: 5, `class="edge-label"`: 2,
			`data-style="solid"`: 3, `data-style="dotted"`: 1, `data-style="thick"`: 1,
			`data-arrow-end="false"`: 1, `data-arrow-start="true"`: 1,
		},
	},
	{name: "flowchart/top down", source: "graph TD\n  A[Alpha] --> B[Beta]", labels: []string{"Alpha", "Beta"}, marks: map[string]int{edgeMark: 1}, from: "Alpha", to: "Beta", flow: flowDown},
	{name: "flowchart/left to right", source: "graph LR\n  A[Alpha] --> B[Beta]", labels: []string{"Alpha", "Beta"}, marks: map[string]int{edgeMark: 1}, from: "Alpha", to: "Beta", flow: flowRight},
	{name: "flowchart/bottom up", source: "graph BT\n  A[Alpha] --> B[Beta]", labels: []string{"Alpha", "Beta"}, marks: map[string]int{edgeMark: 1}, from: "Alpha", to: "Beta", flow: flowUp},
	{name: "flowchart/right to left", source: "graph RL\n  A[Alpha] --> B[Beta]", labels: []string{"Alpha", "Beta"}, marks: map[string]int{edgeMark: 1}, from: "Alpha", to: "Beta", flow: flowLeft},
	{
		name:   "state/composite state with start and end",
		source: "stateDiagram-v2\n  [*] --> Idle\n  state Active {\n    Running --> Paused : pause\n    Paused --> Running : resume\n  }\n  Idle --> Active : start 시작\n  Active --> [*]",
		labels: []string{"Idle", "Active", "Running", "Paused", "pause", "resume", "start 시작"},
		marks: map[string]int{
			`class="subgraph"`: 1, edgeMark: 5, `class="edge-label"`: 3,
			`data-shape="state-start"`: 1, `data-shape="state-end"`: 1, `data-shape="rounded"`: 3,
		},
	},
	{name: "state/top down", source: "stateDiagram-v2\n  Idle --> Done : go", labels: []string{"Idle", "Done", "go"}, marks: map[string]int{edgeMark: 1}, from: "Idle", to: "Done", flow: flowDown},
	{name: "state/left to right", source: "stateDiagram-v2\n  direction LR\n  Idle --> Done : go", labels: []string{"Idle", "Done", "go"}, marks: map[string]int{edgeMark: 1}, from: "Idle", to: "Done", flow: flowRight},
	{name: "state/bottom up", source: "stateDiagram-v2\n  direction BT\n  Idle --> Done : go", labels: []string{"Idle", "Done", "go"}, marks: map[string]int{edgeMark: 1}, from: "Idle", to: "Done", flow: flowUp},
	{name: "state/right to left", source: "stateDiagram-v2\n  direction RL\n  Idle --> Done : go", labels: []string{"Idle", "Done", "go"}, marks: map[string]int{edgeMark: 1}, from: "Idle", to: "Done", flow: flowLeft},
	{
		name:   "sequence/nested blocks and every message style",
		source: "sequenceDiagram\n  participant A as Alice\n  participant B as Bob\n  A->>B: Request 요청\n  loop Retry\n    alt ok\n      B-->>A: Reply\n    else failed\n      B-xA: Error\n    end\n  end\n  A-)B: Async\n  A->>A: Think\n  Note over A,B: Shared note",
		labels: []string{"Alice", "Bob", "Request 요청", "Reply", "Error", "Async", "Think", "Shared note", "loop [Retry]", "alt [ok]", "[failed]"},
		marks: map[string]int{
			`class="actor"`: 2, `class="lifeline"`: 2, `class="block"`: 2, `class="note"`: 1, `class="message"`: 5,
			`data-line-style="solid"`: 4, `data-line-style="dashed"`: 1, `data-arrow-head="open"`: 1, `data-self="true"`: 1,
		},
	},
	{name: "sequence/actors run left to right", source: "sequenceDiagram\n  Alice->>Bob: Hello", labels: []string{"Alice", "Bob", "Hello"}, marks: map[string]int{`class="message"`: 1}, from: "Alice", to: "Bob", flow: flowRight},
	{name: "sequence/messages run top down", source: "sequenceDiagram\n  Alice->>Bob: First\n  Bob->>Alice: Second", labels: []string{"Alice", "Bob", "First", "Second"}, marks: map[string]int{`class="message"`: 2}, from: "First", to: "Second", flow: flowDown},
	{
		name:   "class/members and every relationship",
		source: "classDiagram\n  class Animal {\n    +String name\n    +eat() void\n  }\n  Animal <|-- Dog\n  Animal *-- Leg\n  Animal o-- Tag\n  Dog --> Bone : chews 씹다\n  Dog ..> Food : needs\n  Dog ..|> Pet",
		labels: []string{"Animal", "+ name: String", "+ eat(): void", "Dog", "Leg", "Tag", "Bone", "Food", "Pet", "chews 씹다", "needs"},
		marks: map[string]int{
			`class="class-node"`: 7, `class="class-relationship"`: 6,
			`data-type="inheritance"`: 1, `data-type="composition"`: 1, `data-type="aggregation"`: 1,
			`data-type="association"`: 1, `data-type="dependency"`: 1, `data-type="realization"`: 1,
		},
	},
	{name: "class/top down", source: "classDiagram\n  Animal <|-- Dog", labels: []string{"Animal", "Dog"}, marks: map[string]int{`class="class-relationship"`: 1}, from: "Animal", to: "Dog", flow: flowDown},
	{
		name:   "er/attributes and every relationship line",
		source: "erDiagram\n  CUSTOMER ||--o{ ORDER : places\n  ORDER ||--|{ LINE : contains\n  CUSTOMER }|..|{ ADDRESS : uses 사용\n  CUSTOMER {\n    string name\n    int id PK\n  }",
		labels: []string{"CUSTOMER", "ORDER", "LINE", "ADDRESS", "string", "name", "int", "id", "PK", "places", "contains", "uses 사용"},
		marks: map[string]int{
			`class="entity"`: 4, `class="er-relationship"`: 3, `data-identifying="true"`: 2, `data-identifying="false"`: 1,
			`data-cardinality2="zero-many"`: 1, `data-cardinality2="many"`: 2, `data-cardinality1="one"`: 2,
		},
	},
	{name: "er/left to right", source: "erDiagram\n  CUSTOMER ||--o{ ORDER : places", labels: []string{"CUSTOMER", "ORDER", "places"}, marks: map[string]int{`class="er-relationship"`: 1}, from: "CUSTOMER", to: "ORDER", flow: flowRight},
	{
		name:   "xychart/bars with a line, title and axes",
		source: "xychart-beta\n  title \"Sales 매출\"\n  x-axis [jan, feb, mar]\n  y-axis \"Revenue\" 0 --> 100\n  bar [10, 50, 30]\n  line [20, 40, 60]",
		labels: []string{"Sales 매출", "Revenue", "jan", "feb", "mar", "0", "100"},
		marks:  map[string]int{`class="xychart-bar xychart-color-0" data-value`: 3, `class="xychart-line xychart-color-1"`: 1},
		from:   "jan", to: "mar", flow: flowRight,
	},
	{
		name:   "xychart/horizontal",
		source: "xychart-beta horizontal\n  title \"Sales\"\n  x-axis [jan, feb]\n  y-axis \"Revenue\" 0 --> 100\n  bar [10, 50]",
		labels: []string{"Sales", "Revenue", "jan", "feb"},
		marks:  map[string]int{`class="xychart-bar xychart-color-0" data-value`: 2},
		from:   "jan", to: "feb", flow: flowDown,
	},
}

var nightTheme = Theme{
	Canvas: Color{R: 0x10, G: 0x0F, B: 0x0F, A: 0xFF}, Surface: Color{R: 0x1C, G: 0x1B, B: 0x1A, A: 0xFF}, Tone: Color{R: 0x28, G: 0x27, B: 0x26, A: 0xFF},
	Line: Color{R: 0x40, G: 0x3E, B: 0x3C, A: 0xFF}, Strong: Color{R: 0x87, G: 0x85, B: 0x80, A: 0xFF}, Text: Color{R: 0xCE, G: 0xCD, B: 0xC3, A: 0xFF},
	Dim: Color{R: 0x9F, G: 0x9D, B: 0x96, A: 0xFF}, Accent: Color{R: 0xDA, G: 0x70, B: 0x2C, A: 0xFF},
}

func labelChunk(t *testing.T, l *List, label string) TextChunk {
	t.Helper()
	for _, c := range l.Chunks {
		var text strings.Builder
		for _, r := range c.Runs {
			text.WriteString(r.Text)
		}
		if text.String() == label {
			return c
		}
	}
	t.Fatalf("no text chunk reads %q among labels %q", label, l.Labels)
	return TextChunk{}
}

func (f mermaidFixture) checkFlow(t *testing.T, l *List) {
	t.Helper()
	if f.flow == flowNone {
		return
	}
	a, b := labelChunk(t, l, f.from).Origin, labelChunk(t, l, f.to).Origin
	ok := map[flow]bool{flowDown: b.Y > a.Y, flowUp: b.Y < a.Y, flowRight: b.X > a.X, flowLeft: b.X < a.X}[f.flow]
	if !ok {
		t.Errorf("%q sits at %v and %q at %v; the declared direction is %d", f.from, a, f.to, b, f.flow)
	}
}

func insideFigure(l *List, p Point) bool {
	return p.X >= -1 && p.Y >= -1 && p.X <= l.Width+1 && p.Y <= l.Height+1
}

func firstOutside(l *List, points []Point, stack []Affine) (Point, bool) {
	for _, p := range points {
		for i := len(stack) - 1; i >= 0; i-- {
			p = stack[i].Apply(p)
		}
		if !insideFigure(l, p) {
			return p, true
		}
	}
	return Point{}, false
}

func checkPathsWithinBounds(t *testing.T, l *List) {
	t.Helper()
	var stack []Affine
	for _, o := range l.Ops {
		switch o.Kind {
		case OpTransform:
			stack = append(stack, o.Transform)
		case OpClip, OpOpacity:
			stack = append(stack, Identity())
		case OpPop:
			stack = stack[:len(stack)-1]
		case OpFill:
			if p, out := firstOutside(l, l.Paths[o.Index].Points, stack); out {
				t.Errorf("a painted path reaches %v, outside the %gx%g figure", p, l.Width, l.Height)
			}
		case OpText, OpImage:
		}
	}
}

func checkWithinBounds(t *testing.T, l *List) {
	t.Helper()
	for _, c := range l.Chunks {
		if !insideFigure(l, c.Origin) {
			t.Errorf("label %q at %v is outside the %gx%g figure", c.Runs[0].Text, c.Origin, l.Width, l.Height)
		}
	}
	checkPathsWithinBounds(t, l)
}

func checkThemePaint(t *testing.T, l *List, label string, theme Theme) {
	t.Helper()
	if got := opsOf(l, OpFill)[0].Paint.Color; got != theme.Surface {
		t.Errorf("background paint = %v, want the theme surface %v", got, theme.Surface)
	}
	if got := labelChunk(t, l, label).Runs[0].Fill.Color; got != theme.Text {
		t.Errorf("label %q paint = %v, want the theme text %v", label, got, theme.Text)
	}
}

type mermaidKey struct {
	source string
	theme  Theme
}

var mermaidOutputs = struct {
	sync.Mutex
	svg map[mermaidKey]engineOutput
}{svg: map[mermaidKey]engineOutput{}}

func mermaidOutput(t *testing.T, source string, theme Theme) engineOutput {
	t.Helper()
	mermaidOutputs.Lock()
	defer mermaidOutputs.Unlock()
	key := mermaidKey{source: source, theme: theme}
	if out, ok := mermaidOutputs.svg[key]; ok {
		return out
	}
	out, _, err := loadedMermaid(t).engineSVG(context.Background(), figureRequest{kind: KindMermaid, source: source, theme: theme, scale: 1})
	if err != nil {
		t.Fatalf("Mermaid did not render %q: %v", source, err)
	}
	mermaidOutputs.svg[key] = out
	return out
}

func (f mermaidFixture) check(t *testing.T, theme Theme) {
	t.Helper()
	out := mermaidOutput(t, f.source, theme)
	for mark, want := range f.marks {
		if got := strings.Count(string(out.svg), mark); theme == testTheme && got != want {
			t.Errorf("engine output holds %d of %s, want %d", got, mark, want)
		}
	}
	l, err := DecodeSVG(out.svg, DecodeOptions{Profile: ProfileMermaid, Scale: 1, XHeight: labelXHeight, Overlays: out.overlays})
	if err != nil {
		t.Fatal(err)
	}
	requireLabels(t, l, f.labels...)
	f.checkFlow(t, l)
	checkWithinBounds(t, l)
	checkThemePaint(t, l, f.labels[0], theme)
}

func TestMermaidConformanceFixtures(t *testing.T) {
	for _, f := range mermaidConformance {
		t.Run(f.name, func(t *testing.T) {
			for _, theme := range []Theme{testTheme, nightTheme} {
				f.check(t, theme)
			}
		})
	}
}
