package figure

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/d2lang/d2/d2parser"
	"github.com/d2lang/d2/d2renderers/d2svg"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/svgrender"
)

func TopologyD2(res rpc.TopologyReadResult) string {
	if trimmed := strings.TrimSpace(res.D2Source); trimmed != "" {
		return trimmed
	}
	if len(res.Nodes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("direction: right\n")
	for _, n := range res.Nodes {
		id := safeD2ID(n.ID)
		label := topologyNodeLabel(n)
		fmt.Fprintf(&b, "%s: %s\n", id, strconv.Quote(label))
	}
	for _, e := range res.Edges {
		from, to := safeD2ID(e.From), safeD2ID(e.To)
		if from == "" || to == "" {
			continue
		}
		if e.Kind != "" {
			fmt.Fprintf(&b, "%s -> %s: %s\n", from, to, strconv.Quote(e.Kind))
		} else {
			fmt.Fprintf(&b, "%s -> %s\n", from, to)
		}
	}
	return b.String()
}

func isD2IDRune(r rune) bool {
	return ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') || ('0' <= r && r <= '9') || r == '_' || r == '-'
}

func safeD2ID(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if isD2IDRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "node"
	}
	if out[0] >= '0' && out[0] <= '9' {
		return "n_" + out
	}
	return out
}

func topologyNodeLabel(n rpc.TopologyNode) string {
	title := n.Label
	if title == "" {
		title = n.ID
	}
	parts := []string{title}
	if n.State != "" {
		parts = append(parts, "["+n.State+"]")
	}
	if n.Role != "" {
		parts = append(parts, n.Role)
	}
	if n.Model != "" {
		parts = append(parts, n.Model)
	}
	return strings.Join(parts, " · ")
}

func CompileTopologyD2(ctx context.Context, d2Source string, palette Theme) (*List, error) {
	if len(d2Source) > SourceLimit {
		return nil, fail(FailureLimit, "topology source has %d bytes; the limit is %d", len(d2Source), SourceLimit)
	}
	ast, err := d2parser.Parse("topology.d2", strings.NewReader(d2Source), nil)
	if err != nil {
		return nil, d2Failure(err)
	}
	if _, inspectErr := inspectD2(ast); inspectErr != nil {
		return nil, inspectErr
	}
	diagram, graph, err := compileD2(ctx, d2Source, nil)
	if err != nil {
		return nil, d2Failure(err)
	}
	if len(graph.Objects) > GraphNodeLimit || len(graph.Edges) > GraphEdgeLimit {
		return nil, fail(FailureLimit, "topology has %d nodes and %d edges; the limit is %d nodes and %d edges", len(graph.Objects), len(graph.Edges), GraphNodeLimit, GraphEdgeLimit)
	}
	pad, themeID, omit := int64(16), d2ThemeID, true
	svg, err := d2svg.Render(diagram, &d2svg.RenderOpts{
		Pad:            &pad,
		ThemeID:        &themeID,
		ThemeOverrides: d2Overrides(palette),
		NoXMLTag:       &omit,
		OmitVersion:    &omit,
	})
	if err != nil {
		return nil, fail(FailureEngine, "D2 could not draw topology: %v", err)
	}
	return svgrender.DecodeSVG(svg, svgrender.DecodeOptions{
		Profile: svgrender.ProfileD2,
		Scale:   1,
		XHeight: labelXHeight,
	})
}

func TopologyTextLines(res rpc.TopologyReadResult) []string {
	if len(res.Nodes) == 0 {
		return nil
	}
	out := make([]string, 0, len(res.Nodes))
	for i, n := range res.Nodes {
		branch := "├─ "
		if i == len(res.Nodes)-1 {
			branch = "└─ "
		}
		line := branch + topologyNodeLabel(n)
		if n.Summary != "" {
			line += " · " + n.Summary
		}
		out = append(out, line)
	}
	return out
}
