//go:build gui

package shell

import (
	"image"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func bandSnapshot(hide []string, efforts []string, usage *rpc.ThreadTokenUsage) (state.Snapshot, state.ThreadKey) {
	key := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	ep := endpoint(local, "local", client.PhaseConnected)
	ep.StatusHide = hide
	var options []rpc.ReasoningEffortOption
	for _, e := range efforts {
		options = append(options, rpc.ReasoningEffortOption{ReasoningEffort: e})
	}
	ep.Models = []rpc.Model{{ID: "gpt-test", Model: "gpt-test", DefaultReasoningEffort: "medium", SupportedReasoningEfforts: options}}
	tv := openThread(key, "Thread 0")
	tv.Model, tv.Approval, tv.Sandbox, tv.Usage = "gpt-test", "ask", "off", usage
	tv.EffectiveSandbox = "off"
	tv.Thread.Cwd = "/home/u/work/dalgona"
	snap := state.Snapshot{
		Endpoints: []state.EndpointView{ep},
		Lanes:     map[client.EndpointID]state.LaneView{local: loaded(summary("thread-0", "Thread 0", ""))},
		Threads:   []*state.ThreadView{tv},
		FollowUps: map[state.DraftKey][]state.FollowUp{{Endpoint: local, Window: testWindow, Thread: "thread-0"}: {{ID: 1}, {ID: 2}}},
	}
	return snap, key
}

func openBand(t *testing.T, snap state.Snapshot, size image.Point) (*harness, *state.View) {
	h := newHarness(t)
	h.size = size
	v := snap.View()
	h.settle(v)
	if size.X <= int(theme.ShellStackWidth) {
		h.click(v, sidebarToggleLabel)
		h.settle(v)
	}
	h.click(v, "Thread 0")
	h.settle(v)
	return h, v
}

func TestBandShowsEveryRegisteredValueWithTextNames(t *testing.T) {
	zero := 0
	usage := &rpc.ThreadTokenUsage{ModelContextWindow: 1000, Last: rpc.TokenUsageBreakdown{InputTokens: 900}, EstimatedContextTokens: &zero}
	snap, _ := bandSnapshot(nil, []string{"low", "medium", "high"}, usage)
	h, _ := openBand(t, snap, image.Pt(1600, 800))
	for _, want := range []string{"gpt-test", "Effort medium", "Approval ask", "Sandbox off", "dalgona", "2 follow-ups queued", "Context 0% used", markDescription} {
		if _, ok := h.button(want); !ok {
			t.Errorf("band lacks %q: %v", want, h.labels())
		}
	}
}

func TestModelStaysWhenHiddenAndHiddenItemsLeave(t *testing.T) {
	snap, _ := bandSnapshot([]string{"model", "effort", "queue"}, []string{"low", "high"}, nil)
	h, _ := openBand(t, snap, image.Pt(1600, 800))
	if _, ok := h.button("gpt-test"); !ok {
		t.Error("statusHide removed the model")
	}
	for _, gone := range []string{"Effort medium", "2 follow-ups queued"} {
		if _, ok := h.button(gone); ok {
			t.Errorf("hidden item %q still shows", gone)
		}
	}
}

func TestEffortNeedsTwoLevelsAndUsesItsRank(t *testing.T) {
	if _, ok := effortItem([]rpc.Model{{ID: "m", SupportedReasoningEfforts: []rpc.ReasoningEffortOption{{ReasoningEffort: "high"}}}}, "m", "high", nil); ok {
		t.Error("a single effort level still shows")
	}
	levels := []rpc.ReasoningEffortOption{{ReasoningEffort: "low"}, {ReasoningEffort: "medium"}, {ReasoningEffort: "high"}}
	want := map[string]string{"low": effortGlyphs[0], "medium": effortGlyphs[2], "high": effortGlyphs[3]}
	for effort, glyph := range want {
		it, ok := effortItem([]rpc.Model{{ID: "m", SupportedReasoningEfforts: levels}}, "m", effort, nil)
		if !ok || it.glyph != glyph {
			t.Errorf("effort %q glyph %q, want %q", effort, it.glyph, glyph)
		}
	}
	it, _ := effortItem([]rpc.Model{{ID: "m", DefaultReasoningEffort: "low", SupportedReasoningEfforts: levels}}, "m", "", nil)
	if it.label != "Effort low" {
		t.Errorf("unset thread effort shows %q, want the model default", it.label)
	}
}

func TestAutoEffortUsesOnlyConcreteRanksAndKeepsTheBandStable(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"auto", "low", "medium", "high", "xhigh"}, nil)
	tv := snap.Threads[0]
	tv.Effort = "auto"
	h, _ := openBand(t, snap, image.Pt(1600, 800))
	before, ok := h.button("Effort auto")
	if !ok {
		t.Fatal("the band omitted auto before the pick")
	}
	tv.TurnEffort = &state.TurnEffort{Level: "xhigh", Auto: true}
	v := snap.View()
	h.settle(v)
	after, ok := h.button("Effort auto · xhigh")
	if !ok || after.Desc.Bounds.Dx() != before.Desc.Bounds.Dx() {
		t.Fatalf("pick changed the effort width or lost auto: %v to %v", before.Desc.Bounds, after.Desc.Bounds)
	}
	h.click(v, "Effort auto · xhigh")
	if !h.has("effort auto · xhigh") {
		t.Fatalf("details lost the automatic level: %v", h.labels())
	}
}

func TestEffortGlyphIgnoresAutoAndShowsNoInventedPick(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"auto", "low", "medium", "high", "xhigh"}, nil)
	models := snap.Endpoints[0].Models
	for _, tc := range []struct {
		pick         *state.TurnEffort
		glyph, label string
	}{
		{nil, "", "auto"},
		{&state.TurnEffort{Level: "low", Auto: true}, effortGlyphs[0], "auto · low"},
		{&state.TurnEffort{Level: "medium", Auto: true}, effortGlyphs[1], "auto · medium"},
		{&state.TurnEffort{Level: "high"}, effortGlyphs[2], "high"},
	} {
		it, ok := effortItem(models, "gpt-test", "auto", tc.pick)
		if !ok || it.glyph != tc.glyph || it.label != "Effort "+tc.label {
			t.Errorf("pick %+v: got %+v, want %q and glyph %q", tc.pick, it, tc.label, tc.glyph)
		}
	}
}

func TestNarrowBandDropsFolderAndQueueButKeepsTheRest(t *testing.T) {
	usage := &rpc.ThreadTokenUsage{ModelContextWindow: 1000, Last: rpc.TokenUsageBreakdown{InputTokens: 500}}
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, usage)
	h, _ := openBand(t, snap, image.Pt(400, 900))
	for _, gone := range []string{"dalgona", "2 follow-ups queued"} {
		if _, ok := h.button(gone); ok {
			t.Errorf("%q survives a 400 dp band", gone)
		}
	}
	for _, kept := range []string{"gpt-test", "Approval ask", "Sandbox off", "Context 50% used"} {
		if _, ok := h.button(kept); !ok {
			t.Errorf("%q dropped from a 400 dp band: %v", kept, h.labels())
		}
	}
}

func TestWideBandAtTheDefaultWindowKeepsFolderAndQueue(t *testing.T) {
	usage := &rpc.ThreadTokenUsage{ModelContextWindow: 1000, Last: rpc.TokenUsageBreakdown{InputTokens: 500}}
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, usage)
	size := image.Pt(1280, 800)
	h, _ := openBand(t, snap, size)
	workspace := image.Rect(int(sidebarDefaultWidth), 0, size.X, size.Y)
	for _, want := range []string{"gpt-test", "Effort medium", "Approval ask", "Sandbox off", "dalgona", "2 follow-ups queued", "Context 50% used", markDescription} {
		n, ok := h.button(want)
		if !ok {
			t.Errorf("the three-row band at %v lacks %q: %v", size, want, h.labels())
			continue
		}
		if !n.Desc.Bounds.In(workspace) {
			t.Errorf("%q at %v leaves the workspace column %v", want, n.Desc.Bounds, workspace)
		}
	}
}

func TestBandLayoutFollowsTheWorkspaceColumnWidth(t *testing.T) {
	snap, _ := bandSnapshot(nil, []string{"low", "medium"}, nil)
	for _, tc := range []struct{ rail, column int }{{int(sidebarDefaultWidth), 640}, {int(sidebarDefaultWidth), 641}, {240, 640}, {240, 641}} {
		width := tc.rail + tc.column
		h, v := openBand(t, snap, image.Pt(width, 800))
		h.shell.sidebar.width = tc.rail
		h.settle(v)
		if actual := width - h.region(navigationLabel).Dx(); actual != tc.column {
			t.Errorf("at rail %d dp and column %d dp (width %d dp) the workspace column is %d dp", tc.rail, tc.column, width, actual)
		}
		model, ok := h.button("gpt-test")
		if !ok {
			t.Fatalf("no model button at %d dp: %v", width, h.labels())
		}
		state := findHeaderTitleBounds(t, h, "Unknown")
		bounds := model.Desc.Bounds
		below := bounds.Min.Y >= state.Max.Y
		beside := bounds.Min.X >= state.Max.X && bounds.Min.Y < state.Max.Y && bounds.Max.Y > state.Min.Y
		transcript := h.region(transcriptLabel)
		if below != (tc.column == 640) || beside != (tc.column == 641) || bounds.Max.Y > transcript.Min.Y {
			t.Errorf("at rail %d dp and column %d dp (width %d dp) the model sits at %v, the state line at %v, and the transcript starts at %v; below = %v, beside = %v", tc.rail, tc.column, width, bounds, state, transcript, below, beside)
		}
	}
}

func TestBandActivationOpensModelPanelOrDetails(t *testing.T) {
	snap, key := bandSnapshot(nil, []string{"low", "medium"}, nil)
	h, v := openBand(t, snap, image.Pt(1600, 800))
	h.click(v, "gpt-test")
	if got := h.panels["model"].opened; len(got) != 1 || got[0].Thread != key {
		t.Fatalf("model activation opened %v", got)
	}
	h.click(v, "Close model")
	h.settle(v)
	h.click(v, "Approval ask")
	for _, want := range []string{"approval ask", "sandbox off", "folder /home/u/work/dalgona", "2 follow-ups queued"} {
		if !h.has(want) {
			t.Errorf("details lack %q: %v", want, h.labels())
		}
	}
	h.click(v, closeLabel)
	if h.has("approval ask") {
		t.Error("details stayed open after Close")
	}
}

func TestContextGaugeNeedsAKnownWindow(t *testing.T) {
	if _, ok := contextItem(&rpc.ThreadTokenUsage{Last: rpc.TokenUsageBreakdown{InputTokens: 10}}); ok {
		t.Error("context shows without a context window")
	}
	full, _ := contextItem(&rpc.ThreadTokenUsage{ModelContextWindow: 100, Last: rpc.TokenUsageBreakdown{InputTokens: 300}})
	if full.label != "Context 100% used" || full.glyph != string(rune(moonFirst+moonSteps)) {
		t.Errorf("overfull context = %q %U", full.label, []rune(full.glyph))
	}
}

func TestHiddenOrNarrowMarkKeepsPlainCandyStatusWord(t *testing.T) {
	high := 900
	usage := &rpc.ThreadTokenUsage{ModelContextWindow: 1000, EstimatedContextTokens: &high}
	snapHidden, _ := bandSnapshot([]string{"mark"}, []string{"low", "high"}, usage)
	hiddenHarness, _ := openBand(t, snapHidden, image.Pt(1600, 800))
	if _, ok := hiddenHarness.button(markDescription); ok {
		t.Error("status_hide=[mark] did not hide mark item")
	}
	if _, ok := hiddenHarness.button("Status " + candyWordHighContext); !ok {
		t.Fatalf("status_hide=[mark] dropped plain status word: %v", hiddenHarness.labels())
	}

	snapNarrow, _ := bandSnapshot(nil, []string{"low", "high"}, usage)
	narrowHarness, _ := openBand(t, snapNarrow, image.Pt(180, 900))
	if _, ok := narrowHarness.button(markDescription); ok {
		t.Error("narrow 180dp band did not drop mark item")
	}
	if _, ok := narrowHarness.button("Status " + candyWordHighContext); !ok {
		t.Fatalf("narrow 180dp band dropped plain status word: %v", narrowHarness.labels())
	}
}

func TestBandReportsOnlyEffectiveSandbox(t *testing.T) {
	snap, _ := bandSnapshot(nil, nil, nil)
	tv := snap.Threads[0]
	tv.Sandbox = "read-only"
	tv.OuterSandbox = true
	h, v := openBand(t, snap, image.Pt(1280, 800))
	if _, ok := h.button("Sandbox off · outer sandbox"); !ok {
		t.Fatalf("the band does not show the reported fallback: %v", h.labels())
	}
	h.click(v, "Approval ask")
	if !h.has("sandbox off · outer sandbox") {
		t.Fatalf("status details do not show the reported fallback: %v", h.labels())
	}

	unknown, _ := bandSnapshot(nil, nil, nil)
	unknown.Threads[0].Sandbox = "workspace-write"
	unknown.Threads[0].EffectiveSandbox = ""
	values := statusValues(unknown.View(), unknown.Threads[0], 0)
	if detail, shown := values.detailOf[bandSandbox]; shown {
		t.Fatalf("unconfirmed selection appeared in the band as %q", detail)
	}
}

func TestSandboxInspectorModes(t *testing.T) {
	cases := []struct {
		name          string
		thread        *state.ThreadView
		configured    string
		draft         string
		backend       state.SandboxFacts
		wantEffective string
		wantRequested string
		wantOuter     string
	}{
		{
			name: "configured_fallback", configured: "workspace-write",
			thread:        &state.ThreadView{EffectiveSandbox: "off"},
			backend:       state.SandboxFacts{Reported: true, Available: true},
			wantEffective: "off", wantRequested: "workspace-write", wantOuter: "no",
		},
		{
			name: "selected_fallback", configured: "workspace-write",
			thread:        &state.ThreadView{Sandbox: "read-only", EffectiveSandbox: "off", OuterSandbox: true},
			wantEffective: "off", wantRequested: "read-only", wantOuter: "yes",
		},
		{
			name:          "unreported",
			thread:        &state.ThreadView{Sandbox: "workspace-write"},
			wantEffective: "unknown", wantRequested: "workspace-write", wantOuter: "no",
		},
		{
			name: "unavailable_backend", backend: state.SandboxFacts{Reported: true, Available: false},
			wantEffective: "off", wantOuter: "no",
		},
		{
			name:          "matching_modes",
			thread:        &state.ThreadView{Sandbox: "read-only", EffectiveSandbox: "read-only"},
			backend:       state.SandboxFacts{Reported: true, Available: true, OuterSandbox: true, OuterSandboxReason: "container"},
			wantEffective: "read-only", wantRequested: "read-only", wantOuter: "yes (container)",
		},
		{
			name: "draft_over_config", draft: "read-only", configured: "workspace-write",
			backend:       state.SandboxFacts{Reported: true, Available: true},
			wantEffective: "unknown", wantRequested: "read-only", wantOuter: "no",
		},
		{
			name: "configured_draft", configured: "workspace-write",
			wantEffective: "unknown", wantRequested: "workspace-write", wantOuter: "no",
		},
		{
			name: "unselected_thread_ignores_draft", draft: "read-only",
			thread:        &state.ThreadView{EffectiveSandbox: "workspace-write", OuterSandbox: true},
			backend:       state.SandboxFacts{Reported: true, Available: true},
			wantEffective: "workspace-write", wantOuter: "yes",
		},
		{
			name:          "both_report_outer",
			thread:        &state.ThreadView{EffectiveSandbox: "off", OuterSandbox: true},
			backend:       state.SandboxFacts{Reported: true, Available: true, OuterSandbox: true, OuterSandboxReason: "container"},
			wantEffective: "off", wantOuter: "yes (container)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := connectedView()
			ep := &snap.Endpoints[0]
			ep.Config.SandboxMode, ep.DraftSandbox = tc.configured, tc.draft
			ep.Capabilities.Sandbox = tc.backend
			h := newHarness(t)
			route := Route{Panel: sandboxRoute}
			if tc.thread != nil {
				tc.thread.Key = state.ThreadKey{Endpoint: local, Thread: "thread-0"}
				snap.Threads = []*state.ThreadView{tc.thread}
				route.Thread = tc.thread.Key
				h.shell.Adopt(route.Thread)
			}
			h.shell.OpenPanel(route)
			h.frame(snap.View())
			lines := h.labels()
			checkSandboxMode(t, lines, "sandbox mode", tc.wantEffective)
			checkSandboxMode(t, lines, "requested mode", tc.wantRequested)
			checkSandboxMode(t, lines, "outer sandbox", tc.wantOuter)
		})
	}
}

func checkSandboxMode(t *testing.T, lines []string, label, want string) {
	t.Helper()
	var got []string
	for _, line := range lines {
		if mode, ok := strings.CutPrefix(line, label+": "); ok {
			got = append(got, mode)
		}
	}
	if want == "" && len(got) == 0 {
		return
	}
	if len(got) != 1 || want == "" || got[0] != want {
		t.Errorf("%s values = %q, want %q in %q", label, got, want, lines)
	}
}

func TestSandboxItemGlyphsAndOuterIndicator(t *testing.T) {
	cases := []struct {
		mode      string
		outer     bool
		wantGlyph string
		wantLabel string
		wantCount string
	}{
		{"read-only", false, glyphReadOnly, "Sandbox read-only", ""},
		{"workspace-write", false, glyphSandbox, "Sandbox workspace-write", ""},
		{"off", false, glyphNoBox, "Sandbox off", ""},
		{"accept", false, glyphNoBox, "Sandbox off", ""},
		{"dangerously_accept", false, glyphNoBox, "Sandbox off", ""},
		{"dangerouslyAccept", false, glyphNoBox, "Sandbox off", ""},
		{"read-only", true, glyphReadOnly, "Sandbox read-only · outer sandbox", "outer"},
	}
	for _, tc := range cases {
		got := sandboxItem(tc.mode, tc.outer)
		if got.glyph != tc.wantGlyph || got.label != tc.wantLabel || got.count != tc.wantCount {
			t.Errorf("sandboxItem(%q, %v) = {glyph:%q label:%q count:%q}, want {glyph:%q label:%q count:%q}",
				tc.mode, tc.outer, got.glyph, got.label, got.count, tc.wantGlyph, tc.wantLabel, tc.wantCount)
		}
	}
}
