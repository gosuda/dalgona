//go:build gui

package shell

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type idleCase struct {
	name     string
	moving   bool
	inactive bool
	turn     state.TurnView
	active   string
	phase    client.Phase
	offline  bool
	open     bool
}

func TestQuiescentShellRequestsNoIdleFrames(t *testing.T) {
	cases := []idleCase{
		{name: "empty connected", moving: true, phase: client.PhaseConnected},
		{name: "done turn", moving: true, turn: state.TurnView{ID: "t1", Status: "completed", StartedAt: 1_799_999_990}, phase: client.PhaseConnected, open: true},
		{name: "failed turn", moving: true, turn: state.TurnView{ID: "t1", Status: "failed"}, phase: client.PhaseConnected, open: true},
		{name: "stopped turn", moving: true, turn: state.TurnView{ID: "t1", Status: "interrupted"}, phase: client.PhaseConnected, open: true},
		{name: "offline turn", moving: true, turn: state.TurnView{ID: "t1", Status: "inProgress"}, phase: client.PhaseOffline, offline: true, open: true},
		{name: "working reduced motion", moving: false, turn: state.TurnView{ID: "t1", Status: "inProgress", StartedAt: 1_799_999_990}, active: "t1", phase: client.PhaseConnected, open: true},
		{name: "inactive working without clock", moving: true, inactive: true, turn: state.TurnView{ID: "t1", Status: "inProgress"}, active: "t1", phase: client.PhaseConnected, open: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runIdleCase(t, tc)
		})
	}
}

func runIdleCase(t *testing.T, tc idleCase) {
	t.Helper()
	h := newHarness(t)
	h.moving, h.inactive = tc.moving, tc.inactive
	snap := connectedView(manyRows(2)...)
	snap.Endpoints[0].Phase = tc.phase
	if tc.open {
		key := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
		tv := openThread(key, "Thread 0", tc.turn)
		tv.ActiveTurn = tc.active
		tv.Phase = tc.phase
		tv.Offline = tc.offline
		if tc.phase == client.PhaseOffline {
			tv.Thread.Status = rpc.ThreadStatus{}
		}
		snap.Threads = []*state.ThreadView{tv}
	}
	v := snap.View()
	h.settle(v)
	if tc.open {
		h.click(v, "Thread 0")
		h.settle(v)
	}
	for i := range 4 {
		h.frame(v)
		if h.woke {
			t.Fatalf("quiescent frame %d requested unexpected wakeup at %v (now=%v)", i, h.wake, h.now)
		}
	}
}
