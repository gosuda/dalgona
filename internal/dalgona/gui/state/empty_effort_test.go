//go:build gui

package state_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestEmptyAutomaticEffortCannotInheritAConfiguredRank(t *testing.T) {
	for _, setting := range []string{"", "auto", "high"} {
		pick := state.TurnEffort{Auto: true}
		label, level := pick.Display(setting)
		if label != "auto" || level != "" {
			t.Errorf("empty automatic report over %q displayed %q with rank %q", setting, label, level)
		}
	}
}
