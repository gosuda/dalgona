package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func bandWithWorkers(working, waiting, failed int) model {
	m := costModel(99990000, true)
	m.screen.width = 120
	var nodes []rpc.TopologyNode
	for _, group := range []struct {
		state string
		count int
	}{{"running", working}, {"waiting", waiting}, {"failed", failed}} {
		for i := range group.count {
			nodes = append(nodes, rpc.TopologyNode{ID: fmt.Sprint(group.state, i), Role: "worker", State: group.state})
		}
	}
	m.syncSubagentsFromTopology(&rpc.TopologyReadResult{Nodes: nodes})
	return m
}

func requireBandAt(t *testing.T, row, marker string, col int) {
	t.Helper()
	before, _, found := strings.Cut(row, marker)
	if !found || ansi.StringWidth(before) != col {
		t.Fatalf("want %q at cell %d in %q", marker, col, row)
	}
}

func TestBandMeasuredDigitsKeepNeighborColumns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		count                          int
		input                          int
		cost                           int64
		queue, percent, price, workers string
	}{
		{1, 10000, 0, "+1 queued", "Context 5%", "$0.00+", "Agents   1 Working   1 Waiting   1 Failed"},
		{99, 50000, 12345000, "+99 queued", "Context 25%", "$12.35+", "Agents  99 Working  99 Waiting  99 Failed"},
		{100, 200000, 99990000, "+99+ queued", "Context 100%", "$99.99+", "Agents 99+ Working 99+ Waiting 99+ Failed"},
	} {
		m := bandWithWorkers(tc.count, tc.count, tc.count)
		m.thread.usage.CostUsdMicros = &tc.cost
		m.thread.usage.Last.InputTokens = tc.input
		m.queue = make([]followup, tc.count)
		row := bandRowOf(m)
		if ansi.StringWidth(row) != 119 {
			t.Fatalf("120 columns: wrong right edge in %q", row)
		}
		requireBandAt(t, row, "gpt-test ⣿ ✓ auto ⊡ workspace ▸ ws", 0)
		requireBandAt(t, row, tc.queue, 46-len(tc.queue))
		requireBandAt(t, row, tc.workers, 47)
		requireBandAt(t, row, tc.price, 98-len(tc.price))
		requireBandAt(t, row, tc.percent, 111-len(tc.percent))
		requireBandAt(t, row, "dalgona", 112)
	}
}

func TestBandWorkerRecordNeedsWidthAndSpareCells(t *testing.T) {
	t.Parallel()
	const full = "Agents   1 Working   0 Waiting   0 Failed"
	const compact = "Agents · 0 waiting · 1 working"
	for _, tc := range []struct {
		width        int
		roomy        bool
		want, absent string
	}{
		{120, false, full, compact},
		{88, false, full, compact},
		{87, false, compact, full},
		{80, true, full, compact},
		{79, true, compact, full},
		{80, false, compact, full},
		{67, false, compact, "+2"},
		{66, false, "$99.99+", "Agents"},
		{60, true, compact, full},
		{40, false, "✓ ⊡", "Agents"},
	} {
		m := bandWithWorkers(1, 0, 0)
		m.screen.width = tc.width
		if tc.roomy {
			m.screen.statusHide = []string{"folder", "queue", "cost", "context", "mark"}
		}
		row := bandRowOf(m)
		assertContains(t, row, "gpt-test", tc.want)
		if tc.width == 88 {
			assertContains(t, row, "gpt-test ⣿ ✓ ⊡ ▸ ws   +2", "$99.99+", "25% dalgona")
		}
		if strings.Contains(row, tc.absent) || ansi.StringWidth(row) > tc.width-1 {
			t.Fatalf("%d columns: wanted no %q or clipping in %q", tc.width, tc.absent, row)
		}
	}
}

func TestBandLabelsYieldBeforeGroups(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		width        int
		want, absent string
	}{
		{76, "+2 queued", "+ 2"},
		{75, "✓ auto ⊡ workspace", "queued"},
		{59, "Context 25%", "workspace"},
		{58, "✓ auto", "Context"},
		{46, "✓ ⊡", "auto"},
	} {
		m := costModel(12345000, false)
		m.screen.width = tc.width
		row := bandRowOf(m)
		assertContains(t, row, "gpt-test ⣿", "▸ ws   +2", "$12.35", "25% dalgona", tc.want)
		if strings.Contains(row, tc.absent) || ansi.StringWidth(row) != tc.width-1 {
			t.Fatalf("%d columns: unwanted %q or displaced product in %q", tc.width, tc.absent, row)
		}
	}
}

func TestBandNerdContextKeepsGaugeAndPercentAnchors(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.screen.iconsSetting = "nerd"
	m.thread.usage.ModelContextWindow = 100
	for _, tc := range []struct {
		used          int
		moon, percent string
	}{
		{9, "\ue38e", "9%"},
		{10, "\ue38e", "10%"},
		{100, "\ue39b", "100%"},
	} {
		m.thread.usage.Last.InputTokens = tc.used
		for _, layout := range []struct{ width, gauge int }{{41, 26}, {100, 77}} {
			m.screen.width = layout.width
			row := bandRowOf(m)
			requireBandAt(t, row, tc.moon, layout.gauge)
			requireBandAt(t, row, tc.percent+" dalgona", layout.width-9-len(tc.percent))
		}
	}
}

func TestBandFailureInkBelongsToVisibleWorkers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		width, failed int
		word          string
	}{
		{120, 100, "99+ Failed"},
		{79, 1, "1 failed"},
		{40, 1, "1 failed"},
		{120, 0, "0 Failed"},
	} {
		m := bandWithWorkers(1, 0, tc.failed)
		m.screen.width = tc.width
		m.screen.theme = newTheme(themeNight, true)
		m.thread.modelName = tc.word
		row := m.bandRow()
		ink := m.screen.theme.paintBold(roleFailedText, tc.word)
		if tc.failed == 0 || tc.width == 40 {
			if strings.Contains(row, ink) {
				t.Fatalf("zero or absent failures painted in %q", row)
			}
			continue
		}
		before, _, ok := strings.Cut(row, ink)
		if !ok || !strings.Contains(stripANSI(before), "Agents") || strings.Count(row, ink) != 1 {
			t.Fatalf("only the worker failure should have failed ink: %q", row)
		}
	}
}

func TestBandEffortReservesOnlyAnEligibleChoice(t *testing.T) {
	t.Parallel()
	m := autoBandModel()
	m.screen.width = 120
	m.thread.approvalMode = "ask"
	for _, step := range []struct{ note, want string }{
		{"", "auto"},
		{`{"threadId":"other","turnId":"turn-2","effort":"high","auto":true}`, "auto"},
		{`{"threadId":"t1","turnId":"turn-1","effort":"low","auto":true}`, "auto"},
		{`{"threadId":"t1","turnId":"turn-2","effort":"xhigh","auto":true}`, "auto · ⣿"},
		{`{"threadId":"t1","turnId":"turn-2","effort":"low"}`, "⣀"},
		{`{"threadId":"t1","turnId":"turn-2","effort":""}`, ""},
	} {
		if step.note != "" {
			applyEffortNote(t, &m, step.note)
		}
		row := bandRowOf(m)
		requireBandAt(t, row, "? ask", 18)
		prefix, _, _ := strings.Cut(row, "? ask")
		if got := strings.TrimSpace(strings.TrimPrefix(prefix, "gpt-test")); got != step.want {
			t.Fatalf("after %s: effort %q, want %q in %q", step.note, got, step.want, row)
		}
	}
	for _, levels := range [][]string{nil, {"high"}, {"auto", "high"}} {
		m.thread.levels[m.thread.modelName] = levels
		requireBandAt(t, bandRowOf(m), "? ask", 9)
	}
}

func TestBandPendingFixedEffortNeverGuessesOrMovesApproval(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.screen.width = 80
	m.thread.turnSent = true
	requireBandAt(t, bandRowOf(m), "gpt-test   ✓ auto", 0)
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"active","items":[],"status":"inProgress"}}`)))
	requireBandAt(t, bandRowOf(m), "gpt-test   ✓ auto", 0)
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"active","effort":"low"}`)
	requireBandAt(t, bandRowOf(m), "gpt-test ⣀ ✓ auto", 0)
}

func TestBandHideDoesNotConcealIdentitiesOrWorkers(t *testing.T) {
	t.Parallel()
	m := bandWithWorkers(1, 0, 0)
	m.conn.machine, m.conn.machinePhase = "local", "connected"
	m.setStatusHide([]any{"machine", "model", "agents", "folder", "effort", "approval", "sandbox", "queue", "context", "mark", "cost"})
	if row := bandRowOf(m); row != "local [connected] gpt-test Agents   1 Working   0 Waiting   0 Failed" {
		t.Fatalf("hidden fields took space or removed protected fields: %q", row)
	}
}

func TestBandSandboxLabelsFollowEffectiveConfinement(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.screen.width = 120
	m.thread.sandbox = "read-only"
	m.thread.effectiveSandbox = &rpc.EffectiveSandbox{Mode: "read-only", OuterSandbox: true}
	assertContains(t, bandRowOf(m), "✓ auto ⊠ read-only outer")
	m.thread.sandboxFallback = &rpc.SandboxFallback{Cause: "unavailable"}
	assertContains(t, bandRowOf(m), "✓ auto ⊘ off outer")
	m.thread.sandboxFallback = nil
	m.thread.approvalMode = "yolo"
	assertContains(t, bandRowOf(m), "! yolo ⊘ off outer")
	m.screen.width = 24
	assertContains(t, bandRowOf(m), "gpt-test ! ⊘ outer", "25%")
}

func TestBandOuterSandboxKeepsFittingApprovalAndContext(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ icons, mode, glyph string }{
		{"unicode", "auto", "✓"},
		{"ascii", "auto", "A"},
		{"unicode", "ask", "?"},
		{"ascii", "yolo", "!"},
	} {
		m := bandModel("/work/ws")
		m.screen.width, m.screen.height = 9, 20
		m.screen.iconsSetting = tc.icons
		m.thread.approvalMode = tc.mode
		m.thread.effectiveSandbox = &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true}
		row := bandRowOf(m)
		requireBandAt(t, row, "g ", 0)
		requireBandAt(t, row, tc.glyph+"  ", 2)
		requireBandAt(t, row, "25%", 5)
		if ansi.StringWidth(row) != 8 {
			t.Fatalf("nine columns: protected fields overflow in %q", row)
		}
		hits := m.mouseLayout()
		for x, want := range [...]string{"model", "", "approval", "", "", "", "", "", ""} {
			click := tea.Mouse{Button: tea.MouseLeft, X: x, Y: m.screen.height - 1}
			if got := hits.hit(click).kind; got != want {
				t.Fatalf("%q cell %d: hit %q, want %q", row, x, got, want)
			}
		}
	}
}

func TestBandOuterSandboxYieldsOnlyWhenItCannotFit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		icons string
		hide  []string
	}{
		{"unicode", nil},
		{"ascii", nil},
		{"nerd", nil},
		{"nerd", []string{"approval"}},
		{"unicode", []string{"context"}},
	} {
		m := bandModel("/work/ws")
		m.screen.iconsSetting = tc.icons
		m.thread.effectiveSandbox = &rpc.EffectiveSandbox{Mode: "workspace-write", OuterSandbox: true}
		without := append([]string{"sandbox"}, tc.hide...)
		for width := 1; width <= 9; width++ {
			m.screen.width = width
			m.screen.statusHide = without
			want := bandRowOf(m)
			m.screen.statusHide = tc.hide
			row := bandRowOf(m)
			if row != want || ansi.StringWidth(row) > max(1, width-1) {
				t.Fatalf("%s at %d columns: got %q, want %q without sandbox", tc.icons, width, row, want)
			}
		}
		m.screen.width = 10
		requireBandAt(t, bandRowOf(m), m.iconSet().sandbox["workspace-write"]+" outer", 2)
		m.screen.width = 27
		m.conn.machine, m.conn.machinePhase = "local", "connected"
		if row := bandRowOf(m); row != "local [connected]" {
			t.Fatalf("machine must outrank the other fields: %q", row)
		}
	}
}

func TestBandShortIdentitiesNeverClipAState(t *testing.T) {
	t.Parallel()
	m := bandModel("/work/ws")
	m.conn.machine, m.conn.remote, m.conn.machinePhase = "remote", "界", "connected"
	for width := 1; width <= 40; width++ {
		m.screen.width = width
		row := bandRowOf(m)
		if ansi.StringWidth(row) > max(1, width-1) || strings.ContainsAny(row, "\n\t") {
			t.Fatalf("%d columns: machine overflow in %q", width, row)
		}
		if strings.Contains(row, "[") && !strings.Contains(row, "[connected]") {
			t.Fatalf("%d columns: clipped connection phase in %q", width, row)
		}
		if width >= 16 && width <= 24 && row != "@界 [connected]" {
			t.Fatalf("%d columns: lost short machine identity in %q", width, row)
		}
	}
}

func TestBandRenderedLabelsAndReservedGapsHaveDistinctMouseTargets(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{Model: "模型", Approval: "ask", Sandbox: "workspace-write"})
	m.mouseEnabled = true
	m.thread.levels = map[string][]string{"模型": autoLadder}
	m.thread.effort = "auto"
	m.input.composer.SetValue("draft")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 120, Height: 20})
	label := clickText(t, m, "? ask")
	label.X += 4
	next, _ := drive(t, m, label)
	if next.settings == nil {
		t.Fatal("last approval label cell did not open settings")
	}
	gap := label
	gap.X -= 6
	if got := m.mouseLayout().hit(gap.Mouse()); got.kind != "" {
		t.Fatalf("empty effort reservation activated %q", got.kind)
	}
	next, _ = drive(t, m, clickText(t, m, "workspace"))
	assertContains(t, lastEntry(t, next), "sandbox mode: workspace-write")
}
