package agent

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/hosttest"
)

func pendingCounter(t *testing.T, h *harness, thread *Thread, id string) (<-chan Update, string) {
	t.Helper()
	window := thread.Subscribe()
	h.model.push(calls(call{id: id, name: "exec", args: `{"command":` + strconv.Quote(hosttest.Command(t, "append", "counter", "ran")) + `}`}))
	h.submit(thread, "append one line")
	prompt := nextApprovalPrompt(t, window)
	if prompt.CallID != id || prompt.RequestID == "" || h.read("counter") != "initial\n" {
		t.Fatalf("before answer: prompt=%+v counter=%q", prompt, h.read("counter"))
	}
	return window, prompt.RequestID
}

func requireFinalDecision(t *testing.T, records []event.Seqd, request, want string) {
	t.Helper()
	count := 0
	for _, record := range records {
		resolution, ok := record.Event.(event.ApprovalResolved)
		if !ok || resolution.RequestID != request {
			continue
		}
		count++
		if resolution.By != "user" || resolution.Decision != want {
			t.Fatalf("resolution=%+v, want %s by user", resolution, want)
		}
	}
	if count != 1 {
		t.Fatalf("request %s: %d resolutions, want one", request, count)
	}
}

func TestApprovalFirstAnswerAloneControlsExecution(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name              string
		first, late       Reply
		decision, counter string
	}{
		{"approve_twice", ReplyAccept, ReplyAccept, "accept", "initial ran"},
		{"approve_then_decline", ReplyAccept, ReplyDecline, "accept", "initial ran"},
		{"decline_then_approve", ReplyDecline, ReplyAccept, "decline", "initial"},
		{"interrupt_then_approve", "", ReplyAccept, "cancel", "initial"},
		{"last_window_exits", "", ReplyAccept, "decline", "initial"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, withApproval(config.ApprovalAsk))
			h.write("counter", "initial\n")
			thread := h.start()
			window, request := pendingCounter(t, h, thread, "append")
			h.model.push(text("done"))
			switch tc.name {
			case "interrupt_then_approve":
				thread.Interrupt()
				h.waitIdle(thread)
			case "last_window_exits":
				thread.Unsubscribe(window)
				h.waitIdle(thread)
			default:
				if err := thread.Answer(request, tc.first); err != nil {
					t.Fatal(err)
				}
			}
			if err := thread.Answer(request, tc.late); !errors.Is(err, ErrUnknownRequest) {
				t.Errorf("late %s: got %v, want unknown request", tc.late, err)
			}
			h.waitIdle(thread)
			requireFinalDecision(t, h.events(thread.ID()), request, tc.decision)
			if got := strings.Join(strings.Fields(h.read("counter")), " "); got != tc.counter {
				t.Fatalf("counter=%q, want %q", got, tc.counter)
			}
		})
	}
}

func TestApprovalCannotTransferAcrossClearOrThreads(t *testing.T) {
	t.Parallel()
	for _, boundary := range []string{"clear", "other_thread"} {
		t.Run(boundary, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, withApproval(config.ApprovalAsk))
			h.write("counter", "initial\n")
			owner := h.start()
			window, old := pendingCounter(t, h, owner, "old")
			target := owner
			if boundary == "clear" {
				clearAfterDecline(t, h, owner, window, old)
			} else {
				target = h.start()
			}
			_, current := pendingCounter(t, h, target, "current")
			if err := target.Answer(old, ReplyAccept); !errors.Is(err, ErrUnknownRequest) {
				t.Errorf("misdirected accept: got %v, want unknown request", err)
			}
			declineCounter(t, h, target, current)
			if boundary == "other_thread" {
				declineCounter(t, h, owner, old)
			}
			requireFinalDecision(t, h.events(owner.ID()), old, "decline")
			requireFinalDecision(t, h.events(target.ID()), current, "decline")
			if got := h.read("counter"); got != "initial\n" {
				t.Fatalf("misdirected approval executed: %q", got)
			}
		})
	}
}

func clearAfterDecline(t *testing.T, h *harness, owner *Thread, window <-chan Update, old string) {
	t.Helper()
	if err := owner.ClearContext(t.Context()); !errors.Is(err, ErrThreadRunning) {
		t.Fatalf("clear while pending: %v", err)
	}
	declineCounter(t, h, owner, old)
	owner.Unsubscribe(window)
	if err := owner.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func declineCounter(t *testing.T, h *harness, thread *Thread, request string) {
	t.Helper()
	h.model.push(text("done"))
	if err := thread.Answer(request, ReplyDecline); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
}
