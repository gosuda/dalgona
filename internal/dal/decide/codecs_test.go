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
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

const testAccount = "0123456789abcdef0123456789abcdef"

type decisionAPI struct {
	id, model, endpoint string
	limit               int
}

var decisionAPIs = []decisionAPI{
	{"typesafe", "jev-latest", "api.typesafe.ai/v1/systemone", 32},
	{"openrouter", "typesafe/jev-1.14", "openrouter.ai/api/alpha/decisions", 32},
	{"subq", "subq-snap-1.3", "api.subq.ai/v1/systemone", 256},
	{"liquid", "d1.3", "api.liquid.ai/decisions/v1/systemone", 128},
	{"baseten", "decision-models/baseten-bison-latest", "inference.baseten.co/v1/systemone", 256},
	{"nace", "drex-latest", "console.nace.ai/v1/systemone", 512},
	{"perplexity", "pplx-decider-latest", "api.perplexity.ai/v1/decisions", 32},
	{"inception", "mercury-decide", "api.inceptionlabs.ai/v1/decisions", 32},
	{"google", "gemini-decision-1", "generativelanguage.googleapis.com/v1beta/decisions", 1000},
	{"openai", "gpt-6-luna", "api.openai.com/v1/decisions", 400},
	{"cloudflare-workers-ai", "@cf/cloudflare/clef", "api.cloudflare.com/client/v4/accounts/" + testAccount + "/ai/run/@cf/cloudflare/clef", 64},
}

type testRoute struct {
	t        *testing.T
	endpoint string
	local    *url.URL
}

func (r testRoute) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.URL.String() != "https://"+r.endpoint {
		r.t.Errorf("wrong decision destination: %s %s", req.Method, req.URL)
	}
	local := req.Clone(req.Context())
	local.URL.Scheme, local.URL.Host = r.local.Scheme, r.local.Host
	return http.DefaultTransport.RoundTrip(local)
}

func (a decisionAPI) client(t *testing.T, handler http.HandlerFunc) decide.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	local, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	key := "test-token"
	if a.id == "cloudflare-workers-ai" {
		key = testAccount + ":" + key
	}
	return decide.NewDecisions(decide.DecisionsConfig{
		Model:      a.id + "/" + a.model,
		Token:      func(context.Context) (string, error) { return key, nil },
		HTTPClient: &http.Client{Transport: testRoute{t, a.endpoint, local}},
	})
}

func (a decisionAPI) response(keyed, ordered string) string {
	switch a.id {
	case "openai":
		return `{"answers":[` + ordered + `]}`
	case "cloudflare-workers-ai":
		return `{"success":true,"result":{"answers":{` + keyed + `}}}`
	default:
		return `{"answers":{` + keyed + `}}`
	}
}

func TestDecisionVendorRoutesAndTypedAnswers(t *testing.T) {
	for _, api := range decisionAPIs {
		t.Run(api.id, func(t *testing.T) {
			in := make(chan capturedRequest, 1)
			client := api.client(t, func(w http.ResponseWriter, req *http.Request) {
				captured, err := captureRequest(req)
				if err != nil {
					t.Error(err)
					return
				}
				in <- captured
				_, _ = io.WriteString(w, api.response(
					`"team":{"type":"choice","choice":"backend","confidence":0.75,"probabilities":{"backend":0.84,"frontend":0.16}},"is_bug":{"type":"noul","noul":0.96},"urgency":{"type":"score","score":1.99,"probabilities":{"2":0.99}}`,
					`{"type":"predicate","name":"is_bug","probability":0.96},{"type":"choice","name":"team","choice":"backend","confidence":0.75,"probabilities":[{"value":"backend","probability":0.84}]},{"type":"score","name":"urgency","score":1.99,"confidence":0.99,"probabilities":[{"label":"2","value":2,"probability":0.99}]}`))
			})
			got, err := client.Ask(t.Context(), jsontext.Value(`{"ticket":"Checkout fails"}`), testQuestions())
			if err != nil {
				t.Fatal(err)
			}
			checkDecisionsAnswers(t, got.Answers)
			api.checkRequest(t, <-in)
		})
	}
}

func (a decisionAPI) checkRequest(t *testing.T, captured capturedRequest) {
	t.Helper()
	fields := decodeObject(t, captured.bodyReader())
	if a.id == "cloudflare-workers-ai" {
		a.model = "clef"
	}
	if decodeString(t, fields["model"]) != a.model || captured.header.Get("Content-Type") != "application/json" {
		t.Fatal("wrong model or content type")
	}
	a.checkAuth(t, captured)
	if a.id != "google" && a.id != "openai" {
		checkStateAndQuestions(t, requestValue(t, fields))
		return
	}
	if decodeString(t, fields["input"]) != `{"ticket":"Checkout fails"}` || fields["state"] != nil {
		t.Fatal("input must contain the serialized state")
	}
	checkInputQuestions(t, a.id, fields["questions"])
}

func (a decisionAPI) checkAuth(t *testing.T, captured capturedRequest) {
	t.Helper()
	bearer, key := captured.header.Get("Authorization"), captured.header.Get("x-goog-api-key")
	if a.id == "google" {
		if bearer != "" || key != "test-token" {
			t.Fatal("Gemini requires only the Google API key header")
		}
	} else if bearer != "Bearer test-token" || key != "" {
		t.Fatal("expected only the vendor bearer token")
	}
}

func checkInputQuestions(t *testing.T, vendor string, raw jsontext.Value) {
	t.Helper()
	if vendor == "google" {
		questions := decodeObject(t, bytes.NewReader(raw))
		q := decodeObject(t, bytes.NewReader(questions["is_bug"]))
		criteria := decodeObject(t, bytes.NewReader(q["criteria"]))
		if decodeString(t, criteria["true_description"]) != "Broken behavior." || decodeString(t, criteria["false_description"]) != "A question or feature request." {
			t.Fatal("Gemini lost noul criteria")
		}
		return
	}
	questions := decodeArray(t, raw)
	predicate := decodeObject(t, bytes.NewReader(questions[0]))
	if decodeString(t, predicate["name"]) != "is_bug" || decodeString(t, predicate["type"]) != "predicate" || !strings.Contains(decodeString(t, predicate["instructions"]), "Broken behavior.") {
		t.Fatal("OpenAI lost predicate guidance or identity")
	}
	checkOpenAIOptions(t, questions)
}

func checkOpenAIOptions(t *testing.T, questions []jsontext.Value) {
	t.Helper()
	choice := decodeObject(t, bytes.NewReader(questions[1]))
	option := decodeObject(t, bytes.NewReader(decodeArray(t, choice["choices"])[0]))
	score := decodeObject(t, bytes.NewReader(questions[2]))
	level := decodeObject(t, bytes.NewReader(decodeArray(t, score["levels"])[2]))
	if decodeString(t, option["value"]) != "backend" || decodeString(t, option["description"]) != "API and storage issues." || decodeString(t, level["description"]) != "Now" || decodeString(t, level["label"]) != "2" {
		t.Fatal("OpenAI choices or score levels lost their order or descriptions")
	}
}

type decisionFailure struct {
	name   string
	status int
	body   string
	want   error
}

func TestDecisionCodecFailuresNeverReturnUsableAnswers(t *testing.T) {
	for _, api := range decisionAPIs {
		refusal := api.response(`"q":{"type":"refusal"}`, `{"name":"q","type":"refusal"}`)
		for _, tc := range []decisionFailure{
			{"malformed", 200, `{`, decide.ErrAnswer},
			{"missing", 200, api.response("", ""), decide.ErrAnswer},
			{"refused", 200, refusal, decide.ErrRefusal},
			{"unauthorized", 401, "denied", decide.ErrSignIn},
			{"forbidden", 403, "denied", decide.ErrSignIn},
			{"rate", 429, "limited", nil},
			{"unavailable", 503, "unavailable", nil},
		} {
			t.Run(api.id+"/"+tc.name, func(t *testing.T) { api.checkFailure(t, tc) })
		}
	}
}

func (a decisionAPI) checkFailure(t *testing.T, tc decisionFailure) {
	t.Helper()
	client := a.client(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "75")
		w.WriteHeader(tc.status)
		_, _ = io.WriteString(w, tc.body)
	})
	result, err := client.Ask(t.Context(), jsontext.Value(`"blue"`), map[string]decide.Question{"q": {Type: decide.TypeNoul, Instructions: "Blue?"}})
	if err == nil || result.Answers != nil {
		t.Fatalf("invalid success: %+v, %v", result, err)
	}
	if tc.want != nil && !errors.Is(err, tc.want) {
		t.Fatalf("want %v, got %v", tc.want, err)
	}
	if tc.status >= 400 {
		checkHTTPFailure(t, err, tc.status)
	}
}

func checkHTTPFailure(t *testing.T, err error, status int) {
	t.Helper()
	failure, ok := errors.AsType[*decide.HTTPError](err)
	if !ok || failure.Status != status || failure.RetryAfter != 75*time.Second {
		t.Fatalf("lost HTTP status or retry delay: %v", err)
	}
}

func TestGeminiRestoresUnsafeQuestionNamesWithoutOverwritingCallerIDs(t *testing.T) {
	api := decisionAPI{"google", "gemini-decision-1", "generativelanguage.googleapis.com/v1beta/decisions", 1000}
	client := api.client(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || bytes.Contains(body, []byte("file.name")) {
			t.Error("invalid question key reached Gemini")
		}
		_, _ = io.WriteString(w, `{"answers":{"q0":{"type":"noul","noul":0.25},"q1":{"type":"noul","noul":0.75}}}`)
	})
	questions := map[string]decide.Question{
		"file.name": {Type: decide.TypeNoul, Instructions: "Blue?"},
		"q0":        {Type: decide.TypeNoul, Instructions: "Red?"},
	}
	result, err := client.Ask(t.Context(), jsontext.Value(`"blue"`), questions)
	if err != nil {
		t.Fatal(err)
	}
	checkNoul(t, result.Answers["file.name"], 0.25)
	checkNoul(t, result.Answers["q0"], 0.75)
}

func TestInvalidLaterCriteriaNeverSendFirstBatch(t *testing.T) {
	for _, api := range decisionAPIs {
		if api.id != "openai" && api.id != "google" {
			continue
		}
		t.Run(api.id, api.checkInvalidLaterCriteria)
	}
}

func (a decisionAPI) checkInvalidLaterCriteria(t *testing.T) {
	var calls atomic.Int32
	client := a.client(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})
	questions := make(map[string]decide.Question, a.limit+1)
	for i := range a.limit {
		questions[fmt.Sprintf("q%04d", i)] = decide.Question{Type: decide.TypeNoul, Instructions: "Blue?"}
	}
	invalid := []decide.Question{
		{Type: decide.TypeNoul, Criteria: jsontext.Value(`{"true":1,"false":"no"}`)},
		{Type: decide.TypeNoul, Criteria: jsontext.Value(`{"true":"yes","false":"no"} {}`)},
	}
	if a.id == "openai" {
		invalid = append(invalid,
			decide.Question{Type: decide.TypeChoice, Criteria: map[string]string{"only": "one"}},
			decide.Question{Type: decide.TypeScore, Criteria: make([]string, 11)},
			decide.Question{Type: decide.TypeScore, Criteria: jsontext.Value(`["low",2]`)},
		)
	}
	for _, q := range invalid {
		q.Instructions = "Rate blue"
		questions[fmt.Sprintf("q%04d", a.limit)] = q
		_, err := client.Ask(t.Context(), jsontext.Value(`"blue"`), questions)
		if n := calls.Swap(0); n != 0 || !errors.Is(err, decide.ErrRequest) {
			t.Errorf("invalid %s criteria: sent %d requests, error %v", q.Type, n, err)
		}
	}
}

func TestDecisionBatchesMergeEveryQuestionByID(t *testing.T) {
	for _, api := range decisionAPIs {
		t.Run(api.id, api.checkBatch)
	}
}

func (a decisionAPI) checkBatch(t *testing.T) {
	t.Helper()
	var count atomic.Int32
	questions := make(map[string]decide.Question, a.limit+1)
	for i := range a.limit + 1 {
		questions[fmt.Sprintf("q%04d", i)] = decide.Question{Type: decide.TypeNoul, Instructions: "Blue?"}
	}
	client := a.client(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		start, end := 0, a.limit
		if count.Add(1) == 2 {
			start, end = a.limit, a.limit+1
		}
		a.replyBatch(t, w, body, start, end)
	})
	result, err := client.Ask(t.Context(), jsontext.Value(`"blue"`), questions)
	if err != nil || count.Load() != 2 || len(result.Answers) != len(questions) {
		t.Fatalf("split failed: %d answers in %d batches: %v", len(result.Answers), count.Load(), err)
	}
	checkNoul(t, result.Answers["q0000"], 0.25)
	checkNoul(t, result.Answers[fmt.Sprintf("q%04d", a.limit)], 0.75)
}

func (a decisionAPI) replyBatch(t *testing.T, w http.ResponseWriter, body []byte, start, end int) {
	t.Helper()
	if bytes.Count(body, []byte(`"instructions"`)) != end-start {
		t.Errorf("wrong request size for [%d,%d)", start, end)
	}
	var keyed, ordered []string
	for i := start; i < end; i++ {
		name := fmt.Sprintf(`"q%04d"`, i)
		if !bytes.Contains(body, []byte(name)) {
			t.Errorf("omitted question %s", name)
		}
		p := "0.25"
		if i == a.limit {
			p = "0.75"
		}
		keyed = append(keyed, name+`:{"type":"noul","noul":`+p+`}`)
		ordered = append(ordered, `{"type":"predicate","name":`+name+`,"probability":`+p+`}`)
	}
	_, _ = io.WriteString(w, a.response(strings.Join(keyed, ","), strings.Join(ordered, ",")))
}
