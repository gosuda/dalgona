package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const methodCommandApproval = "item/commandExecution/requestApproval"

func connectWithQuiesce(t *testing.T, r *rig) *wireClient {
	t.Helper()
	return r.connectWith(ServeOptions{Extensions: map[string]Extension{
		"test/quiesce": func(ctx context.Context, _ jsontext.Value) (jsontext.Value, error) {
			s, ok := ctx.Value(serverKey{}).(*server)
			if !ok || s == nil {
				return nil, errors.New("missing server")
			}
			s.tasks.Wait()
			return nil, invalidRequest("quiesced")
		},
	}})
}

func quiesceRequests(t *testing.T, c *wireClient) {
	t.Helper()
	c.fails("test/quiesce", map[string]any{}, rpc.CodeInvalidRequest, "quiesced")
	drainRequests(c)
}

func awaitApprovalOffer(t *testing.T, updates <-chan agent.Update) string {
	t.Helper()
	deadline := time.After(waitLimit)
	for {
		select {
		case update := <-updates:
			if update.Kind == agent.UpdateApproval && !update.Approval.Resolved {
				return update.Approval.RequestID
			}
		case <-deadline:
			t.Fatal("no approval offer")
			return ""
		}
	}
}

func trustInBackground(ctx context.Context, thread *agent.Thread) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := thread.RequestWorkspaceApproval(ctx, agent.WorkspaceApprovalRequest{Cwd: "/work/repo"})
		done <- err
	}()
	return done
}

func approvalAfterResolution(t *testing.T, c *wireClient) (string, bool) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	resolved := map[string]bool{}
	for _, m := range c.arrivals {
		switch m.Method {
		case "serverRequest/resolved":
			resolved[fieldOf(t, m.Params, "requestId")] = true
		case methodCommandApproval:
			if id := string(m.ID[1 : len(m.ID)-1]); resolved[id] {
				return id, true
			}
		}
	}
	return "", false
}

func TestServeOwnApprovalInterruptedAtOfferGetsNoRequestAfterItsResolution(t *testing.T) {
	r := newDalgonaRig(t)
	c := connectWithQuiesce(t, r)
	thread := startQuestionThread(t, r, c)
	observer := thread.Subscribe()
	defer thread.Unsubscribe(observer)
	for range 100 {
		r.llm.push(llmReply{body: sseCall("call-own", "exec", `{"command":"echo own"}`)})
		turnID := startTurn(t, c, thread.ID(), "run it")
		requestID := awaitApprovalOffer(t, observer)
		thread.Interrupt()
		c.await("serverRequest/resolved", func(m message) bool {
			return fieldOf(t, m.Params, "requestId") == requestID
		})
		c.await("turn/completed", func(m message) bool {
			return fieldOf(t, m.Params, "turn", "id") == turnID
		})
		drainRequests(c)
	}
	quiesceRequests(t, c)
	if id, late := approvalAfterResolution(t, c); late {
		t.Fatalf("%s for %s arrived after its serverRequest/resolved", methodCommandApproval, id)
	}
}

func TestServeChildApprovalWithdrawnAtOfferGetsNoRequestAfterItsResolution(t *testing.T) {
	r := newDalgonaRig(t)
	c := connectWithQuiesce(t, r)
	parent := startQuestionThread(t, r, c)
	child, err := r.host.Start(t.Context(), agent.ThreadSpec{Cwd: r.cwd, Parent: parent.ID()})
	if err != nil {
		t.Fatal(err)
	}
	observer := parent.Subscribe()
	defer parent.Unsubscribe(observer)
	timeout := time.NewTimer(waitLimit)
	defer timeout.Stop()
	for range 40 {
		ctx, cancel := context.WithCancel(t.Context())
		done := trustInBackground(ctx, child)
		requestID := awaitApprovalOffer(t, observer)
		cancel()
		timeout.Reset(waitLimit)
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("RequestWorkspaceApproval returned no error after its context ended")
			}
		case <-timeout.C:
			t.Fatal("RequestWorkspaceApproval did not return")
		}
		c.await("serverRequest/resolved", func(m message) bool {
			return fieldOf(t, m.Params, "requestId") == requestID
		})
		drainRequests(c)
	}
	quiesceRequests(t, c)
	if id, late := approvalAfterResolution(t, c); late {
		t.Fatalf("%s for %s arrived after its serverRequest/resolved", methodCommandApproval, id)
	}
}
