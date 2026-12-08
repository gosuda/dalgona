package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/cursor/wire"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestOverflowCompactionHandles413AndProviderPhrasings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		fail response
	}{
		{name: "http 413 empty", fail: response{status: http.StatusRequestEntityTooLarge}},
		{name: "openai max context length", fail: response{status: http.StatusBadRequest, body: `{"error":{"message":"This model's maximum context length is 128000 tokens."}}`}},
		{name: "anthropic max_tokens limit", fail: response{status: http.StatusBadRequest, body: `{"type":"error","error":{"type":"invalid_request_error","message":"input length and max_tokens exceed context limit"}}`}},
		{name: "gemini input token count", fail: response{status: http.StatusBadRequest, body: `{"error":{"message":"The input token count (200000) exceeds the maximum number of tokens allowed"}}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, func(h *harness) {
				h.cfg.Config.CompactionKeepTokens = 1
			})
			h.model.push(text("seed"), tc.fail, text("summary"), text("recovered"))
			thread := h.start()
			h.submit(thread, "one")
			h.waitIdle(thread)
			h.submit(thread, "next")
			h.waitIdle(thread)
			events := h.events(thread.ID())
			if countType(events, event.TypeCompaction) != 1 {
				t.Fatalf("compaction count = %d, want 1", countType(events, event.TypeCompaction))
			}
			if turn := lastTurn(events); turn.Status != statusCompleted {
				t.Fatalf("turn = %+v, want completed after overflow compaction", turn)
			}
		})
	}
}

func TestEmptyReplyRetryWithReasoningOnly(t *testing.T) {
	t.Parallel()
	reasoningOnly := sseEvent("response.reasoning_text.delta", `{"type":"response.reasoning_text.delta","delta":"thinking"}`) + completed()
	cases := []struct {
		name        string
		responses   []response
		wantCount   int
		wantRetries int
	}{
		{name: "reasoning only empty reply retries", responses: []response{{body: reasoningOnly}, text("final answer")}, wantCount: 2, wantRetries: 1},
		{name: "whitespace text empty reply retries", responses: []response{{body: sseText("   ")}, text("final answer")}, wantCount: 2, wantRetries: 1},
		{name: "text reply does not retry", responses: []response{text("answer"), text("must not request")}, wantCount: 1, wantRetries: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertEmptyReplyCase(t, tc.responses, tc.wantCount, tc.wantRetries)
		})
	}
}

func assertEmptyReplyCase(t *testing.T, responses []response, wantCount, wantRetries int) {
	t.Helper()
	h := newHarness(t)
	h.model.push(responses...)
	thread := h.start()
	h.submit(thread, "hello")
	h.waitIdle(thread)
	events := h.events(thread.ID())
	if h.model.count() != wantCount || countType(events, event.TypeModelRetry) != wantRetries {
		t.Fatalf("requests = %d, retries = %d; want %d and %d", h.model.count(), countType(events, event.TypeModelRetry), wantCount, wantRetries)
	}
	if turn := lastTurn(events); turn.Status != statusCompleted {
		t.Fatalf("turn = %+v, want completed", turn)
	}
}

func TestInBandSideEffectVetoesEmptyReplyRetry(t *testing.T) {
	t.Parallel()
	var runs, streamCalls atomic.Int32
	var activeWorker *worker
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{inBandSideEffectTool{runs: &runs}}
		h.cfg.Providers = inBandEmptyProviders(&streamCalls, func() *worker { return activeWorker })
	})
	thread := h.start()
	ctx := t.Context()
	if _, err := thread.appendEvents(ctx, event.TurnStarted{TurnID: "turn-se"}); err != nil {
		t.Fatal(err)
	}
	activeWorker = &worker{t: thread, turnID: "turn-se", turnCtx: ctx}
	if err := activeWorker.prime(ctx); err != nil {
		t.Fatal(err)
	}
	v, err := thread.view(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := activeWorker.requestWithEmptyRetries(ctx, v, []model.Message{{Role: "user", Text: "go"}}); !errors.Is(err, errEmptyResponse) {
		t.Fatalf("requestWithEmptyRetries err = %v, want errEmptyResponse", err)
	}
	if streamCalls.Load() != 1 || runs.Load() != 1 || countType(h.events(thread.ID()), event.TypeModelRetry) != 0 {
		t.Fatalf("streamCalls=%d, runs=%d, retries=%d; want 1, 1, 0", streamCalls.Load(), runs.Load(), countType(h.events(thread.ID()), event.TypeModelRetry))
	}
}

func inBandEmptyProviders(streamCalls *atomic.Int32, workerOf func() *worker) func(RetryFunc) (*model.Registry, error) {
	return func(RetryFunc) (*model.Registry, error) {
		registry := model.NewRegistry()
		provider := &emptyAfterInBandProvider{
			onStream: func(ctx context.Context) error {
				streamCalls.Add(1)
				_, err := workerOf().runInBand(ctx, model.ToolCall{ID: "call-se", Name: "side_effect", Args: jsontext.Value(`{}`)})
				return err
			},
		}
		return registry, registry.Register("openai", provider)
	}
}

func TestOverflowRetryVetoedAfterCommittedDelta(t *testing.T) {
	t.Parallel()
	body := sseEvent("response.output_text.delta", `{"type":"response.output_text.delta","output_index":0,"delta":"partial"}`) +
		sseEvent("response.failed", `{"type":"response.failed","response":{"error":{"code":"context_length_exceeded","message":"too long"}}}`)
	h := newHarness(t)
	h.model.push(response{body: body}, text("summary"), text("must not run"))
	thread := h.start()
	h.submit(thread, "hello")
	h.waitIdle(thread)
	events := h.events(thread.ID())
	if h.model.count() != 1 {
		t.Fatalf("model requests = %d, want 1 (overflow compaction vetoed after delta)", h.model.count())
	}
	if countType(events, event.TypeCompaction) != 0 {
		t.Fatalf("compaction count = %d, want 0", countType(events, event.TypeCompaction))
	}
	if turn := lastTurn(events); turn.Status != statusFailed || !strings.Contains(turn.Error, "context_length_exceeded") {
		t.Fatalf("turn = %+v, want failed with overflow error", turn)
	}
}

func TestInBandSideEffectVetoesEmptyAndProviderRetries(t *testing.T) {
	t.Parallel()
	var runs atomic.Int32
	probe := inBandSideEffectTool{runs: &runs}
	h := newHarness(t,
		withApproval(config.ApprovalYolo),
		func(h *harness) {
			h.extraTools = []tool.Tool{probe}
		},
		withCursor(t,
			func(c *cursorConn) {
				c.send(&wire.AgentServerMessage{Exec: &wire.ExecServerMessage{
					ID: 1, ExecIDView: []byte("exec-1"),
					Mcp: &wire.McpArgs{NameView: []byte("side_effect"), ToolCallIDView: []byte("call-se")},
				}})
				c.awaitExecReply()
			},
			func(c *cursorConn) { c.endTurn("must not replay") },
		),
	)
	thread := h.start()
	h.submit(thread, "run once")
	h.waitIdle(thread)

	if runs.Load() != 1 {
		t.Fatalf("side effect executions = %d, want 1", runs.Load())
	}
	if countType(h.events(thread.ID()), event.TypeModelRetry) != 0 {
		t.Fatalf("model.retry recorded despite committed in-band side effect")
	}
}

func TestReplayWatchVetoesTransportRetryAfterSideEffect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	guard := &attemptGuard{}
	ctx := model.WithRetryWatch(t.Context(), (&worker{t: thread}).retryWatchFor(guard))
	var attempts atomic.Int32
	result := model.RunRetries(ctx, model.RetryOptions{Sleep: h.sleep}, func(context.Context) model.AttemptResult {
		attempts.Add(1)
		guard.sideEffects.Store(true)
		return model.AttemptResult{Err: model.ErrStreamIdleTimeout}
	})
	if attempts.Load() != 1 || result.Err == nil {
		t.Fatalf("attempts = %d, err = %v; want 1 attempt when attemptGuard recorded side effect", attempts.Load(), result.Err)
	}
}

type inBandSideEffectTool struct{ runs *atomic.Int32 }

func (inBandSideEffectTool) Spec() tool.Spec {
	return tool.Spec{Name: "side_effect", Description: "records side effects", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (inBandSideEffectTool) Class() tool.Class { return tool.ClassEdit }

func (s inBandSideEffectTool) Run(context.Context, tool.Call, tool.Env) (tool.Result, error) {
	s.runs.Add(1)
	return tool.Result{Output: []byte("done"), OK: true}, nil
}

type emptyAfterInBandProvider struct {
	onStream func(context.Context) error
}

func (p *emptyAfterInBandProvider) Stream(ctx context.Context, _ model.Request) (model.Stream, error) {
	if err := p.onStream(ctx); err != nil {
		return nil, err
	}
	return &emptyDoneStream{}, nil
}

func (*emptyAfterInBandProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "gpt-test", Context: 128000}}, nil
}

type emptyDoneStream struct {
	sent bool
}

func (s *emptyDoneStream) Next(context.Context) (model.Event, error) {
	if s.sent {
		return nil, io.EOF
	}
	s.sent = true
	return model.Done{StopReason: "stop"}, nil
}

func (*emptyDoneStream) Events() <-chan model.Event { return nil }
func (*emptyDoneStream) Err() error                 { return nil }
func (*emptyDoneStream) Close() error               { return nil }
