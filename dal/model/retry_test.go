package model

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestClassifyHTTP413AndOverflowPhrasings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
		body   string
		want   Verdict
	}{
		{name: "http 413 empty body", status: http.StatusRequestEntityTooLarge, want: Overflow},
		{name: "http 413 json body", status: http.StatusRequestEntityTooLarge, body: `{"error":{"type":"request_too_large","message":"Request exceeds maximum size"}}`, want: Overflow},
		{name: "sse error status 413", status: http.StatusOK, body: `{"type":"error","code":413,"message":"Request too large"}`, want: Overflow},
		{name: "sse error code 412 stays terminal", status: http.StatusOK, body: `{"type":"error","code":412,"message":"Precondition failed"}`, want: Terminal},
		{name: "sse error code 4130 stays terminal", status: http.StatusOK, body: `{"type":"error","code":4130,"message":"Custom error"}`, want: Terminal},
		{name: "stream status=4131 stays terminal", status: http.StatusOK, body: `{"type":"error","message":"status=4131 error"}`, want: Terminal},
		{name: "4130 followed by 413 matches overflow", status: http.StatusOK, body: `{"type":"error","status":4130,"code":413}`, want: Overflow},
		{name: "non error refusal with 413", status: http.StatusOK, body: `{"type":"response.refusal.delta","delta":"code: 413 payload too large"}`, want: Terminal},
		{name: "openai max context length", status: http.StatusBadRequest, body: `{"error":{"message":"This model's maximum context length is 128000 tokens. However, your messages resulted in 135000 tokens."}}`, want: Overflow},
		{name: "openai context window exceeded", status: http.StatusBadRequest, body: `{"error":{"code":"context_window_exceeded","message":"Your input exceeds the context window of this model."}}`, want: Overflow},
		{name: "openai input too long", status: http.StatusBadRequest, body: `{"error":{"message":"input is too long for model"}}`, want: Overflow},
		{name: "anthropic max_tokens context limit", status: http.StatusBadRequest, body: `{"type":"error","error":{"type":"invalid_request_error","message":"input length and max_tokens exceed context limit: 210000 > 200000"}}`, want: Overflow},
		{name: "anthropic request too large", status: http.StatusBadRequest, body: `{"type":"error","error":{"type":"request_too_large"}}`, want: Overflow},
		{name: "gemini token count exceeds", status: http.StatusBadRequest, body: `{"error":{"status":"INVALID_ARGUMENT","message":"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576)."}}`, want: Overflow},
		{name: "gemini payload size exceeds", status: http.StatusBadRequest, body: `{"error":{"status":"INVALID_ARGUMENT","message":"Request payload size exceeds the limit: 20971520 bytes."}}`, want: Overflow},
		{name: "input_too_large overflow", status: http.StatusBadRequest, body: `{"error":{"code":"input_too_large","message":"Prompt exceeds 1000000 tokens"}}`, want: Overflow},
		{name: "non error refusal with input_too_large stays terminal", status: http.StatusOK, body: `{"type":"response.refusal.delta","delta":"input_too_large"}`, want: Terminal},
		{name: "429 tpm rate limit stays retry", status: http.StatusTooManyRequests, body: `{"error":{"type":"rate_limit_error","message":"Request too large for gpt-4o on tokens per min (TPM): Limit 30000, Requested 45000."}}`, want: Retry},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Classify(tc.status, []byte(tc.body)); got != tc.want {
				t.Fatalf("Classify(%d, %q) = %v, want %v", tc.status, tc.body, got, tc.want)
			}
		})
	}
}

func TestRunRetriesReplaySafetyVeto(t *testing.T) {
	t.Parallel()
	netErr := &url.Error{Op: "Post", URL: "https://example.com/v1", Err: errors.New("connection reset by peer")}
	noSleep := func(context.Context, time.Duration) error { return nil }

	t.Run("replay watch false vetoes retry", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		var safe atomic.Bool
		safe.Store(true)
		ctx := WithRetryWatch(t.Context(), RetryWatch{ReplaySafe: safe.Load})
		result := RunRetries(ctx, RetryOptions{Sleep: noSleep}, func(context.Context) AttemptResult {
			attempts.Add(1)
			safe.Store(false)
			return AttemptResult{Err: netErr}
		})
		if attempts.Load() != 1 || result.Err == nil {
			t.Fatalf("attempts = %d, err = %v; want 1 attempt when ReplaySafe turns false", attempts.Load(), result.Err)
		}
	})

	t.Run("replay watch true allows retry", func(t *testing.T) {
		t.Parallel()
		var attempts atomic.Int32
		ctx := WithRetryWatch(t.Context(), RetryWatch{ReplaySafe: func() bool { return true }})
		result := RunRetries(ctx, RetryOptions{Sleep: noSleep}, func(context.Context) AttemptResult {
			attempts.Add(1)
			return AttemptResult{Err: netErr}
		})
		if attempts.Load() != 4 || result.Err == nil {
			t.Fatalf("attempts = %d, err = %v; want 4 attempts when ReplaySafe stays true", attempts.Load(), result.Err)
		}
	})
}
