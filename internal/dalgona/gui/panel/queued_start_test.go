//go:build gui

package panel

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type connectingPort struct{ state.Port }

func (connectingPort) Endpoints() []client.EndpointStatus { return nil }

func TestQueuedStartShowsDisconnectBeforeDispatch(t *testing.T) {
	h := newThreadHarness(t, threadB)
	h.click("Start thread")
	call := h.call("thread/start")
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		owner := state.New(h.wake, t.TempDir())
		go func() {
			if err := owner.Run(ctx, connectingPort{}); err != nil {
				t.Error(err)
			}
		}()
		link := client.Link{Endpoint: call.Endpoint}
		owner.PhaseChanged(client.PhaseChange{Link: link, Phase: client.PhaseConnecting})
		owner.Submit(call)
		synctest.Wait()
		if v, ok := owner.View().Call(call.ID); !ok || v.State != state.CallRunning {
			t.Fatalf("start was not queued: %+v", v)
		}
		owner.PhaseChanged(client.PhaseChange{Link: link, Phase: client.PhaseOffline})
		synctest.Wait()
		h.calls[call.ID], _ = owner.View().Call(call.ID)
	})
	h.settle()
	h.want("Unable to start the thread on box", "reconnect to send", "Try again")
}
