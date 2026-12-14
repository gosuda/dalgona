package agent

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestRepeatedInterruptCannotCancelSuccessorOrReorderToolSteers(t *testing.T) {
	t.Parallel()
	gate := &gatedInterruptTool{entered: make(chan string, 2), release: make(chan struct{})}
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{gate}
	})
	h.model.push(calls(call{id: "first", name: "hold", args: `{}`}),
		calls(call{id: "next", name: "hold", args: `{}`}), text("finished"))
	thread := h.start()
	h.submit(thread, "first request")
	first := awaitRunningTurn(t, thread, gate.entered, "first")
	if err := thread.InterruptTurn(t.Context(), first.Turn); err != nil {
		t.Fatal(err)
	}
	requireTurnInterrupted(t, h, thread)
	h.submit(thread, "next request")
	next := awaitRunningTurn(t, thread, gate.entered, "next")
	requireStaleInterruptRefused(t, thread, first.Turn, next.Turn)
	submitFlankingSteers(t, thread, first.Turn, next.Turn)
	close(gate.release)
	h.waitIdle(thread)
	if err := thread.InterruptTurn(t.Context(), next.Turn); !errors.Is(err, ErrTurnNotRunning) {
		t.Fatalf("interrupt after completion = %v, want ErrTurnNotRunning", err)
	}
	if n := h.model.count(); n != 3 {
		t.Fatalf("provider received %d requests, want two prompts and a tool continuation", n)
	}
	var got []string
	for _, item := range inputItems(h.model.request(2)) {
		if item["type"] == "function_call_output" && item["call_id"] == "next" {
			got = append(got, "tool")
		}
		if body := textOf(item); strings.Contains(body, "delivery-") {
			got = append(got, body)
		}
	}
	if want := []string{"tool", "delivery-alpha", "delivery-beta"}; !slices.Equal(got, want) {
		t.Fatalf("provider continuation = %q, want %q", got, want)
	}
}

func submitFlankingSteers(t *testing.T, thread *Thread, stale, active string) {
	t.Helper()
	for _, tc := range []struct {
		input Input
		want  error
	}{
		{Input{Kind: InputSteer, ExpectedTurnID: active, Text: "delivery-alpha"}, nil},
		{Input{Kind: InputPrompt, Text: "delivery-busy"}, ErrThreadRunning},
		{Input{Kind: InputSteer, ExpectedTurnID: stale, Text: "delivery-stale"}, ErrTurnNotRunning},
		{Input{Kind: InputSteer, ExpectedTurnID: active, Text: "delivery-beta"}, nil},
	} {
		if err := thread.Submit(t.Context(), tc.input); !errors.Is(err, tc.want) {
			t.Fatalf("submit %s = %v, want %v", tc.input.Text, err, tc.want)
		}
	}
}
