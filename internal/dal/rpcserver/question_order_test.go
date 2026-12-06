package rpcserver

import (
	"context"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	asktool "github.com/gosuda/dalgona/internal/dal/tool/ask"
)

func awaitQuestionOffer(t *testing.T, updates <-chan agent.Update) string {
	t.Helper()
	deadline := time.After(waitLimit)
	for {
		select {
		case update := <-updates:
			if update.Kind == agent.UpdateQuestion && !update.Question.Resolved {
				return update.Question.RequestID
			}
		case <-deadline:
			t.Fatal("no question offer")
			return ""
		}
	}
}

func drainRequests(c *wireClient) {
	for {
		select {
		case <-c.requests:
		default:
			return
		}
	}
}

func requestAfterResolution(t *testing.T, c *wireClient) (string, bool) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	resolved := map[string]bool{}
	for _, m := range c.arrivals {
		switch m.Method {
		case "serverRequest/resolved":
			resolved[fieldOf(t, m.Params, "requestId")] = true
		case methodRequestUserInput:
			if id := string(m.ID[1 : len(m.ID)-1]); resolved[id] {
				return id, true
			}
		}
	}
	return "", false
}

func TestServeQuestionInterruptedAtOfferGetsNoRequestAfterItsResolution(t *testing.T) {
	r := newDalgonaRig(t)
	c := r.connect()
	thread := startQuestionThread(t, r, c)
	observer := thread.Subscribe()
	defer thread.Unsubscribe(observer)
	for range 40 {
		ctx, cancel := context.WithCancel(t.Context())
		results := askInBackground(ctx, thread)
		requestID := awaitQuestionOffer(t, observer)
		cancel()
		if reply := awaitAsk(t, results); reply.Outcome != asktool.OutcomeInterrupted {
			t.Fatalf("outcome = %v, want interrupted", reply.Outcome)
		}
		c.await("serverRequest/resolved", func(m message) bool {
			return fieldOf(t, m.Params, "requestId") == requestID && fieldOf(t, m.Params, "resolution") == "interrupted"
		})
		drainRequests(c)
	}
	time.Sleep(100 * time.Millisecond)
	if id, late := requestAfterResolution(t, c); late {
		t.Fatalf("%s for %s arrived after its serverRequest/resolved", methodRequestUserInput, id)
	}
}
