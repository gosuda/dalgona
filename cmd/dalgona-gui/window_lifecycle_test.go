//go:build gui

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type recordingPort struct {
	mu    sync.Mutex
	calls []string
}

func (p *recordingPort) record(call string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, call)
}

func (p *recordingPort) recorded() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

func (p *recordingPort) Endpoints() []client.EndpointStatus { return nil }

func (p *recordingPort) Connect(client.EndpointID) error { return nil }

func (p *recordingPort) Disconnect(endpoint client.EndpointID) error {
	p.record("disconnect " + string(endpoint))
	return nil
}

func (p *recordingPort) Attach(client.EndpointID) (func(), error) { return func() {}, nil }

func (p *recordingPort) Call(_ context.Context, _ client.Link, method string, _, _ any) error {
	p.record(method)
	return nil
}

func (p *recordingPort) CallOperation(_ context.Context, _ client.Link, op rpc.Operation, _, _ any) error {
	p.record(fmt.Sprint(op))
	return nil
}

func (p *recordingPort) Respond(_ context.Context, _ client.Link, requestID string, _ any) error {
	p.record("respond " + requestID)
	return nil
}

type lifecycleApp struct {
	*application
	port    *recordingPort
	changed chan struct{}
	probes  int
}

func runLifecycleApp(t *testing.T) *lifecycleApp {
	t.Helper()
	l := &lifecycleApp{port: &recordingPort{}, changed: make(chan struct{}, 1)}
	owner := state.New(func() {
		select {
		case l.changed <- struct{}{}:
		default:
		}
	}, t.TempDir())
	l.application = &application{open: map[state.WindowID]*window{}, presence: map[state.WindowID]presence{}, owner: owner}
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = owner.Run(ctx, l.port)
	}()
	t.Cleanup(func() {
		stop()
		<-stopped
	})
	return l
}

func (l *lifecycleApp) settled(t *testing.T) map[state.WindowID][]state.ThreadKey {
	t.Helper()
	l.probes++
	probe := state.WindowID(fmt.Sprintf("probe-%d", l.probes))
	l.owner.Submit(state.OpenView{Window: probe, Thread: state.ThreadKey{Endpoint: "probe", Thread: string(probe)}})
	for {
		windows := map[state.WindowID][]state.ThreadKey{}
		seen := false
		for _, wv := range l.view().Windows() {
			if wv.ID == probe {
				seen = true
			}
			if !strings.HasPrefix(string(wv.ID), "probe-") {
				windows[wv.ID] = slices.Clone(wv.Threads)
			}
		}
		if seen {
			return windows
		}
		select {
		case <-l.changed:
		case <-t.Context().Done():
			t.Fatal("the state owner never applied the submitted intents")
		}
	}
}

func (l *lifecycleApp) show(id state.WindowID, threads ...state.ThreadKey) *window {
	for _, key := range threads {
		l.owner.Submit(state.OpenView{Window: id, Thread: key})
	}
	win := &window{id: id, cancel: func() {}}
	l.open[id] = win
	return win
}

func labThread(id string) state.ThreadKey { return state.ThreadKey{Endpoint: "lab", Thread: id} }

func TestClosingAWindowForgetsItUnlessItIsTheFinalWindow(t *testing.T) {
	l := runLifecycleApp(t)
	first := l.show("window-1", labThread("t-1"))
	second := l.show("window-2", labThread("t-2"))
	both := map[state.WindowID][]state.ThreadKey{"window-1": {labThread("t-1")}, "window-2": {labThread("t-2")}}
	if got := l.settled(t); fmt.Sprint(got) != fmt.Sprint(both) {
		t.Fatalf("open windows %v, want %v", got, both)
	}

	cancelled := false
	second.cancel = func() { cancelled = true }
	l.closed(second, nil)
	if !cancelled {
		t.Fatal("closing a window did not cancel its pending operations")
	}
	onlyFirst := map[state.WindowID][]state.ThreadKey{"window-1": {labThread("t-1")}}
	if got := l.settled(t); fmt.Sprint(got) != fmt.Sprint(onlyFirst) {
		t.Fatalf("windows after closing one of two: %v, want %v", got, onlyFirst)
	}

	l.closed(first, nil)
	if got := l.settled(t); fmt.Sprint(got) != fmt.Sprint(onlyFirst) {
		t.Fatalf("windows after closing the final window: %v, want %v so the next start restores its thread", got, onlyFirst)
	}
	for _, call := range l.port.recorded() {
		if call == "turn/interrupt" || strings.HasPrefix(call, "disconnect ") {
			t.Fatalf("closing the final window sent %q; it must not interrupt a turn or leave the daemon", call)
		}
	}
}

func TestFinalWindowErrorIsTheApplicationFailure(t *testing.T) {
	l := runLifecycleApp(t)
	first := l.show("window-1")
	second := l.show("window-2")
	l.closed(second, fmt.Errorf("lost the display"))
	if l.failure != nil {
		t.Fatalf("an error of a window that was not final became the application failure: %v", l.failure)
	}
	failure := fmt.Errorf("lost the renderer")
	l.closed(first, failure)
	if !errors.Is(l.failure, failure) {
		t.Fatalf("application failure %v, want the error of the final window", l.failure)
	}
}

func TestAdoptKeepsOnlyTheLastThreadOfASavedWindow(t *testing.T) {
	l := runLifecycleApp(t)
	saved := []state.ThreadKey{labThread("t-1"), labThread("t-2"), labThread("t-3")}
	l.show("window-1", saved...)
	l.show("window-2", labThread("t-2"))
	l.settled(t)
	var restored state.WindowView
	for _, wv := range l.view().Windows() {
		if wv.ID == "window-1" {
			restored = wv
		}
	}
	if !slices.Equal(restored.Threads, saved) {
		t.Fatalf("saved threads %v, want %v", restored.Threads, saved)
	}
	if got := l.adopt(restored); got != labThread("t-3") {
		t.Fatalf("adopted thread %v, want the last saved thread t-3", got)
	}
	want := map[state.WindowID][]state.ThreadKey{"window-1": {labThread("t-3")}, "window-2": {labThread("t-2")}}
	if got := l.settled(t); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("windows after restore: %v, want %v", got, want)
	}
}
