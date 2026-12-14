package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestClassifyReadsOnlyErrorObjectsBelowStatus400(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		body string
		want Verdict
	}{
		{name: "refusal text with status code", body: `{"type":"response.refusal.delta","delta":"upstream status: 503"}`, want: Terminal},
		{name: "refusal text with overflow phrase", body: `{"type":"response.refusal.delta","delta":"prompt is too long"}`, want: Terminal},
		{name: "tool arguments string", body: `{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{\"code\":500,\"error\":{\"code\":503}}"}}]},"finish_reason":"tool_calls"}]}`, want: Terminal},
		{name: "tool input object with error member", body: `{"type":"content_block_start","content_block":{"type":"tool_use","input":{"error":{"code":503}}}}`, want: Terminal},
		{name: "blocked prompt with model text", body: `{"promptFeedback":{"blockReason":"SAFETY"},"candidates":[{"content":{"parts":[{"text":"context_length_exceeded code: 529"}]}}]}`, want: Terminal},
		{name: "code member on a non-error event", body: `{"type":"response.output_text.delta","code":"503","message":"prompt is too long"}`, want: Terminal},
		{name: "failed response echoes instructions", body: `{"type":"response.failed","response":{"error":{"code":"server_error","message":"failed"},"instructions":"on status: 503 say prompt is too long"}}`, want: Terminal},
		{name: "truncated event", body: `{"error":{"code":503}`, want: Terminal},
		{name: "protobuf frame with model text", body: "\n\x12prompt is too long", want: Terminal},
		{name: "error object overflow", body: `{"type":"response.failed","response":{"error":{"code":"context_length_exceeded","message":"too many tokens"},"output":[]}}`, want: Overflow},
		{name: "error event overflow", body: `{"type":"error","code":"context_length_exceeded","message":"too many tokens"}`, want: Overflow},
		{name: "error event numeric code", body: `{"type":"error","code":"503","message":"busy"}`, want: Retry},
		{name: "wrapped error object", body: `{"response":{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}}`, want: Retry},
		{name: "error object in array", body: `[{"candidates":[]},{"error":{"code":503,"status":"UNAVAILABLE"}}]`, want: Retry},
		{name: "error object quota", body: `{"error":{"code":429,"type":"insufficient_quota"}}`, want: Terminal},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := Classify(200, []byte(test.body)); got != test.want {
				t.Fatalf("Classify(200, %q) = %v, want %v", test.body, got, test.want)
			}
		})
	}
}

func TestRunRetriesStopsOnModelTextInFailingEvent(t *testing.T) {
	t.Parallel()
	for _, delta := range []string{"upstream status: 503", "prompt is too long"} {
		var attempts int
		body := []byte(`{"type":"response.refusal.delta","delta":"` + delta + `"}`)
		result := RunRetries(t.Context(), RetryOptions{Sleep: func(context.Context, time.Duration) error { return nil }}, func(context.Context) AttemptResult {
			attempts++
			return AttemptResult{Status: 200, Body: body, Err: errors.New("openai: refusal")}
		})
		if attempts != 1 || result.Err == nil || Classify(result.Status, result.Body) != Terminal {
			t.Fatalf("delta %q: attempts = %d, err = %v, verdict = %v; want 1 attempt and Terminal", delta, attempts, result.Err, Classify(result.Status, result.Body))
		}
	}
}

func TestClassifyAttemptIgnoresTransientTextOnHTTPFailureStatus(t *testing.T) {
	t.Parallel()
	control := AttemptResult{Status: 400, Err: errors.New("antigravity: /v1internal:loadCodeAssist: http 400: request timeout")}
	if got := classifyAttempt(control); got != Terminal {
		t.Fatalf("classifyAttempt(http 400 with timeout text) = %v, want Terminal", got)
	}
	withBody := AttemptResult{Status: 404, Body: []byte("upstream timeout"), Err: errors.New("devin: /GetUserJwt: http 404: upstream timeout")}
	if got := classifyAttempt(withBody); got != Terminal {
		t.Fatalf("classifyAttempt(http 404 with timeout body) = %v, want Terminal", got)
	}
}

func TestClassifyAttemptRetriesMarkedTransportText(t *testing.T) {
	t.Parallel()
	eof := AttemptResult{Err: fmt.Errorf("google: read: %w", io.ErrUnexpectedEOF)}
	if got := classifyAttempt(eof); got != Retry {
		t.Fatalf("classifyAttempt(unexpected EOF) = %v, want Retry", got)
	}
	reset := &os.SyscallError{Syscall: "read", Err: syscall.ECONNRESET}
	resetResult := AttemptResult{Err: reset}
	if got := classifyAttempt(resetResult); got != Retry {
		t.Fatalf("classifyAttempt(connection reset) = %v, want Retry", got)
	}
	plain := AttemptResult{Err: errors.New("connection reset by peer")}
	if got := classifyAttempt(plain); got != Terminal {
		t.Fatalf("classifyAttempt(unmarked text) = %v, want Terminal", got)
	}
}
