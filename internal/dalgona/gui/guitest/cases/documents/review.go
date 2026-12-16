//go:build gui

package documents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const (
	output  = "first record\na\nb\nc\nd\ne\nf\ng\nh\ni\nlast record\n"
	preview = "Showing the last 10 of 11 lines."
)

func reviews() []cases.Case {
	full := command(guitest.Field{Name: "aggregatedOutput", Data: output})
	empty := command(guitest.Field{Name: "aggregatedOutput"})
	missing := command()
	unreadable := full
	unreadable.Setup = func(f *guitest.Fixture) error {
		if err := full.Setup(f); err != nil {
			return err
		}
		delete(f.Contents, f.Turns[0].Items[0].Contents[1].ContentID)
		return nil
	}
	denied := full
	denied.ConfigureTranscript = func(_ testing.TB, d *transcript.Deps) {
		d.Save = func(_ context.Context, req platform.DialogRequest) (platform.DialogResult, error) {
			if req.Kind != platform.DialogSaveFile || req.SuggestedName != "full-text.txt" {
				return platform.DialogResult{}, fmt.Errorf("unexpected export request: %+v", req)
			}
			return platform.DialogResult{}, errors.New("destination is read-only")
		}
	}
	return []cases.Case{
		{Component: 19, Route: "review-output", State: "full-text", Step: "open-latest", Scene: full, Exercise: func(t *testing.T, r *guitest.Rig) {
			restore := discloseOutput(t, r)
			fullText(t, r)
			restore()
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "full-text", Step: "search", Scene: full, Exercise: search},
		{Component: 19, Route: "review-output", State: "full-text", Step: "dismiss", Scene: full, Exercise: dismiss},
		{Component: 19, Route: "review-output", State: "empty", Step: "open", Scene: empty, Exercise: func(t *testing.T, r *guitest.Rig) {
			restore := discloseOutput(t, r)
			require(t, r.Click("Open full text"))
			waitReview(t, r, "Empty output.")
			if r.HasLabel("No content was recorded") {
				t.Fatal("empty output mistaken for missing content")
			}
			restore()
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "missing", Step: "open", Scene: missing, Exercise: func(t *testing.T, r *guitest.Rig) {
			restore := discloseOutput(t, r)
			require(t, r.Click("Open full text"))
			waitReview(t, r, "No content was recorded for this item.")
			if r.HasLabel("Empty output.") {
				t.Fatal("missing content mistaken for empty output")
			}
			restore()
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "load-failed", Step: "offer-retry", Scene: unreadable, Exercise: func(t *testing.T, r *guitest.Rig) {
			restore := discloseOutput(t, r)
			loadFailed(t, r)
			restore()
			checkReview(t, r)
		}},
		{Component: 19, Route: "review-output", State: "export-failed", Step: "save", Scene: denied, Exercise: exportFailed},
	}
}

func command(fields ...guitest.Field) guitest.Scene {
	fields = append([]guitest.Field{{Name: "command", Data: "cat results.txt"}}, fields...)
	return guitest.Scene{Setup: func(f *guitest.Fixture) error {
		run, err := f.Item("report", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "exitCode": 0, "durationMs": 250}, fields...)
		if err != nil {
			return err
		}
		f.Turns = []rpc.HistoryTurn{turn("turn-1", run)}
		return nil
	}}
}

func discloseOutput(t *testing.T, r *guitest.Rig) func() {
	t.Helper()
	restore := roomForControls(t, r)
	require(t, r.Wait("$ cat results.txt", "Details"))
	details := r.Access.Find(t, "Details", platform.RoleButton)
	if !details.Expandable || details.Expanded || r.HasLabel("Open full text") {
		t.Fatal("command did not start collapsed")
	}
	if r.HasLabel("first record") || r.HasLabel("last record") || r.HasLabel(strings.TrimSuffix(spillLine, "\n")) {
		t.Fatal("collapsed command exposed its output")
	}
	require(t, r.Click("Details"))
	require(t, r.Wait("Open full text"))
	if !r.Access.Find(t, "Details", platform.RoleButton).Expanded {
		t.Fatal("command disclosure did not expand")
	}
	return restore
}

func waitReview(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	require(t, r.Wait("Find in full text", "Copy all", "Export", want))
	doc := r.Access.Find(t, "Review text", platform.RoleDocument)
	require(t, r.Until("command bytes in the review document", func() bool {
		for _, node := range r.Access.Nodes {
			if node.Parent == doc.ID && node.Role == platform.RoleCode && strings.TrimSpace(node.Value) == "cat results.txt" {
				return true
			}
		}
		return false
	}))
}

func checkReview(t *testing.T, r *guitest.Rig) {
	t.Helper()
	r.Access.Find(t, "Full text", platform.RoleDialog)
	doc := r.Access.Find(t, "Review text", platform.RoleDocument)
	if !r.Transcript.ModalActive() || !doc.TextSelectable {
		t.Fatal("full output is not a selectable modal document")
	}
	if r.Size.X == 320 && r.Metric.PxPerSp == 2 && !doc.Bounds.Empty() {
		t.Fatalf("expected clipped full-text body, got %v", doc.Bounds)
	}
	if r.Size.X == 1280 && doc.Bounds.Empty() {
		t.Fatal("review text missing at full width")
	}
}

func fullText(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait(preview, "last record"))
	if r.HasLabel("first record") {
		t.Fatal("command preview did not truncate to its last ten lines")
	}
	focusTranscript(t, r)
	require(t, r.Key("O", key.ModShortcut))
	waitReview(t, r, "first record")
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleCode && strings.TrimSpace(n.Value) == "last record" {
			return
		}
	}
	t.Fatal("full output lost the final line")
}

func search(t *testing.T, r *guitest.Rig) {
	restore := discloseOutput(t, r)
	fullText(t, r)
	field := r.Access.Find(t, "Find in full text", platform.RoleTextField)
	r.Access.Request(t, field, platform.ActionFocus)
	require(t, r.Until("full-text search focus", func() bool { return r.Access.Tree.Snapshot().Focus() == field.ID }))
	require(t, r.Input(key.EditEvent{Text: "record"}))
	require(t, r.Key(key.NameReturn, 0))
	require(t, r.Wait("2 matches in 2 sections of the full text"))
	restore()
	checkReview(t, r)
	current := r.Access.Find(t, "Find in full text", platform.RoleTextField)
	if current.Value != "record" || r.Access.Tree.Snapshot().Focus() != current.ID {
		t.Fatal("search lost the query or focus")
	}
}

func dismiss(t *testing.T, r *guitest.Rig) {
	restore := discloseOutput(t, r)
	fullText(t, r)
	require(t, r.Key(key.NameEscape, 0))
	restore()
	require(t, r.Until("review dismissed and transcript focus restored", func() bool {
		return !r.Transcript.ModalActive() && r.Router.Source().Focused(r.Transcript.FocusTag()) && !r.HasLabel("Find in full text")
	}))
}

func loadFailed(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait("Content could not load:"))
	require(t, r.Click("Open full text"))
	waitReview(t, r, "Loading stopped at byte 0:")
	retry := r.Access.Find(t, "Retry", platform.RoleButton)
	if retry.Disabled || retry.Bounds.Empty() || r.HasLabel("Empty output.") {
		t.Fatal("failed read did not offer retry at the interrupted cursor")
	}
}

func exportFailed(t *testing.T, r *guitest.Rig) {
	restore := discloseOutput(t, r)
	fullText(t, r)
	require(t, r.Click("Export"))
	require(t, r.Wait("Export failed: destination is read-only", "first record"))
	if export, ok := r.Button("Export"); !ok || export.Desc.Disabled || !r.Transcript.ModalActive() {
		t.Fatal("failed export lost its viewer or left the action disabled")
	}
	restore()
	checkReview(t, r)
	if r.Access.Find(t, "Export", platform.RoleButton).Disabled {
		t.Fatal("export unavailable after returning to the capture size")
	}
}

const spillLine = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde\n"

const offsetLine = "Page two starts here; this marker is not present in other pages.\n"

func spill(f *guitest.Fixture) error {
	data := strings.Repeat(spillLine, 256) + offsetLine + strings.Repeat(spillLine, 4800-257)
	return command(guitest.Field{Name: "aggregatedOutput", Data: "Output truncated"}, guitest.Field{Name: "outputSpill", Data: data}).Setup(f)
}

func sourceBytes(t *testing.T, r *guitest.Rig) {
	restore := discloseOutput(t, r)
	require(t, r.Wait("Showing the last 10 of 4800 lines.", strings.TrimSuffix(spillLine, "\n")))
	if r.HasLabel("Output truncated") || r.HasLabel(strings.TrimSuffix(offsetLine, "\n")) {
		t.Fatal("spill preview showed the truncated placeholder or an earlier page")
	}
	n := r.Access.Find(t, "Source bytes 16385 to 32768", platform.RoleDocument)
	tree := r.Access.Tree
	if _, err := tree.QueryText(n.ID, tree.Snapshot().Revision()); !errors.Is(err, platform.ErrAccessibilityBusy) {
		t.Fatalf("uncached byte range should request loading, got %v", err)
	}
	require(t, r.Until("requested source bytes", func() bool {
		current, ok := tree.Snapshot().Node(n.ID)
		return ok && current.TextState == platform.TextReady
	}))
	restore()
	text, err := tree.QueryText(n.ID, tree.Snapshot().Revision())
	require(t, err)
	if text != (offsetLine + strings.Repeat(spillLine, 256))[:16384] {
		t.Fatalf("source range returned incorrect content (%d bytes)", len(text))
	}
}
