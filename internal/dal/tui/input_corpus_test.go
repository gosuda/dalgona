package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func corpusComposerWant(t *testing.T, v corpusVector) string {
	t.Helper()
	switch v.Policy {
	case "accept":
		return "a" + v.Text + "b"
	case "multiline_adapter_lf":
		return "a\nb"
	case "reject_disallowed_control":
		return "ab"
	}
	t.Fatalf("unknown policy %q", v.Policy)
	return ""
}

func TestComposerPasteSendsCorpusVectorsExactly(t *testing.T) {
	t.Parallel()
	for _, v := range loadInputCorpus(t).Vectors {
		t.Run(v.ID, func(t *testing.T) {
			t.Parallel()
			want := corpusComposerWant(t, v)
			m, caller := corpusModel(t)
			m, _ = drive(t, m, press('a', 0, "a"))
			m, _ = drive(t, m, tea.PasteMsg{Content: v.Text})
			m, _ = drive(t, m, press('b', 0, "b"))
			if got := m.input.composer.Value(); got != want {
				t.Fatalf("composer holds %q after the %s paste, want %q", got, v.Policy, want)
			}
			m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
			runCommand(t, m, command, "Enter did not send the draft")
			if len(caller.calls) != 1 || caller.calls[0].method != "turn/start" {
				t.Fatalf("calls = %#v, want one turn/start", caller.calls)
			}
			input := caller.calls[0].params.(rpc.TurnStartParams).Input
			if len(input) != 1 || input[0].Text != want {
				t.Fatalf("sent %q, want %q", input, want)
			}
		})
	}
}
