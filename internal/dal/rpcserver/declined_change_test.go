package rpcserver

import (
	"encoding/json/jsontext"
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestDeclinedEditWireKeepsOnlyTargetsAndReason(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, by, reason, args string
		paths                  []any
	}{
		{"decider", "decider:judge", "declined by decider judge: outside scope", `"*** Begin Patch\n*** Update File: notes.md\n*** Move to: next.md\n@@\n-private\n+replacement\n*** End Patch\n"`, []any{"notes.md", "next.md"}},
		{"user", "user", "declined by user", `{"changes":[{"path":"notes.md","old":"private","new":"replacement"},{"path":"two.md","rename":"next.md"}]}`, []any{"notes.md", "two.md", "next.md"}},
		{"steer", "user", "Declined: replaced by your new instruction", `{"input":"*** Begin Patch\n*** Add File: notes.md\n+*** Update File: private\n*** End Patch\n"}`, []any{"notes.md"}},
		{"direct", "user", "declined by user", `{"path":"notes.md","content":"private"}`, []any{"notes.md"}},
		{"anchor", "user", "declined by user", `"*** File: a.go #ABCDEF12\n*** Replace File\nprivate\n*** Move: b.go -> c.go\n"`, []any{"a.go", "b.go", "c.go"}},
		{"hashline", "user", "declined by user", `"[a.go#ABCD]\nMV b.go\n[c.go#NEW]\nPUT >$:\n+private\n"`, []any{"a.go", "b.go", "c.go"}},
		{"magic", "user", "declined by user", `"# a.go\n~~~\n# private\n~~~\n# b.go\nchange\n"`, []any{"a.go", "b.go"}},
		{"masked", "user", "declined by user", `{"path":"dir/ghp_` + strings.Repeat("a", 36) + `.md"}`, []any{"dir/[REDACTED:github_token].md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &argsStore{data: map[string]string{"edit": tc.args}}
			tr, sink := emissionTracker(t, store.load)
			call := event.ToolCall{ID: "p", Name: "patch", Args: jsontext.Value(tc.args)}
			if tc.name == "decider" {
				tr.deferred = true
				call.Name, call.Args, call.ArgsBlob = "apply_patch", nil, blobRef("edit")
			}
			tr.apply(1, event.TurnStarted{TurnID: "u"})
			tr.apply(2, event.AssistantMessage{TurnID: "u", ToolCalls: []event.ToolCall{call}})
			tr.apply(3, event.ApprovalRequested{RequestID: "r", CallID: "p", Class: "edit"})
			if tr.blobs["p"][fieldArguments] != nil {
				t.Error("native edit exposes the unprojected patch blob")
			}
			tr.apply(4, event.ApprovalResolved{RequestID: "r", Decision: "decline", By: tc.by, Reason: tc.reason})
			tr.apply(5, event.ToolCompleted{CallID: "p", Output: tc.reason, Recovered: "none"})
			got := sink.out[len(sink.out)-1]
			want := map[string]any{"paths": tc.paths}
			if got.method != methodItemCompleted || got.body["status"] != "declined" || !reflect.DeepEqual(got.body["changes"], []any{}) || !reflect.DeepEqual(got.body["arguments"], want) || got.body["aggregatedOutput"] != tc.reason {
				t.Fatalf("declined edit wire = %v, want no changes, targets %v and reason %q", got.body, tc.paths, tc.reason)
			}
		})
	}
}

func TestDeclinedEditNativeHistoryMasksConfiguredPath(t *testing.T) {
	t.Setenv("EDIT_PROBE_TOKEN", "fixture-mask-value")
	r := newRig(t, config.ApprovalAsk)
	s := &server{host: r.host, log: r.cfg.Logger}
	tr := s.contentTracker("t1")
	sink := &emissionSink{t: t}
	tr.sink = sink
	call := event.ToolCall{ID: "p", Name: "patch", Args: jsontext.Value(`{"path":"fixture-mask-value/a.go"}`)}
	tr.apply(1, event.TurnStarted{TurnID: "u"})
	tr.apply(2, event.AssistantMessage{TurnID: "u", ToolCalls: []event.ToolCall{call}})
	tr.apply(3, event.ApprovalRequested{RequestID: "r", CallID: "p", Class: "edit"})
	tr.apply(4, event.ApprovalResolved{RequestID: "r", Decision: "decline", By: "user", Reason: "declined by user"})
	tr.apply(5, event.ToolCompleted{CallID: "p", Output: "declined by user", Recovered: "none"})
	got := sink.out[len(sink.out)-1].body["arguments"]
	if !reflect.DeepEqual(got, map[string]any{"paths": []any{"{{secret:EDIT_PROBE_TOKEN}}/a.go"}}) {
		t.Fatalf("declined path not masked: %v", got)
	}
}
