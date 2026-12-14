package rpcserver

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestInterruptedClearRecoversWithoutRepeatingClear(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{Cwd: r.cwd})
	if err != nil {
		t.Fatal(err)
	}
	id := rpc.NewOperationID()
	writeInterruptedReceipt(t, r.home, receipt{OperationID: id, Method: rpc.MethodThreadClear, ThreadID: thread.ID(), State: stateRunning})
	if clearErr := thread.ClearContext(agent.WithOperation(t.Context(), id)); clearErr != nil {
		t.Fatal(clearErr)
	}
	before := len(journalRecords(t, r, thread.ID()))
	record := r.connectNative(ServeOptions{}).operation(id)
	if record.State != stateSucceeded || string(record.Result) != "{}" {
		t.Fatalf("interrupted clear recovered as %q with result %s, want succeeded with {}", record.State, record.Result)
	}
	if after := len(journalRecords(t, r, thread.ID())); after != before {
		t.Fatalf("clear recovery changed the journal from %d to %d events", before, after)
	}
}
