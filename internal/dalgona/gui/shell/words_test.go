//go:build gui

package shell

import (
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestHeaderStateWords(t *testing.T) {
	approval := state.RequestView{Key: state.RequestKey{Request: "r1"}, Method: "item/commandExecution/requestApproval", Actionable: true}
	question := state.RequestView{Key: state.RequestKey{Request: "r2"}, Method: "item/tool/requestUserInput", Actionable: true}
	unknown := state.RequestView{Key: state.RequestKey{Request: "r3"}, Method: "extension/requestUserInput"}
	answered := approval
	answered.Answered = true
	cases := []struct {
		name  string
		tv    state.ThreadView
		phase client.Phase
		want  string
	}{
		{"missing summary status", state.ThreadView{}, client.PhaseConnected, "Unknown"},
		{"missing turn status", state.ThreadView{Turns: []state.TurnView{{ID: "t1"}}}, client.PhaseConnected, "Unknown"},
		{"thread alias on turn", state.ThreadView{Turns: []state.TurnView{{Status: "active"}}}, client.PhaseConnected, "active"},
		{"offline with thread error on turn", state.ThreadView{Turns: []state.TurnView{{Status: "systemError"}}}, client.PhaseOffline, "Offline"},
		{"never prompted", state.ThreadView{Thread: state.ThreadSummary{Status: state.ThreadStatus{Type: "notLoaded"}}}, client.PhaseConnected, "Ready"},
		{"running", state.ThreadView{ActiveTurn: "t1", Turns: []state.TurnView{{ID: "t1", Status: "inProgress"}}}, client.PhaseConnected, "Working"},
		{"approval", state.ThreadView{ActiveTurn: "t1", Turns: []state.TurnView{{ID: "t1", Status: "inProgress"}}, Requests: []state.RequestView{approval}}, client.PhaseConnected, "Waiting · needs approval"},
		{"question", state.ThreadView{Requests: []state.RequestView{question}}, client.PhaseConnected, "Waiting · needs an answer"},
		{"unknown method before question", state.ThreadView{Requests: []state.RequestView{unknown, question}}, client.PhaseConnected, "Waiting · needs an answer"},
		{"unknown method alone", state.ThreadView{Requests: []state.RequestView{unknown}}, client.PhaseConnected, "Waiting"},
		{"answered approval before unknown", state.ThreadView{Requests: []state.RequestView{answered, unknown}}, client.PhaseConnected, "Waiting"},
		{"first known reason", state.ThreadView{Requests: []state.RequestView{unknown, question, approval}}, client.PhaseConnected, "Waiting · needs an answer"},
		{"answered request leaves outcome visible", state.ThreadView{Turns: []state.TurnView{{Status: "completed"}}, Requests: []state.RequestView{answered}}, client.PhaseOffline, "Done"},
		{"offline with an unknown pending request", state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: "completed"}}, Requests: []state.RequestView{unknown}}, client.PhaseOffline, "Offline"},
		{"summary awaiting input", state.ThreadView{Thread: state.ThreadSummary{Status: state.ThreadStatus{Type: "active", Wait: state.AnswerWait}}}, client.PhaseConnected, "Waiting · needs an answer"},
		{"running turn awaiting approval", state.ThreadView{Thread: state.ThreadSummary{Status: state.ThreadStatus{Type: "active", Wait: state.ApprovalWait}}, Turns: []state.TurnView{{ID: "t1", Status: "inProgress"}}}, client.PhaseConnected, "Waiting · needs approval"},
		{"unknown thread status", state.ThreadView{Thread: state.ThreadSummary{Status: state.ThreadStatus{Type: "paused"}}}, client.PhaseConnected, "paused"},
		{"done", state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: "completed"}}}, client.PhaseConnected, "Done"},
		{"failed", state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: "failed"}}}, client.PhaseConnected, "Failed"},
		{"interrupted", state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: "interrupted"}}}, client.PhaseConnected, "Stopped"},
		{"offline keeps a recorded outcome", state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: "completed"}}}, client.PhaseOffline, "Done"},
		{"offline without an outcome", state.ThreadView{Thread: state.ThreadSummary{Status: state.ThreadStatus{Type: "idle"}}}, client.PhaseOffline, "Offline"},
		{"offline during a turn", state.ThreadView{ActiveTurn: "t1", Turns: []state.TurnView{{ID: "t1", Status: "inProgress"}}}, client.PhaseOffline, "Offline"},
		{"offline with a pending request", state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: "completed"}}, Requests: []state.RequestView{approval}}, client.PhaseOffline, "Offline"},
		{"unknown turn status", state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: "paused"}}}, client.PhaseConnected, "paused"},
	}
	for _, c := range cases {
		if got := threadTag(&c.tv, c.phase).Label(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestOfflineSummaryCannotInviteAnAnswerOrClaimReadiness(t *testing.T) {
	for _, status := range []state.ThreadStatus{{Type: "idle"}, {Type: "active", Wait: state.AnswerWait}} {
		h := newHarness(t)
		cached := summary("cached", "Saved work", "")
		cached.Status = status
		h.settle(twoLanes(loaded(), loaded(cached), client.PhaseOffline).View())
		found := false
		for _, node := range h.nodes {
			if node.Desc.Label == "Saved work" && strings.HasPrefix(node.Desc.Description, "Offline · ") {
				found = true
			}
		}
		if !found {
			t.Fatalf("offline summary %+v lacks its Offline row: %v", status, h.labels())
		}
	}
}

func TestOfflineKeepsTheRecordedOutcome(t *testing.T) {
	for status, want := range map[string]string{"completed": "Done", "failed": "Failed", "interrupted": "Stopped"} {
		tv := &state.ThreadView{Turns: []state.TurnView{{ID: "t1", Status: status}}}
		if got := threadTag(tv, client.PhaseOffline).Name(); got != want {
			t.Errorf("a %s turn on an offline endpoint reads %q, want %q", status, got, want)
		}
		lost := &state.ThreadView{Offline: true, Turns: []state.TurnView{{ID: "t1", Status: status}}}
		if got := rowTag(state.ThreadSummary{}, lost, client.PhaseReconnecting).Name(); got != want {
			t.Errorf("the row of a %s turn on a lost endpoint reads %q, want %q", status, got, want)
		}
		if got := threadTag(tv, client.PhaseConnected).Name(); got != want {
			t.Errorf("after reconnect the outcome reads %q, want %q", got, want)
		}
	}
}

func TestOfflineHeaderShowsTheOutcomeAndTheEndpointPhaseSeparately(t *testing.T) {
	h := newHarness(t)
	key := state.ThreadKey{Endpoint: local, Thread: "thread-0"}
	snap := connectedView(summary("thread-0", "Fix the parser", ""))
	snap.Endpoints = []state.EndpointView{endpoint(local, "local", client.PhaseOffline)}
	snap.Threads = []*state.ThreadView{openThread(key, "Fix the parser", state.TurnView{ID: "t1", Status: "failed"})}
	v := snap.View()
	h.settle(v)
	h.click(v, "Fix the parser")
	h.settle(v)
	for _, want := range []string{"Failed", "local · Offline", "local, Offline"} {
		found := false
		for _, l := range h.labels() {
			found = found || l == want
		}
		if !found {
			t.Errorf("no label %q beside the others: %v", want, h.labels())
		}
	}
	if got, want := h.shell.WindowTitle(Frame{Theme: theme.Night, View: v}), "dalgona · Fix the parser · Failed"; got != want {
		t.Errorf("title = %q, want %q", got, want)
	}
}

func TestItemStateWords(t *testing.T) {
	for _, tc := range []struct{ status, want string }{
		{"", "Unknown"},
		{" paused ", " paused "},
		{"completed", "Done"},
		{"failed", "Failed"},
		{"declined", "Declined"},
		{"timedOut", "Timed out"},
		{"inProgress", "Working"},
		{"interrupted", "Stopped"},
		{"queuedRemotely", "queuedRemotely"},
	} {
		if got := ItemTag(tc.status).Name(); got != tc.want {
			t.Errorf("ItemTag(%q) = %q, want %q", tc.status, got, tc.want)
		}
	}
}

func TestDurationForms(t *testing.T) {
	cases := map[time.Duration]string{
		420 * time.Millisecond:                "420 ms",
		59*time.Second + 999*time.Millisecond: "59s",
		61 * time.Second:                      "1m 01s",
		59*time.Minute + 5*time.Second:        "59m 05s",
		3*time.Hour + 4*time.Minute:           "3h 04m",
	}
	for d, want := range cases {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%v) = %q, want %q", d, got, want)
		}
	}
	if got, want := formatRetry(75*time.Second), "rate limited · retrying in 1m 15s · esc stops"; got != want {
		t.Errorf("formatRetry = %q, want %q", got, want)
	}
}

func TestWorkingTagCountsFromTheServerStart(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	tv := &state.ThreadView{ActiveTurn: "t1", Turns: []state.TurnView{{ID: "t1", Status: "inProgress", StartedAt: start.Unix()}}}
	tag := threadTag(tv, client.PhaseConnected)
	if got := liveClock(start.Add(65*time.Second+300*time.Millisecond), tag); got != "1m 05s" {
		t.Errorf("elapsed = %q, want 1m 05s", got)
	}
	fresh := &state.ThreadView{ActiveTurn: "t2", Turns: []state.TurnView{{ID: "t1", Status: "completed", StartedAt: start.Unix()}, {ID: "t2", Status: "inProgress"}}}
	if got := liveClock(start.Add(time.Hour), threadTag(fresh, client.PhaseConnected)); got != "" {
		t.Errorf("a new turn without a start shows %q, want empty", got)
	}
	wait := &state.ThreadView{ActiveTurn: "t1", Turns: []state.TurnView{{ID: "t1", Status: "inProgress", StartedAt: start.Unix(), RetryWait: 90 * time.Second, RetryWaitAt: start}}}
	if got := liveClock(start.Add(30*time.Second), threadTag(wait, client.PhaseConnected)); got != "rate limited · retrying in 1m 00s · esc stops" {
		t.Errorf("rate-limit text = %q", got)
	}
}

func TestBreathCycleStaysAboveItsFloor(t *testing.T) {
	start := time.Unix(0, 0)
	low := float32(1)
	for step := range 180 {
		a := breath(start.Add(time.Duration(step) * 10 * time.Millisecond))
		low = min(low, a)
		if a < 0.4-1e-3 || a > 1+1e-3 {
			t.Fatalf("opacity %v at step %d leaves [0.4, 1]", a, step)
		}
	}
	if low > 0.41 {
		t.Errorf("the cycle never reaches its 0.4 floor; lowest %v", low)
	}
	if a := breath(start.Add(1800 * time.Millisecond)); a < 0.999 {
		t.Errorf("a full 1.8 s cycle ends at %v, want 1", a)
	}
}
