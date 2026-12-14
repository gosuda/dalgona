package agent

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type resetAfterDelta struct{ handlerTransport }

func (tr resetAfterDelta) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := tr.handlerTransport.RoundTrip(req)
	if err == nil && req.Method == http.MethodPost {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(resp.Body, iotest.ErrReader(syscall.ECONNRESET)), resp.Body}
	}
	return resp, err
}

func streamFaultProvider(h *harness) {
	h.cfg.Providers = func(onRetry RetryFunc) (*model.Registry, error) {
		retry := model.DefaultRetryOptions()
		retry.Sleep, retry.OnRetry, retry.StartTimeout = h.sleep, onRetry, time.Second
		provider := openai.New(openai.Config{
			BaseURL: fakeModelURL,
			Client:  &http.Client{Transport: resetAfterDelta{handlerTransport{handler: h.model.handler}}},
			Retry:   retry,
			APIKey:  func(context.Context) (string, error) { return "test-key", nil },
		})
		registry := model.NewRegistry()
		return registry, registry.Register("openai", provider)
	}
}

const markerArgs = `{"command":"echo ran > provider-marker"}`

func TestProviderFailureJournalRetainsOneCauseAndRecovers(t *testing.T) {
	partial := strings.TrimSuffix(sseText("partial"), completed())
	for _, tc := range []struct {
		name     string
		reply    response
		attempts int
		cause    string
	}{
		{"HTTP500", failing(500, `{"error":{"message":"backend-47"}}`), 4, "500: backend-47"},
		{"HTTP429", failing(429, "capacity-58"), 4, "429: capacity-58"},
		{"RetryAfter59", response{status: 429, retryAfter: "59", body: "capacity-59"}, 4, "429: capacity-59"},
		{"RetryAfter60", response{status: 429, retryAfter: "60", body: "capacity-60"}, 4, "429: capacity-60"},
		{"RetryAfter61", response{status: 429, retryAfter: "61"}, 1, "61 s, over the 60 s"},
		{"ResetAfterText", response{body: partial}, 1, syscall.ECONNRESET.Error()},
		{"MalformedAfterText", response{body: partial + sseEvent("response.output_text.delta", `{"type":!}`) + completed()}, 1, "json"},
		{"TruncatedExec", calls(call{id: "cut", name: "exec", args: strings.TrimSuffix(markerArgs, "}")}), 1, "exec"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
				if tc.name == "ResetAfterText" {
					streamFaultProvider(h)
				}
			})
			requireFailedPrompt(h, tc.reply, tc.attempts, tc.cause)
		})
	}
}

func TestProviderStalledHeadersExhaustRetriesAndRecover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, streamFaultProvider)
		requireFailedPrompt(h, response{gate: make(chan struct{})}, 4, model.ErrStreamStartTimeout.Error())
	})
}

func requireFailedPrompt(h *harness, reply response, attempts int, cause string) {
	h.t.Helper()
	var waited atomic.Int64
	h.sleep = func(_ context.Context, d time.Duration) error { waited.Add(int64(d)); return nil }
	for range attempts {
		h.model.push(reply)
	}
	thread := h.idleThread("first prompt")
	turn := lastTurn(h.events(thread.ID()))
	if got := h.model.count(); got != attempts || turn.Status != "failed" || !strings.Contains(strings.ToLower(turn.Error), cause) {
		h.t.Errorf("got %d requests and %+v, want %d requests and failed with %q", got, turn, attempts, cause)
	}
	requireRetryDelay(h.t, reply.retryAfter, time.Duration(waited.Load()))
	requireRecoveryPrompt(h, thread, turn)
}

func requireRetryDelay(t *testing.T, retryAfter string, waited time.Duration) {
	t.Helper()
	var want time.Duration
	switch retryAfter {
	case "59":
		want = 177 * time.Second
	case "60":
		want = 180 * time.Second
	case "61":
		want = 0
	default:
		return
	}
	if waited != want {
		t.Errorf("Retry-After %s: slept %v, want %v", retryAfter, waited, want)
	}
}

func TestUnknownToolDeclinedOnceWithoutExecutingAndThreadRecovers(t *testing.T) {
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) { h.cfg.Config.Product = config.ProductDal })
	h.model.push(calls(call{id: "unknown", name: "exec_missing", args: markerArgs}), text("decline acknowledged"))
	thread := h.idleThread("first prompt")
	events := h.events(thread.ID())
	declined := completedOutputs(events)["unknown"]
	const reason = "Tool exec_missing not found"
	if declined.OK || declined.Output != reason {
		t.Errorf("want one failed unknown call with %q, got %+v", reason, declined)
	}
	if countType(events, event.TypeToolCompleted) != 1 {
		t.Error("expected exactly one tool completion")
	}
	if h.model.count() != 2 || !strings.Contains(callOutputs(h.model.request(1))["unknown"], reason) || lastTurn(events).Status != "completed" {
		t.Errorf("decline not delivered to provider in a completed turn: %+v", lastTurn(events))
	}
	requireRecoveryPrompt(h, thread, lastTurn(events))
}

func recoveryJournal(events []event.Seqd) ([]event.TurnCompleted, string) {
	var ends []event.TurnCompleted
	var answerTurn string
	for _, entry := range events {
		switch e := entry.Event.(type) {
		case event.TurnCompleted:
			ends = append(ends, e)
		case event.AssistantMessage:
			if e.Text == "fresh response" {
				answerTurn = e.TurnID
			}
		}
	}
	return ends, answerTurn
}

func requireRecoveryPrompt(h *harness, thread *Thread, first event.TurnCompleted) {
	h.t.Helper()
	h.model.push(text("fresh response"))
	h.submit(thread, "next prompt")
	h.waitIdle(thread)
	ends, answerTurn := recoveryJournal(h.events(thread.ID()))
	if len(ends) != 2 || ends[0] != first {
		h.t.Fatalf("want exactly original and recovery turns, got %+v", ends)
	}
	if ends[1].TurnID == first.TurnID || ends[1].Status != "completed" || ends[1].TurnID != answerTurn {
		h.t.Errorf("want first turn then fresh response in a new completed turn, got %+v, answer turn %q", ends, answerTurn)
	}
	if _, err := os.Stat(filepath.Join(h.cwd, "provider-marker")); !errors.Is(err, fs.ErrNotExist) {
		h.t.Errorf("rejected command left a marker or cannot check it: %v", err)
	}
}
