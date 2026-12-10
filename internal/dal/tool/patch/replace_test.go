package patch

import (
	"errors"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestPlanReplaceRefusesOmissionLine(t *testing.T) {
	env, cwd := editTestEnv(t)
	const source = "package a\n\nfunc f() {\n\treturn\n}\n"
	writeFixture(t, cwd, "a.go", source)
	placeholder := strings.Join([]string{"//", "...", "existing", "code", "..."}, " ")
	after := "package a\n\nfunc f() {\n\t" + placeholder + "\n}\n"
	plan, err := PlanReplace(t.Context(), env, "", []ReplacedFile{{
		Path: "a.go", Before: []byte(source), After: []byte(after),
	}})
	if err == nil {
		plan.Discard()
		t.Fatal("PlanReplace accepted an omission placeholder")
	}
	if plan.Apply != nil {
		t.Fatal("refused PlanReplace returned an Apply function")
	}
	var refusal refusalError
	if !errors.As(err, &refusal) {
		t.Fatalf("PlanReplace error = %T (%v), want refusalError", err, err)
	}
	if got := outcomeOf(err); got.Reason != tool.ReasonObserverBlocked || got.Class != tool.ErrClassBlocked {
		t.Fatalf("PlanReplace outcome = %+v, want observer_blocked/blocked", got)
	}
	if got := readFixture(t, cwd, "a.go"); got != source {
		t.Fatalf("file changed to %q after a refused plan", got)
	}
}
