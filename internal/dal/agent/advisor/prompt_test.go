package advisor_test

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/advisor"
)

func requireBudgetSubstitution(t *testing.T) {
	t.Helper()
	baseA := advisor.System(77771, "", "")
	baseB := advisor.System(88882, "", "")
	if strings.Contains(baseA, "{{") || strings.Contains(baseB, "{{") {
		t.Fatalf("unresolved template marker in advisor system prompt")
	}
	if baseA == baseB || !strings.Contains(baseA, "77771") || strings.ReplaceAll(baseA, "77771", "88882") != baseB {
		t.Fatalf("System(maxNotes) did not substitute budget cleanly")
	}
}

func TestSystem_fillsBudgetAndAppendsSpecializationThenWatchdog(t *testing.T) {
	t.Parallel()
	requireBudgetSubstitution(t)
	watchdog := `<watchdog path="/w/WATCHDOG.md">Watch migrations.</watchdog>`
	got := advisor.System(7, "  Focus on auth.  ", watchdog)
	if strings.Contains(got, "{{") || !strings.HasPrefix(got, advisor.System(7, "", "")) {
		t.Fatalf("budget or base section broken:\n%s", got)
	}
	suffix := "\n\n<specialization>\nFocus on auth.\n</specialization>\n\n" + watchdog
	if !strings.HasSuffix(got, suffix) {
		t.Fatalf("System suffix = %q, want %q", got[max(0, len(got)-len(suffix)-20):], suffix)
	}
	if bare := advisor.System(3, " ", ""); strings.Contains(bare, "<specialization>") || strings.HasSuffix(bare, "\n") {
		t.Fatalf("empty parts leaked into the prompt: %q", bare[len(bare)-40:])
	}
}
