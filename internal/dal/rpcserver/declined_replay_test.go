package rpcserver

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestThreadReadMasksStoredDeclinedEditPath(t *testing.T) {
	t.Setenv("EDIT_PROBE_TOKEN", "fixture-mask-value")
	r := newRig(t, config.ApprovalAsk)
	thread, err := r.host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatal(err)
	}
	call := event.ToolCall{ID: "p", Name: "patch", Args: jsontext.Value(`{"path":"fixture-mask-value/a.go"}`)}
	err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: "u"},
		event.AssistantMessage{TurnID: "u", ItemID: "i", StopReason: "tool_use", ToolCalls: []event.ToolCall{call}},
		event.ApprovalRequested{RequestID: "r", CallID: "p", Summary: "edit file", Class: "edit"},
		event.ApprovalResolved{RequestID: "r", Decision: "decline", By: "user", Reason: "declined by user"},
		event.ToolCompleted{CallID: "p", Output: "declined by user", Recovered: "none"},
		event.TurnCompleted{TurnID: "u", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	var read rpc.ThreadReadResponse
	r.connect().ok("thread/read", map[string]any{"threadId": thread.ID(), "includeTurns": true}, &read)
	for _, item := range read.Thread.Turns[0].Items {
		if item.Type != "fileChange" || item.Status != "declined" {
			continue
		}
		if string(item.Arguments) != `{"paths":["{{secret:EDIT_PROBE_TOKEN}}/a.go"]}` {
			t.Fatalf("unmasked declined path in thread/read: %s", item.Arguments)
		}
		return
	}
	t.Fatal("missing declined edit in thread/read")
}

func declinedPatchEvents(name string, blob *event.BlobRef) []event.Event {
	call := event.ToolCall{ID: "p", Name: name, ArgsBlob: blob}
	return []event.Event{
		event.TurnStarted{TurnID: "u"},
		event.AssistantMessage{TurnID: "u", ItemID: "i", StopReason: "tool_use", ToolCalls: []event.ToolCall{call}},
		event.ApprovalRequested{RequestID: "r", CallID: "p", Summary: "edit file", Class: "edit"},
		event.ApprovalResolved{RequestID: "r", Decision: "decline", By: "user", Reason: "declined by user"},
		event.ToolCompleted{CallID: "p", Output: "declined by user", Recovered: "none"},
		event.TurnCompleted{TurnID: "u", Status: "completed"},
	}
}

func TestDeclinedLargePatchKeepsOnlyMaskedTargetsOnBothTransports(t *testing.T) {
	t.Setenv("EDIT_PROBE_TOKEN", editRoot)
	pair := projectionClients(t)
	raw := jsontext.Value(`{"input":"*** Begin Patch\n*** Add File: ` + editRoot + `/a.txt\n+private ` + strings.Repeat("x", 300<<10) + `\n*** Add File: docs/b.txt\n+*** Delete File: hidden\n*** End Patch\n"}`)
	_, blob, err := pair.thread.StoreRaw(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := pair.thread.Append(t.Context(), declinedPatchEvents("apply_patch", blob)...); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"paths": []any{shownEditPath, "docs/b.txt"}}
	for _, got := range pair.arguments(t, rpc.KindFileChange) {
		if !reflect.DeepEqual(handMap(t, string(got)), want) {
			t.Error("decline did not preserve only the masked targets in proposal order")
		}
	}
}

func TestDeclinedDirectTargetRequiresValidBoundedPath(t *testing.T) {
	secret := strings.Repeat("declined", 128)
	t.Setenv("EDIT_TARGET_TOKEN", secret)
	for name, raw := range map[string]string{
		"oversize": `{"path":"` + strings.Repeat(secret+"/", 256) + `file"}`,
		"trailing": `{"path":"discard.txt"} false`,
		"blank":    `{"path":" \t "}`,
		"nul":      `{"path":"file\u0000.txt"}`,
	} {
		t.Run(name, func(t *testing.T) {
			requireDeclineWithoutTargets(t, "patch", raw)
		})
	}
}

func TestDeclinedTargetsRespectEncodedDisplayBudget(t *testing.T) {
	quoted := strings.Repeat(`\"`, 64<<10)
	raw := `{"input":"*** Begin Patch\n*** Delete File: a/` + quoted + `\n*** Delete File: b/` + quoted + `\n*** End Patch\n"}`
	requireDeclineWithoutTargets(t, "apply_patch", raw)
}

func requireDeclineWithoutTargets(t *testing.T, name, raw string) {
	t.Helper()
	p := projectionClients(t)
	blob, err := p.thread.PutBlob([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.thread.Append(t.Context(), declinedPatchEvents(name, &blob)...); err != nil {
		t.Fatal(err)
	}
	live := itemOf(t, p.standard.await(methodItemCompleted, nil))
	var read rpc.ThreadReadResponse
	p.standard.ok("thread/read", map[string]any{"threadId": p.thread.ID(), "includeTurns": true}, &read)
	for _, it := range []rpc.Item{live, findItem(read.Thread.Turns[0].Items, "p")} {
		if it.Status != rpc.StatusDeclined || it.Output != "declined by user" || len(it.Changes) != 0 || len(it.Arguments) != 0 {
			t.Error("invalid targets changed the refusal or leaked through standard arguments")
		}
	}
	p.requireNativeRefusal(t, eventItem(t, p.native.awaitEvent(methodItemCompleted, nil)))
	p.requireNativeRefusal(t, pageItemHeader(t, p.native, p.thread.ID(), rpc.KindFileChange))
}

func (p projectionPair) requireNativeRefusal(t *testing.T, header rpc.ItemHeader) {
	t.Helper()
	var status string
	mustUnmarshal(t, header.Metadata["status"], &status)
	if _, ok := contentField(header, fieldArguments); ok || len(header.Metadata[fieldArguments]) != 0 {
		t.Error("native refusal exposed invalid targets")
	}
	if header.ID != "p" || status != rpc.StatusDeclined {
		t.Errorf("expected declined edit p, got %s %s", status, header.ID)
	}
	for name, want := range map[string]string{"changes": "[]", "aggregatedOutput": "declined by user"} {
		if ref, ok := contentField(header, name); !ok || string(p.native.readContent(ref)) != want {
			t.Errorf("native refusal lost %s", name)
		}
	}
}

func TestDeclinedPatchWithholdsTargetsOnBlobFailure(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	s := &server{host: r.host, log: r.cfg.Logger}
	raw := `"*** Begin Patch\n*** Add File: old.txt\n+` + strings.Repeat("x", 300<<10) + `\n*** End Patch\n"`
	blob := &event.BlobRef{Blob: sha256Hex(raw), Bytes: int64(len(raw))}
	var records []event.Seqd
	for _, ev := range declinedPatchEvents("apply_patch", blob) {
		records = appendRecord(records, ev)
	}
	requireUnreadableDecline(t, s, records)
	changed := strings.Replace(raw, "old.txt", "new.txt", 1)
	if err := os.WriteFile(filepath.Join(r.home, "blobs", blob.Blob), []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	requireUnreadableDecline(t, s, records)
}

func requireUnreadableDecline(t *testing.T, s *server, records []event.Seqd) {
	t.Helper()
	for _, tr := range []*tracker{s.newTracker("thread"), s.contentTracker("thread")} {
		turns, refs := tr.collectSourced(records)
		item := findItem(turns[0].Items, "p")
		if item.Status != rpc.StatusDeclined || item.Output != "declined by user" || len(item.Arguments) != 0 || len(refs["p"]) != 0 {
			t.Fatal("unreadable patch lost the refusal or exposed unverified data")
		}
	}
}
