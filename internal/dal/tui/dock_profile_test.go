package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestASCIIDockKeepsAuthoredTextAndCaret(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, tea.EnvMsg{"TERM=linux"})
	rows, row, col := m.dock()
	if line := stripANSI(rows[row]); col != 2 || !strings.HasPrefix(line, "> Send a prompt : / commands : ? keys") {
		t.Fatalf("empty editor at %d: %q", col, line)
	}
	const authored = "표 · ↑/↓ → …"
	m.thread.parentID = "parent"
	m.thread.parentTitle = authored
	m.input.composer.SetValue(authored)
	m.notice = authored + "\nnext"
	rows, row, col = m.dock()
	assertFrame(t, rows, 80, 24)
	assertContains(t, stripANSI(rows[0]), "-- Back to "+authored+" : Alt+B")
	if line := stripANSI(rows[row]); !strings.HasPrefix(line, "> "+authored) || col != 2+m.screen.cells(authored) {
		t.Fatalf("authored editor changed at %d: %q", col, line)
	}
	assertContains(t, stripANSI(m.liveRow()), ": Ready", authored+" : next")
}

func TestLiveMarksKeepTheSameStatusSlot(t *testing.T) {
	t.Parallel()
	for _, profile := range []string{"ascii", "unicode", "nerd"} {
		m := newTestModel(nil, Options{})
		m.screen.iconsSetting = profile
		m.thread.id = "live"
		for state, want := range map[string]string{
			stateIdle:             ": Ready",
			stateFailed:           "x Failed",
			stateAwaitingInput:    "? Waiting",
			stateAwaitingApproval: "? Waiting",
			stateInterrupted:      "/ Stopped",
			stateDisconnected:     "! Offline",
			stateUnknown:          "Unknown",
		} {
			m.thread.state = state
			got := stripANSI(m.liveTag())
			if m.screen.cells(got) != 10 || strings.TrimSpace(got) != want {
				t.Errorf("%s %s label %q, want %q in the fixed state slot", profile, state, got, want)
			}
		}
	}
}

func TestTopologyProjectionLeavesAuthoredArrowsAlone(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 120
	m.screen.iconsSetting = "ascii"
	topo := sampleWaveTopology()
	topo.Recipe = "build · verify"
	topo.Nodes[1].Label = "A → B"
	topo.Nodes[2].Summary = "Wait · retry"
	cards := stripANSI(strings.Join(m.renderAgentsCardsBody(&topo), "\n"))
	graph := stripANSI(strings.Join(m.renderAgentsGraphBody(&topo), "\n"))
	for _, body := range []string{cards, graph} {
		assertContains(t, body, "build · verify : 2 active : 1 done : 1 failed", "A → B", "Wait · retry")
		if strings.ContainsAny(body, "│└├─") || strings.Count(body, " · ") != 2 {
			t.Errorf("ASCII projection changed authored separators or left chrome behind:\n%s", body)
		}
	}
}

func TestWaitingWithoutRequestNamesTheNeedOnce(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.live.plan = decoderPlan()
	for state, want := range map[string]string{
		stateAwaitingApproval: "needs approval",
		stateAwaitingInput:    "needs an answer",
	} {
		m.thread.state = state
		for _, width := range []int{40, 80} {
			m.screen.width = width
			line := liveRowText(m)
			assertContains(t, line, "? Waiting", want)
			if strings.Count(line, "Waiting") != 1 {
				t.Errorf("%s live row %q mentions Waiting %d times, want once", state, line, strings.Count(line, "Waiting"))
			}
		}
	}
}

func TestTopologyDoesNotInventReadiness(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 120
	topo := sampleWaveTopology()
	topo.Nodes[1].State, topo.Nodes[1].Label = "", "absent"
	topo.Nodes[2].State, topo.Nodes[2].Label = "future-state", "unrecognized"
	assertContains(t, stripANSI(strings.Join(m.renderAgentsGraphBody(&topo), "\n")),
		"[Unknown] absent", "[Unknown] unrecognized")
	for _, node := range topo.Nodes[1:3] {
		if !strings.HasPrefix(stripANSI(m.renderAgentCard(node)[0]), "Unknown ") {
			t.Errorf("node state %q rendered as %q, want an Unknown prefix", node.State, stripANSI(m.renderAgentCard(node)[0]))
		}
	}
}
