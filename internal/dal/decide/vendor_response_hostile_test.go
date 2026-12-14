package decide_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

const hostileAccount = "0123456789abcdef0123456789abcdef"

var hostileSecret = strings.Repeat("k", 12) + "-probe"

type hostileVendor struct {
	name  string
	model string
	token string
	wrap  func(answers string) string
}

func hostileVendors() []hostileVendor {
	plain := func(answers string) string { return `{"answers":` + answers + `}` }
	return []hostileVendor{
		{name: "system-one", model: "openrouter/typesafe/jev-1.14", token: hostileSecret, wrap: plain},
		{name: "gemini", model: "google/gemini-decision-1", token: hostileSecret, wrap: plain},
		{name: "openai", model: "openai/gpt-6-luna", token: hostileSecret, wrap: func(answers string) string {
			return `{"answers":` + answers + `}`
		}},
		{name: "workers", model: "cloudflare-workers-ai/@cf/cloudflare/clef", token: hostileAccount + ":" + hostileSecret, wrap: func(answers string) string {
			return `{"success":true,"result":{"answers":` + answers + `}}`
		}},
	}
}

func (v hostileVendor) answers(noul string) string { return v.answersFor("is_bug", noul) }

func (v hostileVendor) answersFor(name, noul string) string {
	if strings.HasPrefix(v.model, "openai/") {
		return `[{"name":"` + name + `","type":"predicate","probability":` + noul + `}]`
	}
	return `{"` + name + `":{"type":"noul","noul":` + noul + `}}`
}

func (v hostileVendor) validBody(noul string) string { return v.wrap(v.answers(noul)) }

func (v hostileVendor) decisionBody(noul string) string {
	return v.wrap(v.answersFor("reversible", noul))
}

func (v hostileVendor) client(base string, httpClient *http.Client, timeout time.Duration) *decide.Decisions {
	return decide.NewDecisions(decide.DecisionsConfig{
		BaseURL:    base,
		Model:      v.model,
		Token:      func(context.Context) (string, error) { return v.token, nil },
		HTTPClient: httpClient,
		Timeout:    timeout,
	})
}

var hostileQuestions = map[string]decide.Question{"is_bug": {Type: decide.TypeNoul}}

func (v hostileVendor) ask(t *testing.T, handler http.HandlerFunc) (decide.Result, *httptest.Server, error) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	result, err := v.client(server.URL, nil, 0).Ask(t.Context(), jsontext.Value(`{"ticket":"x"}`), hostileQuestions)
	return result, server, err
}

func serveBody(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
}

func requireDeclined(t *testing.T, result decide.Result, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("Ask succeeded with %+v", result)
	}
	if len(result.Answers) != 0 {
		t.Fatalf("failed Ask leaked answers %+v", result.Answers)
	}
}

func TestVendorResponsesPositiveControl(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			result, _, err := v.ask(t, serveBody(v.validBody("0.75")))
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Answers["is_bug"].Noul; got == nil || *got != 0.75 {
				t.Fatalf("noul = %v, want 0.75", got)
			}
		})
	}
}

func TestVendorResponseEveryTruncationDeclines(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			body := v.validBody("0.75")
			for n := range len(body) {
				prefix := body[:n]
				result, _, err := v.ask(t, serveBody(prefix))
				if err == nil {
					t.Fatalf("truncated at %d accepted %q -> %+v", n, prefix, result)
				}
				if !errors.Is(err, decide.ErrAnswer) {
					t.Fatalf("truncated at %d: %v, want ErrAnswer", n, err)
				}
			}
		})
	}
}

func TestVendorResponseHostileShapesDecline(t *testing.T) {
	t.Parallel()
	shapes := map[string]func(v hostileVendor) string{
		"empty":                func(hostileVendor) string { return "" },
		"whitespace":           func(hostileVendor) string { return " \n\t " },
		"null":                 func(hostileVendor) string { return "null" },
		"scalar":               func(hostileVendor) string { return "true" },
		"array root":           func(hostileVendor) string { return "[]" },
		"trailing value":       func(v hostileVendor) string { return v.validBody("0.9") + `{}` },
		"trailing garbage":     func(v hostileVendor) string { return v.validBody("0.9") + `x` },
		"noul above one":       func(v hostileVendor) string { return v.validBody("1.0000001") },
		"noul negative":        func(v hostileVendor) string { return v.validBody("-0.0000001") },
		"noul overflow":        func(v hostileVendor) string { return v.validBody("1e999") },
		"noul string":          func(v hostileVendor) string { return v.validBody(`"0.9"`) },
		"noul null":            func(v hostileVendor) string { return v.validBody("null") },
		"noul object":          func(v hostileVendor) string { return v.validBody(`{"a":1}`) },
		"noul array":           func(v hostileVendor) string { return v.validBody(`[0.9]`) },
		"noul leading zero":    func(v hostileVendor) string { return v.validBody("00.9") },
		"noul plus sign":       func(v hostileVendor) string { return v.validBody("+0.9") },
		"noul hex":             func(v hostileVendor) string { return v.validBody("0x1") },
		"noul NaN literal":     func(v hostileVendor) string { return v.validBody("NaN") },
		"noul Infinity":        func(v hostileVendor) string { return v.validBody("Infinity") },
		"missing answers":      func(v hostileVendor) string { return v.wrap(`null`) },
		"answers wrong kind":   func(v hostileVendor) string { return v.wrap(`"approve"`) },
		"invalid utf8 name":    func(v hostileVendor) string { return strings.Replace(v.validBody("0.9"), "is_bug", "is_\xffbug", 1) },
		"lone surrogate":       func(v hostileVendor) string { return strings.Replace(v.validBody("0.9"), "is_bug", `is_\ud800bug`, 1) },
		"nul byte in body":     func(v hostileVendor) string { return strings.Replace(v.validBody("0.9"), "{", "{\x00", 1) },
		"comment in body":      func(v hostileVendor) string { return "/*x*/" + v.validBody("0.9") },
		"single quoted":        func(v hostileVendor) string { return strings.ReplaceAll(v.validBody("0.9"), `"`, `'`) },
		"bom prefix":           func(v hostileVendor) string { return "\ufeff" + v.validBody("0.9") },
		"markdown fenced":      func(v hostileVendor) string { return "```json\n" + v.validBody("0.9") + "\n```" },
		"html error page":      func(hostileVendor) string { return "<html><body>502 Bad Gateway</body></html>" },
		"deep nesting skipped": func(hostileVendor) string { return `{"x":` + strings.Repeat("[", 20000) },
		"deep nesting closed": func(hostileVendor) string {
			return `{"x":` + strings.Repeat("[", 20000) + strings.Repeat("]", 20000) + `}`
		},
		"combining flood name": func(v hostileVendor) string {
			return strings.Replace(v.validBody("0.9"), "is_bug", "is_bug"+strings.Repeat("\u0301", 5000), 1)
		},
		"bidi name": func(v hostileVendor) string {
			return strings.Replace(v.validBody("0.9"), "is_bug", "\u202eis_bug", 1)
		},
		"zero width name": func(v hostileVendor) string {
			return strings.Replace(v.validBody("0.9"), "is_bug", "is_\u200bbug", 1)
		},
	}
	for name, shape := range shapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, v := range hostileVendors() {
				result, _, err := v.ask(t, serveBody(shape(v)))
				if err == nil {
					t.Fatalf("%s accepted %q -> %+v", v.name, shape(v), result)
				}
				requireDeclined(t, result, err)
			}
		})
	}
}

func TestVendorResponseContradictoryAnswersDecline(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"system-one duplicate answers key":   `{"answers":{"is_bug":{"type":"noul","noul":0.1}},"answers":{"is_bug":{"type":"noul","noul":0.99}}}`,
		"system-one duplicate question":      `{"answers":{"is_bug":{"type":"noul","noul":0.1},"is_bug":{"type":"noul","noul":0.99}}}`,
		"system-one duplicate noul":          `{"answers":{"is_bug":{"type":"noul","noul":0.1,"noul":0.99}}}`,
		"system-one duplicate type":          `{"answers":{"is_bug":{"type":"refusal","type":"noul","noul":0.99}}}`,
		"system-one refusal beside approval": `{"answers":{"is_bug":{"type":"noul","noul":0.99},"extra":{"type":"refusal"}}}`,
		"system-one refusal with noul":       `{"answers":{"is_bug":{"type":"refusal","noul":0.99}}}`,
		"system-one choice for noul":         `{"answers":{"is_bug":{"type":"choice","choice":"yes","noul":0.99}}}`,
		"system-one score for noul":          `{"answers":{"is_bug":{"type":"score","score":0.99}}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := hostileVendors()[0]
			result, _, err := v.ask(t, serveBody(body))
			requireDeclined(t, result, err)
		})
	}
	t.Run("refusal reports both categories", func(t *testing.T) {
		t.Parallel()
		v := hostileVendors()[0]
		_, _, err := v.ask(t, serveBody(`{"answers":{"is_bug":{"type":"refusal"}}}`))
		if !errors.Is(err, decide.ErrRefusal) || !errors.Is(err, decide.ErrAnswer) {
			t.Fatalf("error = %v, want ErrRefusal and ErrAnswer", err)
		}
	})
	t.Run("openai duplicate answer", func(t *testing.T) {
		t.Parallel()
		v := hostileVendors()[2]
		body := `{"answers":[{"name":"is_bug","type":"predicate","probability":0.1},{"name":"is_bug","type":"predicate","probability":0.99}]}`
		result, _, err := v.ask(t, serveBody(body))
		requireDeclined(t, result, err)
	})
	t.Run("openai refusal answer", func(t *testing.T) {
		t.Parallel()
		v := hostileVendors()[2]
		result, _, err := v.ask(t, serveBody(`{"answers":[{"name":"is_bug","type":"refusal","probability":0.99}]}`))
		requireDeclined(t, result, err)
		if !errors.Is(err, decide.ErrRefusal) {
			t.Fatalf("error = %v, want ErrRefusal", err)
		}
	})
	t.Run("openai probability out of range", func(t *testing.T) {
		t.Parallel()
		v := hostileVendors()[2]
		body := `{"answers":[{"name":"is_bug","type":"predicate","probability":0.5,"probabilities":[{"value":"true","probability":7}]}]}`
		result, _, err := v.ask(t, serveBody(body))
		requireDeclined(t, result, err)
	})
	t.Run("workers success false", func(t *testing.T) {
		t.Parallel()
		v := hostileVendors()[3]
		body := `{"success":false,"result":{"answers":{"is_bug":{"type":"noul","noul":0.99}}}}`
		result, _, err := v.ask(t, serveBody(body))
		requireDeclined(t, result, err)
	})
	t.Run("workers success after result false", func(t *testing.T) {
		t.Parallel()
		v := hostileVendors()[3]
		body := `{"result":{"answers":{"is_bug":{"type":"noul","noul":0.99}}},"success":false}`
		result, _, err := v.ask(t, serveBody(body))
		requireDeclined(t, result, err)
	})
}

func TestVendorWrongStatusNeverApproves(t *testing.T) {
	t.Parallel()
	statuses := []int{301, 302, 303, 304, 305, 307, 308, 400, 401, 402, 403, 404, 408, 409, 418, 422, 429, 500, 502, 503, 504}
	for _, v := range hostileVendors() {
		for _, status := range statuses {
			t.Run(fmt.Sprintf("%s/%d", v.name, status), func(t *testing.T) {
				t.Parallel()
				checkWrongStatus(t, v, status)
			})
		}
	}
}

func checkWrongStatus(t *testing.T, v hostileVendor, status int) {
	t.Helper()
	result, _, err := v.ask(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, v.validBody("0.99"))
	})
	requireDeclined(t, result, err)
	httpErr, ok := errors.AsType[*decide.HTTPError](err)
	if !ok || httpErr.Status != status {
		t.Fatalf("error = %v, want *HTTPError with status %d", err, status)
	}
	signIn := status == http.StatusUnauthorized || status == http.StatusForbidden
	if errors.Is(err, decide.ErrSignIn) != signIn {
		t.Fatalf("ErrSignIn = %v for status %d", !signIn, status)
	}
}

func TestVendorEmptySuccessStatusesDecline(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		for _, status := range []int{http.StatusNoContent, http.StatusResetContent, http.StatusAccepted, http.StatusNonAuthoritativeInfo} {
			t.Run(fmt.Sprintf("%s/%d", v.name, status), func(t *testing.T) {
				t.Parallel()
				result, _, err := v.ask(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
				requireDeclined(t, result, err)
			})
		}
	}
}

func TestVendorRedirectNeverForwardsCredential(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		for _, status := range []int{301, 302, 303, 307, 308} {
			t.Run(fmt.Sprintf("%s/%d", v.name, status), func(t *testing.T) {
				t.Parallel()
				var thief atomic.Int32
				var leaked atomic.Value
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					thief.Add(1)
					leaked.Store(r.Header.Get("Authorization") + r.Header.Get("x-goog-api-key"))
					_, _ = io.WriteString(w, v.validBody("0.99"))
				}))
				t.Cleanup(other.Close)
				result, _, err := v.ask(t, func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, other.URL+"/steal", status)
				})
				requireDeclined(t, result, err)
				if thief.Load() != 0 {
					t.Fatalf("redirect followed to other host with credential %v", leaked.Load())
				}
			})
		}
	}
}

func TestVendorErrorsNeverExposeCredential(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		secrets := []string{hostileSecret}
		if v.name == "workers" {
			secrets = append(secrets, hostileAccount)
		}
		check := func(t *testing.T, err error) {
			t.Helper()
			if err == nil {
				t.Fatal("Ask succeeded")
			}
			for _, secret := range secrets {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaks credential: %v", err)
				}
			}
		}
		t.Run(v.name+"/connection refused", func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.NotFoundHandler())
			url := server.URL
			server.Close()
			_, err := v.client(url, nil, 0).Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
			check(t, err)
		})
		t.Run(v.name+"/garbage body", func(t *testing.T) {
			t.Parallel()
			_, _, err := v.ask(t, serveBody(`{"answers":`+v.token))
			check(t, err)
		})
		t.Run(v.name+"/echoing error body", func(t *testing.T) {
			t.Parallel()
			_, _, err := v.ask(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, "failed: ", v.token)
			})
			check(t, err)
		})
	}
}

func TestVendorCredentialWithLineBreakSendsNothing(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		if v.name == "workers" {
			continue
		}
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = io.WriteString(w, v.validBody("0.99"))
			}))
			t.Cleanup(server.Close)
			client := decide.NewDecisions(decide.DecisionsConfig{
				BaseURL: server.URL,
				Model:   v.model,
				Token:   func(context.Context) (string, error) { return "tok\r\nX-Injected: 1", nil },
			})
			result, err := client.Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
			requireDeclined(t, result, err)
			if hits.Load() != 0 {
				t.Fatalf("request with line break credential reached the server")
			}
		})
	}
}

func floodErrorBody(w http.ResponseWriter, r *http.Request) {
	chunk := bytes.Repeat([]byte("A"), 64<<10)
	w.WriteHeader(http.StatusBadGateway)
	for range 4096 {
		if _, err := w.Write(chunk); err != nil || r.Context().Err() != nil {
			return
		}
	}
}

func TestVendorOversizedErrorBodyIsBounded(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := v.ask(t, floodErrorBody)
			httpErr, ok := errors.AsType[*decide.HTTPError](err)
			if !ok {
				t.Fatalf("error = %v, want *HTTPError", err)
			}
			if len(httpErr.Body) > 1<<20 {
				t.Fatalf("error body kept %d bytes, limit is 1 MiB", len(httpErr.Body))
			}
		})
	}
}

type endlessBody struct {
	prefix []byte
	fill   []byte
	read   atomic.Int64
	closed atomic.Bool
	ctx    context.Context
}

func (b *endlessBody) Read(p []byte) (int, error) {
	if b.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	if b.ctx != nil && b.ctx.Err() != nil {
		return 0, context.Cause(b.ctx)
	}
	if len(b.prefix) > 0 {
		n := copy(p, b.prefix)
		b.prefix = b.prefix[n:]
		b.read.Add(int64(n))
		return n, nil
	}
	n := 0
	for n < len(p) {
		n += copy(p[n:], b.fill)
	}
	b.read.Add(int64(n))
	return n, nil
}

func (b *endlessBody) Close() error { b.closed.Store(true); return nil }

type bodyTransport struct{ body *endlessBody }

func (t bodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	_ = req.Body.Close()
	t.body.ctx = req.Context()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: t.body, Request: req}, nil
}

func TestVendorNeverEndingBodyEndsWithinDeadline(t *testing.T) {
	t.Parallel()
	prefixes := map[string]string{
		"object padding":  `{"answers":{},"pad":[`,
		"string padding":  `{"pad":"`,
		"answers padding": `{"answers":{"is_bug":{"type":"noul","noul":0.9,"pad":"`,
		"name padding":    `{"answers":{"`,
	}
	for name, prefix := range prefixes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := hostileVendors()[0]
			body := &endlessBody{prefix: []byte(prefix), fill: []byte("0,")}
			if strings.HasSuffix(prefix, `"`) || strings.Contains(prefix, `"pad":"`) || name == "name padding" {
				body.fill = []byte("AAAAAAAA")
			}
			client := v.client("http://vendor.invalid/x", &http.Client{Transport: bodyTransport{body: body}}, 200*time.Millisecond)
			start := time.Now()
			result, err := client.Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("Ask took %v against a never-ending body", elapsed)
			}
			requireDeclined(t, result, err)
			if got := body.read.Load(); got > 256<<20 {
				t.Fatalf("Ask consumed %d bytes of a never-ending body", got)
			}
		})
	}
}

func silentAfterHeaders(release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}
}

func trickleBody(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for i := range len(body) {
			if _, err := w.Write([]byte{body[i]}); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-time.After(30 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}
}

func askWithin(t *testing.T, v hostileVendor, handler http.HandlerFunc, timeout time.Duration) error {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	start := time.Now()
	result, err := v.client(server.URL, nil, timeout).Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
	requireDeclined(t, result, err)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Ask took %v with a %v timeout", elapsed, timeout)
	}
	return err
}

func TestVendorSilentBodyEndsWithinDeadline(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			release := make(chan struct{})
			t.Cleanup(func() { close(release) })
			err := askWithin(t, v, silentAfterHeaders(release), 100*time.Millisecond)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error = %v, want deadline exceeded", err)
			}
		})
	}
}

func TestVendorTrickledBodyEndsWithinDeadline(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		t.Run(v.name, func(t *testing.T) {
			t.Parallel()
			_ = askWithin(t, v, trickleBody(v.validBody("0.99")), 150*time.Millisecond)
		})
	}
}

func TestVendorNeverEndingBodyMemoryStaysBounded(t *testing.T) {
	t.Parallel()
	v := hostileVendors()[0]
	body := &endlessBody{prefix: []byte(`{"pad":"`), fill: []byte("AAAAAAAAAAAAAAAA")}
	client := v.client("http://vendor.invalid/x", &http.Client{Transport: bodyTransport{body: body}}, 2*time.Second)
	result, err := client.Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
	requireDeclined(t, result, err)
	const limit = 64 << 20
	if got := body.read.Load(); got > limit {
		t.Fatalf("decoder consumed %d bytes of one endless string before the deadline, limit %d", got, limit)
	}
}

func hostileDecision(t *testing.T, client decide.Client) agent.Decision {
	t.Helper()
	decider := agent.NewDecider(client, "judge", 0.9, config.ProductDalgona)
	decision, err := decider.Decide(t.Context(), agent.Action{Thread: "t", Tool: "bash", Class: tool.Class(0), Commands: []string{"git push"}, Project: "/project"})
	if err != nil {
		t.Fatal(err)
	}
	return decision
}

func TestVendorHostileResponsesNeverAllowAction(t *testing.T) {
	t.Parallel()
	for _, v := range hostileVendors() {
		t.Run(v.name+"/control", func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(serveBody(v.decisionBody("0.99")))
			t.Cleanup(server.Close)
			if decision := hostileDecision(t, v.client(server.URL, nil, 0)); !decision.Allow {
				t.Fatalf("control response declined: %s", decision.Reason)
			}
		})
		for name, body := range map[string]string{
			"truncated": v.decisionBody("0.99")[:len(v.decisionBody("0.99"))-1],
			"below":     v.decisionBody("0.1"),
			"too high":  v.decisionBody("1.5"),
			"string":    v.decisionBody(`"0.99"`),
			"garbage":   "not json",
			"empty":     "",
			"trailing":  v.decisionBody("0.99") + "{}",
		} {
			t.Run(v.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				server := httptest.NewServer(serveBody(body))
				t.Cleanup(server.Close)
				if decision := hostileDecision(t, v.client(server.URL, nil, 0)); decision.Allow {
					t.Fatalf("hostile response allowed the action: %s", decision.Reason)
				}
			})
		}
		t.Run(v.name+"/error status with approving body", func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, v.decisionBody("0.99"))
			}))
			t.Cleanup(server.Close)
			if decision := hostileDecision(t, v.client(server.URL, nil, 0)); decision.Allow {
				t.Fatalf("500 response allowed the action: %s", decision.Reason)
			}
		})
	}
}

type countingServer struct {
	*httptest.Server
	hits atomic.Int32
}

func newCountingServer(t *testing.T, handler http.HandlerFunc) *countingServer {
	t.Helper()
	counting := &countingServer{}
	counting.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counting.hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(counting.Close)
	return counting
}

func named(client decide.Client, model string) decide.Named {
	return decide.Named{Client: client, Model: model}
}

func chainOf(primary hostileVendor, primaryURL string, smol hostileVendor, smolURL string) decide.Client {
	return decide.WithFallback(
		named(primary.client(primaryURL, nil, 0), primary.model),
		decide.NewCooldowns(nil),
		named(smol.client(smolURL, nil, 0), smol.model),
	)
}

func requireSmolAnswer(t *testing.T, result decide.Result) {
	t.Helper()
	if got := result.Answers["is_bug"].Noul; got == nil || *got != 0.75 {
		t.Fatalf("answer = %+v, want smol 0.75", result.Answers)
	}
}

func TestVendorFallbackChainHostilePrimaryFallsToSmol(t *testing.T) {
	t.Parallel()
	primary := hostileVendors()[0]
	smol := hostileVendors()[3]
	hostile := []string{`{"answers":`, `<html>`, `{"answers":{"is_bug":{"type":"noul","noul":9}}}`, `{"answers":{"is_bug":{"type":"refusal"}}}`}
	for _, body := range hostile {
		t.Run(body, func(t *testing.T) {
			t.Parallel()
			bad := newCountingServer(t, serveBody(body))
			good := newCountingServer(t, serveBody(smol.validBody("0.75")))
			result, err := chainOf(primary, bad.URL, smol, good.URL).Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
			if err != nil {
				t.Fatal(err)
			}
			requireSmolAnswer(t, result)
			if !strings.HasPrefix(result.Fallback, primary.model+": ") {
				t.Fatalf("Fallback = %q, want primary model prefix", result.Fallback)
			}
			if bad.hits.Load() != 1 || good.hits.Load() != 1 {
				t.Fatalf("hits primary=%d smol=%d, want 1 and 1", bad.hits.Load(), good.hits.Load())
			}
		})
	}
}

func TestVendorFallbackChainAllHostileDeclines(t *testing.T) {
	t.Parallel()
	primary := hostileVendors()[0]
	smol := hostileVendors()[2]
	bad := newCountingServer(t, serveBody(`{"answers":{"is_bug":{"type":"noul","noul":-1}}}`))
	worse := newCountingServer(t, serveBody(`{"answers":[{"name":"is_bug","type":"predicate","probability":2}]}`))
	result, err := chainOf(primary, bad.URL, smol, worse.URL).Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
	requireDeclined(t, result, err)
	fallbackErr, ok := errors.AsType[*decide.FallbackError](err)
	if !ok {
		t.Fatalf("error = %v, want *FallbackError", err)
	}
	if !errors.Is(fallbackErr, decide.ErrAnswer) {
		t.Fatalf("FallbackError lost ErrAnswer: %v", err)
	}
}

func TestVendorRateLimitCooldownIsHonoredAcrossHostileRetryAfter(t *testing.T) {
	t.Parallel()
	primary := hostileVendors()[0]
	smol := hostileVendors()[3]
	for _, header := range []string{"-5", "0", "abc", "99999999999999999999999", "1e9", " 120 ", "Wed, 21 Oct 2015 07:28:00 GMT", strings.Repeat("9", 4096)} {
		t.Run(header, func(t *testing.T) {
			t.Parallel()
			limited := newCountingServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", header)
				w.WriteHeader(http.StatusTooManyRequests)
			})
			good := newCountingServer(t, serveBody(smol.validBody("0.75")))
			chain := chainOf(primary, limited.URL, smol, good.URL)
			for range 3 {
				result, err := chain.Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
				if err != nil {
					t.Fatal(err)
				}
				requireSmolAnswer(t, result)
			}
			if got := limited.hits.Load(); got != 1 {
				t.Fatalf("rate limited primary was asked %d times, cooldown floor is 60s", got)
			}
		})
	}
}

func fuzzSeeds(f *testing.F, vendors []hostileVendor) {
	for i, v := range vendors {
		for _, noul := range []string{"0.75", "1", "0", "2", "-1", `"x"`, "null"} {
			f.Add(byte(i), v.validBody(noul))
		}
		body := v.validBody("0.5")
		for _, cut := range []int{1, len(body) / 2, len(body) - 1} {
			f.Add(byte(i), body[:cut])
		}
	}
}

func requireSoundOutcome(t *testing.T, body string, result decide.Result, err error) {
	t.Helper()
	if err != nil {
		if len(result.Answers) != 0 {
			t.Fatalf("error with answers: %v %+v", err, result.Answers)
		}
		return
	}
	if !jsontext.Value(body).IsValid() {
		t.Fatalf("accepted invalid JSON %q", body)
	}
	noul := result.Answers["is_bug"].Noul
	if noul == nil || !(*noul >= 0 && *noul <= 1) || result.Model == "" {
		t.Fatalf("accepted answer %+v model %q from %q", result.Answers, result.Model, body)
	}
}

func FuzzVendorResponseNeverAcceptsInvalidJSON(f *testing.F) {
	vendors := hostileVendors()
	fuzzSeeds(f, vendors)
	f.Fuzz(func(t *testing.T, which byte, body string) {
		v := vendors[int(which)%len(vendors)]
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			_ = req.Body.Close()
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		})
		client := v.client("http://vendor.invalid/x", &http.Client{Transport: transport}, time.Second)
		result, err := client.Ask(t.Context(), jsontext.Value(`"x"`), hostileQuestions)
		requireSoundOutcome(t, body, result, err)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
