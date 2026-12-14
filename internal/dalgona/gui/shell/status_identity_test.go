//go:build gui

package shell_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

func TestItemTagCannotTurnNearMissesIntoKnownStates(t *testing.T) {
	for status, word := range map[string]shell.Word{"active": shell.Working, "systemError": shell.Failed, "disconnected": shell.Offline} {
		if got := shell.ItemTag(status); got.Word != word {
			t.Fatalf("valid %q classified as %v, want %v", status, got.Word, word)
		}
		for _, altered := range []string{status + " ", status + "\x00", "\u200d" + status} {
			got := shell.ItemTag(altered)
			if got.Word != shell.Unknown || got.Label() != altered {
				t.Errorf("distinct wire value %q became word %v with label %q", altered, got.Word, got.Label())
			}
		}
	}
}
