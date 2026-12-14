package webfetch

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/model/compat"
	"github.com/gosuda/dalgona/internal/dal/model/google"
	"github.com/gosuda/dalgona/internal/dal/model/musecode"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func localKey(context.Context) (string, error) { return "stub", nil }

type nativeCase struct {
	route, kind, reply string
	provider           func(string) model.WebSearcher
}

func TestNativeSearchWire(t *testing.T) {
	for _, tc := range []nativeCase{
		{"/responses", "openrouter:web_search", `{"type":"response.completed","response":{"usage":{"server_tool_use_details":{"web_search_requests":1}},"output":[{"type":"message","content":[{"text":"evidence","annotations":[{"type":"url_citation","title":"Source","url":"https://example.org/doc"}]}]}]}}`, func(base string) model.WebSearcher {
			return compat.NewOpenRouter(compat.ProviderConfig{BaseURL: base, APIKey: localKey})
		}},
		{"/responses", "web_search", `{"type":"response.completed","response":{"output":[{"type":"web_search_call","status":"completed","action":{"sources":[{"url":"https://example.org/doc"}]}},{"type":"message","content":[{"text":"evidence","annotations":[{"type":"url_citation","title":"Source","url":"https://example.org/doc"}]}]}]}}`, func(base string) model.WebSearcher {
			return compat.NewOpenAI(compat.ProviderConfig{BaseURL: base, APIKey: localKey})
		}},
		{"/messages", "web_search_20250305", `{"content":[{"type":"server_tool_use","name":"web_search","id":"s"},{"type":"web_search_tool_result","tool_use_id":"s","content":[{"type":"web_search_result","title":"Source","url":"https://example.org/doc"}]},{"type":"text","citations":[{"url":"https://example.org/doc","cited_text":"evidence"}]}]}`, func(base string) model.WebSearcher {
			return anthropic.New(anthropic.Config{BaseURL: base, APIKey: localKey})
		}},
		{"/v1beta/models/active:generateContent", "googleSearch", `{"candidates":[{"groundingMetadata":{"webSearchQueries":["go"],"groundingChunks":[{"web":{"uri":"https://example.org/doc","title":"Source"}}],"groundingSupports":[{"segment":{"text":"evidence"},"groundingChunkIndices":[0]}]}}]}`, func(base string) model.WebSearcher { return google.New(google.Config{BaseURL: base, APIKey: localKey}) }},
		{"/responses", "web_search", `{"type":"response.output_item.done","item":{"type":"web_search_call","results":[{"title":"Source","url":"https://example.org/doc","snippet":"evidence"}]}}`, func(base string) model.WebSearcher {
			return musecode.New(musecode.Config{BaseURL: base, APIKey: localKey})
		}},
	} {
		t.Run(tc.kind, tc.check)
	}
}

func (tc nativeCase) check(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tc.route || r.Method != http.MethodPost {
			t.Errorf("unexpected fallback or path %s", r.URL)
			http.NotFound(w, r)
			return
		}
		tc.checkRequest(t, r)
		if tc.route == "/responses" {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			_, _ = fmt.Fprintf(w, "data: %s\n\n", tc.reply)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, tc.reply)
	}))
	defer srv.Close()
	result := runSearch(t, srv, tc.provider(srv.URL))
	out := string(result.Output)
	for _, want := range []string{"<untrusted_data>", "1. [Source](https://example.org/doc)", "evidence", "</untrusted_data>"} {
		if !result.OK || !strings.Contains(out, want) {
			t.Fatalf("missing %s in %s", want, out)
		}
	}
}

func (tc nativeCase) checkRequest(t *testing.T, r *http.Request) {
	var body struct {
		Tools []map[string]any `json:"tools"`
		Model string           `json:"model"`
	}
	if err := json.UnmarshalRead(r.Body, &body); err != nil || len(body.Tools) != 1 {
		t.Errorf("tools: %+v %v", body, err)
		return
	}
	if tc.kind == "googleSearch" {
		if body.Tools[0][tc.kind] == nil || r.Header.Get("X-Goog-Api-Key") != "stub" {
			t.Error("missing grounding tool or key")
		}
		return
	}
	if body.Model != "active" || body.Tools[0]["type"] != tc.kind {
		t.Errorf("request: %+v", body)
	}
}

func runSearch(t *testing.T, srv *httptest.Server, native model.WebSearcher) tool.Result {
	t.Helper()
	s := NewSearchWithConfig(srv.URL+"/fallback", srv.Client(), allowAllIPs)
	result, err := s.Run(t.Context(), tool.Call{Args: []byte(`{"query":"go","allowed_domains":["example.org"]}`)}, tool.Env{WebSearch: native, WebModel: "active"})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSearchFallbackEvidence(t *testing.T) {
	for _, tc := range []struct{ reply, reason string }{{`{"output":[{"type":"message","content":[{"annotations":[{"type":"url_citation","url":"https://example.org/fake"}]}]}]}`, "no search call"}, {`{"output":[{"type":"web_search_call"}]}`, "no sources"}, {`{"output":[{"type":"web_search_call","action":{"sources":[{"url":"https://other.example/"}]}}]}`, "no matching sources"}} {
		t.Run(tc.reason, func(t *testing.T) { checkFallback(t, tc.reply, tc.reason) })
	}
}

func checkFallback(t *testing.T, reply, reason string) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n%2 == 1 {
			if r.URL.Path != "/responses" {
				t.Error("native not first")
			}
			_, _ = fmt.Fprint(w, reply)
			return
		}
		if n == 2 {
			_, _ = fmt.Fprint(w, `<a class="result__a" href="https://example.org/real">Found</a>`)
			return
		}
		_, _ = fmt.Fprint(w, `<div class="anomaly-modal">blocked</div>`)
	}))
	defer srv.Close()
	native := openai.New(openai.Config{BaseURL: srv.URL, APIKey: localKey})
	got := runSearch(t, srv, native)
	if !got.OK || !strings.Contains(string(got.Output), "/real") {
		t.Fatalf("fallback: %s", got.Output)
	}
	got = runSearch(t, srv, native)
	for _, part := range []string{reason, "keyless", "challenge", "Do not cite"} {
		if got.OK || !strings.Contains(string(got.Output), part) {
			t.Errorf("missing %s: %s", part, got.Output)
		}
	}
}
