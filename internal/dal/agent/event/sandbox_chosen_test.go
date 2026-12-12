package event_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

func TestSandboxChosenValidation(t *testing.T) {
	t.Parallel()
	valid := event.SandboxChosen{RequestID: "req-1", Choice: event.SandboxChoiceAccept, Cause: "cause"}
	tests := []struct {
		name    string
		mutate  func(*event.SandboxChosen)
		wantErr bool
	}{
		{name: "accept is valid", mutate: func(*event.SandboxChosen) {}},
		{name: "dangerously accept is valid", mutate: func(e *event.SandboxChosen) { e.Choice = event.SandboxChoiceDangerous }},
		{name: "empty request id", mutate: func(e *event.SandboxChosen) { e.RequestID = "" }, wantErr: true},
		{name: "empty cause", mutate: func(e *event.SandboxChosen) { e.Cause = "" }, wantErr: true},
		{name: "unknown choice", mutate: func(e *event.SandboxChosen) { e.Choice = "maybe" }, wantErr: true},
		{name: "cause over one KiB", mutate: func(e *event.SandboxChosen) { e.Cause = strings.Repeat("x", 1<<10+1) }, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			value := valid
			tt.mutate(&value)
			if err := value.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() = %v, want error %t", err, tt.wantErr)
			}
		})
	}
}

func TestSandboxRootGrantedCodecAndFold(t *testing.T) {
	t.Parallel()
	grant := event.SandboxRootGranted{RequestID: "req-root-1", Root: "/tmp/extra", Reason: "build cache"}
	raw, err := event.Encode(grant)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	decoded, err := event.Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	got, ok := decoded.(event.SandboxRootGranted)
	if !ok || got != grant {
		t.Fatalf("decoded = %#v, want %#v", decoded, grant)
	}

	var state event.State
	seq := uint64(1)
	for _, ev := range []event.Event{
		event.SessionCreated{ID: "s1", Cwd: "/work", Model: "p/m", Approval: "auto", Sandbox: "read-only", Runner: "local"},
		grant,
		grant,
		event.SandboxRootGranted{RequestID: "req-root-2", Root: "/tmp/second"},
	} {
		state, err = event.Fold(state, seq, ev)
		if err != nil {
			t.Fatalf("Fold seq %d: %v", seq, err)
		}
		seq++
	}
	wantRoots := []string{"/tmp/extra", "/tmp/second"}
	if !slices.Equal(state.SandboxRoots, wantRoots) {
		t.Fatalf("SandboxRoots = %q, want %q", state.SandboxRoots, wantRoots)
	}
	cloned := state.Clone()
	cloned.SandboxRoots[0] = "/mutated"
	if state.SandboxRoots[0] != "/tmp/extra" {
		t.Fatal("Clone shared SandboxRoots backing array")
	}
}

func TestSandboxRootGrantedValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		ev      event.SandboxRootGranted
		wantErr bool
	}{
		{name: "valid without reason", ev: event.SandboxRootGranted{RequestID: "req-1", Root: "/tmp/a"}},
		{name: "empty request id", ev: event.SandboxRootGranted{Root: "/tmp/a"}, wantErr: true},
		{name: "empty root", ev: event.SandboxRootGranted{RequestID: "req-1"}, wantErr: true},
		{name: "root too long", ev: event.SandboxRootGranted{RequestID: "req-1", Root: strings.Repeat("a", event.MaxCommandBytes+1)}, wantErr: true},
		{name: "reason too long", ev: event.SandboxRootGranted{RequestID: "req-1", Root: "/tmp/a", Reason: strings.Repeat("r", 1<<10+1)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := tt.ev.Validate(); (err != nil) != tt.wantErr {
				t.Fatalf("Validate() = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestToolProcessBoundCodecAndFold(t *testing.T) {
	t.Parallel()
	bound := event.ToolProcessBound{CallID: "c1", ProcessID: "c1-grant"}
	raw, err := event.Encode(bound)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	decoded, err := event.Decode(raw)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	got, ok := decoded.(event.ToolProcessBound)
	if !ok || got != bound {
		t.Fatalf("decoded = %#v, want %#v", decoded, bound)
	}

	var state event.State
	for i, ev := range []event.Event{
		event.SessionCreated{ID: "s1", Cwd: "/work", Model: "p/m", Approval: "auto", Sandbox: "workspace-write", Runner: "local"},
		event.TurnStarted{TurnID: "t1"},
		event.ToolStarted{CallID: "c1", TurnID: "t1", Tool: "exec", Class: "exec", Args: []byte(`{"command":"true"}`)},
		bound,
	} {
		state, err = event.Fold(state, uint64(i+1), ev)
		if err != nil {
			t.Fatalf("Fold %d: %v", i+1, err)
		}
	}
	if state.InFlight["c1"].ExecID != "c1-grant" {
		t.Fatalf("InFlight[c1].ExecID = %q, want %q", state.InFlight["c1"].ExecID, "c1-grant")
	}
	if _, err := event.Fold(state, 5, event.ToolProcessBound{CallID: "missing", ProcessID: "p2"}); err == nil {
		t.Fatal("expected fold error for missing in-flight call")
	}
}

func TestReadOnlySandboxAcceptedInSessionAndUserMessage(t *testing.T) {
	t.Parallel()
	created := event.SessionCreated{ID: "s1", Cwd: "/work", Model: "p/m", Approval: "auto", Sandbox: "read-only", Runner: "local"}
	if err := created.Validate(); err != nil {
		t.Fatalf("SessionCreated read-only Validate(): %v", err)
	}
	msg := event.UserMessage{ItemID: "i1", TurnID: "t1", Text: "check", Kind: "prompt", Sandbox: "read-only"}
	if err := msg.Validate(); err != nil {
		t.Fatalf("UserMessage read-only Validate(): %v", err)
	}
}
