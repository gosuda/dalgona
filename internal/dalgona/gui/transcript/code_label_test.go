//go:build gui

package transcript

import (
	"image"
	"slices"
	"testing"

	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func fencedBlocks(d *daemon) []rpc.HistoryTurn {
	text := "```nolang\nalpha := beta\n```\n\n```go\ngamma := 1\n```\n\n```\ndelta\n```"
	return []rpc.HistoryTurn{frozenTurn("u1", rpc.StatusCompleted, d.header("a1", rpc.KindAgent, nil, fieldData{name: "text", data: text}))}
}

func TestCodeBlockShowsItsLanguageLabelBesideCopyCode(t *testing.T) {
	withTranscript(t, fencedBlocks, func(t *testing.T, h *harness) {
		want := []string{"dalgona", "Copy Markdown", "Save Markdown", "Fork", "Rewind to here", "nolang", "Copy", "Save", "alpha := beta", "go", "Copy", "Save", "gamma := 1", "Copy", "Save", "delta"}
		if got := h.labels(); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
			t.Fatalf("the three code blocks read %q, want the prefix %q", got, want)
		}
		for language, body := range map[string]string{"nolang": "alpha := beta", "go": "gamma := 1"} {
			tag, code := labelOrigin(t, h, language), labelOrigin(t, h, body)
			if tag.Y >= code.Y || code.Y-tag.Y > 64 {
				t.Fatalf("label %q at %v does not head its code at %v", language, tag, code)
			}
			if !besideCopyCode(h, tag) {
				t.Fatalf("label %q at %v does not sit on the left of its header Copy action", language, tag)
			}
		}
	})
}

func labelOrigin(t *testing.T, h *harness, label string) image.Point {
	t.Helper()
	for _, n := range h.nodes {
		if n.Desc.Label == label {
			return n.Desc.Bounds.Min
		}
	}
	t.Fatalf("no label %q among %q", label, h.labels())
	return image.Point{}
}

func besideCopyCode(h *harness, tag image.Point) bool {
	for _, n := range h.nodes {
		b := n.Desc.Bounds
		if n.Desc.Label == "Copy" && n.Desc.Class == semantic.Button && b.Min.Y <= tag.Y && tag.Y < b.Max.Y && tag.X < b.Min.X {
			return true
		}
	}
	return false
}
