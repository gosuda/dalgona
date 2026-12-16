//go:build gui

package shell

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func requestAttentionSnapshot(threads ...*state.ThreadView) state.Snapshot {
	ep := endpoint(remote, "Lab box", client.PhaseConnected)
	ep.Settings = []rpc.Setting{{Key: "notifications", Value: true}}
	return state.Snapshot{
		Endpoints: []state.EndpointView{ep},
		Lanes:     map[client.EndpointID]state.LaneView{remote: loaded()},
		Threads:   threads,
	}
}

func requireWaitingNotification(t *testing.T, sent []platform.Notification, source state.ThreadKey) string {
	t.Helper()
	if len(sent) != 1 {
		t.Fatalf("want one waiting notification for %v, got %+v", source, sent)
	}
	note := sent[0]
	if note.Title != "Waiting for your reply" || !strings.Contains(note.Body, "Lab box") {
		t.Errorf("waiting notification does not identify the event and endpoint: %+v", note)
	}
	if key, ok := ParseTag(note.Tag); !ok || key != source {
		t.Errorf("activation of %q targets %v, want source %v", note.Tag, key, source)
	}
	return note.Body
}

func TestAttentionWaitsForFamilyHeadResolution(t *testing.T) {
	for name, head := range map[string]state.RequestView{
		"sent":    {Answered: true},
		"loading": {Loading: true},
	} {
		t.Run(name, func(t *testing.T) {
			n := &fakeNotifier{permission: platform.PermissionGranted}
			a := NewAttention(n, true, nil, nil)
			first := openThread(state.ThreadKey{Endpoint: remote, Thread: "worker-a"}, "Build")
			next := openThread(state.ThreadKey{Endpoint: remote, Thread: "worker-b"}, "Checks")
			first.Thread.ParentThreadID, next.Thread.ParentThreadID = "release", "release"
			head.Key = state.RequestKey{Thread: first.Key, Request: "gate"}
			head.Method, head.Arrival = "item/commandExecution/requestApproval", 10
			first.Requests = []state.RequestView{head, {
				Key:    state.RequestKey{Thread: first.Key, Request: "tail"},
				Method: "item/fileChange/requestApproval", Arrival: 30, Actionable: true,
			}}
			next.Requests = []state.RequestView{{
				Key:    state.RequestKey{Thread: next.Key, Request: "review"},
				Method: "item/tool/requestUserInput", Arrival: 20, Actionable: true,
			}}
			s := requestAttentionSnapshot(first, next)
			a.Observe(s.View(), nil)
			drain(a)
			if len(n.sent) != 0 {
				t.Fatalf("notified through a %s family head: %+v", name, n.sent)
			}

			first.Requests = first.Requests[1:]
			a.Observe(s.View(), nil)
			drain(a)
			if body := requireWaitingNotification(t, n.sent, next.Key); !strings.Contains(body, "Checks") {
				t.Errorf("notification omitted the newly available source name: %q", body)
			}
		})
	}
}

func TestAttentionKeepsUnnamedSourceAcrossRequestTransfer(t *testing.T) {
	n := &fakeNotifier{permission: platform.PermissionGranted}
	a := NewAttention(n, true, nil, nil)
	parent := openThread(state.ThreadKey{Endpoint: remote, Thread: "build"}, "Coordinator")
	child := openThread(state.ThreadKey{Endpoint: remote, Thread: "opaque-worker-id"}, "")
	child.Thread.ParentThreadID = parent.Key.Thread
	child.Thread.Preview = "transcript fragment"
	request := state.RequestView{
		Key:    state.RequestKey{Thread: child.Key, Request: "approval"},
		Method: "item/commandExecution/requestApproval", Arrival: 11, Actionable: true,
	}
	parent.Requests = []state.RequestView{request}
	s := requestAttentionSnapshot(parent)
	s.Lanes[remote] = loaded(child.Thread)
	a.Observe(s.View(), nil)
	drain(a)
	requireWaitingNotification(t, n.sent, child.Key)

	child.Requests = []state.RequestView{request}
	s.Threads = append(s.Threads, child)
	a.Observe(s.View(), nil)
	parent.Requests = nil
	a.Observe(s.View(), nil)
	drain(a)
	if len(n.sent) != 1 {
		t.Fatalf("mirroring or transferring one request notified again: %+v", n.sent)
	}

	request.Arrival = 24
	child.Requests = []state.RequestView{request}
	v := s.View()
	a.Observe(v, nil)
	a.Observe(v, nil)
	drain(a)
	requireWaitingNotification(t, n.sent[1:], child.Key)
	for _, note := range n.sent {
		if !strings.Contains(note.Body, "Untitled thread") ||
			strings.Contains(note.Body, child.Thread.Preview) ||
			strings.Contains(note.Body, child.Key.Thread) ||
			strings.Contains(note.Body, parent.Thread.Name) {
			t.Errorf("unnamed source did not use a private fallback: %q", note.Body)
		}
	}
}

func TestAttentionNotifiesOncePerRejectedReply(t *testing.T) {
	parent := openThread(state.ThreadKey{Endpoint: remote, Thread: "build"}, "Coordinator")
	offer := state.RequestView{
		Key:    state.RequestKey{Thread: state.ThreadKey{Endpoint: remote, Thread: "worker"}, Request: "ask"},
		Method: "item/tool/requestUserInput", Arrival: 13, Actionable: true,
	}
	sent, correction := offer, offer
	sent.Answered, sent.Actionable = true, false
	correction.Warning = &state.AnswerWarning{Field: "answers.q2.text", Reason: "invalid_answer", Message: "private answer"}
	loading := correction
	loading.Actionable, loading.Loading = false, true

	for _, initial := range []struct {
		focus   state.ThreadKey
		notices int
	}{{parent.Key, 0}, {state.ThreadKey{}, 1}} {
		n := &fakeNotifier{permission: platform.PermissionGranted}
		a := NewAttention(n, true, nil, nil)
		child := openThread(offer.Key.Thread, "Checks")
		child.Thread.ParentThreadID = parent.Key.Thread
		s := requestAttentionSnapshot(parent, child)
		holder := parent
		focus := initial.focus
		observe := func(r state.RequestView, want int) {
			t.Helper()
			holder.Requests = []state.RequestView{r}
			a.Observe(s.View(), func(k state.ThreadKey) bool { return k == focus })
			drain(a)
			if got := len(n.sent) - initial.notices; got != want {
				t.Fatalf("initial focus %v: got %d correction notices, want %d: %+v", initial.focus, got, want, n.sent)
			}
		}

		observe(offer, 0)
		focus = state.ThreadKey{}
		observe(correction, 0)
		observe(sent, 0)
		observe(loading, 0)
		observe(correction, 1)
		parent.Requests, holder = nil, child
		replay := correction
		replay.Warning = new(*correction.Warning)
		observe(replay, 1)
		observe(sent, 1)
		s.Endpoints[0].Link.Generation++
		observe(replay, 1)
		child.Link = s.Endpoints[0].Link
		observe(offer, 1)
		observe(replay, 1)
		observe(sent, 1)
		observe(replay, 2)
		observe(replay, 2)
		failed := offer
		failed.Warning = &state.AnswerWarning{Message: "private transport failure"}
		observe(sent, 2)
		observe(failed, 2)
		for i := range n.sent {
			if body := requireWaitingNotification(t, n.sent[i:i+1], child.Key); body != "Checks · Lab box" {
				t.Errorf("waiting notice must only name its source and endpoint: %q", body)
			}
		}
	}
}

func TestAttentionSuppressesOnlyWindowsShowingTheDecisionBranch(t *testing.T) {
	v := nestedWaitingThreads().View()
	for _, focused := range []state.ThreadKey{
		{Endpoint: remote, Thread: "review"},
		{Endpoint: remote, Thread: "build"},
		{Endpoint: local, Thread: "review"},
	} {
		n := &fakeNotifier{permission: platform.PermissionGranted}
		a := NewAttention(n, true, nil, nil)
		a.Observe(v, func(k state.ThreadKey) bool { return k == focused })
		drain(a)
		if focused == (state.ThreadKey{Endpoint: remote, Thread: "review"}) {
			if len(n.sent) != 0 {
				t.Fatalf("visible branch notified again: %v", n.sent)
			}
			continue
		}
		if len(n.sent) != 1 {
			t.Fatalf("focus on %v hid waiting notice: %v", focused, n.sent)
		}
		if got, ok := ParseTag(n.sent[0].Tag); !ok || got != (state.ThreadKey{Endpoint: remote, Thread: "lint"}) {
			t.Fatalf("wrong nested activation target %v with focus on %v", got, focused)
		}
	}
}
