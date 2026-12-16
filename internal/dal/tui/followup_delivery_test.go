package tui

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type deliveryCaller struct {
	threadDirCaller
	turn int
}

func (c *deliveryCaller) Call(ctx context.Context, method string, params, result any) error {
	err := c.threadDirCaller.Call(ctx, method, params, result)
	if out, ok := result.(*rpc.TurnStartResponse); ok {
		c.turn++
		out.Turn.ID = fmt.Sprintf("turn-%d", c.turn)
	}
	return err
}

func TestInterruptedQueueDeliversOnlyAcceptedDraftsInOrderToConfirmedThread(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command, destination string
	}{
		{"/clear", "t1"},
		{"/new", "t9"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				checkHeldDelivery(t, tc.command, tc.destination)
			})
		})
	}
}

func checkHeldDelivery(t *testing.T, command, destination string) {
	t.Helper()
	client := new(deliveryCaller)
	m := panelPicker(t, client)
	m, start := drive(t, typeText(t, m, "active"), press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, start, "missing initial turn")
	m, drafts := fillFollowupQueue(t, m)
	m = firstEscArms(t, m, &client.fakeCaller)
	m, stop := drive(t, m, press(tea.KeyEscape, 0, ""))
	m = runCommand(t, m, stop, "missing interrupt")
	m, pending := drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	if pending != nil {
		m, _ = drive(t, m, pending())
	}
	assertShown(t, m, "Held")
	assertShown(t, m, "32")
	m, _ = drive(t, typeKeys(t, m, command), press(tea.KeyEnter, 0, ""))
	m, confirm := drive(t, armModel(m), press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, confirm, "missing confirmed command")
	if command == "/new" {
		assertShown(t, m, "32 follow-ups moved")
	} else {
		assertShown(t, m, "context cleared")
	}
	if len(startedDrafts(t, client)) != 1 {
		t.Fatal("held queue released without empty Enter")
	}
	drainHeldDrafts(t, m, destination, drafts)
	want := []string{"t1:active"}
	for _, draft := range drafts {
		want = append(want, destination+":"+draft)
	}
	if got := startedDrafts(t, client); !slices.Equal(got, want) {
		t.Fatalf("turn/start deliveries = %q, want %q", got, want)
	}
}

func fillFollowupQueue(t *testing.T, m model) (model, []string) {
	t.Helper()
	var drafts []string
	for i := range 32 {
		draft := fmt.Sprintf("q%02d", i+1)
		drafts = append(drafts, draft)
		m, _ = drive(t, typeText(t, m, draft), press(tea.KeyEnter, tea.ModAlt, ""))
		if i >= 30 {
			assertShown(t, m, fmt.Sprintf("queued follow-up %d of 32", i+1))
		}
	}
	m, _ = drive(t, typeText(t, m, "overflow"), press(tea.KeyEnter, tea.ModAlt, ""))
	assertShown(t, m, "queue is full")
	assertShown(t, m, "overflow")
	m, _ = drive(t, m, press('u', tea.ModCtrl, ""))
	return m, drafts
}

func drainHeldDrafts(t *testing.T, m model, destination string, drafts []string) {
	t.Helper()
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	for i, draft := range drafts {
		completed := fmt.Sprintf(`{"threadId":%q,"turn":{"id":"turn-%d","items":[],"status":"completed"}}`, destination, i+2)
		m = runCommand(t, m, cmd, "missing delivery of "+draft)
		m, cmd = drive(t, m, newNotification("turn/completed", []byte(completed)))
	}
	if cmd != nil {
		drive(t, m, cmd())
	}
}

func startedDrafts(t *testing.T, client *deliveryCaller) []string {
	t.Helper()
	var sent []string
	for _, c := range client.calls {
		if c.method != "turn/start" {
			continue
		}
		p, ok := c.params.(rpc.TurnStartParams)
		if !ok || len(p.Input) != 1 {
			t.Fatalf("unexpected start: %#v", c)
		}
		sent = append(sent, p.ThreadID+":"+p.Input[0].Text)
	}
	return sent
}

func TestLateInterruptReplyCannotRedirectSuccessorSteer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, checkLateInterruptDelivery)
}

func checkLateInterruptDelivery(t *testing.T) {
	t.Helper()
	client := new(deliveryCaller)
	m := panelPicker(t, client)
	m, start := drive(t, typeText(t, m, "first"), press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, start, "missing first turn")
	m = firstEscArms(t, m, &client.fakeCaller)
	m, stop := drive(t, m, press(tea.KeyEscape, 0, ""))
	if stop == nil {
		t.Fatal("missing interrupt")
	}
	reply := stop()
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"interrupted"}}`)))
	m, start = drive(t, typeText(t, m, "second"), press(tea.KeyEnter, 0, ""))
	m = runCommand(t, m, start, "missing successor")
	m, _ = drive(t, m, reply)
	m, steer := drive(t, typeText(t, m, "correction"), press(tea.KeyEnter, 0, ""))
	runCommand(t, m, steer, "missing successor steer")
	last := client.calls[len(client.calls)-1]
	params, ok := last.params.(rpc.TurnSteerParams)
	if !ok || params.ExpectedTurnID != "turn-2" || len(params.Input) != 1 || params.Input[0].Text != "correction" {
		t.Fatalf("after delayed interrupt got %#v, want steer for turn-2", last)
	}
}
