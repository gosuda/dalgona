package event_test

import (
	"bytes"
	"encoding/json/jsontext"
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

const (
	strictMailID   = "mail-" + digest
	strictToolCall = `{"id":"c","name":"exec","args":{},"freeform":false,"resolved":false}`
)

var requiredMemberRows = []struct {
	raw      string
	required []string
}{
	{`{"type":"session.created","id":"s","cwd":"/w","model":"p/m","approval":"auto","sandbox":"workspace-write","runner":"local"}`, []string{"id", "cwd", "model", "approval", "sandbox", "runner"}},
	{`{"type":"runner.bound","runner":"local","service":"svc","box_id":"b","baseline":"x"}`, []string{"runner", "service", "box_id", "baseline"}},
	{`{"type":"sandbox.chosen","request_id":"r","choice":"accept","cause":"c"}`, []string{"request_id", "choice", "cause"}},
	{`{"type":"prompt.base","generation":1,"content":"base"}`, []string{"generation", "content"}},
	{`{"type":"memory.updated","generation":1,"content":""}`, []string{"generation", "content"}},
	{`{"type":"prompt.bound","turn_id":"t","base_generation":1,"memory_generation":0}`, []string{"turn_id", "base_generation", "memory_generation"}},
	{`{"type":"turn.started","turn_id":"t"}`, []string{"turn_id"}},
	{`{"type":"turn.effort","turn_id":"t","effort":""}`, []string{"turn_id"}},
	{`{"type":"turn.completed","turn_id":"t","status":"completed"}`, []string{"turn_id", "status"}},
	{`{"type":"turn.recovery","turn_id":"t","attempt":1}`, []string{"turn_id", "attempt"}},
	{`{"type":"turn.judged","turn_id":"t","by":"p/m","verdict":"clean","paths":["a"],"scores":{"sound":1,"incomplete":0},"elapsed_ms":0}`, []string{"turn_id", "by", "verdict", "paths", "elapsed_ms"}},
	{`{"type":"user.message","item_id":"i","turn_id":"t","text":"hi","kind":"prompt"}`, []string{"item_id", "turn_id", "text", "kind"}},
	{`{"type":"assistant.message","item_id":"a","turn_id":"t","text":"","reasoning":"","tool_calls":[],"usage":{"input":0,"output":0,"cache_read":0,"cache_write":0},"stop_reason":"end_turn"}`, []string{"item_id", "turn_id", "text", "reasoning", "tool_calls", "usage", "stop_reason"}},
	{`{"type":"tool.started","call_id":"c","turn_id":"t","tool":"exec","args":{},"class":"exec","repairs":0}`, []string{"call_id", "turn_id", "tool", "args", "class", "repairs"}},
	{`{"type":"tool.completed","call_id":"c","ok":false,"output":"","recovered":"none"}`, []string{"call_id", "ok", "output", "recovered"}},
	{`{"type":"tool.judged","call_id":"c","turn_id":"t","by":"p/m","verdict":"clean","paths":["a"],"scores":{"sound":1,"incomplete":0},"elapsed_ms":0}`, []string{"call_id", "turn_id", "by", "verdict", "paths", "elapsed_ms"}},
	{`{"type":"model.retry","turn_id":"t","attempt":1,"verdict":"retry","status":0,"delay_ms":0}`, []string{"turn_id", "attempt", "verdict", "status", "delay_ms"}},
	{`{"type":"approval.requested","request_id":"r","call_id":"c","summary":"s"}`, []string{"request_id", "call_id", "summary"}},
	{`{"type":"approval.resolved","request_id":"r","decision":"accept","by":"user","reason":""}`, []string{"request_id", "decision", "by", "reason"}},
	{`{"type":"compaction","first_kept_seq":1,"summary":"s","method":"auto","tokens_before":0,"tokens_after":0}`, []string{"first_kept_seq", "summary", "method", "tokens_before", "tokens_after"}},
	{`{"type":"context.pruned","turn_id":"t","call_ids":["c"]}`, []string{"turn_id", "call_ids"}},
	{`{"type":"child.spawned","call_id":"c","child_id":"k","runner":"local"}`, []string{"call_id", "child_id", "runner"}},
	{`{"type":"branch","parent_seq":0}`, []string{"parent_seq"}},
	{`{"type":"script.started","run_id":"s","source_blob":{"blob":"` + digest + `","bytes":1},"entry":"main","args":{},"seed":0}`, []string{"run_id", "source_blob", "entry", "args", "seed"}},
	{`{"type":"script.effect","run_id":"s","n":0,"op":"tool","args_sha":"` + digest + `","result":1}`, []string{"run_id", "n", "op", "args_sha", "result"}},
	{`{"type":"script.completed","run_id":"s","ok":false,"error":"boom"}`, []string{"run_id", "ok"}},
	{`{"type":"advisor.note","advisor":"a","severity":"nit","note":"n","review_seq":0,"delivery":"aside"}`, []string{"advisor", "severity", "note", "review_seq", "delivery"}},
	{`{"type":"thread.named","name":"n"}`, []string{"name"}},
	{`{"type":"thread.archived","archived":false}`, []string{"archived"}},
	{`{"type":"hashline.invocation_started","call_id":"c","turn_id":"t","identity":"` + digest + `","fingerprint":"` + digest + `","style":"hashline-light","contract_version":1,"paths":["a"]}`, []string{"call_id", "turn_id", "identity", "fingerprint", "style", "contract_version", "paths"}},
	{`{"type":"hashline.invocation_settled","identity":"` + digest + `","ok":false,"output":""}`, []string{"identity", "ok", "output"}},
	{`{"type":"mail.outgoing","id":"` + strictMailID + `","from":{"session_id":"a","agent_id":"main"},"to":{"session_id":"b","agent_id":"main"},"pair_seq":1,"text":"hi","hop":1,"accepted_ms":1}`, []string{"id", "from", "to", "pair_seq", "text", "hop", "accepted_ms"}},
	{`{"type":"mail.received","id":"` + strictMailID + `","from":{"session_id":"a","agent_id":"main"},"to":{"session_id":"b","agent_id":"main"},"pair_seq":1,"text":"hi","hop":1,"accepted_ms":1}`, []string{"id", "from", "to", "pair_seq", "text", "hop", "accepted_ms"}},
	{`{"type":"mail.consumed","ids":["` + strictMailID + `"],"turn_id":"t","hop":1}`, []string{"ids", "turn_id", "hop"}},
	{`{"type":"mail.settled","id":"` + strictMailID + `","outcome":"queued"}`, []string{"id", "outcome"}},
	{`{"type":"mail.run_set","enabled":false}`, []string{"enabled"}},
	{`{"type":"mail.auto_started","turn_id":"t"}`, []string{"turn_id"}},
	{`{"type":"mail.human_reset","turn_id":"t"}`, []string{"turn_id"}},
	{`{"type":"mail.hop_advanced","turn_id":"t","hop":1}`, []string{"turn_id", "hop"}},
	{`{"type":"mail.held","reason":"Mail held: 4 automatic mail turns reached; send a message to continue"}`, []string{"reason"}},
}

func withoutMember(t *testing.T, raw, name string) string {
	t.Helper()
	decoder := jsontext.NewDecoder(strings.NewReader(raw))
	var out bytes.Buffer
	encoder := jsontext.NewEncoder(&out)
	copyToken := func() jsontext.Token {
		token, err := decoder.ReadToken()
		if err != nil {
			t.Fatalf("fixture %s: %v", raw, err)
		}
		return token.Clone()
	}
	write := func(err error) {
		if err != nil {
			t.Fatalf("fixture %s: %v", raw, err)
		}
	}
	write(encoder.WriteToken(copyToken()))
	removed := false
	for decoder.PeekKind() != '}' {
		key := copyToken()
		value, err := decoder.ReadValue()
		write(err)
		if key.String() == name {
			removed = true
			continue
		}
		write(encoder.WriteToken(key))
		write(encoder.WriteValue(value))
	}
	write(encoder.WriteToken(copyToken()))
	if !removed {
		t.Fatalf("fixture %s has no member %q", raw, name)
	}
	return strings.TrimSpace(out.String())
}

func TestDecodeRejectsMissingRequiredMembers(t *testing.T) {
	t.Parallel()
	for _, row := range requiredMemberRows {
		decoded, err := event.Decode([]byte(row.raw))
		if err != nil {
			t.Errorf("complete record %s: %v", row.raw, err)
			continue
		}
		for _, name := range row.required {
			short := withoutMember(t, row.raw, name)
			if _, err := event.Decode([]byte(short)); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s without %q: err = %v, want a refusal that names the member", decoded.Type(), name, err)
			}
		}
	}
}

func TestDecodeRejectsMissingToolCallMembers(t *testing.T) {
	t.Parallel()
	message := func(call string) string {
		return `{"type":"assistant.message","item_id":"a","turn_id":"t","text":"","reasoning":"","tool_calls":[` + call + `],"usage":{"input":0,"output":0,"cache_read":0,"cache_write":0},"stop_reason":"tool_calls"}`
	}
	if _, err := event.Decode([]byte(message(strictToolCall))); err != nil {
		t.Fatalf("complete tool call: %v", err)
	}
	for _, name := range []string{"id", "name", "args", "freeform", "resolved"} {
		short := message(withoutMember(t, strictToolCall, name))
		if _, err := event.Decode([]byte(short)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("tool call without %q: err = %v, want a refusal that names the member", name, err)
		}
	}
}

func TestDecodeRejectsScoresThatAreNotNumbers(t *testing.T) {
	t.Parallel()
	record := func(score string) string {
		return `{"type":"approval.resolved","request_id":"r","decision":"accept","by":"decider","reason":"","scores":{"sound":` + score + `}}`
	}
	decoded, err := event.Decode([]byte(record("0.5")))
	if err != nil {
		t.Fatalf("number score: %v", err)
	}
	if got := decoded.(event.ApprovalResolved).Scores["sound"]; got != 0.5 {
		t.Fatalf("score = %v, want 0.5", got)
	}
	for _, score := range []string{`"0.5"`, "true", "null", "[0.5]", `{"v":0.5}`} {
		if _, err := event.Decode([]byte(record(score))); err == nil {
			t.Errorf("score %s decoded, want a refusal", score)
		}
	}
}

func TestFoldAcceptsFarOutOfOrderScriptEffects(t *testing.T) {
	t.Parallel()
	script := event.ScriptStarted{RunID: "s", SourceBlob: event.BlobRef{Blob: digest, Bytes: 1}, Entry: "main", Args: jsontext.Value(`{}`)}
	effect := func(n uint64) event.Event {
		return event.ScriptEffect{RunID: "s", N: n, Op: "tool", ArgsSHA: digest, Result: jsontext.Value(`1`)}
	}
	state, err := foldEvents(t, event.TurnStarted{TurnID: "t"}, script, effect(0), effect(4096))
	if err != nil {
		t.Fatalf("fold rejected a legal out-of-order effect: %v", err)
	}
	if state.Status == event.StatusDamaged {
		t.Fatal("session marked damaged for a legal journal")
	}
	if _, err := event.Fold(state, 99, effect(4096)); err == nil {
		t.Fatal("duplicate effect index accepted")
	}
}

func TestFoldAcceptSessionBlobbedExecCreatesGrant(t *testing.T) {
	t.Parallel()
	assistant := event.AssistantMessage{
		ItemID: "a", TurnID: "t",
		ToolCalls:  []event.ToolCall{{ID: "c", Name: "exec", ArgsBlob: &event.BlobRef{Blob: digest, Bytes: 70000}}},
		StopReason: "tool_calls",
	}
	state, err := foldEvents(t,
		event.TurnStarted{TurnID: "t"},
		assistant,
		event.ApprovalRequested{RequestID: "r", CallID: "c", Summary: "big", Class: "exec", GrantPrefix: "git"},
		event.ApprovalResolved{RequestID: "r", Decision: "accept_session", By: "user", Reason: "ok"},
	)
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	if state.Grants["git"] != "exec" {
		t.Fatalf("grants = %#v, want a git prefix grant for exec", state.Grants)
	}
}

func TestToolCallSignatureRoundTrip(t *testing.T) {
	t.Parallel()
	original := event.AssistantMessage{
		ItemID: "a", TurnID: "t",
		ToolCalls:  []event.ToolCall{{ID: "c", Name: "exec", Args: jsontext.Value(`{"command":"ls"}`), Signature: "sig-abc"}},
		Usage:      event.Usage{Input: 1},
		StopReason: "tool_calls",
	}
	encoded, err := event.Encode(original)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !bytes.Contains(encoded, []byte(`"signature"`)) {
		t.Fatalf("encoded %s omits signature", encoded)
	}
	decoded, err := event.Decode(encoded)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !reflect.DeepEqual(decoded, event.Event(original)) {
		t.Fatalf("round trip mismatch: %#v", decoded)
	}
	plain := event.AssistantMessage{
		ItemID: "a", TurnID: "t",
		ToolCalls:  []event.ToolCall{{ID: "c", Name: "exec", Args: jsontext.Value(`{"command":"ls"}`)}},
		Usage:      event.Usage{Input: 1},
		StopReason: "tool_calls",
	}
	encoded, err = event.Encode(plain)
	if err != nil {
		t.Fatalf("encode plain: %v", err)
	}
	if bytes.Contains(encoded, []byte(`"signature"`)) {
		t.Fatalf("encoded %s emits an empty signature", encoded)
	}
}

func TestToolCallRedactedThinkingRoundTrip(t *testing.T) {
	t.Parallel()
	original := event.AssistantMessage{
		ItemID: "a", TurnID: "t",
		ToolCalls:  []event.ToolCall{{ID: "c", Name: "exec", Args: jsontext.Value(`{"command":"ls"}`), RedactedThinking: []string{"enc-1", "enc-2"}}},
		Usage:      event.Usage{Input: 1},
		StopReason: "tool_calls",
	}
	encoded, err := event.Encode(original)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !bytes.Contains(encoded, []byte(`"redacted_thinking":["enc-1","enc-2"]`)) {
		t.Fatalf("encoded %s omits redacted_thinking", encoded)
	}
	decoded, err := event.Decode(encoded)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !reflect.DeepEqual(decoded, event.Event(original)) {
		t.Fatalf("round trip mismatch: %#v", decoded)
	}
	empty := original
	empty.ToolCalls = []event.ToolCall{{ID: "c", Name: "exec", Args: jsontext.Value(`{"command":"ls"}`), RedactedThinking: []string{""}}}
	if err := empty.Validate(); err == nil || !strings.Contains(err.Error(), "redacted_thinking[0] must not be empty") {
		t.Fatalf("validate empty redacted_thinking: %v", err)
	}
}
