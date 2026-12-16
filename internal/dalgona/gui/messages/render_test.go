//go:build gui

package messages_test

import (
	"image"
	"slices"
	"testing"

	"gioui.org/io/input"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/messages"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/uilanguage"
)

type catalogLine struct{ text, spoken string }

func catalogExamples() [][]catalogLine {
	_, waiting := messages.Activity{State: uilanguage.Waiting, Reason: uilanguage.NeedsAnswer}.Label()
	requested, effective := messages.SandboxModes{Requested: "workspace-write"}.Labels()
	return [][]catalogLine{
		{
			{waiting, "Waiting · needs an answer"},
			{requested, "Requested sandbox: Workspace write"},
			{effective, "Effective sandbox: Unknown"},
		},
		{
			{messages.LoginRequired("검토"), "Log in with /login 검토"},
			{messages.AnswerPending, "Answer sent. Waiting for confirmation."},
			{messages.DecisionPending, "Decision sent. Waiting for confirmation."},
		},
		{
			{messages.FolderCopied, "Copied folder path."},
			{messages.FollowUps(1), "1 follow-up queued"},
			{messages.FindNext(2), "Find next (2 matches)"},
		},
		{
			{messages.InterruptFailed("offline"), "Interrupt failed: offline"},
			{messages.SettingsSaveFailed("disk full"), "Could not save settings: disk full. Open Settings and save again."},
		},
		{
			{messages.Unconfirmed{Endpoint: "Lab", Action: "send"}.CheckReceipt(), "Lab lost the connection before confirming whether it could send. Check its receipt before sending again."},
		},
	}
}

func TestCatalogRetainsActionAndReasonAtNarrowWidths(t *testing.T) {
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	for _, scale := range []float32{1, 2} {
		for _, lines := range catalogExamples() {
			r := renderCatalog(t, shaper, scale, lines)
			checkVisiblePage(t, r, lines)
		}
	}
}

func renderCatalog(t *testing.T, shaper *text.Shaper, scale float32, lines []catalogLine) *record.Recorder {
	t.Helper()
	r := record.New(t, image.Pt(320, 320), 1, scale)
	gtx := r.Begin()
	p := theme.Day.Palette()
	chrome.FillRect(gtx, p.Canvas, image.Rectangle{Max: r.Size})
	st := chrome.TextStyle{Face: platform.ProseFace, Weight: theme.WeightText, Size: theme.SizeSmall, Tracking: chrome.TrackingFor(theme.SizeSmall), Leading: theme.LeadingBody, Color: p.Text}
	inset := chrome.Dp(gtx, theme.Space3)
	gtx.Constraints.Min = image.Point{}
	gtx.Constraints.Max.X -= 2 * inset
	y := inset
	for _, line := range lines {
		pos := op.Offset(image.Pt(inset, y)).Push(gtx.Ops)
		dims := chrome.DrawText(gtx, shaper, st, line.text)
		pos.Pop()
		y += dims.Size.Y + inset
	}
	r.End()
	return r
}

func checkVisiblePage(t *testing.T, r *record.Recorder, lines []catalogLine) {
	t.Helper()
	img, err := r.Capture()
	if err != nil {
		t.Fatal(err)
	}
	em := r.Metric.Sp(unit.Sp(theme.SizeSmall))
	bottom := 0
	for _, line := range lines {
		i := slices.IndexFunc(r.Nodes, func(n input.SemanticNode) bool { return n.Desc.Label == line.spoken })
		if i < 0 {
			t.Fatalf("missing spoken label %q", line.spoken)
		}
		bounds := r.Nodes[i].Desc.Bounds
		if bounds.Empty() || !bounds.In(img.Bounds()) || bounds.Min.Y < bottom {
			t.Fatalf("clipped or overlapping %q at %v after y=%d in %v", line.spoken, bounds, bottom, img.Bounds())
		}
		bottom = bounds.Max.Y
		checkLineInk(t, img, bounds, em, line.spoken)
	}
}

func checkLineInk(t *testing.T, img *image.RGBA, bounds image.Rectangle, em int, spoken string) {
	t.Helper()
	ink := labelInk(img, bounds)
	if ink.Dy() < em/2 || ink.Min.Y-bounds.Min.Y >= em || bounds.Max.Y-ink.Max.Y >= em {
		t.Fatalf("missing first or final line of %q: ink %v in %v", spoken, ink, bounds)
	}
}

func labelInk(img *image.RGBA, bounds image.Rectangle) image.Rectangle {
	background := img.RGBAAt(0, 0)
	var ink image.Rectangle
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if img.RGBAAt(x, y) != background {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
				break
			}
		}
	}
	return ink
}
