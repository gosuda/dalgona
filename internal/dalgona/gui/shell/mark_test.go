//go:build gui

package shell

import (
	"encoding/json/jsontext"
	"image"
	"os"
	"runtime"
	"strings"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestBothCommittedMarksDecode(t *testing.T) {
	marks, err := decodeMarks()
	if err != nil {
		t.Fatal(err)
	}
	if marks.large.Width != 120 || marks.hairline.Width != 120 || marks.stampedClean.Width != 120 || marks.small.Width != 120 {
		t.Fatalf("mark canvases %vx / %vx / %vx / %vx, want the 120-unit viewBox", marks.large.Width, marks.hairline.Width, marks.stampedClean.Width, marks.small.Width)
	}
}

func markNodes(t *testing.T, m Mark) []input.SemanticNode {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	router := new(input.Router)
	ops := new(op.Ops)
	gtx := layout.Context{Ops: ops, Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Constraints: layout.Exact(image.Pt(200, 200)), Source: router.Source()}
	dims := m.Layout(gtx, Env{Theme: theme.Day, Shaper: shaper})
	if want := image.Pt(int(m.Size), int(m.Size)); dims.Size != want {
		t.Errorf("mark at %v dp measures %v", m.Size, dims.Size)
	}
	router.Frame(ops)
	return router.AppendSemantics(nil)
}

func TestMarkDescribesTheCandyUnlessDecorative(t *testing.T) {
	described := false
	for _, n := range markNodes(t, Mark{Size: 48}) {
		described = described || n.Desc.Label == markDescription
	}
	if !described {
		t.Error("a standalone mark lacks its accessible description")
	}
	for _, n := range markNodes(t, Mark{Size: 20, Decorative: true}) {
		if n.Desc.Label != "" {
			t.Errorf("a decorative mark exposes %q", n.Desc.Label)
		}
	}
}

func passedCommandItem() state.ItemView {
	return state.ItemView{
		Header: rpc.ItemHeader{
			Type: rpc.KindCommand,
			Metadata: map[string]jsontext.Value{
				"status":   jsontext.Value(`"completed"`),
				"exitCode": jsontext.Value(`0`),
			},
		},
	}
}

func failedCommandItem() state.ItemView {
	return state.ItemView{
		Header: rpc.ItemHeader{
			Type: rpc.KindCommand,
			Metadata: map[string]jsontext.Value{
				"status":   jsontext.Value(`"failed"`),
				"exitCode": jsontext.Value(`1`),
			},
		},
	}
}

func TestCandyStatusStateMachineTransitions(t *testing.T) {
	if markBandSize < markSmallBelow {
		t.Fatalf("markBandSize = %d, want >= %d", markBandSize, markSmallBelow)
	}
	high := 850
	roundUp := 846
	roundDown := 844
	low := 400
	cases := []struct {
		name      string
		tv        *state.ThreadView
		wantState CandyState
		wantWord  string
	}{
		{name: "nil thread", tv: nil, wantState: CandyIntact, wantWord: candyWordReady},
		{name: "empty thread", tv: &state.ThreadView{}, wantState: CandyIntact, wantWord: candyWordReady},
		{
			name: "plain completed turn without verification stays ready",
			tv: &state.ThreadView{
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusCompleted}},
			},
			wantState: CandyIntact,
			wantWord:  candyWordReady,
		},
		{
			name: "context below 85 percent rounded stays intact",
			tv: &state.ThreadView{
				Usage: &rpc.ThreadTokenUsage{ModelContextWindow: 1000, EstimatedContextTokens: &roundDown},
			},
			wantState: CandyIntact,
			wantWord:  candyWordReady,
		},
		{
			name: "context rounding to 85 percent cracks",
			tv: &state.ThreadView{
				Usage: &rpc.ThreadTokenUsage{ModelContextWindow: 1000, EstimatedContextTokens: &roundUp},
			},
			wantState: CandyHairlineCrack,
			wantWord:  candyWordHighContext,
		},
		{
			name: "context at 85 percent cracks",
			tv: &state.ThreadView{
				Usage: &rpc.ThreadTokenUsage{ModelContextWindow: 1000, EstimatedContextTokens: &high},
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusCompleted, Items: []state.ItemView{passedCommandItem()}}},
			},
			wantState: CandyHairlineCrack,
			wantWord:  candyWordHighContext,
		},
		{
			name: "high context takes precedence over failure streak",
			tv: &state.ThreadView{
				Usage: &rpc.ThreadTokenUsage{ModelContextWindow: 1000, EstimatedContextTokens: &high},
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusFailed}, {ID: "t2", Status: rpc.StatusFailed}, {ID: "t3", Status: rpc.StatusFailed}},
			},
			wantState: CandyHairlineCrack,
			wantWord:  candyWordHighContext,
		},
		{
			name: "compacted context heals to verified",
			tv: &state.ThreadView{
				Usage: &rpc.ThreadTokenUsage{ModelContextWindow: 1000, EstimatedContextTokens: &low},
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusCompleted, Items: []state.ItemView{passedCommandItem()}}},
			},
			wantState: CandyStampedClean,
			wantWord:  candyWordVerified,
		},
		{
			name: "clean turn review marks verified",
			tv: &state.ThreadView{
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusCompleted, Review: &state.Review{Verdict: "clean"}}},
			},
			wantState: CandyStampedClean,
			wantWord:  candyWordVerified,
		},
		{
			name: "clean item review marks verified",
			tv: &state.ThreadView{
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusCompleted, Items: []state.ItemView{{Review: &state.Review{Verdict: "clean"}}}}},
			},
			wantState: CandyStampedClean,
			wantWord:  candyWordVerified,
		},
		{
			name: "command passed and failed in same turn is not verified",
			tv: &state.ThreadView{
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusCompleted, Items: []state.ItemView{passedCommandItem(), failedCommandItem()}}},
			},
			wantState: CandyIntact,
			wantWord:  candyWordReady,
		},
		{
			name: "two failures stay intact",
			tv: &state.ThreadView{
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusFailed}, {ID: "t2", Status: rpc.StatusFailed}},
			},
			wantState: CandyIntact,
			wantWord:  candyWordReady,
		},
		{
			name: "three consecutive failures crack",
			tv: &state.ThreadView{
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusFailed}, {ID: "t2", Status: rpc.StatusFailed}, {ID: "t3", Status: rpc.StatusFailed}},
			},
			wantState: CandyHairlineCrack,
			wantWord:  "Stuck · 3 fails",
		},
		{
			name: "three failed command turns separated by interrupted crack",
			tv: &state.ThreadView{
				Turns: []state.TurnView{
					{ID: "t1", Status: rpc.StatusCompleted, Items: []state.ItemView{failedCommandItem()}},
					{ID: "t2", Status: "interrupted"},
					{ID: "t3", Status: rpc.StatusCompleted, Review: &state.Review{Verdict: "flagged"}},
					{ID: "t4", Status: rpc.StatusCompleted, Items: []state.ItemView{failedCommandItem()}},
				},
			},
			wantState: CandyHairlineCrack,
			wantWord:  "Stuck · 3 fails",
		},
		{
			name: "compaction resets failure streak and stays intact",
			tv: &state.ThreadView{
				Turns: []state.TurnView{
					{ID: "t1", Status: rpc.StatusFailed},
					{ID: "t2", Status: rpc.StatusFailed},
					{ID: "t3", Status: rpc.StatusCompleted, Items: []state.ItemView{{Header: rpc.ItemHeader{Type: rpc.KindCompaction}}, passedCommandItem()}},
					{ID: "t4", Status: rpc.StatusFailed},
				},
			},
			wantState: CandyIntact,
			wantWord:  candyWordReady,
		},
		{
			name: "four consecutive failures show exact count",
			tv: &state.ThreadView{
				Turns: []state.TurnView{{ID: "t1", Status: rpc.StatusFailed}, {ID: "t2", Status: rpc.StatusFailed}, {ID: "t3", Status: rpc.StatusFailed}, {ID: "t4", Status: rpc.StatusFailed}},
			},
			wantState: CandyHairlineCrack,
			wantWord:  "Stuck · 4 fails",
		},
		{
			name: "clean verified turn after failures heals to stamped clean",
			tv: &state.ThreadView{
				Turns: []state.TurnView{
					{ID: "t1", Status: rpc.StatusFailed},
					{ID: "t2", Status: rpc.StatusFailed},
					{ID: "t3", Status: rpc.StatusFailed},
					{ID: "t4", Status: rpc.StatusCompleted, Items: []state.ItemView{passedCommandItem()}},
				},
			},
			wantState: CandyStampedClean,
			wantWord:  candyWordVerified,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotState, gotWord := CandyStatusFor(tc.tv)
			if gotState != tc.wantState || gotWord != tc.wantWord {
				t.Fatalf("CandyStatusFor = (%v, %q), want (%v, %q)", gotState, gotWord, tc.wantState, tc.wantWord)
			}
		})
	}
}

func TestThreeStateCandyMarksRenderDistinctlyAtZeroFPS(t *testing.T) {
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		if os.Getenv("EGL_PLATFORM") == "" {
			t.Setenv("EGL_PLATFORM", "surfaceless")
		}
		if os.Getenv("LIBGL_ALWAYS_SOFTWARE") == "" {
			t.Setenv("LIBGL_ALWAYS_SOFTWARE", "1")
		}
	}
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	states := []CandyState{CandyIntact, CandyHairlineCrack, CandyStampedClean}
	renders := make(map[CandyState]*image.RGBA, len(states))
	for _, st := range states {
		renders[st] = renderCandyMark(t, shaper, st, 24)
	}
	assertImagesDiffer(t, "intact vs hairline-crack", renders[CandyIntact], renders[CandyHairlineCrack])
	assertImagesDiffer(t, "intact vs stamped-clean", renders[CandyIntact], renders[CandyStampedClean])
	assertImagesDiffer(t, "hairline-crack vs stamped-clean", renders[CandyHairlineCrack], renders[CandyStampedClean])
}

func renderCandyMark(t *testing.T, shaper *text.Shaper, st CandyState, size theme.Dp) *image.RGBA {
	t.Helper()
	router := new(input.Router)
	ops := new(op.Ops)
	px := int(size)
	gtx := layout.Context{
		Ops:         ops,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(px, px)),
		Source:      router.Source(),
	}
	dims := Mark{Size: size, State: st, Status: st.String()}.Layout(gtx, Env{Theme: theme.Night, Shaper: shaper})
	if dims.Size != image.Pt(px, px) {
		t.Fatalf("state %v size = %v, want %dx%d", st, dims.Size, px, px)
	}
	router.Frame(ops)
	if _, woke := router.WakeupTime(); woke {
		t.Fatalf("state %v requested idle frame, want 0 FPS", st)
	}
	w, err := headless.NewWindow(px, px)
	if err != nil {
		t.Fatalf("headless.NewWindow: %v", err)
	}
	defer w.Release()
	if err := w.Frame(ops); err != nil {
		t.Fatalf("headless.Frame: %v", err)
	}
	img := image.NewRGBA(image.Rectangle{Max: image.Pt(px, px)})
	if err := w.Screenshot(img); err != nil {
		t.Fatalf("headless.Screenshot: %v", err)
	}
	return img
}

func assertImagesDiffer(t *testing.T, label string, a, b *image.RGBA) {
	t.Helper()
	diff := 0
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			diff++
		}
	}
	if diff == 0 {
		t.Fatalf("%s rendered identical pixels", label)
	}
}

func TestBandPairsCandyStateWithPlainStatusWord(t *testing.T) {
	high := 900
	usage := &rpc.ThreadTokenUsage{ModelContextWindow: 1000, EstimatedContextTokens: &high}
	snap, _ := bandSnapshot(nil, []string{"low", "high"}, usage)
	h, _ := openBand(t, snap, image.Pt(1600, 800))
	n, ok := h.button(markDescription)
	if !ok {
		t.Fatalf("band lacks candy mark button: %v", h.labels())
	}
	if !strings.Contains(n.Desc.Description, CandyHairlineCrack.String()) || !strings.Contains(n.Desc.Description, candyWordHighContext) {
		t.Fatalf("band candy mark description = %q, want state %q and %q", n.Desc.Description, CandyHairlineCrack, candyWordHighContext)
	}
	if n.Desc.Bounds.Dy() < int(markBandSize) {
		t.Fatalf("band candy height = %d, want >= %d", n.Desc.Bounds.Dy(), markBandSize)
	}
}
