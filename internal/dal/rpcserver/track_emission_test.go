package rpcserver

import (
	json "encoding/json/v2"
	"errors"
	"log/slog"
	"reflect"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type emission struct {
	method string
	body   map[string]any
}

type emissionSink struct {
	t   *testing.T
	out []emission
}

func (s *emissionSink) turn(method string, turn rpc.Turn) {
	s.out = append(s.out, emission{method: method, body: wireMap(s.t, turn)})
}

func (s *emissionSink) item(method, _ string, it *rpc.Item) {
	s.out = append(s.out, emission{method: method, body: wireMap(s.t, *it)})
}

func (s *emissionSink) notify(method string, build func() rpc.Encoder) {
	s.out = append(s.out, emission{method: method, body: wireMap(s.t, build())})
}

func wireMap(t *testing.T, v any) map[string]any {
	t.Helper()
	var raw []byte
	var err error
	if enc, ok := v.(rpc.Encoder); ok {
		raw, err = rpc.Marshal(enc)
	} else {
		raw, err = json.Marshal(v)
	}
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	mustUnmarshal(t, raw, &out)
	return out
}

func handMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	mustUnmarshal(t, []byte(raw), &out)
	return out
}

func emissionTracker(t *testing.T, load func(*event.BlobRef) ([]byte, error)) (*tracker, *emissionSink) {
	tr := newTracker("t1", load, nil, nil, slog.New(slog.DiscardHandler))
	sink := &emissionSink{t: t}
	tr.sink = sink
	return tr, sink
}

func requireEmission(t *testing.T, got emission, method, body string) {
	t.Helper()
	if got.method != method || !reflect.DeepEqual(got.body, handMap(t, body)) {
		t.Fatalf("emission = %s %v, want %s %s", got.method, got.body, method, body)
	}
}

func methodsOf(out []emission) []string {
	methods := make([]string, len(out))
	for i, e := range out {
		methods[i] = e.method
	}
	return methods
}

func TestTrackerEmitsApprovalStatusRetryAndFailure(t *testing.T) {
	t.Parallel()
	tr, sink := emissionTracker(t, nil)
	tr.apply(1, event.TurnStarted{TurnID: "turn-1"})
	sink.out = nil
	tr.apply(2, event.ApprovalRequested{RequestID: "r1", CallID: "c1", Summary: "run"})
	tr.apply(3, event.ApprovalResolved{RequestID: "r1", Decision: "accept", By: "user"})
	tr.apply(4, event.ModelRetry{TurnID: "turn-1", Attempt: 2, Verdict: "transient", Status: 503, DelayMS: 1500})
	tr.apply(5, event.TurnCompleted{TurnID: "turn-1", Status: "failed", Error: "boom"})
	want := []string{"thread/status/changed", "serverRequest/resolved", "thread/status/changed", "error", "error", "turn/completed", "thread/status/changed"}
	if got := methodsOf(sink.out); !reflect.DeepEqual(got, want) {
		t.Fatalf("methods = %v, want %v", got, want)
	}
	requireEmission(t, sink.out[0], "thread/status/changed", `{"threadId":"t1","status":{"type":"active","activeFlags":["waitingOnApproval"]},"seq":2}`)
	requireEmission(t, sink.out[1], "serverRequest/resolved", `{"threadId":"t1","requestId":"r1","resolution":"answered"}`)
	requireEmission(t, sink.out[2], "thread/status/changed", `{"threadId":"t1","status":{"type":"active","activeFlags":[]},"seq":3}`)
	retry := sink.out[3].body
	message, _ := retry["error"].(map[string]any)["message"].(string)
	if retry["willRetry"] != true || retry["threadId"] != "t1" || retry["turnId"] != "turn-1" || message == "" {
		t.Fatalf("model.retry error = %v, want willRetry true with a message", retry)
	}
	requireEmission(t, sink.out[4], "error", `{"threadId":"t1","turnId":"turn-1","willRetry":false,"error":{"message":"boom"}}`)
	if completed := sink.out[5].body; completed["status"] != "failed" || completed["error"].(map[string]any)["message"] != "boom" {
		t.Fatalf("turn/completed = %v, want failed with error boom", completed)
	}
	requireEmission(t, sink.out[6], "thread/status/changed", `{"threadId":"t1","status":{"type":"idle"},"seq":5}`)
}

func TestTrackerSucceededTurnSendsNoError(t *testing.T) {
	t.Parallel()
	tr, sink := emissionTracker(t, nil)
	tr.apply(1, event.TurnStarted{TurnID: "turn-1"})
	tr.apply(2, event.TurnCompleted{TurnID: "turn-1", Status: "completed"})
	want := []string{"turn/started", "thread/status/changed", "turn/completed", "thread/status/changed"}
	if got := methodsOf(sink.out); !reflect.DeepEqual(got, want) {
		t.Fatalf("methods = %v, want %v", got, want)
	}
}

func TestTrackerOmitsDiffForMissingOrUnloadableBlob(t *testing.T) {
	t.Parallel()
	blobs := map[string]string{"pre-ok": "one\n", "post-ok": "uno\n"}
	load := func(ref *event.BlobRef) ([]byte, error) {
		body, ok := blobs[ref.Blob]
		if !ok {
			return nil, errors.New("blob gone")
		}
		return []byte(body), nil
	}
	tr, sink := emissionTracker(t, load)
	tr.apply(1, event.TurnStarted{TurnID: "turn-1"})
	sink.out = nil
	tr.apply(2, event.ToolStarted{TurnID: "turn-1", CallID: "p", Tool: "patch", Class: "edit", Files: []event.FileChange{
		{Path: "legacy.txt", PreSHA: "a", PostSHA: "b", PreBlob: &event.BlobRef{Blob: "pre-ok"}},
		{Path: "lost.txt", PreSHA: "a", PostSHA: "b", PreBlob: &event.BlobRef{Blob: "missing"}, PostBlob: &event.BlobRef{Blob: "post-ok"}},
		{Path: "a.txt", PreSHA: "a", PostSHA: "b", PreBlob: &event.BlobRef{Blob: "pre-ok"}, PostBlob: &event.BlobRef{Blob: "post-ok"}},
	}})
	if len(sink.out) != 1 || sink.out[0].method != "item/started" {
		t.Fatalf("emissions = %v, want one item/started", methodsOf(sink.out))
	}
	var item wireItem
	raw, err := json.Marshal(sink.out[0].body)
	if err != nil {
		t.Fatal(err)
	}
	mustUnmarshal(t, raw, &item)
	if len(item.Changes) != 3 {
		t.Fatalf("changes = %+v, want three", item.Changes)
	}
	requireOmittedChange(t, item.Changes[0])
	requireOmittedChange(t, item.Changes[1])
	requireUnifiedChange(t, item.Changes[2])
}
