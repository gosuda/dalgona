package model

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func failureOf(provider string, status int, body string) AttemptResult {
	resp := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
	return HTTPFailure(provider, resp)
}

func TestHTTPFailureShapesTheProviderError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		provider string
		status   int
		body     string
		want     string
	}{
		{
			name: "pretty printed quota body", provider: "chatcompat", status: 402,
			body: "{\n        \"error\": {\n          \"code\": \"insufficient_quota\",\n          \"message\": \"quota exhausted\"\n        }\n      }",
			want: "chatcompat: status 402: insufficient_quota: quota exhausted",
		},
		{
			name: "openai code beats type", provider: "openai", status: 401,
			body: `{"error":{"message":"Incorrect API key provided.","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`,
			want: "openai: status 401: invalid_api_key: Incorrect API key provided.",
		},
		{
			name: "anthropic type when no code", provider: "anthropic", status: 529,
			body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`,
			want: "anthropic: status 529: overloaded_error: Overloaded",
		},
		{
			name: "google status word beats the numeric code", provider: "google", status: 429,
			body: `{"error":{"code":429,"message":"Resource has been exhausted (e.g. check quota).","status":"RESOURCE_EXHAUSTED"}}`,
			want: "google: status 429: RESOURCE_EXHAUSTED: Resource has been exhausted (e.g. check quota).",
		},
		{
			name: "numeric code equal to the status is dropped", provider: "antigravity", status: 403,
			body: `{"error":{"code":403,"message":"PERMISSION_DENIED"}}`,
			want: "antigravity: status 403: PERMISSION_DENIED",
		},
		{
			name: "numeric code that differs from the status stays", provider: "chatcompat", status: 400,
			body: `{"error":{"code":1302,"message":"too fast"}}`,
			want: "chatcompat: status 400: 1302: too fast",
		},
		{
			name: "message only", provider: "chatcompat", status: 404,
			body: `{"error":{"message":"model not found"}}`,
			want: "chatcompat: status 404: model not found",
		},
		{
			name: "error member is a string", provider: "chatcompat", status: 404,
			body: `{"error":"model not found"}`,
			want: "chatcompat: status 404: model not found",
		},
		{
			name: "top level fields", provider: "chatcompat", status: 400,
			body: `{"object":"error","message":"bad request","type":"BadRequestError","param":null,"code":400}`,
			want: "chatcompat: status 400: BadRequestError: bad request",
		},
		{
			name: "code only", provider: "chatcompat", status: 402,
			body: `{"error":{"code":"insufficient_quota"}}`,
			want: "chatcompat: status 402: insufficient_quota",
		},
		{
			name: "message with line breaks and tabs", provider: "cursor", status: 400,
			body: `{"error":{"code":"bad","message":"first\nsecond\t third"}}`,
			want: "cursor: status 400: bad: first second third",
		},
		{
			name: "plain text", provider: "google", status: 500,
			body: "upstream boom",
			want: "google: status 500: upstream boom",
		},
		{
			name: "plain text on several rows", provider: "devin", status: 502,
			body: "<html>\n  <body>Bad Gateway</body>\r\n</html>\n",
			want: "devin: status 502: <html> <body>Bad Gateway</body> </html>",
		},
		{
			name: "json without a known member", provider: "chatcompat", status: 400,
			body: "{\n  \"detail\": [\n    \"bad\"\n  ]\n}",
			want: `chatcompat: status 400: { "detail": [ "bad" ] }`,
		},
		{
			name: "message member that is not text", provider: "chatcompat", status: 400,
			body: `{"error":{"message":{"a":1}}}`,
			want: `chatcompat: status 400: {"error":{"message":{"a":1}}}`,
		},
		{
			name: "empty body", provider: "chatcompat", status: 503,
			body: "  \n",
			want: "chatcompat: status 503",
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := failureOf(test.provider, test.status, test.body)
			got := result.Err.Error()
			if got != test.want {
				t.Fatalf("HTTPFailure(%q, %d, %q) = %q, want %q", test.provider, test.status, test.body, got, test.want)
			}
			if strings.ContainsAny(got, "\r\n\t") {
				t.Fatalf("message %q spans more than one row", got)
			}
			if string(result.Body) != test.body || result.Status != test.status {
				t.Fatalf("result kept status %d and body %q, want %d and %q", result.Status, result.Body, test.status, test.body)
			}
		})
	}
}

func TestHTTPFailureBoundsTheDetail(t *testing.T) {
	t.Parallel()
	const detailRunes = 400
	body := strings.Repeat("é", 5000)
	got := failureOf("chatcompat", 500, body).Err.Error()
	prefix := "chatcompat: status 500: "
	detail, found := strings.CutPrefix(got, prefix)
	if !found || !strings.HasSuffix(detail, "...") || !utf8.ValidString(detail) {
		t.Fatalf("message %q lacks the prefix, the cut mark, or valid UTF-8", got)
	}
	if runes := utf8.RuneCountInString(strings.TrimSuffix(detail, "...")); runes != detailRunes {
		t.Fatalf("detail holds %d characters before the cut mark, want %d", runes, detailRunes)
	}
	exact := strings.Repeat("x", detailRunes)
	if got := failureOf("chatcompat", 500, exact).Err.Error(); got != prefix+exact {
		t.Fatalf("a detail of exactly %d characters was cut: %q", detailRunes, got)
	}
}

func TestHTTPFailureKeepsTheVerdictOfTheRawBody(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
		body   string
		want   Verdict
	}{
		{name: "payment required", status: 402, body: `{"error":{"code":"insufficient_quota","message":"quota exhausted"}}`, want: Terminal},
		{name: "quota on 429", status: 429, body: `{"error":{"code":"insufficient_quota","message":"quota exhausted"}}`, want: Terminal},
		{name: "rate limit on 429", status: 429, body: `{"error":{"message":"slow down"}}`, want: Retry},
		{name: "overflow", status: 400, body: `{"error":{"code":"context_length_exceeded","message":"too long"}}`, want: Overflow},
		{name: "forbidden", status: 403, body: `{"error":{"message":"no"}}`, want: Auth},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyAttempt(failureOf("chatcompat", test.status, test.body)); got != test.want {
				t.Fatalf("classifyAttempt(%d, %q) = %v, want %v", test.status, test.body, got, test.want)
			}
		})
	}
}
