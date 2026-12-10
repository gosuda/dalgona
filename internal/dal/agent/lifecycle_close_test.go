package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type closeBlockingTool struct {
	started chan struct{}
	release chan struct{}
}

func (b closeBlockingTool) Spec() tool.Spec {
	return tool.Spec{Name: "blocker", Description: "blocks until closed", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (b closeBlockingTool) Class() tool.Class { return tool.ClassRead }

func (b closeBlockingTool) Run(ctx context.Context, _ tool.Call, _ tool.Env) (tool.Result, error) {
	close(b.started)
	<-ctx.Done()
	<-b.release
	return tool.Result{Output: []byte("settled-after-cancel"), OK: true}, nil
}

func TestHostCloseFailsFastAfterClose(t *testing.T) {
	t.Parallel()
	var runnerCalls sync.Mutex
	openedRunner := 0
	h := newHarness(t, func(h *harness) {
		h.cfg.Runner = func(_ context.Context, id, _ string) (runner.Runner, error) {
			runnerCalls.Lock()
			openedRunner++
			runnerCalls.Unlock()
			return runner.NewLocal(filepath.Join(h.home, "sessions", id, "runs"))
		}
	})
	thread := h.start()
	if got := len(h.host.Threads()); got != 1 {
		t.Fatalf("threads before close = %d, want 1", got)
	}
	if err := h.host.Close(); err != nil {
		t.Fatalf("host close: %v", err)
	}
	if err := h.host.Close(); err != nil {
		t.Fatalf("second host close: %v", err)
	}
	runnerCalls.Lock()
	callsAtClose := openedRunner
	runnerCalls.Unlock()

	assertClosed := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("%s after close = %v, want ErrClosed", name, err)
		}
	}
	_, startErr := h.host.Start(t.Context(), ThreadSpec{})
	assertClosed("start", startErr)
	_, resumeErr := h.host.Resume(t.Context(), thread.ID())
	assertClosed("resume", resumeErr)
	_, resumeWithErr := h.host.ResumeWith(t.Context(), thread.ID(), Overrides{})
	assertClosed("resumeWith", resumeWithErr)
	assertClosed("recover", h.host.Recover(t.Context()))
	_, forkErr := thread.Fork(t.Context(), "")
	assertClosed("fork", forkErr)

	runnerCalls.Lock()
	defer runnerCalls.Unlock()
	if openedRunner != callsAtClose {
		t.Fatalf("opened runners after close = %d, want %d", openedRunner, callsAtClose)
	}
}

func TestHostCloseWaitsForConcurrentStart(t *testing.T) {
	t.Parallel()
	inPrepare := make(chan struct{})
	releasePrepare := make(chan struct{})
	var gateOnce sync.Once
	h := newHarness(t, func(h *harness) {
		h.cfg.Runner = func(_ context.Context, id, _ string) (runner.Runner, error) {
			gateOnce.Do(func() {
				close(inPrepare)
				<-releasePrepare
			})
			return runner.NewLocal(filepath.Join(h.home, "sessions", id, "runs"))
		}
	})
	startDone := make(chan error, 1)
	go func() {
		_, err := h.host.Start(context.Background(), ThreadSpec{})
		startDone <- err
	}()
	<-inPrepare
	closeDone := make(chan error, 2)
	for range 2 {
		go func() { closeDone <- h.host.Close() }()
	}
	select {
	case err := <-closeDone:
		t.Fatalf("close returned %v while open was still in prepare", err)
	default:
	}
	close(releasePrepare)
	if err := <-startDone; err != nil && !errors.Is(err, ErrClosed) {
		t.Fatalf("start during close = %v, want nil or ErrClosed", err)
	}
	for range 2 {
		if err := <-closeDone; err != nil {
			t.Fatalf("concurrent close = %v", err)
		}
	}
	h.host.hostStateMu.Lock()
	remaining := len(h.host.threads)
	h.host.hostStateMu.Unlock()
	if remaining != 0 {
		t.Fatalf("open threads remaining after close = %d, want 0", remaining)
	}
}

func TestHostStartCloseDuringRunnerReturnsErrClosed(t *testing.T) {
	t.Parallel()
	inPrepare := make(chan struct{})
	h := newHarness(t, func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, _, _ string) (runner.Runner, error) {
			close(inPrepare)
			<-ctx.Done()
			return nil, ctx.Err()
		}
	})
	startErr := make(chan error, 1)
	go func() {
		_, err := h.host.Start(context.Background(), ThreadSpec{})
		startErr <- err
	}()
	<-inPrepare
	closeDone := make(chan error, 1)
	go func() { closeDone <- h.host.Close() }()
	if err := <-startErr; !errors.Is(err, ErrClosed) {
		t.Fatalf("Start during close = %v, want ErrClosed", err)
	}
	assertCloseDone(t, h.host, closeDone)
}

func TestHostResumeCloseDuringRunnerReturnsErrClosed(t *testing.T) {
	t.Parallel()
	inPrepare := make(chan struct{})
	var mu sync.Mutex
	blockResume := false
	h := newHarness(t, func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, _ string) (runner.Runner, error) {
			mu.Lock()
			block := blockResume
			mu.Unlock()
			if !block {
				return runner.NewLocal(filepath.Join(h.home, "sessions", id, "runs"))
			}
			close(inPrepare)
			<-ctx.Done()
			return nil, ctx.Err()
		}
	})
	thread := h.start()
	if err := thread.Close(); err != nil {
		t.Fatalf("close thread before resume: %v", err)
	}
	mu.Lock()
	blockResume = true
	mu.Unlock()
	resumeErr := make(chan error, 1)
	go func() {
		_, err := h.host.ResumeWith(context.Background(), thread.ID(), Overrides{})
		resumeErr <- err
	}()
	<-inPrepare
	closeDone := make(chan error, 1)
	go func() { closeDone <- h.host.Close() }()
	if err := <-resumeErr; !errors.Is(err, ErrClosed) {
		t.Fatalf("ResumeWith during close = %v, want ErrClosed", err)
	}
	assertCloseDone(t, h.host, closeDone)
}

func TestHostCloseOpenCtxPreservesErrClosed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	if !h.host.beginOpen() {
		t.Fatal("beginOpen returned false before Close")
	}
	releaseOpen := sync.OnceFunc(h.host.endOpen)
	t.Cleanup(releaseOpen)

	openCtx, stop := h.host.withClosing(context.Background())
	defer stop()

	closeDone := make(chan error, 1)
	go func() { closeDone <- h.host.Close() }()
	<-openCtx.Done()

	if _, err := thread.appendEvents(openCtx, event.ThreadNamed{Name: "during-close"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("appendEvents during close = %v, want ErrClosed", err)
	}
	assertAskCancelPreservesErrClosed(t, openCtx, thread)
	for range 32 {
		if err := h.host.waitThreadClosed(openCtx, thread); !errors.Is(err, ErrClosed) {
			t.Fatalf("waitThreadClosed during close = %v, want ErrClosed", err)
		}
	}

	releaseOpen()
	assertCloseDone(t, h.host, closeDone)
}

func assertAskCancelPreservesErrClosed(t *testing.T, ctx context.Context, thread *Thread) {
	t.Helper()
	releaseAsk := make(chan struct{})
	defer close(releaseAsk)
	_, err := ask(ctx, thread, func(*actor) struct{} {
		<-releaseAsk
		return struct{}{}
	})
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("ask during close = %v, want ErrClosed", err)
	}
}

func TestThreadCloseDrainsWorkersAndCommitsTerminalEvents(t *testing.T) {
	t.Parallel()
	blocker := closeBlockingTool{started: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	releaseBlocker := func() { releaseOnce.Do(func() { close(blocker.release) }) }
	t.Cleanup(releaseBlocker)
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{blocker}
	})
	h.model.push(calls(call{id: "b1", name: "blocker", args: `{}`}), text("unreachable"))
	thread := h.start()
	h.submit(thread, "block")
	<-blocker.started

	closeDone := make(chan error, 1)
	go func() { closeDone <- thread.Close() }()
	<-thread.closing

	assertRejectedDuringClose(t, thread)
	reopened, reopenErr := startResumeWhileClosing(t, h.host, thread.ID())

	releaseBlocker()
	if err := <-closeDone; err != nil {
		t.Fatalf("thread close = %v", err)
	}
	if err := <-reopenErr; err != nil {
		t.Fatalf("resume after close finished = %v", err)
	}
	if next := <-reopened; next == thread {
		t.Fatal("ResumeWith returned the closing Thread instance instead of reopening")
	} else if err := next.Close(); err != nil {
		t.Fatalf("reopened close = %v", err)
	}
	verifySettledCloseEvents(t, h.events(thread.ID()))
}

func assertRejectedDuringClose(t *testing.T, thread *Thread) {
	t.Helper()
	if err := thread.Submit(t.Context(), Input{Text: "after closing"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("submit while closing = %v, want ErrClosed", err)
	}
	if err := thread.Compact(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatalf("compact while closing = %v, want ErrClosed", err)
	}
	if _, err := thread.SubscribeSeeded(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatalf("subscribeSeeded while closing = %v, want ErrClosed", err)
	}
}

func startResumeWhileClosing(t *testing.T, host *Host, id string) (<-chan *Thread, <-chan error) {
	t.Helper()
	reopened := make(chan *Thread, 1)
	errCh := make(chan error, 1)
	go func() {
		next, err := host.ResumeWith(t.Context(), id, Overrides{})
		errCh <- err
		reopened <- next
	}()
	return reopened, errCh
}

func verifySettledCloseEvents(t *testing.T, events []event.Seqd) {
	t.Helper()
	var completedTool bool
	var turnDone *event.TurnCompleted
	for _, item := range events {
		switch value := item.Event.(type) {
		case event.ToolCompleted:
			if value.CallID == "b1" && value.Output == "settled-after-cancel" {
				completedTool = true
			}
		case event.TurnCompleted:
			copied := value
			turnDone = &copied
		}
	}
	if !completedTool {
		t.Fatalf("missing ToolCompleted for b1 after Thread.Close drain; events = %+v", events)
	}
	if turnDone == nil || turnDone.Status != statusInterrupted {
		t.Fatalf("turnDone = %+v, want status interrupted committed before Close returns", turnDone)
	}
}

func TestActorSettleDeterministicOrder(t *testing.T) {
	t.Parallel()
	for range 8 {
		h := newHarness(t)
		thread := h.start()
		if err := thread.Append(t.Context(),
			event.TurnStarted{TurnID: "turn-1"},
			event.UserMessage{ItemID: "u1", TurnID: "turn-1", Kind: "prompt", Text: "go"},
			event.AssistantMessage{ItemID: "m1", TurnID: "turn-1", ToolCalls: []event.ToolCall{
				{ID: "p-z", Name: "read", Args: jsontext.Value(`{}`)},
				{ID: "p-a", Name: "read", Args: jsontext.Value(`{}`)},
				{ID: "i-z", Name: "read", Args: jsontext.Value(`{}`)},
				{ID: "i-a", Name: "read", Args: jsontext.Value(`{}`)},
			}, StopReason: "tool_calls"},
			event.ApprovalRequested{RequestID: "req-z", CallID: "p-z", Summary: "z"},
			event.ApprovalRequested{RequestID: "req-a", CallID: "p-a", Summary: "a"},
			event.ToolStarted{CallID: "i-z", TurnID: "turn-1", Tool: "read", Args: jsontext.Value(`{}`), Class: "read"},
			event.ToolStarted{CallID: "i-a", TurnID: "turn-1", Tool: "read", Args: jsontext.Value(`{}`), Class: "read"},
		); err != nil {
			t.Fatalf("append seed: %v", err)
		}
		_, err := ask(t.Context(), thread, func(a *actor) bool {
			return a.settleTurn("turn-1", outcome{status: statusInterrupted}, a.head())
		})
		if err != nil {
			t.Fatalf("settleTurn: %v", err)
		}
		got := settledSequence(h.events(thread.ID()))
		want := []string{
			"resolved:req-a", "resolved:req-z",
			"completed:i-a", "completed:i-z",
			"completed:p-a", "completed:p-z",
			"turn:interrupted",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("settled sequence = %v, want %v", got, want)
		}
	}
}

func settledSequence(events []event.Seqd) []string {
	var got []string
	for _, item := range events {
		switch value := item.Event.(type) {
		case event.ApprovalResolved:
			got = append(got, "resolved:"+value.RequestID)
		case event.ToolCompleted:
			got = append(got, "completed:"+value.CallID)
		case event.TurnCompleted:
			got = append(got, "turn:"+value.Status)
		}
	}
	return got
}

func TestExternalRecoverCancelSettlesInterrupted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	thread := h.start()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	thread.ext = matchFailExt{cancel: cancel}
	if err := thread.Append(t.Context(),
		event.TurnStarted{TurnID: "turn-ext"},
		event.UserMessage{ItemID: "u1", TurnID: "turn-ext", Kind: "prompt", Text: "run"},
	); err != nil {
		t.Fatalf("append seed: %v", err)
	}
	w := &worker{t: thread, turnID: "turn-ext", recovering: true}
	if !w.recoverExternalTurn(ctx) {
		t.Fatal("recoverExternalTurn returned false, want true")
	}
	var turnDone *event.TurnCompleted
	for _, item := range h.events(thread.ID()) {
		if value, ok := item.Event.(event.TurnCompleted); ok && value.TurnID == "turn-ext" {
			copied := value
			turnDone = &copied
		}
	}
	if turnDone == nil || turnDone.Status != statusInterrupted {
		t.Fatalf("turnDone = %+v, want status interrupted", turnDone)
	}
}

func TestApproveInBandCommitsCancelOnCancelledCtx(t *testing.T) {
	t.Parallel()
	h, thread, w := inBandHarness(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	p := &prepared{call: event.ToolCall{ID: "c1", Name: "durable", Args: jsontext.Value(`{}`)}, class: tool.ClassRemote}
	if err := w.journalCover(ctx, p.call); err != nil {
		t.Fatalf("journalCover: %v", err)
	}
	w.inBand.begin(1)
	w.settings.Approval = config.ApprovalAsk
	sub := thread.Subscribe()
	defer thread.Unsubscribe(sub)
	done := make(chan verdict, 1)
	errCh := make(chan error, 1)
	go func() {
		v, err := w.approveInBand(ctx, p, gateCall{call: p.call, class: tool.ClassRemote}, "req-cancel")
		done <- v
		errCh <- err
	}()
	waitApprovalAndCancel(sub, func() { cancel(errInterrupted) })
	if err := <-errCh; err != nil {
		t.Fatalf("approveInBand error = %v", err)
	}
	if got := <-done; got.decision != "cancel" {
		t.Fatalf("verdict decision = %q, want cancel", got.decision)
	}
	assertApprovalResolved(t, h.events(thread.ID()), "req-cancel", "cancel")
}

func waitApprovalAndCancel(sub <-chan Update, cancel func()) {
	for item := range sub {
		if item.Kind == UpdateApproval && !item.Approval.Resolved {
			cancel()
			return
		}
	}
}

func assertApprovalResolved(t *testing.T, events []event.Seqd, requestID, decision string) {
	t.Helper()
	for _, item := range events {
		if value, ok := item.Event.(event.ApprovalResolved); ok && value.RequestID == requestID && value.Decision == decision {
			return
		}
	}
	t.Fatalf("missing ApprovalResolved(%s, %s)", requestID, decision)
}

type matchFailExt struct {
	baseExtension
	cancel context.CancelFunc
}

func (m matchFailExt) MatchExternalTurn(context.Context, string) (bool, error) {
	m.cancel()
	return false, context.Canceled
}

func (matchFailExt) ResumeExternalTurn(context.Context) error {
	return errors.New("unused")
}

type ctxBlockingTool struct {
	started chan struct{}
	release chan struct{}
}

func (b ctxBlockingTool) Spec() tool.Spec {
	return tool.Spec{Name: "ctxblocker", Description: "blocks until ctx done", Schema: jsontext.Value(`{"type":"object"}`)}
}

func (ctxBlockingTool) Class() tool.Class { return tool.ClassRead }

func (b ctxBlockingTool) Run(ctx context.Context, _ tool.Call, _ tool.Env) (tool.Result, error) {
	b.started <- struct{}{}
	<-ctx.Done()
	if b.release != nil {
		<-b.release
	}
	return tool.Result{}, context.Cause(ctx)
}

func TestHostCloseDuringChildSpawnRunnerWait(t *testing.T) {
	t.Parallel()
	childRunnerStarted := make(chan struct{})
	var rootMu sync.Mutex
	rootID := ""
	var once sync.Once
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, _ string) (runner.Runner, error) {
			rootMu.Lock()
			parent := rootID
			rootMu.Unlock()
			if parent != "" && id != parent {
				once.Do(func() { close(childRunnerStarted) })
				<-ctx.Done()
				return nil, context.Cause(ctx)
			}
			return runner.NewLocal(filepath.Join(h.home, "sessions", id, "runs"))
		}
	})
	root := h.start()
	rootMu.Lock()
	rootID = root.ID()
	rootMu.Unlock()
	h.model.push(calls(call{id: "t1", name: "task", args: `{"prompt":"spawn child"}`}), text("unreachable"))
	h.submit(root, "spawn")
	<-childRunnerStarted
	assertHostCloseCompletesPromptly(t, h.host)
}

func TestHostCloseDuringRecoveringSlotWait(t *testing.T) {
	t.Parallel()
	blocker := ctxBlockingTool{started: make(chan struct{}, maxChildren), release: make(chan struct{})}
	var releaseOnce sync.Once
	releaseBlocker := func() { releaseOnce.Do(func() { close(blocker.release) }) }
	t.Cleanup(releaseBlocker)
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.extraTools = []tool.Tool{blocker}
		h.model.route = routeSlotBlocker(maxChildren)
	})
	parent := h.start()
	seedRecoveringChild(t, h, "rec-child", parent.ID())
	h.submit(parent, "fill slots")
	for range maxChildren {
		<-blocker.started
	}
	resumeErr := make(chan error, 1)
	go func() {
		_, err := h.host.ResumeWith(context.Background(), "rec-child", Overrides{})
		resumeErr <- err
	}()
	waitAdmitOccupied(t, parent.slots())
	closeDone := make(chan error, 1)
	go func() { closeDone <- h.host.Close() }()
	select {
	case err := <-resumeErr:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("ResumeWith during Host.Close = %v, want ErrClosed", err)
		}
	case <-time.After(10 * time.Second):
		releaseBlocker()
		t.Fatal("ResumeWith blocked in slot wait after Host.Close started")
	}
	releaseBlocker()
	assertCloseDone(t, h.host, closeDone)
}

func routeSlotBlocker(n int) func([]byte) (response, bool) {
	taskCalls := make([]call, 0, n)
	for i := range n {
		taskCalls = append(taskCalls, call{id: fmt.Sprintf("t-%d", i), name: "task", args: `{"prompt":"hold slot"}`})
	}
	return func(raw []byte) (response, bool) {
		if strings.Contains(string(raw), "hold slot") {
			return calls(call{id: "hold-1", name: "ctxblocker", args: `{}`}), true
		}
		return calls(taskCalls...), true
	}
}

func seedRecoveringChild(t *testing.T, h *harness, childID, parentID string) {
	t.Helper()
	events := []event.Event{
		event.SessionCreated{ID: childID, Parent: parentID, Cwd: h.cwd, Model: h.cfg.Config.Model, Approval: string(config.ApprovalYolo), Sandbox: "off", Runner: "local"},
		event.TurnStarted{TurnID: "t-rec"},
		event.UserMessage{ItemID: "u-rec", TurnID: "t-rec", Kind: "prompt", Text: "resume"},
	}
	raws := make([][]byte, 0, len(events))
	for _, ev := range events {
		raw, err := event.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		raws = append(raws, raw)
	}
	if _, err := h.journal.Append(t.Context(), childID, raws...); err != nil {
		t.Fatal(err)
	}
}

func waitAdmitOccupied(t *testing.T, slots *slotGroup) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(slots.admit) == 1 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("ResumeWith never entered slotGroup.take")
}

func assertHostCloseCompletesPromptly(t *testing.T, host *Host) {
	t.Helper()
	closeDone := make(chan error, 1)
	go func() { closeDone <- host.Close() }()
	assertCloseDone(t, host, closeDone)
}

func assertCloseDone(t *testing.T, host *Host, closeDone <-chan error) {
	t.Helper()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Host.Close = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Host.Close deadlocked")
	}
	host.hostStateMu.Lock()
	remaining := len(host.threads)
	host.hostStateMu.Unlock()
	if remaining != 0 {
		t.Fatalf("remaining threads = %d, want 0", remaining)
	}
}
