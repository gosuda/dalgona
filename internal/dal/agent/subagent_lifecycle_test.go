package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type holdAfterCancelTool struct {
	entered     chan struct{}
	interrupted chan struct{}
	release     chan struct{}
}

func (h holdAfterCancelTool) Spec() tool.Spec {
	return tool.Spec{Name: "hold_after_cancel", Description: "holds until released after cancel", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (holdAfterCancelTool) Class() tool.Class { return tool.ClassRead }

func (h holdAfterCancelTool) Run(ctx context.Context, _ tool.Call, _ tool.Env) (tool.Result, error) {
	close(h.entered)
	<-ctx.Done()
	close(h.interrupted)
	<-h.release
	return tool.Result{}, ctx.Err()
}

func TestSpawnChildTimeoutHoldsThenEvictsSlot(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	interrupted := make(chan struct{})
	release := make(chan struct{})
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{holdAfterCancelTool{entered: entered, interrupted: interrupted, release: release}}
	})
	var slowCalls sync.Once
	h.model.route = func(raw []byte) (response, bool) {
		if strings.Contains(string(raw), "slow subagent") {
			called := false
			slowCalls.Do(func() { called = true })
			if called {
				return calls(call{id: "h1", name: "hold_after_cancel", args: `{}`}), true
			}
			return text("late"), true
		}
		return response{}, false
	}
	parent := h.start()
	seedSpawnCalls(t, h, parent, "to", 2)

	timeoutCtx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	errCh := make(chan error, 1)
	go func() {
		_, err := parent.spawnChild(timeoutCtx, "to-0", TaskRequest{Prompt: "slow subagent"})
		errCh <- err
	}()
	<-entered
	cancel(context.DeadlineExceeded)
	if err := <-errCh; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed out spawn err = %v, want context.DeadlineExceeded", err)
	}
	<-interrupted
	if got := runningChildren(parent); got != 1 {
		t.Fatalf("running children while cancelled child still drains = %d, want 1", got)
	}
	close(release)
	h.host.slots.join()
	if got := runningChildren(parent); got != 0 {
		t.Fatalf("running children after timeout drain = %d, want 0", got)
	}

	h.model.route = nil
	h.model.push(calls(call{id: "y1", name: tool.YieldName, args: `{"data":"fast"}`}), text("done"))
	res, err := parent.spawnChild(t.Context(), "to-1", TaskRequest{Prompt: "fast"})
	if err != nil || !res.OK {
		t.Fatalf("subsequent spawn after timeout = (%+v, %v), want slot available", res, err)
	}
	if got := runningChildren(parent); got != 0 {
		t.Fatalf("running children after normal exit = %d, want 0", got)
	}
}

func TestSpawnChildCancelAttributionAndSlotEviction(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		marker  string
		cause   error
		wantErr error
	}{
		{name: "parent close attributes ErrClosed", marker: "parent shutdown", cause: ErrClosed, wantErr: ErrClosed},
		{name: "user cancel attributes errInterrupted", marker: "user cancel", cause: errInterrupted, wantErr: errInterrupted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			started := make(chan struct{})
			release := make(chan struct{})
			var gateOnce sync.Once
			h := newHarness(t)
			h.model.route = func(raw []byte) (response, bool) {
				if strings.Contains(string(raw), tc.marker) {
					gateOnce.Do(func() { close(started) })
					return response{body: sseText("late"), gate: release}, true
				}
				return response{}, false
			}
			parent := h.start()
			seedSpawnCalls(t, h, parent, "attr", 1)

			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			errCh := make(chan error, 1)
			go func() {
				_, err := parent.spawnChild(ctx, "attr-0", TaskRequest{Prompt: tc.marker})
				errCh <- err
			}()
			<-started
			cancel(tc.cause)
			if err := <-errCh; !errors.Is(err, tc.wantErr) {
				t.Fatalf("spawn err = %v, want %v", err, tc.wantErr)
			}
			close(release)
			h.host.slots.join()
			if got := runningChildren(parent); got != 0 {
				t.Fatalf("running children after cancel = %d, want 0", got)
			}
		})
	}
}

func TestChildTextPropagatesFailureBeforeFirstReply(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.model.push(failing(400, `{"error":{"message":"request rejected"}}`), text("recovered"))
	parent := h.start()
	seedSpawnCalls(t, h, parent, "fail", 1)
	id, err := parent.StartChild(t.Context(), "fail-0", TaskRequest{Prompt: "prepare report"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := parent.ChildText(t.Context(), id)
	ended := lastTurn(h.events(id))
	if ended.Status != statusFailed || ended.Error == "" {
		t.Fatalf("child turn = %+v, want a recorded provider failure", ended)
	}
	if got != "" || err == nil || !strings.Contains(err.Error(), ended.Error) {
		t.Fatalf("ChildText = (%q, %v), want no output and the recorded failure %q", got, err, ended.Error)
	}

	h.submit(resumeOrFail(t, h.host, id), "try again")
	if got, err := parent.ChildText(t.Context(), id); err != nil || got != "recovered" {
		t.Fatalf("ChildText after successful retry = (%q, %v)", got, err)
	}
}

func TestChildTextRejectsStaleOutputAfterChildInterrupt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reply response
		want  string
	}{
		{"assistant text", text("draft"), "draft"},
		{"yield", yieldData("draft", `"draft"`), `{"data":"draft"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			gate := make(chan struct{})
			defer close(gate)
			h.model.push(tc.reply, response{body: sseText("final"), gate: gate})
			parent := h.start()
			seedSpawnCalls(t, h, parent, "interrupt", 1)
			id, err := parent.StartChild(t.Context(), "interrupt-0", TaskRequest{Prompt: "prepare draft"})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := parent.ChildText(t.Context(), id); err != nil || got != tc.want {
				t.Fatalf("ChildText before interrupt = (%q, %v), want %q", got, err, tc.want)
			}
			child := resumeOrFail(t, h.host, id)
			h.submit(child, "finish report")
			h.waitRequests(2)
			child.Interrupt()
			if got, err := parent.ChildText(t.Context(), id); got != "" || !errors.Is(err, errInterrupted) {
				t.Fatalf("ChildText = (%q, %v), want no output and a child interruption", got, err)
			}
		})
	}
}

func TestWaitTurnEndDoesNotSpinOrLeakOnChildClose(t *testing.T) {
	t.Parallel()
	blocker := closeBlockingTool{started: make(chan struct{}), release: make(chan struct{})}
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{blocker}
	})
	h.model.push(calls(call{id: "b1", name: "blocker", args: `{}`}), text("unreachable"))
	child := h.start()
	h.submit(child, "hold turn")
	<-blocker.started

	waitDone := make(chan error, 1)
	go func() { waitDone <- waitTurnEnd(t.Context(), child) }()
	waitSubscribers(t, child, 1)

	closeDone := make(chan error, 1)
	go func() { closeDone <- child.Close() }()
	<-child.closing
	close(blocker.release)

	if err := <-closeDone; err != nil {
		t.Fatalf("child close = %v", err)
	}
	if err := <-waitDone; !errors.Is(err, ErrClosed) {
		t.Fatalf("waitTurnEnd after child close = %v, want ErrClosed", err)
	}
}

func TestReviewCancellationAttribution(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		makeCtx   func(t *testing.T) (context.Context, func())
		wantErr   error
		notWant   error
		timeoutIt bool
	}{
		{
			name: "user interrupt",
			makeCtx: func(t *testing.T) (context.Context, func()) {
				ctx, cancel := context.WithCancelCause(t.Context())
				return ctx, func() { cancel(errInterrupted) }
			},
			wantErr: errReviewInterrupted,
		},
		{
			name: "parent shutdown",
			makeCtx: func(t *testing.T) (context.Context, func()) {
				ctx, cancel := context.WithCancelCause(t.Context())
				return ctx, func() { cancel(ErrClosed) }
			},
			wantErr: ErrClosed,
			notWant: errReviewInterrupted,
		},
		{
			name: "deadline exceeded timeout",
			makeCtx: func(t *testing.T) (context.Context, func()) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
				return ctx, cancel
			},
			wantErr:   context.DeadlineExceeded,
			notWant:   errReviewInterrupted,
			timeoutIt: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			verifyReviewCase(t, tc.makeCtx, tc.wantErr, tc.notWant, tc.timeoutIt)
		})
	}
}

func verifyReviewCase(
	t *testing.T,
	makeCtx func(*testing.T) (context.Context, func()),
	wantErr, notWant error,
	waitForTimeout bool,
) {
	t.Helper()
	gate := make(chan struct{})
	started := make(chan struct{})
	h := newHarness(t, func(h *harness) {
		h.cfg.EditJudge = func(context.Context, string) (decide.Client, string, error) {
			return &gatedJudge{gate: gate, started: started, inner: &judgeStub{}}, "stub-judge", nil
		}
		h.cfg.Config.EditReview.Enabled = true
	})
	thread := h.start()
	ctx, cancel := makeCtx(t)
	defer cancel()
	if !waitForTimeout {
		cancel()
	}
	w := &worker{t: thread, turnID: "t1"}
	part := judgeInput{state: jsontext.Value(`{}`), questions: map[string]decide.Question{"sound": {Type: decide.TypeNoul}}}
	client, name, err := h.host.cfg.EditJudge(ctx, thread.ID())
	if err != nil {
		t.Fatalf("EditJudge: %v", err)
	}
	j := w.askPart(ctx, client, name, part)
	close(gate)
	if !errors.Is(j.err, wantErr) {
		t.Fatalf("askPart err = %v, want %v", j.err, wantErr)
	}
	if notWant != nil && errors.Is(j.err, notWant) {
		t.Fatalf("askPart err = %v, must not match %v", j.err, notWant)
	}
}

func TestReviewFailureMapsUserCancelWithDeadlineErr(t *testing.T) {
	t.Parallel()
	canceledCtx, cancel := context.WithCancelCause(t.Context())
	cancel(context.Canceled)
	got := reviewFailure(canceledCtx, context.DeadlineExceeded)
	if !errors.Is(got, errReviewInterrupted) || errors.Is(got, context.Canceled) {
		t.Fatalf("reviewFailure(canceledCtx, DeadlineExceeded) = %v, want errReviewInterrupted without raw context.Canceled", got)
	}
}
