//go:build gui

package main

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"gioui.org/app"

	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const flushTag = "flush"

var (
	shownFirst  = state.ThreadKey{Endpoint: "lab", Thread: "t-first"}
	shownSecond = state.ThreadKey{Endpoint: "lab", Thread: "t-second"}
	shownNo     = state.ThreadKey{Endpoint: "lab", Thread: "t-elsewhere"}
)

type activationRig struct {
	t       *testing.T
	app     *application
	tags    chan string
	mu      sync.Mutex
	intents map[state.WindowID][]state.Intent
}

func newActivationRig(t *testing.T) *activationRig {
	t.Helper()
	r := &activationRig{
		t: t, tags: make(chan string), intents: map[state.WindowID][]state.Intent{},
		app: &application{open: map[state.WindowID]*window{}, presence: map[state.WindowID]presence{}},
	}
	r.window("window-1", shownFirst, false)
	r.window("window-2", shownSecond, true)
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go r.app.routeActivations(ctx, r.tags)
	return r
}

func (r *activationRig) window(id state.WindowID, showing state.ThreadKey, focused bool) {
	win := &window{
		app: r.app, id: id, w: new(app.Window), focused: focused, activations: make(chan state.ThreadKey, activationQueue),
		frame: shell.New(shell.Config{Window: id, Submit: func(i state.Intent) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.intents[id] = append(r.intents[id], i)
		}}),
	}
	win.frame.Adopt(showing)
	r.app.open[id] = win
	r.app.observe(win)
}

func (r *activationRig) deliver(tags ...string) {
	r.t.Helper()
	for _, tag := range append(tags, flushTag) {
		select {
		case r.tags <- tag:
		case <-time.After(5 * time.Second):
			r.t.Fatalf("the activation router stopped reading before tag %q", tag)
		}
	}
}

func (r *activationRig) queued(id state.WindowID) []state.ThreadKey {
	win := r.app.open[id]
	var out []state.ThreadKey
	for range len(win.activations) {
		key := <-win.activations
		out = append(out, key)
		win.activations <- key
	}
	return out
}

func (r *activationRig) submitted(id state.WindowID) []state.Intent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.intents[id])
}

func (r *activationRig) wantQueues(first, second []state.ThreadKey) {
	r.t.Helper()
	if got := r.queued("window-1"); !slices.Equal(got, first) {
		r.t.Fatalf("window-1 received %v, want %v", got, first)
	}
	if got := r.queued("window-2"); !slices.Equal(got, second) {
		r.t.Fatalf("window-2 received %v, want %v", got, second)
	}
}

func TestNotificationActivationChoosesTheWindowAlreadyShowingTheThread(t *testing.T) {
	r := newActivationRig(t)
	r.deliver("lab\x1ft-first")
	r.wantQueues([]state.ThreadKey{shownFirst}, nil)
	r.app.open["window-1"].drainActivations()
	if got := r.app.open["window-1"].frame.Open(); got != shownFirst {
		t.Fatalf("window-1 shows %v after activation, want %v", got, shownFirst)
	}
	if first, second := r.submitted("window-1"), r.submitted("window-2"); len(first) != 0 || len(second) != 0 {
		t.Fatalf("activating a thread that is already on screen submitted %v and %v, want nothing", first, second)
	}
}

func TestNotificationActivationOpensAnUnshownThreadInTheRecentWindowOnly(t *testing.T) {
	r := newActivationRig(t)
	r.deliver("lab\x1ft-elsewhere")
	r.wantQueues(nil, []state.ThreadKey{shownNo})
	r.app.open["window-1"].drainActivations()
	r.app.open["window-2"].drainActivations()
	if got := r.app.open["window-2"].frame.Open(); got != shownNo {
		t.Fatalf("the recent window shows %v, want %v", got, shownNo)
	}
	if got := r.app.open["window-1"].frame.Open(); got != shownFirst {
		t.Fatalf("the other window moved to %v", got)
	}
	want := []state.Intent{
		state.OpenView{Window: "window-2", Thread: shownNo},
		state.CloseView{Window: "window-2", Thread: shownSecond},
	}
	if got := r.submitted("window-2"); !slices.Equal(got, want) {
		t.Fatalf("activation submitted %v, want only the view change %v", got, want)
	}
	if got := r.submitted("window-1"); len(got) != 0 {
		t.Fatalf("the other window submitted %v", got)
	}
}

func TestNotificationActivationFallsBackToTheFirstWindowWhenTheRecentOneClosed(t *testing.T) {
	r := newActivationRig(t)
	delete(r.app.open, "window-2")
	delete(r.app.presence, "window-2")
	r.deliver("lab\x1ft-elsewhere")
	if got := r.queued("window-1"); !slices.Equal(got, []state.ThreadKey{shownNo}) {
		t.Fatalf("window-1 received %v, want %v", got, shownNo)
	}
}

func TestMalformedNotificationTagsReachNoWindow(t *testing.T) {
	r := newActivationRig(t)
	r.deliver("", "lab", "lab\x1f", "\x1ft-first", "lab t-first")
	r.wantQueues(nil, nil)
	if first, second := r.submitted("window-1"), r.submitted("window-2"); len(first) != 0 || len(second) != 0 {
		t.Fatalf("malformed tags submitted %v and %v", first, second)
	}
}

func TestActivationsBeyondTheWindowQueueAreDroppedWithoutBlocking(t *testing.T) {
	r := newActivationRig(t)
	r.deliver("lab\x1fa", "lab\x1fb", "lab\x1fc", "lab\x1fd", "lab\x1fe")
	want := []state.ThreadKey{
		{Endpoint: "lab", Thread: "a"},
		{Endpoint: "lab", Thread: "b"},
		{Endpoint: "lab", Thread: "c"},
		{Endpoint: "lab", Thread: "d"},
	}
	r.wantQueues(nil, want)
}
