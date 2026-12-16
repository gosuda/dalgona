package tui

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestStartupBandShowsApprovalWithoutOverridingConfig(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	if got := bandItem(m, "approval"); got != "✓" {
		t.Errorf("initial approval = %q, want ✓", got)
	}
	assertContains(t, bandRowOf(m), "✓ auto")
	m.applySetting(settingValue{Key: "approval", Value: "ask"})
	if got := bandItem(m, "approval"); got != "?" {
		t.Errorf("configured approval = %q, want ?", got)
	}
	assertContains(t, bandRowOf(m), "? ask")
	m.startThread()()
	if got := caller.calls[0].params.(rpc.ThreadStartParams).ApprovalPolicy; got != "" {
		t.Fatalf("display overrode configured approval with %q", got)
	}
}
