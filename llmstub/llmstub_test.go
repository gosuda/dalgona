package llmstub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	json "encoding/json/v2"
)

const (
	testKey    = "dummy"
	modelsJSON = `"models":[{"id":"qwen-test","context_length":32000}]`
	userHello  = `{"messages":[{"role":"user","content":"hello"}]}`
	chatRoute  = "POST /v1/chat/completions"
	modelRoute = "GET /v1/models"
)

func expectParseError(t *testing.T, src, want string) {
	t.Helper()
	_, err := Parse("test", []byte(src))
	if err == nil {
		t.Fatalf("Parse accepted %s", src)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to contain %q", err, want)
	}
}

func mustParse(t *testing.T, src string) Script {
	t.Helper()
	script, err := Parse("test", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return script
}

func serve(t *testing.T, h http.Handler, route, auth, body string) *httptest.ResponseRecorder {
	t.Helper()
	method, path, _ := strings.Cut(route, " ")
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestParseRejectsStepWithTwoKinds(t *testing.T) {
	t.Parallel()
	expectParseError(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"text":"a","reasoning":"b"},{"finish":"stop"}]}]}`, "turn 1: step 1: needs exactly one of")
}

func TestParseRejectsStatusTurnWithSteps(t *testing.T) {
	t.Parallel()
	expectParseError(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hi"},"status":429,"body":{"error":"x"},"steps":[{"text":"a"}]}]}`, "a status turn takes no steps")
}

func TestParseRejectsRetryAfterWithoutRetryableStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		turn string
	}{
		{name: "status 500", turn: `"status":500,"body":{"error":"x"}`},
		{name: "text turn", turn: `"steps":[{"text":"a"},{"finish":"stop"}]`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			expectParseError(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hi"},"retry_after":"2",`+c.turn+`}]}`, "retry_after needs status 429 or 503")
		})
	}
}

func TestParseRejectsTurnWithoutTerminalStep(t *testing.T) {
	t.Parallel()
	expectParseError(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"text":"a"}]}]}`, "the last step MUST be finish, error_frame or drop")
}

func TestUnmatchedRequestIsTerminal400(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hello"},"steps":[{"finish":"stop"}]}]}`)
	h := NewHandler(script, Options{Key: testKey})
	rec := serve(t, h, chatRoute, "Bearer "+testKey, `{"messages":[{"role":"user","content":"other text"}]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"code":"llmstub_unmatched"`) || !strings.Contains(body, "other text") {
		t.Fatalf("body = %s", body)
	}
}

func TestWrongBearerIs401(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hello"},"steps":[{"finish":"stop"}]}]}`)
	h := NewHandler(script, Options{Key: testKey})
	rec := serve(t, h, chatRoute, "Bearer wrong", userHello)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"llmstub_auth"`) {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestHandlerAnswersUnknownPathAndWrongMethod(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hello"},"steps":[{"finish":"stop"}]}]}`)
	h := NewHandler(script, Options{Key: testKey})
	cases := []struct {
		name  string
		route string
		auth  string
		want  int
	}{
		{"known route with the bearer", chatRoute, "Bearer " + testKey, http.StatusOK},
		{"unknown path", "POST /v1/unknown", "Bearer " + testKey, http.StatusNotFound},
		{"wrong method", "GET /v1/chat/completions", "Bearer " + testKey, http.StatusMethodNotAllowed},
		{"head on the models path", "HEAD /v1/models", "Bearer " + testKey, http.StatusMethodNotAllowed},
		{"head on the models path without the bearer", "HEAD /v1/models", "", http.StatusMethodNotAllowed},
		{"known route without the bearer", chatRoute, "", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := serve(t, h, tc.route, tc.auth, userHello)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d, body = %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestOnceTurnIsSpent(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[`+
		`{"id":"limited","when":{"user":"hello"},"once":true,"status":429,"retry_after":"2","body":{"error":{"code":"rate_limit","message":"slow down"}}},`+
		`{"id":"ok","when":{"user":"hello"},"steps":[{"text":"hi"},{"finish":"stop"}]}]}`)
	h := NewHandler(script, Options{Key: testKey})
	first := serve(t, h, chatRoute, "Bearer "+testKey, userHello)
	second := serve(t, h, chatRoute, "Bearer "+testKey, userHello)
	if first.Code != http.StatusTooManyRequests || first.Header().Get("Retry-After") != "2" {
		t.Fatalf("first status = %d, Retry-After = %q", first.Code, first.Header().Get("Retry-After"))
	}
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"content":"hi"`) {
		t.Fatalf("second status = %d, body = %s", second.Code, second.Body.String())
	}
}

func TestDelayEndsOnClientCancel(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[{"id":"slow","when":{"user":"hello"},"steps":[{"text":"start"},{"delay_ms":60000},{"finish":"stop"}]}]}`)
	inner := NewHandler(script, Options{Key: testKey})
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(userHello))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err = bufio.NewReader(resp.Body).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the delay ignored the client cancel")
	}
}

func TestModelsListShape(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{"models":[{"id":"qwen-test","context_length":32000,"architecture":{"input_modalities":["text","image"]}}],"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"finish":"stop"}]}]}`)
	h := NewHandler(script, Options{Key: testKey})
	rec := serve(t, h, modelRoute, "Bearer "+testKey, "")
	const want = `{"object":"list","data":[{"id":"qwen-test","context_length":32000,"architecture":{"input_modalities":["text","image"]}}]}`
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("status = %d, body = %s, want %s", rec.Code, rec.Body.String(), want)
	}
}

func TestRecordWritesOneLinePerRequest(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hello"},"steps":[{"finish":"stop"}]}]}`)
	var record, log bytes.Buffer
	h := NewHandler(script, Options{Key: testKey, Record: &record, Log: &log})
	body := "{\n \"messages\": [{\"role\": \"user\", \"content\": \"hello\"}]\n}"
	serve(t, h, chatRoute, "Bearer "+testKey, body)
	want := `{"seq":1,"path":"/v1/chat/completions","turn":"t1","body":{"messages":[{"role":"user","content":"hello"}]}}` + "\n"
	if record.String() != want {
		t.Fatalf("record = %q, want %q", record.String(), want)
	}
	if log.String() != "llmstub: 1 t1 /v1/chat/completions\n" {
		t.Fatalf("log = %q", log.String())
	}
}

func TestParseRejectsWhenWithoutExactlyOneValue(t *testing.T) {
	t.Parallel()
	const oneOf = "test: turn 1: when needs exactly one of user, user_exact, tool_result, any_text"
	const size = "test: turn 1: when value must be 1 to 200 bytes"
	cases := []struct {
		name string
		when string
		want string
	}{
		{name: "no key", when: `{}`, want: oneOf},
		{name: "two keys", when: `{"user":"a","any_text":"b"}`, want: oneOf},
		{name: "empty first key beside a second key", when: `{"user":"","any_text":"x"}`, want: oneOf},
		{name: "empty second key beside a first key", when: `{"user":"x","tool_result":""}`, want: oneOf},
		{name: "one empty key", when: `{"user_exact":""}`, want: size},
		{name: "one key of 201 bytes", when: `{"any_text":"` + strings.Repeat("a", 201) + `"}`, want: size},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			expectParseError(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":`+c.when+`,"steps":[{"finish":"stop"}]}]}`, c.want)
		})
	}
}

func TestParseAcceptsEachWhenKey(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[`+
		`{"id":"a","when":{"user":"`+strings.Repeat("a", 200)+`"},"steps":[{"finish":"stop"}]},`+
		`{"id":"b","when":{"user_exact":"b"},"steps":[{"finish":"stop"}]},`+
		`{"id":"c","when":{"tool_result":"c"},"steps":[{"finish":"stop"}]},`+
		`{"id":"d","when":{"any_text":"d"},"steps":[{"finish":"stop"}]}]}`)
	want := []When{{User: strings.Repeat("a", 200)}, {UserExact: "b"}, {ToolResult: "c"}, {AnyText: "d"}}
	for i, turn := range script.Turns {
		if turn.When != want[i] {
			t.Fatalf("turn %d when = %+v, want %+v", i+1, turn.When, want[i])
		}
	}
}

func TestParseRejectsEmptyTextAndReasoning(t *testing.T) {
	t.Parallel()
	cases := []struct {
		step string
		want string
	}{
		{step: `{"text":""}`, want: "test: turn 1: step 2: text must not be empty"},
		{step: `{"reasoning":""}`, want: "test: turn 1: step 2: reasoning must not be empty"},
	}
	for _, c := range cases {
		t.Run(c.step, func(t *testing.T) {
			t.Parallel()
			expectParseError(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"text":"a"},`+c.step+`,{"finish":"stop"}]}]}`, c.want)
		})
	}
}

func TestParseNamesTurnAndStepOfDecoderError(t *testing.T) {
	t.Parallel()
	const first = `{"id":"t1","when":{"user":"hi"},"steps":[{"finish":"stop"}]}`
	cases := []struct {
		name  string
		src   string
		want  string
		avoid string
	}{
		{name: "unknown step member", src: `{` + modelsJSON + `,"turns":[` + first + `,{"id":"t2","when":{"user":"yo"},"steps":[{"text":"a"},{"bogus":1},{"finish":"stop"}]}]}`, want: "llmstub: test: turn 2: step 2: ", avoid: "\x00"},
		{name: "wrong step value type", src: `{` + modelsJSON + `,"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"delay_ms":"soon"},{"finish":"stop"}]}]}`, want: "llmstub: test: turn 1: step 1: ", avoid: "\x00"},
		{name: "unknown turn member", src: `{` + modelsJSON + `,"turns":[` + first + `,{"id":"t2","bogus":1}]}`, want: "llmstub: test: turn 2: ", avoid: "step "},
		{name: "unknown when member", src: `{` + modelsJSON + `,"turns":[` + first + `,` + first + `,{"id":"t3","when":{"bogus":"x"}}]}`, want: "llmstub: test: turn 3: ", avoid: "step "},
		{name: "syntax error in a step", src: `{` + modelsJSON + `,"turns":[` + first + `,{"id":"t2","when":{"user":"yo"},"steps":[{"text":"a"},{"text":"b"},{"text":}]}]}`, want: "llmstub: test: turn 2: step 3: ", avoid: "\x00"},
		{name: "unknown model member", src: `{"models":[{"id":"qwen-test","bogus":1}],"turns":[` + first + `]}`, want: "llmstub: test: json: ", avoid: "turn "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse("test", []byte(c.src))
			if err == nil {
				t.Fatalf("Parse accepted %s", c.src)
			}
			if !strings.HasPrefix(err.Error(), c.want) || strings.Contains(err.Error(), c.avoid) {
				t.Fatalf("error = %q, want prefix %q without %q", err, c.want, c.avoid)
			}
		})
	}
}

func TestUndecodableChatBodyIs400AndWritesNothing(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"any_text":"s"},"steps":[{"finish":"stop"}]}]}`)
	for _, body := range []string{"not json", `{"messages":"s"}`} {
		t.Run(body, func(t *testing.T) {
			t.Parallel()
			var record, log bytes.Buffer
			h := NewHandler(script, Options{Key: testKey, Record: &record, Log: &log})
			rec := serve(t, h, chatRoute, "Bearer "+testKey, body)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"llmstub_request"`) {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if record.Len() != 0 || log.Len() != 0 {
				t.Fatalf("record = %q, log = %q, want both empty", record.String(), log.String())
			}
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestRecordFailureIs500WithoutStream(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[{"id":"t1","when":{"user":"hello"},"steps":[{"text":"hi"},{"finish":"stop"}]}]}`)
	var log bytes.Buffer
	h := NewHandler(script, Options{Key: testKey, Record: failingWriter{}, Log: &log})
	rec := serve(t, h, chatRoute, "Bearer "+testKey, userHello)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), `"code":"llmstub_record"`) {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "data: ") || log.Len() != 0 {
		t.Fatalf("body = %s, log = %q, want no frame and no log line", rec.Body.String(), log.String())
	}
}

func TestParseRejectsUnknownInputModality(t *testing.T) {
	t.Parallel()
	expectParseError(t, `{"models":[{"id":"qwen-test","architecture":{"input_modalities":["text","audio"]}}],"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"text":"a"},{"finish":"stop"}]}]}`, `input_modalities entry "audio" must be text or image`)
}

func TestParseRejectsExplicitZeroChunks(t *testing.T) {
	t.Parallel()
	expectParseError(t, `{"models":[{"id":"qwen-test"}],"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"tool_call":{"id":"c1","name":"read","arguments":{"path":"a"},"chunks":0}},{"finish":"tool_calls"}]}]}`, "chunks must be 1 to 16")
}

func TestParseDefaultsMissingChunksToOne(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{"models":[{"id":"qwen-test"}],"turns":[{"id":"t1","when":{"user":"hi"},"steps":[{"tool_call":{"id":"c1","name":"read","arguments":{"path":"a"}}},{"finish":"tool_calls"}]}]}`)
	if got := script.Turns[0].Steps[0].ToolCall.Chunks; got != 1 {
		t.Fatalf("chunks = %d, want 1", got)
	}
}

func TestConcurrentStreamErrorsShareOneLogWriter(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{"models":[{"id":"qwen-test"}],"turns":[{"id":"slow","when":{"user":"hello"},"steps":[{"text":"start"},{"delay_ms":60000},{"finish":"stop"}]}]}`)
	var logs bytes.Buffer
	server := httptest.NewServer(NewHandler(script, Options{Key: testKey, Log: &logs}))
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() { streamUntilStart(t, server.URL) })
	}
	wg.Wait()
	server.Close()
	if got := strings.Count(logs.String(), " stream: "); got != 32 {
		t.Fatalf("logged %d stream errors, want 32:\n%s", got, logs.String())
	}
}

func streamUntilStart(t *testing.T, url string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/v1/chat/completions", strings.NewReader(userHello))
	if err != nil {
		t.Error(err)
		return
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	reader := bufio.NewReader(resp.Body)
	for {
		line, err := reader.ReadString('\n')
		if strings.Contains(line, `"content":"start"`) {
			return
		}
		if err != nil {
			t.Error(err)
			return
		}
	}
}

const (
	oneModel = `{"id":"qwen-test"}`
	stopTurn = `{"id":"t1","when":{"user":"hi"},"steps":[{"finish":"stop"}]}`
)

func scriptOf(models, turns string) string {
	return `{"models":[` + models + `],"turns":[` + turns + `]}`
}

func turnOf(rest string) string {
	return scriptOf(oneModel, `{"id":"t1","when":{"user":"hi"},`+rest+`}`)
}

func stepsOf(steps string) string {
	return turnOf(`"steps":[` + steps + `]`)
}

func numbered(n int, format string) string {
	items := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		items = append(items, fmt.Sprintf(format, i))
	}
	return strings.Join(items, ",")
}

func TestParseRejectsEachBrokenScriptRule(t *testing.T) {
	t.Parallel()
	const numberedTurn = `{"id":"t%d","when":{"user":"hi"},"steps":[{"finish":"stop"}]}`
	const idRule = "llmstub: test: turn 2: id must match ^[a-z0-9-]{1,40}$"
	const statusRule = "llmstub: test: turn 1: status must be 0 or 400 to 599"
	const digitsRule = "llmstub: test: turn 1: retry_after must be 1 to 5 digits"
	const lastRule = "finish, error_frame and drop MUST be the last step"
	const objectRule = "llmstub: test: turn 1: step 2: tool_call arguments must be a JSON object"
	const delayRule = "llmstub: test: turn 1: step 1: delay_ms must be 0 to 120000"
	toolStep := func(call string) string {
		return stepsOf(`{"text":"a"},{"tool_call":{` + call + `}},{"finish":"tool_calls"}`)
	}
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"no model", scriptOf("", stopTurn), "llmstub: test: models needs 1 to 8 items, got 0"},
		{"nine models", scriptOf(numbered(9, `{"id":"m%d"}`), stopTurn), "llmstub: test: models needs 1 to 8 items, got 9"},
		{"empty model id", scriptOf(`{"id":""}`, stopTurn), "llmstub: test: model 1: id is empty"},
		{"repeated model id", scriptOf(oneModel+","+oneModel, stopTurn), `llmstub: test: model 2: id "qwen-test" repeats`},
		{"negative context length", scriptOf(`{"id":"qwen-test","context_length":-1}`, stopTurn), "llmstub: test: model 1: context_length is negative"},
		{"no turn", scriptOf(oneModel, ""), "llmstub: test: turns needs 1 to 256 items, got 0"},
		{"257 turns", scriptOf(oneModel, numbered(257, numberedTurn)), "llmstub: test: turns needs 1 to 256 items, got 257"},
		{"upper case turn id", scriptOf(oneModel, stopTurn+`,{"id":"T2","when":{"user":"hi"},"steps":[{"finish":"stop"}]}`), idRule},
		{"turn id of 41 characters", scriptOf(oneModel, stopTurn+`,{"id":"`+strings.Repeat("a", 41)+`","when":{"user":"hi"},"steps":[{"finish":"stop"}]}`), idRule},
		{"empty turn id", scriptOf(oneModel, stopTurn+`,{"id":"","when":{"user":"hi"},"steps":[{"finish":"stop"}]}`), idRule},
		{"repeated turn id", scriptOf(oneModel, stopTurn+","+stopTurn), `llmstub: test: turn 2: id "t1" repeats turn 1`},
		{"status 399", turnOf(`"status":399,"body":{}`), statusRule},
		{"status 600", turnOf(`"status":600,"body":{}`), statusRule},
		{"status without a body", turnOf(`"status":500`), "llmstub: test: turn 1: a status turn needs a valid body"},
		{"body without a status", turnOf(`"body":{},"steps":[{"finish":"stop"}]`), "llmstub: test: turn 1: body needs status"},
		{"retry_after of six digits", turnOf(`"status":429,"retry_after":"123456","body":{}`), digitsRule},
		{"retry_after with a unit", turnOf(`"status":503,"retry_after":"2s","body":{}`), digitsRule},
		{"no step", turnOf(`"steps":[]`), "llmstub: test: turn 1: steps needs 1 to 512 items, got 0"},
		{"513 steps", stepsOf(strings.Repeat(`{"text":"a"},`, 512) + `{"finish":"stop"}`), "llmstub: test: turn 1: steps needs 1 to 512 items, got 513"},
		{"usage on a text step", stepsOf(`{"text":"a","usage":{"prompt_tokens":1,"completion_tokens":1}},{"finish":"stop"}`), "llmstub: test: turn 1: step 1: usage needs finish"},
		{"finish before the last step", stepsOf(`{"text":"a"},{"finish":"stop"},{"finish":"stop"}`), "llmstub: test: turn 1: step 2: " + lastRule},
		{"error_frame before the last step", stepsOf(`{"error_frame":{"code":"x","message":"y"}},{"finish":"stop"}`), "llmstub: test: turn 1: step 1: " + lastRule},
		{"drop before the last step", stepsOf(`{"text":"a"},{"text":"b"},{"drop":true},{"finish":"stop"}`), "llmstub: test: turn 1: step 3: " + lastRule},
		{"unknown finish reason", stepsOf(`{"finish":"done"}`), "llmstub: test: turn 1: step 1: finish must be stop, length or tool_calls"},
		{"error_frame without a code", stepsOf(`{"error_frame":{"message":"y"}}`), "llmstub: test: turn 1: step 1: error_frame needs a code"},
		{"drop set to false", stepsOf(`{"drop":false}`), "llmstub: test: turn 1: step 1: drop must be true"},
		{"tool_call without an id", toolStep(`"name":"read","arguments":{}`), "llmstub: test: turn 1: step 2: tool_call needs an id"},
		{"tool_call without a name", toolStep(`"id":"c1","arguments":{}`), "llmstub: test: turn 1: step 2: tool_call needs a name"},
		{"tool_call without arguments", toolStep(`"id":"c1","name":"read"`), objectRule},
		{"tool_call with string arguments", toolStep(`"id":"c1","name":"read","arguments":"{}"`), objectRule},
		{"tool_call with array arguments", toolStep(`"id":"c1","name":"read","arguments":[]`), objectRule},
		{"17 chunks", toolStep(`"id":"c1","name":"read","arguments":{},"chunks":17`), "llmstub: test: turn 1: step 2: chunks must be 1 to 16"},
		{"negative delay", stepsOf(`{"delay_ms":-1},{"finish":"stop"}`), delayRule},
		{"delay of 120001", stepsOf(`{"delay_ms":120001},{"finish":"stop"}`), delayRule},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse("test", []byte(c.src))
			if err == nil || err.Error() != c.want {
				t.Fatalf("error = %v, want %s", err, c.want)
			}
		})
	}
}

func TestParseAcceptsEachLimit(t *testing.T) {
	t.Parallel()
	longID := strings.Repeat("a", 40)
	steps := `{"tool_call":{"id":"c1","name":"read","arguments":{},"chunks":16}},{"delay_ms":0},{"delay_ms":120000},` +
		strings.Repeat(`{"text":"a"},`, 508) + `{"finish":"length"}`
	turns := numbered(252, `{"id":"t%d","when":{"user":"hi"},"steps":[{"finish":"stop"}]}`) +
		`,{"id":"` + longID + `","when":{"user":"hi"},"steps":[` + steps + `]}` +
		`,{"id":"low","when":{"user":"hi"},"status":400,"body":{}}` +
		`,{"id":"high","when":{"user":"hi"},"status":599,"body":{}}` +
		`,{"id":"wait","when":{"user":"hi"},"status":503,"retry_after":"12345","body":{}}`
	script := mustParse(t, scriptOf(numbered(8, `{"id":"m%d"}`), turns))
	if len(script.Models) != 8 || len(script.Turns) != 256 {
		t.Fatalf("models = %d, turns = %d, want 8 and 256", len(script.Models), len(script.Turns))
	}
	long := script.Turns[252]
	if long.ID != longID || len(long.Steps) != 512 || long.Steps[0].ToolCall.Chunks != 16 || long.Steps[2].DelayMS != 120000 {
		t.Fatalf("turn 253 = %q with %d steps", long.ID, len(long.Steps))
	}
	if got := script.Turns[255]; got.Status != 503 || got.RetryAfter != "12345" {
		t.Fatalf("turn 256 status = %d, retry_after = %q", got.Status, got.RetryAfter)
	}
}

func chat(t *testing.T, script string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHandler(mustParse(t, script), Options{Key: testKey})
	return serve(t, h, chatRoute, "Bearer "+testKey, `{"messages":[{"role":"user","content":"hi"}]}`)
}

func TestDropEndsTheResponseWithoutDone(t *testing.T) {
	t.Parallel()
	rec := chat(t, stepsOf(`{"text":"partial"},{"drop":true}`))
	const want = `data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}` + "\n\n"
	if rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Fatalf("status = %d, body = %q, want %q", rec.Code, rec.Body.String(), want)
	}
}

func TestFinishWithoutUsageReportsOneTokenEach(t *testing.T) {
	t.Parallel()
	rec := chat(t, stepsOf(`{"finish":"stop"}`))
	const want = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}` + "\n\ndata: [DONE]\n\n"
	if rec.Body.String() != want {
		t.Fatalf("body = %q, want %q", rec.Body.String(), want)
	}
}

func TestStatusTurnRepliesWithItsBodyAsJSON(t *testing.T) {
	t.Parallel()
	const body = `{"error":{"code":"overloaded","message":"try later"}}`
	rec := chat(t, turnOf(`"status":503,"body":`+body))
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != body {
		t.Fatalf("status = %d, body = %s, want 503 and %s", rec.Code, rec.Body.String(), body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
}

type toolPiece struct {
	entryKeys    string
	functionKeys string
	arguments    string
}

func toolPieces(t *testing.T, body string) []toolPiece {
	t.Helper()
	var pieces []toolPiece
	for block := range strings.SplitSeq(body, "\n\n") {
		var frame struct {
			Choices []struct {
				Delta struct {
					ToolCalls []map[string]jsontext.Value `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		payload := strings.TrimPrefix(block, "data: ")
		if payload == "" || payload == "[DONE]" {
			continue
		}
		if err := json.Unmarshal([]byte(payload), &frame); err != nil {
			t.Fatalf("frame %q: %v", payload, err)
		}
		for _, entry := range frame.Choices[0].Delta.ToolCalls {
			pieces = append(pieces, toolPieceOf(t, entry))
		}
	}
	return pieces
}

func toolPieceOf(t *testing.T, entry map[string]jsontext.Value) toolPiece {
	t.Helper()
	var function map[string]jsontext.Value
	if err := json.Unmarshal(entry["function"], &function); err != nil {
		t.Fatal(err)
	}
	var arguments string
	if err := json.Unmarshal(function["arguments"], &arguments); err != nil {
		t.Fatal(err)
	}
	return toolPiece{
		entryKeys:    strings.Join(slices.Sorted(maps.Keys(entry)), ","),
		functionKeys: strings.Join(slices.Sorted(maps.Keys(function)), ","),
		arguments:    arguments,
	}
}

func checkToolPiece(t *testing.T, i int, piece toolPiece) {
	t.Helper()
	wantEntry, wantFunction := "function,index", "arguments"
	if i == 0 {
		wantEntry, wantFunction = "function,id,index,type", "arguments,name"
	}
	if piece.entryKeys != wantEntry || piece.functionKeys != wantFunction {
		t.Fatalf("frame %d keys = %s and %s, want %s and %s", i+1, piece.entryKeys, piece.functionKeys, wantEntry, wantFunction)
	}
	if piece.arguments == "" || !utf8.ValidString(piece.arguments) || strings.ContainsRune(piece.arguments, utf8.RuneError) {
		t.Fatalf("frame %d piece = %q, want one or more whole characters", i+1, piece.arguments)
	}
}

func TestToolCallFramesSplitArgumentsAtCharacterBoundaries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		arguments string
		chunks    int
		pieces    int
	}{
		{"multi-byte text in three chunks", `{"p":"달고나"}`, 3, 3},
		{"more chunks than characters", `{}`, 16, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			call := fmt.Sprintf(`{"tool_call":{"id":"c1","name":"read","arguments":%s,"chunks":%d}},{"finish":"tool_calls"}`, c.arguments, c.chunks)
			pieces := toolPieces(t, chat(t, stepsOf(call)).Body.String())
			if len(pieces) != c.pieces {
				t.Fatalf("pieces = %d, want %d: %+v", len(pieces), c.pieces, pieces)
			}
			joined := ""
			for i, piece := range pieces {
				checkToolPiece(t, i, piece)
				joined += piece.arguments
			}
			if joined != c.arguments {
				t.Fatalf("joined = %q, want %q", joined, c.arguments)
			}
		})
	}
}
