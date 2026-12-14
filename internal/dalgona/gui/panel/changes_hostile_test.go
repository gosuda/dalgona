//go:build gui

package panel

import (
	"image"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func openHostileChanges(t *testing.T, path string) *harness {
	t.Helper()
	h := newHarness(t)
	h.docked = true
	h.size = image.Pt(480, 820)
	h.thread = threadA
	tv := idleThread(threadA, "Parser work")
	tv.Turns = []state.TurnView{
		{
			ID: "t",
			Items: []state.ItemView{
				{
					Key:    state.ItemKey{Turn: "t", Item: "i"},
					Header: rpc.ItemHeader{ID: "i", Type: rpc.KindFileChange},
					Changes: []rpc.FileChange{
						{Path: "a.go", Kind: rpc.KindUpdate, Diff: samplePatchA},
						{Path: path, Kind: rpc.KindUpdate, Diff: samplePatchB},
					},
				},
			},
		},
	}
	h.snap.Threads = []*state.ThreadView{tv}
	h.open(shell.Route{Panel: "changes", Thread: threadA})
	return h
}

func TestChangesQuoteKeepsSelectedHostilePath(t *testing.T) {
	for _, path := range []string{"../a\u202e.go", "a\u200b.go", strings.Repeat("x", 16384) + ".go", "a" + strings.Repeat("\u0301", 2048) + ".go", "a\xff\xe2\x82.go"} {
		h := openHostileChanges(t, path)
		h.click("Next")
		h.click("Quote")
		if len(h.quotes) != 1 || !strings.Contains(h.quotes[0], path) || !strings.Contains(h.quotes[0], "package main") {
			t.Fatalf("selected path of %d bytes did not quote its own diff", len(path))
		}
	}
}

func TestChangesExposesHiddenPathDifference(t *testing.T) {
	h := openHostileChanges(t, "a\u200b.go")
	h.want("a.go", "a<U+200B>.go")
}
