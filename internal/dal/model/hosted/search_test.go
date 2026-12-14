package hosted_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/dal/model/anthropic"
	"github.com/gosuda/dalgona/dal/model/openai"
	"github.com/gosuda/dalgona/internal/dal/model/google"
)

func localKey(context.Context) (string, error) { return "stub", nil }

func endpoint(t *testing.T, media, reply string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", media)
		if _, err := io.WriteString(w, reply); err != nil {
			t.Errorf("write search reply: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestSearchFramesRequireOneCompleteValue(t *testing.T) {
	const reply = `{"output":[{"action":{"extra":[{"url":"ignored"}],"sources":[{"url":"source"}]},"type":"web_search_call"},{"content":[{"annotations":[{"url":"cited","type":"url_citation"}],"text":"proof"}],"type":"message"}],"type":"response"}`
	want := []model.WebHit{{URL: "cited", Snippet: "proof"}, {URL: "source"}}
	for _, tc := range []struct {
		name, media, body string
		valid             bool
	}{
		{"ordinary", "application/json", reply, true},
		{"stream", "text/event-stream; charset=utf-8", "data: {\"type\":\"progress\"}\n\ndata: " + reply + "\n\ndata: [DONE]\n\n", true},
		{"extra value", "application/json", reply + "{}", false},
		{"extra value in event", "text/event-stream", "data: " + reply + "{}\n\n", false},
		{"failed after evidence", "text/event-stream", "data: " + reply + "\n\ndata: {\"type\":\"response.failed\"}\n\n", false},
		{"over limit", "application/json", reply + strings.Repeat(" ", (4<<20)+1-len(reply)), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := openai.New(openai.Config{BaseURL: endpoint(t, tc.media, tc.body), APIKey: localKey})
			got, err := p.WebSearch(t.Context(), "active", "query")
			if tc.valid {
				if err != nil || !slices.Equal(got, want) {
					t.Fatalf("sources = %+v, error = %v", got, err)
				}
			} else if err == nil || len(got) != 0 {
				t.Fatalf("accepted invalid evidence: %+v, error = %v", got, err)
			}
		})
	}
}

func TestSearchAttributionSurvivesReorderedFields(t *testing.T) {
	const messages = `{"content":[
		{"id":"search","name":"web_search","type":"server_tool_use"},
		{"content":{"type":"error"},"tool_use_id":"other","type":"web_search_tool_result"},
		{"content":[{"url":"source","type":"web_search_result"}],"tool_use_id":"search","type":"web_search_tool_result"},
		{"citations":[{"cited_text":"proof","url":"source"}]}]}`
	const grounding = `{"candidates":[{"groundingMetadata":{
		"groundingSupports":[{"groundingChunkIndices":[-1,0,1],"segment":{"text":"proof"}}],
		"groundingChunks":[{"web":{"uri":"source"}}],"webSearchQueries":["query"]}},
		{"groundingMetadata":{"groundingChunks":[{"web":{"uri":"other"}}]}}]}`
	for _, provider := range []model.WebSearcher{
		anthropic.New(anthropic.Config{BaseURL: endpoint(t, "application/json", messages), APIKey: localKey}),
		google.New(google.Config{BaseURL: endpoint(t, "application/json", grounding), APIKey: localKey}),
	} {
		got, err := provider.WebSearch(t.Context(), "active", "query")
		if err != nil || !slices.Equal(got, []model.WebHit{{URL: "source", Snippet: "proof"}}) {
			t.Errorf("%T sources = %+v, error = %v", provider, got, err)
		}
	}
}
