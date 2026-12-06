package rpcserver

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type servedThread struct {
	client *wireClient
	thread *agent.Thread
	server *server
	watch  *watch
}

func serveThread(t *testing.T, r *rig) servedThread {
	t.Helper()
	var served atomic.Pointer[server]
	c := r.connectWith(ServeOptions{Extensions: map[string]Extension{
		"test/server": func(ctx context.Context, _ jsontext.Value) (jsontext.Value, error) {
			s, _ := ctx.Value(serverKey{}).(*server)
			served.Store(s)
			return nil, invalidRequest("captured")
		},
	}})
	threadID := startThread(t, r, c, nil)
	c.fails("test/server", map[string]any{}, -32600, "captured")
	s := served.Load()
	s.mu.Lock()
	w := s.watches[threadID]
	s.mu.Unlock()
	thread, err := r.host.Resume(t.Context(), threadID)
	if err != nil || w == nil {
		t.Fatalf("thread %s: watch %v, resume error %v", threadID, w, err)
	}
	return servedThread{client: c, thread: thread, server: s, watch: w}
}

func burstOfEvents(count int) ([]event.Event, []string) {
	var names []string
	events := make([]event.Event, 0, count)
	var generation uint64
	for i := range count {
		if i%50 != 0 {
			generation++
			events = append(events, event.MemoryUpdated{Generation: generation, Content: "filler"})
			continue
		}
		name := fmt.Sprintf("burst-%04d", i)
		names = append(names, name)
		events = append(events, event.ThreadNamed{Name: name})
	}
	return events, names
}

func (st servedThread) overflow(t *testing.T, events []event.Event) {
	t.Helper()
	st.watch.apply.Lock()
	defer st.watch.apply.Unlock()
	err := st.thread.Append(t.Context(), events...)
	status, statusErr := st.thread.Status()
	if err != nil || statusErr != nil || status.Subscribers != 0 {
		t.Fatalf("after %d events at a stalled window: append %v, status %v, %d subscribers, want the slow subscription closed", len(events), err, statusErr, status.Subscribers)
	}
}

func (st servedThread) appendTail(t *testing.T, limit int, stop <-chan struct{}) <-chan int {
	t.Helper()
	appended := make(chan int, 1)
	go func() {
		defer close(appended)
		for i := range limit {
			select {
			case <-stop:
				appended <- i
				return
			default:
			}
			if err := st.thread.Append(t.Context(), event.ThreadNamed{Name: fmt.Sprintf("tail-%04d", i)}); err != nil {
				t.Errorf("append tail event %d: %v", i, err)
				return
			}
		}
		appended <- limit
	}()
	return appended
}

func (st servedThread) requireStaleUpdatesDropped(t *testing.T) {
	t.Helper()
	st.watch.apply.Lock()
	delivered := st.watch.head
	st.watch.apply.Unlock()
	for _, seq := range []uint64{delivered, delivered - 1, 1} {
		st.server.applyUpdate(st.watch, agent.Update{Kind: agent.UpdateEvent, Thread: st.thread.ID(), Seq: seq, Event: event.ThreadNamed{Name: "stale"}})
	}
	if err := st.thread.Append(t.Context(), event.ThreadNamed{Name: "end"}); err != nil {
		t.Fatal(err)
	}
	if after := namesUntil(t, st.client, "end"); !slices.Equal(after, []string{"end"}) {
		t.Fatalf("after three updates at or below the delivered sequence the window received %v, want only end", after)
	}
}

func TestSlowSubscriptionReplaysMissedEventsOnceInOrder(t *testing.T) {
	st := serveThread(t, newRig(t, config.ApprovalYolo))
	events, want := burstOfEvents(6000)
	st.overflow(t, events)
	stop := make(chan struct{})
	appended := st.appendTail(t, 3000, stop)
	got := namesUntil(t, st.client, "tail-0000")
	close(stop)
	tail, ok := <-appended
	if !ok {
		t.FailNow()
	}
	for i := range tail {
		want = append(want, fmt.Sprintf("tail-%04d", i))
	}
	if tail > 1 {
		got = append(got, namesUntil(t, st.client, want[len(want)-1])...)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the window received %d names, want %d, each once and in journal order; first difference at %d", len(got), len(want), firstDifference(got, want))
	}
	st.requireStaleUpdatesDropped(t)
}

func namesUntil(t *testing.T, c *wireClient, last string) []string {
	t.Helper()
	var names []string
	deadline := time.After(waitLimit)
	for {
		select {
		case m := <-c.notes:
			if m.Method != "thread/name/updated" {
				continue
			}
			names = append(names, fieldOf(t, m.Params, "threadName"))
			if names[len(names)-1] == last {
				return names
			}
		case <-deadline:
			t.Fatalf("no thread/name/updated for %s after %d names", last, len(names))
			return nil
		}
	}
}

func firstDifference(got, want []string) int {
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			return i
		}
	}
	return min(len(got), len(want))
}
