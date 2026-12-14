package herdr

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
)

const paneQueueSize = 64

type statusKey struct {
	endpoint string
	threadID string
}

type childPane struct {
	id  string
	cwd string
}

type worker struct {
	reporter *reporter
	limit    time.Duration
	stop     context.CancelFunc
	wake     chan struct{}
	done     chan struct{}
	mu       sync.Mutex
	closed   bool
	last     app.Status
	pending  map[statusKey]app.Status
	order    []statusKey
	panes    []childPane
}

func newWorker(r *reporter, limit time.Duration) *worker {
	return &worker{
		reporter: r, limit: limit,
		wake: make(chan struct{}, 1), done: make(chan struct{}), pending: make(map[statusKey]app.Status),
	}
}

func startWorker(ctx context.Context, r *reporter, limit time.Duration) *worker {
	w := newWorker(r, limit)
	work, stop := context.WithCancel(context.WithoutCancel(ctx))
	w.stop = stop
	go w.run(work)
	return w
}

func (w *worker) attach(opts app.TUIOptions, panes bool) app.TUIOptions {
	opts.OnStatus = thenStatus(opts.OnStatus, w.status)
	if panes {
		opts.OnChildSpawned = thenChild(opts.OnChildSpawned, w.childSpawned)
	}
	return opts
}

func thenStatus(first, next func(app.Status)) func(app.Status) {
	if first == nil {
		return next
	}
	return func(status app.Status) {
		first(status)
		next(status)
	}
}

func thenChild(first, next func(childID, cwd string)) func(childID, cwd string) {
	if first == nil {
		return next
	}
	return func(childID, cwd string) {
		first(childID, cwd)
		next(childID, cwd)
	}
}

func (w *worker) status(status app.Status) {
	if status.ThreadID == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	sameThread := status.Endpoint == w.last.Endpoint && status.ThreadID == w.last.ThreadID
	if w.closed || (sameThread && (status.Seq < w.last.Seq || status == w.last)) {
		return
	}
	w.last = status
	key := statusKey{endpoint: status.Endpoint, threadID: status.ThreadID}
	if pos := slices.Index(w.order, key); pos >= 0 {
		w.order = slices.Delete(w.order, pos, pos+1)
	}
	w.order = append(w.order, key)
	w.pending[key] = status
	w.signal()
}

func (w *worker) childSpawned(childID, cwd string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || len(w.panes) >= paneQueueSize {
		return
	}
	w.panes = append(w.panes, childPane{id: childID, cwd: cwd})
	w.signal()
}

func (w *worker) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *worker) run(ctx context.Context) {
	defer close(w.done)
	for range w.wake {
		statuses, panes := w.take()
		for _, status := range statuses {
			w.bounded(ctx, func(call context.Context) { w.reporter.report(call, status) })
		}
		for _, pane := range panes {
			w.bounded(ctx, func(call context.Context) { w.reporter.subagentPane(call, pane.id, pane.cwd) })
		}
	}
}

func (w *worker) bounded(ctx context.Context, do func(context.Context)) {
	if ctx.Err() != nil {
		return
	}
	call, cancel := context.WithTimeout(ctx, w.limit)
	defer cancel()
	do(call)
}

func (w *worker) take() ([]app.Status, []childPane) {
	w.mu.Lock()
	defer w.mu.Unlock()
	statuses := make([]app.Status, 0, len(w.order))
	for _, key := range w.order {
		statuses = append(statuses, w.pending[key])
	}
	clear(w.pending)
	panes := w.panes
	w.order, w.panes = nil, nil
	return statuses, panes
}

func (w *worker) close(base context.Context) {
	w.mu.Lock()
	w.closed = true
	close(w.wake)
	w.mu.Unlock()
	drain := time.NewTimer(w.limit)
	defer drain.Stop()
	select {
	case <-w.done:
	case <-drain.C:
		w.reporter.fail(errors.New("herdr: pending reports did not finish before exit"))
		w.stop()
		<-w.done
	}
	w.stop()
	ctx, cancel := context.WithTimeout(base, w.limit)
	defer cancel()
	w.reporter.release(ctx)
}
