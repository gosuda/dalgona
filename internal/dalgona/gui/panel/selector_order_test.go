//go:build gui

package panel

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type selectorPort struct {
	connectingPort
	writes  chan string
	release chan struct{}
}

func (p selectorPort) Call(_ context.Context, _ client.Link, method string, params, _ any) error {
	if method != "config/batchWrite" {
		return nil
	}
	model, _ := params.(batchWrite)
	value, _ := model.Edits[0].Value.(string)
	p.writes <- value
	if value == "A" {
		<-p.release
	}
	return nil
}

func (p selectorPort) CallOperation(ctx context.Context, link client.Link, op rpc.Operation, params, result any) error {
	return p.Call(ctx, link, op.Method, params, result)
}

func TestPanelModelSaveCannotOvertakeSelector(t *testing.T) {
	h := modelPanelWith(t, sampleModels, rpc.ConfigValues{Model: "openai/main"})
	h.choose("Tiny")
	h.click("Use model")
	save := h.call("config/batchWrite")
	synctest.Test(t, func(t *testing.T) {
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		owner := state.New(h.wake, t.TempDir())
		port := selectorPort{writes: make(chan string, 3), release: make(chan struct{})}
		go func() {
			if err := owner.Run(ctx, port); err != nil {
				t.Error(err)
			}
		}()
		owner.PhaseChanged(client.PhaseChange{Link: client.Link{Endpoint: save.Endpoint, Generation: 1}, Phase: client.PhaseConnected})
		synctest.Wait()
		for _, model := range []string{"A", "B"} {
			owner.Submit(state.Call{ID: state.CallID(model), Endpoint: save.Endpoint, Method: save.Method, Params: batchWrite{Edits: []settingEdit{replaceEdit("model", model)}}, Selector: &state.SelectorWrite{Setting: "model", Done: make(chan error, 1)}})
			synctest.Wait()
		}
		owner.Submit(save)
		synctest.Wait()
		before := len(port.writes)
		close(port.release)
		synctest.Wait()
		if before != 1 || len(port.writes) != 2 || <-port.writes != "A" || <-port.writes != "openai/tiny" {
			t.Fatalf("panel overtook selector: %d writes before A replied, want only A followed by Tiny", before)
		}
		if v, ok := owner.View().Call(save.ID); !ok || v.State != state.CallSucceeded {
			t.Fatalf("panel did not receive save result: %+v", v)
		}
	})
}
