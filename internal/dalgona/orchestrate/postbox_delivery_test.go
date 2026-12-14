package orchestrate

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestPostboxTeardownCannotOvertakeResolvedDelivery(t *testing.T) {
	for _, action := range []string{"finish", "unregister"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkResolvedDelivery(t, action)
			})
		})
	}
}

func checkResolvedDelivery(t *testing.T, action string) {
	t.Helper()
	fx := testFixture(t)
	source := fx.startChildEndpoint(t, fx.idA, "run", "source")
	target := fx.startChildEndpoint(t, fx.idA, "run", "target")
	sender := bindSender(t, fx.svc, source.ID())
	pending := routedPost{
		ctx: context.Background(), sender: source, senderID: source.ID(), senderTurn: sender.turnID, from: sender.from,
		request: PostboxRequest{OperationID: "delivery", To: "target", Text: "before teardown"},
	}
	recipient, err := fx.svc.resolvePeer(pending.ctx, pending, "target")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		if action == "finish" {
			done <- fx.svc.Transition(pending.ctx, target.ID(), StateFinished)
			return
		}
		fx.svc.Unregister(target.ID())
		done <- nil
	}()
	synctest.Wait()
	if len(done) != 0 {
		t.Error("recipient teardown returned before resolved mail entered the inbox")
	}
	if _, _, sendErr := fx.svc.send(pending, recipient); sendErr != nil {
		t.Fatal(sendErr)
	}
	if teardownErr := <-done; teardownErr != nil {
		t.Fatal(teardownErr)
	}
	requirePostboxStatus(t, fx.svc, target.ID(), PostboxStatus{Pending: 1})
}

type pausedReceive struct {
	clockReads atomic.Int32
	entered    chan struct{}
	resume     chan struct{}
}

func (p *pausedReceive) clock() time.Time {
	if p.clockReads.Add(1) == 0 {
		close(p.entered)
		<-p.resume
	}
	return time.Now()
}

func deliveryFixture(t *testing.T, pause *pausedReceive) *postFixture {
	t.Helper()
	home := t.TempDir()
	store, err := journal.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	host, err := agent.NewHost(agent.HostConfig{
		Journal: store, Clock: pause.clock,
		Config:    config.Config{Home: home, Cwd: home, Model: "openai/gpt-test", Approval: config.ApprovalAuto, Sandbox: config.SandboxConfig{Mode: config.SandboxOff}, Product: config.ProductDalgona},
		Providers: func(agent.RetryFunc) (*model.Registry, error) { return model.NewRegistry(), nil },
		Tools:     func(context.Context, string, string) ([]tool.Tool, error) { return nil, nil },
		Runner: func(_ context.Context, id, _ string) (runner.Runner, error) {
			return runner.NewLocal(filepath.Join(home, id))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	svc, err := NewPostbox(context.Background(), PostboxOptions{Host: host, Sessions: true, UserID: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	fx := &postFixture{host: host, svc: svc}
	fx.idA = fx.newThread(t)
	return fx
}

func TestPostboxConcurrentDeliveryCannotAppendAfterFinish(t *testing.T) {
	synctest.Test(t, checkConcurrentFinish)
}

func checkConcurrentFinish(t *testing.T) {
	pause := &pausedReceive{entered: make(chan struct{}), resume: make(chan struct{})}
	fx := deliveryFixture(t, pause)
	ctx := context.Background()
	target := fx.startChildEndpoint(t, fx.idA, "run", "target")
	post := func(name string) routedPost {
		source := fx.startChildEndpoint(t, fx.idA, "run", name)
		sender := bindSender(t, fx.svc, source.ID())
		return routedPost{
			ctx: ctx, sender: source, senderID: source.ID(), senderTurn: sender.turnID, from: sender.from,
			request: PostboxRequest{OperationID: name, To: "target", Text: name},
		}
	}
	first, second := post("first"), post("second")
	received := pause.post(t, fx, first)
	finished := make(chan error, 1)
	go func() { finished <- fx.svc.Transition(ctx, target.ID(), StateFinished) }()
	synctest.Wait()
	resolved := make(chan resolvedRecipient, 1)
	go func() {
		next, resolveErr := fx.svc.resolvePeer(ctx, second, "target")
		if resolveErr != nil {
			t.Error(resolveErr)
		}
		resolved <- next
	}()
	synctest.Wait()
	if len(resolved)+len(finished) != 0 {
		t.Error("second reservation or finish overtook the recipient append")
	}
	close(pause.resume)
	if err := <-received; err != nil {
		t.Fatal(err)
	}
	next := <-resolved
	synctest.Wait()
	alreadyFinished := len(finished) != 0
	_, _, sendErr := fx.svc.send(second, next)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if alreadyFinished {
		requireFinishedRejection(t, sendErr)
		requirePostboxStatus(t, fx.svc, target.ID(), PostboxStatus{Pending: 1})
	} else if sendErr != nil {
		t.Fatal(sendErr)
	}
	second.request.OperationID = "after-finish"
	_, _, err := fx.svc.deliver(second)
	requireFinishedRejection(t, err)
}

func requireFinishedRejection(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "finished") {
		t.Errorf("delivery after finish: %v", err)
	}
}

func (p *pausedReceive) post(t *testing.T, fx *postFixture, first routedPost) <-chan error {
	t.Helper()
	sender := bindSender(t, fx.svc, first.senderID)
	received := make(chan error, 1)
	const outgoingStampAndIndex = 2
	p.clockReads.Store(-outgoingStampAndIndex - 1)
	go func() {
		_, err := sender.Post(first.ctx, first.request)
		received <- err
	}()
	select {
	case <-p.entered:
	case err := <-received:
		t.Fatalf("post returned before recipient append: %v", err)
	}
	return received
}

func TestPostboxCloseCannotReleaseRecipientDuringAppend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pause := &pausedReceive{entered: make(chan struct{}), resume: make(chan struct{})}
		fx := deliveryFixture(t, pause)
		source := fx.startChildEndpoint(t, fx.idA, "run", "source")
		target := fx.startChildEndpoint(t, fx.idA, "run", "target")
		ctx := context.Background()
		received := pause.post(t, fx, routedPost{ctx: ctx, senderID: source.ID(), request: PostboxRequest{OperationID: "close", To: "target", Text: "before close"}})
		removed := make(chan struct{})
		go func() {
			fx.svc.Unregister(target.ID())
			close(removed)
		}()
		closed := make(chan error, 1)
		go func() { closed <- fx.svc.Close(ctx) }()
		synctest.Wait()
		select {
		case <-removed:
			t.Error("unregister overtook the recipient append during close")
		default:
		}
		if len(closed) != 0 || len(received) != 0 {
			t.Error("postbox returned before recipient acknowledgement")
		}
		close(pause.resume)
		<-removed
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if err := <-received; err != nil {
			t.Fatal(err)
		}
		requirePostboxStatus(t, fx.svc, target.ID(), PostboxStatus{Pending: 1})
	})
}
