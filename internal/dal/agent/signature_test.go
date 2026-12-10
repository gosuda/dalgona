package agent

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"slices"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
)

type signedToolProvider struct {
	mu       sync.Mutex
	requests []model.Request
	turns    [][]model.Event
}

func (p *signedToolProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "gpt-test"}}, nil
}

func (p *signedToolProvider) Stream(_ context.Context, req model.Request) (model.Stream, error) {
	p.mu.Lock()
	idx := len(p.requests)
	p.requests = append(p.requests, req)
	var events []model.Event
	if idx < len(p.turns) {
		events = p.turns[idx]
	} else {
		events = []model.Event{model.Done{StopReason: "end_turn"}}
	}
	p.mu.Unlock()
	return newSliceStream(events), nil
}

func (p *signedToolProvider) snapshot() []model.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

type sliceStream struct {
	events []model.Event
	pos    int
	ch     chan model.Event
}

func newSliceStream(events []model.Event) *sliceStream {
	ch := make(chan model.Event, len(events))
	for _, ev := range events {
		ch <- ev
	}
	close(ch)
	return &sliceStream{events: events, ch: ch}
}

func (s *sliceStream) Next(context.Context) (model.Event, error) {
	if s.pos >= len(s.events) {
		return nil, io.EOF
	}
	ev := s.events[s.pos]
	s.pos++
	return ev, nil
}

func (s *sliceStream) Events() <-chan model.Event { return s.ch }

func (*sliceStream) Err() error { return nil }

func (*sliceStream) Close() error { return nil }

func findSignedCall(req model.Request, callID string) (model.ToolCall, bool) {
	for _, msg := range req.Messages {
		if msg.Role != "assistant" {
			continue
		}
		for _, tc := range msg.ToolCalls {
			if tc.ID == callID {
				return tc, true
			}
		}
	}
	return model.ToolCall{}, false
}

func requireSignedCall(t *testing.T, reqs []model.Request, index int, label string) {
	t.Helper()
	if len(reqs) != index+1 {
		t.Fatalf("requests after %s = %d, want %d", label, len(reqs), index+1)
	}
	got, ok := findSignedCall(reqs[index], "c1")
	if !ok || got.Signature != "sig-abc" || !slices.Equal(got.RedactedThinking, []string{"enc-1", "enc-2"}) {
		t.Fatalf("%s tool call = %+v (found=%v), want Signature=sig-abc RedactedThinking=[enc-1 enc-2]", label, got, ok)
	}
}

func TestSignedAndRedactedToolCallsRoundTripAcrossTurnsAndResume(t *testing.T) {
	t.Parallel()
	prov := &signedToolProvider{
		turns: [][]model.Event{
			{
				model.ToolCall{
					ID:               "c1",
					Name:             "read",
					Args:             jsontext.Value(`{"path":"a.txt"}`),
					Signature:        "sig-abc",
					RedactedThinking: []string{"enc-1", "enc-2"},
				},
				model.Done{StopReason: "tool_calls"},
			},
			{
				model.TextDelta{Text: "done1"},
				model.Done{StopReason: "end_turn"},
			},
			{
				model.TextDelta{Text: "done2"},
				model.Done{StopReason: "end_turn"},
			},
		},
	}
	h := newHarness(t, func(h *harness) {
		h.cfg.Providers = func(RetryFunc) (*model.Registry, error) {
			reg := model.NewRegistry()
			return reg, reg.Register("openai", prov)
		}
	})
	h.write("a.txt", "hello\n")
	thread := h.start()
	h.submit(thread, "read it")
	h.waitIdle(thread)
	requireSignedCall(t, prov.snapshot(), 1, "round 2")

	id := thread.ID()
	if err := h.host.Close(); err != nil {
		t.Fatal(err)
	}
	h.host = h.newHost()
	resumed, err := h.host.Resume(t.Context(), id)
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	h.submit(resumed, "follow up")
	h.waitIdle(resumed)
	requireSignedCall(t, prov.snapshot(), 2, "resume")
}
