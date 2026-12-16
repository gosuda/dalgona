//go:build gui

package records

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
)

func changes() []cases.Case {
	change := route{40, "file-change"}
	const patch = `{"path":"index.txt","kind":{"type":"update"},"diff":"@@ -1 +1 @@\n-Elm\n+Fir\n","additions":1,"deletions":1}`
	const add = `{"path":"counts.txt","kind":{"type":"add"},"diff":"@@ -0,0 +1 @@\n+24\n","additions":1,"deletions":0}`
	const title = "diff index.txt · Changed · +1 −1"
	edit := func(files string) []item {
		return []item{{rpc.KindFileChange, map[string]any{"status": rpc.StatusCompleted}, []guitest.Field{
			{Name: "changes", JSON: true, Data: "[" + files + "]"},
		}}}
	}
	out := []cases.Case{
		change.scene("completed", "ordered-files", screen{items: edit(patch + "," + add), drive: checkFileOrder}, "+24", "Edit", title, "-Elm", "+Fir", "diff counts.txt · Added · +1 −0"),
		change.scene("completed", "folded", screen{items: edit(patch), drive: func(t *testing.T, r *guitest.Rig) {
			discloseChanges(t, r, "Done", "1 file · +1 −1")
			expect(t, r, "Collapse file", "+Fir", "-Elm")
			click(t, r, "Collapse file")
		}, absent: []string{"+Fir", "-Elm"}}, "Expand file", title, "… 3 more lines folded"),
		change.scene("declined", "proposed-paths", screen{
			items: []item{{rpc.KindFileChange, map[string]any{"status": rpc.StatusDeclined}, []guitest.Field{
				{Name: "arguments", JSON: true, Data: `{"paths":["index.txt","counts.txt"]}`},
				{Name: "aggregatedOutput", Data: "Keep the published catalog unchanged."},
			}}},
			drive:  func(t *testing.T, r *guitest.Rig) { discloseChanges(t, r, "Declined", "2 files") },
			absent: []string{"Collapse file", "Changed ·", "Added ·"},
		}, "Keep the published catalog unchanged.", "Declined", "index.txt", "counts.txt"),
	}
	const turnSummary = "The updated index still names 24 entries."
	out = append(out, change.scene("clean", "turn-review", screen{items: edit(patch), drive: func(t *testing.T, r *guitest.Rig) {
		discloseChanges(t, r, "Done", "1 file · +1 −1")
		expect(t, r, title, "+Fir")
		require(t, r.Fixture.Notify("dalgona/turn/judged", rpc.TurnJudgedNotification{
			ThreadID: guitest.ThreadID, TurnID: turnID, Verdict: "clean",
			Summary: turnSummary, Paths: []string{"index.txt"}, By: "catalog-review",
		}))
		require(t, r.Until("review on the open turn only", func() bool {
			turn := thread(t, r).Turns[0]
			return turn.Review != nil && turn.Review.Verdict == "clean" && turn.Review.Summary == turnSummary && turn.Items[0].Review == nil
		}))
	}}, turnSummary, title, "+Fir"))
	for _, review := range []struct{ verdict, summary string }{
		{"flagged", "Two entries now share a title."},
		{"error", "Review could not read the index."},
		{"clean", "The new title matches the catalog."},
		{"uncertain", "Check the spelling against the source."},
	} {
		out = append(out, change.scene(review.verdict, "live-review", screen{items: edit(patch), drive: func(t *testing.T, r *guitest.Rig) {
			discloseChanges(t, r, "Done", "1 file · +1 −1")
			expect(t, r, title, "+Fir")
			if thread(t, r).Turns[0].Items[0].Review != nil || r.HasLabel(review.summary) {
				t.Fatal("history supplied a live verdict")
			}
			require(t, r.Fixture.Notify("dalgona/tool/judged", rpc.ToolJudgedNotification{
				ThreadID: guitest.ThreadID, TurnID: turnID, ItemID: "row-0", Verdict: review.verdict,
				Summary: review.summary, Paths: []string{"index.txt"}, By: "catalog-review",
			}))
			require(t, r.Until("edit review on the index", func() bool {
				got := thread(t, r).Turns[0].Items[0].Review
				return got != nil && got.Verdict == review.verdict && got.Summary == review.summary
			}))
		}}, review.summary, title, "+Fir"))
	}
	return out
}

func discloseChanges(t *testing.T, r *guitest.Rig, status, counts string) {
	t.Helper()
	disclose("Edit · index.txt · "+status, []string{"+Fir", "counts.txt"}, "Edit", "index.txt", status, counts, "Details")(t, r)
}

func checkFileOrder(t *testing.T, r *guitest.Rig) {
	t.Helper()
	discloseChanges(t, r, "Done", "2 files · +2 −1")
	expect(t, r, "+Fir", "+24")
	var first, second int
	for _, n := range r.Nodes {
		switch n.Desc.Label {
		case "+Fir":
			first = n.Desc.Bounds.Min.Y
		case "+24":
			second = n.Desc.Bounds.Min.Y
		}
	}
	if first >= second {
		t.Fatalf("file order reversed: index at %d, counts at %d", first, second)
	}
}
