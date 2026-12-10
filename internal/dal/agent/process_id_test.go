package agent

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestPreparedProcessIDEscapesNestedCallID(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	events := runCalls(t, h, call{id: "run-1/3", name: "exec", args: `{"command":"echo nested-ok"}`})
	got, ok := completedOutputs(events)["run-1/3"]
	if !ok || !got.OK || !strings.Contains(got.Output, "nested-ok") {
		t.Fatalf("nested exec call = %+v (ok=%v), want OK with nested-ok", got, ok)
	}
}
