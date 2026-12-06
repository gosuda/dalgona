package figure

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"testing"
	"time"
)

const labelFitTolerance = 0.5

var mermaidLabelBox = regexp.MustCompile(`<g class="(node|edge-label)"[^>]*>\s*<rect [^>]*?width="([0-9.]+)"[^>]*/>\s*<text [^>]*?font-size="([0-9.]+)" font-weight="([0-9]+)"[^>]*>([^<]+)</text>`)

var mermaidLabelPadding = map[string]float64{"node": 20, "edge-label": 8}

var mermaidHangulFixtures = []struct {
	name   string
	source string
	boxes  int
}{
	{name: "flowchart/Hangul node labels", source: "graph TD\n  A[한글 라벨이 들어간 상자] --> B[가나다라마바사 아자차카타파하]", boxes: 2},
	{name: "flowchart/mixed-script node labels", source: "graph LR\n  A[Hangul 가나다라마바사 mixed] --> B[Render 렌더러 figure 그림]", boxes: 2},
	{name: "flowchart/Hangul edge label", source: "graph TD\n  A[시작하는 상자] -->|연결되는 라벨 한글| B[끝나는 상자]", boxes: 3},
}

func TestMermaidHangulLabelsFitTheirMeasuredBoxes(t *testing.T) {
	faces := testFaces(t)
	vm, err := newMermaidVM(faces)
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	for _, fixture := range mermaidHangulFixtures {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		svg, err := renderMermaid(ctx, vm, fixture.source, testTheme)
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", fixture.name, err)
		}
		boxes := mermaidLabelBox.FindAllStringSubmatch(string(svg), -1)
		if len(boxes) != fixture.boxes {
			t.Fatalf("%s: found %d labelled boxes, want %d", fixture.name, len(boxes), fixture.boxes)
		}
		for _, box := range boxes {
			width, _ := strconv.ParseFloat(box[2], 64)
			size, _ := strconv.ParseFloat(box[3], 64)
			weight, _ := strconv.Atoi(box[4])
			measured := width - 2*mermaidLabelPadding[box[1]]
			drawn := float64(faces.Face(weight, false).MeasureText(box[5], float32(size)).Width)
			if math.Abs(measured-drawn) > labelFitTolerance {
				t.Errorf("%s: %s %q measures %.3f px, the bundled faces draw it %.3f px wide; the tolerance is %.1f px", fixture.name, box[1], box[5], measured, drawn, labelFitTolerance)
			}
		}
	}
}
