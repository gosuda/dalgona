package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type gatedDecision struct {
	model   string
	started chan<- string
	release <-chan struct{}
}

func (d gatedDecision) Ask(ctx context.Context, _ jsontext.Value, _ map[string]decide.Question) (decide.Result, error) {
	d.started <- d.model
	select {
	case <-d.release:
		return decide.Result{Model: d.model, Answers: map[string]decide.Answer{"check": {Noul: new(1.0)}}}, nil
	case <-ctx.Done():
		return decide.Result{}, ctx.Err()
	}
}

func TestDeciderBusyCheckCannotBorrowPreviousSelection(t *testing.T) {
	const x, y = "openai/first", "openai/second"
	for _, first := range []string{"", "llm:" + x} {
		t.Run("first="+first, func(t *testing.T) {
			r := newRig(t, config.ApprovalAuto)
			started := make(chan string, 2)
			release := make(chan struct{})
			r.cfg.PrimaryDecision = func(_ context.Context, spec decide.Spec) (decide.Client, error) {
				return gatedDecision{spec.Model, started, release}, nil
			}
			r.openHost()
			a, b := r.connect(), r.connect()
			b.ok(rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: "llm:" + x}, nil)
			var result rpc.DeciderCheckResponse
			done := make(chan struct{})
			go func() {
				defer close(done)
				a.ok(rpc.MethodDeciderCheck, rpc.DeciderCheckParams{Spec: first}, &result)
			}()
			requireProbeStarted(t, started, x)
			requireBusyModel(t, b, "", x)
			b.ok(rpc.MethodDeciderSet, rpc.DeciderSetParams{Spec: "llm:" + y}, nil)
			requireBusyModel(t, b, "", y)
			requireBusyModel(t, b, "llm:"+x, x)
			requireBusyModel(t, b, "llm:"+y, y)
			close(release)
			<-done
			if !result.OK || result.Model != x {
				t.Errorf("completed probe lost its original selection: %+v", result)
			}
			var next rpc.DeciderCheckResponse
			b.ok(rpc.MethodDeciderCheck, rpc.DeciderCheckParams{}, &next)
			requireProbeStarted(t, started, y)
			if !next.OK || next.Model != y {
				t.Errorf("next idle check did not probe the new selection: %+v", next)
			}
		})
	}
}

func requireProbeStarted(t *testing.T, started <-chan string, want string) {
	t.Helper()
	select {
	case model := <-started:
		if model != want {
			t.Errorf("probe started for %q, want %q", model, want)
		}
	case <-time.After(waitLimit):
		t.Fatal("probe did not start")
	}
}

func requireBusyModel(t *testing.T, client *wireClient, spec, want string) {
	t.Helper()
	var reply rpc.DeciderCheckResponse
	client.ok(rpc.MethodDeciderCheck, rpc.DeciderCheckParams{Spec: spec}, &reply)
	if reply.OK || reply.Error == nil || reply.Error.Kind != "timeout" || reply.Model != want {
		t.Errorf("busy check %q returned %+v, want timeout for %q", spec, reply, want)
	}
}
