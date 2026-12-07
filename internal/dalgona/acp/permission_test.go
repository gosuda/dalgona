package acp

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type sentOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type sentPermission struct {
	SessionID string `json:"sessionId"`
	ToolCall  struct {
		ToolCallID string `json:"toolCallId"`
		Title      string `json:"title"`
		Kind       string `json:"kind"`
		Status     string `json:"status"`
		Locations  []struct {
			Path string `json:"path"`
		} `json:"locations"`
	} `json:"toolCall"`
	Options []sentOption `json:"options"`
}

type approvalCase struct {
	name      string
	method    string
	params    string
	kind      string
	title     string
	plan      string
	always    bool
	outcome   string
	decision  string
	offSchema bool
}

func approvalCases() []approvalCase {
	const (
		command = "item/commandExecution/requestApproval"
		file    = "item/fileChange/requestApproval"
		session = `,"availableDecisions":["accept","acceptForSession","decline","cancel"]`
		once    = `,"availableDecisions":["accept","decline","cancel"]`
	)
	selected := func(option string) string { return `{"outcome":{"outcome":"selected","optionId":"` + option + `"}}` }
	return []approvalCase{
		{"a command that lists acceptForSession offers allow_always", command, `"command":"make"` + session, "execute", "make", "", true, selected("allow_always"), "acceptForSession", false},
		{"a selected reject_once answers decline", command, `"command":"make"` + session, "execute", "make", "", true, selected("reject_once"), "decline", false},
		{"a command without acceptForSession omits allow_always", command, `"command":"make"` + once, "execute", "make", "", false, selected("allow_once"), "accept", false},
		{"required human approval omits allow_always", command, `"command":"make","requiredHumanApproval":true` + session, "execute", "make", "", false, selected("allow_always"), "decline", false},
		{"a plan path omits allow_always and switches mode", command, `"command":"Leave plan mode","planPath":"/work/plan.md"` + session, "switch_mode", "Leave plan mode", "/work/plan.md", false, selected("allow_once"), "accept", false},
		{"a plan path on a file change switches mode", file, `"planPath":"/work/plan.md"` + session, "switch_mode", "Exit plan mode", "/work/plan.md", false, selected("reject_once"), "decline", false},
		{"a file change is an edit", file, `"reason":"edit main.go"` + session, "edit", "edit main.go", "", true, selected("allow_always"), "acceptForSession", false},
		{"a cancelled outcome answers cancel", file, `"reason":"edit main.go"` + once, "edit", "edit main.go", "", false, `{"outcome":{"outcome":"cancelled"}}`, "cancel", false},
		{"an unknown option answers decline", command, `"command":"make"` + session, "execute", "make", "", true, selected("allow_forever"), "decline", false},
		{"an unknown outcome answers decline", command, `"command":"make"` + session, "execute", "make", "", true, `{"outcome":{"outcome":"expired","optionId":"allow_once"}}`, "decline", true},
	}
}

func (c approvalCase) wantOptions() []sentOption {
	options := []sentOption{{"allow_once", "Allow once", "allow_once"}}
	if c.always {
		options = append(options, sentOption{"allow_always", "Allow for this thread", "allow_always"})
	}
	return append(options, sentOption{"reject_once", "Reject", "reject_once"})
}

func (c approvalCase) run(t *testing.T, f *fixture, sessionID string) {
	var approval struct {
		Decision string `json:"decision"`
	}
	answered := make(chan error, 1)
	go func() {
		answered <- f.d.conn.Call(t.Context(), c.method, jsontext.Value(`{"threadId":"t1","turnId":"u1","itemId":"c1",`+c.params+`}`), &approval)
	}()
	perm := f.ed.next()
	if perm.Method != "session/request_permission" || len(perm.ID) == 0 {
		t.Fatalf("expected a permission request, got %+v", perm)
	}
	c.requireRequest(t, perm.Params, sessionID)
	if c.offSchema {
		f.ed.write(message{ID: perm.ID, Result: jsontext.Value(c.outcome)})
	} else {
		f.ed.respond(perm.ID, jsontext.Value(c.outcome))
	}
	if err := <-answered; err != nil {
		t.Fatalf("daemon request: %v", err)
	}
	if approval.Decision != c.decision {
		t.Fatalf("decision = %q, want %q", approval.Decision, c.decision)
	}
}

func (c approvalCase) requireRequest(t *testing.T, params jsontext.Value, sessionID string) {
	t.Helper()
	var sent sentPermission
	if err := json.Unmarshal(params, &sent); err != nil {
		t.Fatal(err)
	}
	call := sent.ToolCall
	got := [5]string{sent.SessionID, call.ToolCallID, call.Status, call.Kind, call.Title}
	if want := [5]string{sessionID, "c1", "pending", c.kind, c.title}; got != want {
		t.Fatalf("session, call id, status, kind and title = %q, want %q", got, want)
	}
	paths := make([]string, 0, len(call.Locations))
	for _, at := range call.Locations {
		paths = append(paths, at.Path)
	}
	if strings.Join(paths, ",") != c.plan {
		t.Fatalf("locations = %v, want plan path %q", paths, c.plan)
	}
	if want := c.wantOptions(); !reflect.DeepEqual(sent.Options, want) {
		t.Fatalf("options = %+v, want %+v", sent.Options, want)
	}
}

func TestApprovalMapsOptionsToolCallAndDecision(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session()
	for _, c := range approvalCases() {
		t.Run(c.name, func(t *testing.T) { c.run(t, f, sessionID) })
	}
}

func TestUserInputRequestIsRefused(t *testing.T) {
	f := newFixture(t)
	f.session()
	err := f.d.conn.Call(t.Context(), "item/tool/requestUserInput", jsontext.Value(`{"threadId":"t1","turnId":"u1","itemId":"q1","questions":[]}`), nil)
	refusal, ok := errors.AsType[*rpc.RPCError](err)
	if !ok || refusal.Code != -32601 || refusal.Message != "ask is not supported by this client" {
		t.Fatalf("requestUserInput = %v, want -32601 ask is not supported by this client", err)
	}
}
