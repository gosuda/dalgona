package tui

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

var autoLadder = []string{"auto", "low", "medium", "high", "xhigh"}

func autoBandModel() model {
	m := bandModel("/work")
	m.thread.levels["gpt-test"] = autoLadder
	m.thread.effort = "auto"
	m.thread.id = "t1"
	m.thread.turnID = "turn-2"
	return m
}

func applyEffortNote(t *testing.T, m *model, raw string) {
	t.Helper()
	if err := m.applyTurnEffort([]byte(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestAutoEffortHiddenWithoutDeclaredLevels(t *testing.T) {
	t.Parallel()
	m := autoBandModel()
	m.rememberLevels([]rpc.Model{{ID: "gpt-test"}})
	for _, turn := range []string{"", "turn-2"} {
		m.thread.turnID = turn
		if got := m.effortText(unicodeIcons); got != "" {
			t.Errorf("turn %q without levels shows %q", turn, got)
		}
	}
}

func TestAutoEffortBandShowsPickAndIgnoresForeignOrStaleTurns(t *testing.T) {
	t.Parallel()
	m := autoBandModel()
	if got := m.effortText(unicodeIcons); got != "auto" {
		t.Fatalf("before a pick the band shows %q, want auto", got)
	}
	applyEffortNote(t, &m, `{"threadId":"other","turnId":"turn-2","effort":"low","auto":true}`)
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"turn-1","effort":"low","auto":true}`)
	if got := m.effortText(unicodeIcons); got != "auto" {
		t.Fatalf("a pick for another thread or an older turn changed the band to %q", got)
	}
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"turn-2","effort":"xhigh","auto":true}`)
	if got := m.effortText(unicodeIcons); got != "auto · ⣿" {
		t.Fatalf("auto pick shows %q, want auto · ⣿", got)
	}
	if m.thread.effort != "auto" {
		t.Fatalf("picked level was stored as the setting: %q", m.thread.effort)
	}
	applyEffortNote(t, &m, `{"threadId":"t1","turnId":"turn-2","effort":"low"}`)
	if got := m.effortText(unicodeIcons); got != "⣀" {
		t.Fatalf("a pick without auto shows %q, want the plain level glyph", got)
	}
}

func TestAutoEffortResumeSeedsPickWithAutoWord(t *testing.T) {
	t.Parallel()
	m := bandModel("/work")
	m.thread.levels["gpt-test"] = autoLadder
	picked := "high"
	m.applyResumed(&resumedThread{
		ThreadReadResponse: rpc.ThreadReadResponse{Thread: rpc.Thread{ID: "t1", Turns: []rpc.Turn{{ID: "active", Status: "inProgress"}}}},
		effort:             "auto", turnEffort: &picked, turnEffortAuto: true, model: "gpt-test",
	})
	if got := m.effortText(unicodeIcons); got != "auto · ⣶" {
		t.Fatalf("resumed auto turn shows %q, want auto · ⣶", got)
	}
}

func TestAutoEffortModelPanelOffersAutoOnce(t *testing.T) {
	t.Parallel()
	options := make([]rpc.ReasoningEffortOption, 0, len(autoLadder))
	for _, level := range autoLadder {
		options = append(options, rpc.ReasoningEffortOption{ReasoningEffort: level, Description: level})
	}
	list := newModelList([]rpc.Model{{ID: "gpt-test", DefaultReasoningEffort: "medium", SupportedReasoningEfforts: options}}, "gpt-test", "auto")
	pick := list.efforts["gpt-test"]
	if pick.current != "auto" {
		t.Fatalf("active auto effort rejected by the model panel: current=%q", pick.current)
	}
	count := 0
	for _, level := range pick.levels {
		if level == "auto" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("auto listed %d times in %v", count, pick.levels)
	}
}
