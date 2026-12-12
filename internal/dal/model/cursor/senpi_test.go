package cursor_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/connectwire"
	"github.com/gosuda/dalgona/internal/dal/model/cursor"
	"github.com/gosuda/dalgona/internal/dal/model/cursor/wire"
)

func newCatalogServer(t *testing.T, listed []wire.ModelDetails, scripts ...func(*fakeConn)) (*fakeCursor, *httptest.Server) {
	t.Helper()
	fake := &fakeCursor{t: t, script: scripts}
	mux := http.NewServeMux()
	mux.HandleFunc("/agent.v1.AgentService/GetUsableModels", func(w http.ResponseWriter, r *http.Request) {
		response := wire.GetUsableModelsResponse{Models: listed}
		_, _ = w.Write(connectwire.AppendFrame(nil, 0, wire.AppendGetUsableModelsResponse(nil, &response)))
	})
	mux.HandleFunc("/agent.v1.AgentService/Run", fake.ServeHTTP)
	server := httptest.NewUnstartedServer(mux)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	return fake, server
}

func TestGetUsableModelsGroupingEffortsMaxModeAndContext(t *testing.T) {
	listed := []wire.ModelDetails{
		{ModelIDView: []byte("gpt-5.5-low")},
		{ModelIDView: []byte("gpt-5.5-medium")},
		{ModelIDView: []byte("gpt-5.5-high")},
		{ModelIDView: []byte("gpt-5.5-extra-high")},
		{ModelIDView: []byte("claude-4.6-opus-high"), MaxMode: true},
		{ModelIDView: []byte("claude-4.6-opus-max"), MaxMode: true},
		{ModelIDView: []byte("claude-4.6-opus-high-thinking"), MaxMode: true},
		{ModelIDView: []byte("claude-4.6-opus-max-thinking"), MaxMode: true},
		{ModelIDView: []byte("claude-opus-5-5"), DisplayNameView: []byte("Claude Opus 5.5 1M"), MaxMode: true},
		{ModelIDView: []byte("claude-opus-5-5-high-fast"), MaxMode: true},
		{ModelIDView: []byte("custom-future-low")},
		{ModelIDView: []byte("custom-future-high")},
		{ModelIDView: []byte("composer-2.5")},
	}
	_, server := newCatalogServer(t, listed, func(*fakeConn) {})
	models, err := newProvider(server, time.Second).Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]model.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}
	assertGroupedModelMetadata(t, byID)
}

func assertGroupedModelMetadata(t *testing.T, byID map[string]model.Model) {
	t.Helper()
	cases := []struct {
		id      string
		efforts []string
		context int
	}{
		{id: "gpt-5.5", efforts: []string{"low", "medium", "high", "xhigh"}, context: 1000000},
		{id: "claude-4.6-opus", efforts: []string{"high", "max"}, context: 1000000},
		{id: "claude-4.6-opus-thinking", efforts: []string{"high", "max"}, context: 1000000},
		{id: "claude-opus-5-5", efforts: []string{"low", "medium", "high", "xhigh", "max"}, context: 300000},
		{id: "claude-opus-5-5-high-fast", efforts: nil, context: 300000},
		{id: "custom-future", efforts: []string{"low", "high"}, context: 0},
		{id: "composer-2.5", efforts: nil, context: 200000},
	}
	for _, tc := range cases {
		got := byID[tc.id]
		if !slices.Equal(got.Efforts, tc.efforts) {
			t.Fatalf("%s efforts = %v, want %v", tc.id, got.Efforts, tc.efforts)
		}
		if tc.context != 0 && got.Context != tc.context {
			t.Fatalf("%s context = %d, want %d", tc.id, got.Context, tc.context)
		}
	}
}

func TestRequestedModelParametersMaxModeAndContextOverrides(t *testing.T) {
	listed := []wire.ModelDetails{
		{ModelIDView: []byte("gpt-5.5-low")},
		{ModelIDView: []byte("gpt-5.5-medium")},
		{ModelIDView: []byte("gpt-5.5-extra-high")},
		{ModelIDView: []byte("claude-opus-5-5"), DisplayNameView: []byte("Claude Opus 5.5 1M"), MaxMode: true},
		{ModelIDView: []byte("claude-4.6-opus-high")},
		{ModelIDView: []byte("custom-future-low")},
		{ModelIDView: []byte("custom-future-high")},
	}
	var mu sync.Mutex
	var captured []wire.RequestedModel
	_, server := newCatalogServer(t, listed, func(c *fakeConn) {
		mu.Lock()
		if c.run.RequestedModel != nil {
			captured = append(captured, *c.run.RequestedModel)
		}
		mu.Unlock()
		c.endTurn()
	})
	provider := cursor.New(cursor.Config{
		BaseURL: server.URL,
		Token:   func(context.Context) (string, error) { return "cursor-token", nil },
		Client:  server.Client(),
		ContextWindows: map[string]int{
			"claude-opus-5-5": 1000000,
			"claude-4-sonnet": 200000,
		},
		Retry: model.RetryOptions{StartTimeout: 2 * time.Second, IdleTimeout: time.Second, Sleep: func(context.Context, time.Duration) error { return nil }},
	})
	if _, err := provider.Models(t.Context()); err != nil {
		t.Fatal(err)
	}
	runParameterRequests(t, provider)
	assertCapturedRequestedModels(t, captured)
}

func runParameterRequests(t *testing.T, provider *cursor.Provider) {
	t.Helper()
	requests := []model.Request{
		{Model: "gpt-5.5", Reasoning: "xhigh", Messages: []model.Message{{Role: "user", Text: "a"}}},
		{Model: "claude-opus-5-5", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "b"}}},
		{Model: "custom-future", Reasoning: "high", Messages: []model.Message{{Role: "user", Text: "c"}}},
		{Model: "claude-opus-5", Reasoning: "xhigh", Messages: []model.Message{{Role: "user", Text: "d"}}},
	}
	for _, req := range requests {
		stream, err := provider.Stream(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if out := drain(t, stream); out.failure != nil {
			t.Fatalf("req %s failed: %+v", req.Model, out.failure)
		}
	}
}

func assertCapturedRequestedModels(t *testing.T, captured []wire.RequestedModel) {
	t.Helper()
	if len(captured) != 4 {
		t.Fatalf("captured = %d, want 4", len(captured))
	}
	if string(captured[0].ModelIDView) != "gpt-5.5-extra-high" || len(captured[0].Parameters) != 0 {
		t.Fatalf("gpt-5.5 xhigh = %+v", captured[0])
	}
	if string(captured[1].ModelIDView) != "claude-opus-5-5" || !captured[1].MaxMode {
		t.Fatalf("claude-opus-5-5 requested = %+v", captured[1])
	}
	if got := paramPairs(captured[1].Parameters); !slices.Equal(got, []string{"context=1m", "effort=high", "fast=false"}) {
		t.Fatalf("claude-opus-5-5 params = %v", got)
	}
	if string(captured[2].ModelIDView) != "custom-future-high" {
		t.Fatalf("derived custom-future = %+v", captured[2])
	}
	if got := paramPairs(captured[3].Parameters); !slices.Equal(got, []string{"thinking=false", "context=1m", "effort=xhigh"}) {
		t.Fatalf("claude-opus-5 params = %v", got)
	}
}

func paramPairs(params []wire.ModelParameter) []string {
	out := make([]string, len(params))
	for i, p := range params {
		out[i] = string(p.IDView) + "=" + string(p.ValueView)
	}
	return out
}

func TestZeroTokenResourceExhaustedRotatesConversationIDAndPersists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "conv-state")
	var mu sync.Mutex
	var seenIDs []string
	recordID := func(id []byte) {
		mu.Lock()
		seenIDs = append(seenIDs, string(id))
		mu.Unlock()
	}
	reScript := func(c *fakeConn) {
		recordID(c.run.ConversationIDView)
		frame := connectwire.AppendFrame(nil, connectwire.EndStream, []byte(`{"error":{"code":"resource_exhausted","message":"poisoned"}}`))
		_, _ = c.writer.Write(frame)
		c.flusher.Flush()
	}
	okScript := func(c *fakeConn) {
		recordID(c.run.ConversationIDView)
		c.send(&wire.AgentServerMessage{Interaction: &wire.InteractionUpdate{Text: &wire.TextDelta{TextView: []byte("recovered")}}})
		c.endTurn()
	}
	_, server := newServer(t, reScript, reScript, okScript)
	provider := newProvider(server, time.Second)
	stream, err := provider.StreamWith(t.Context(), userRequest("one"), cursor.StreamOptions{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	out := drain(t, stream)
	if out.failure != nil || out.text != "recovered" || !distinctIDs(seenIDs, 3) {
		t.Fatalf("out = %+v, seenIDs = %v", out, seenIDs)
	}
	persistedID := seenIDs[2]
	assertRotationPersisted(t, provider, dir, persistedID, &seenIDs)
}

func assertRotationPersisted(t *testing.T, provider *cursor.Provider, dir string, persistedID string, seenIDs *[]string) {
	t.Helper()
	if rotInfo, statErr := os.Stat(filepath.Join(dir, "rotation.json")); statErr != nil || rotInfo.Mode().Perm() != 0o600 {
		t.Fatalf("rotation.json stat = %v, %v", rotInfo, statErr)
	}
	*seenIDs = nil
	stream2, err := provider.StreamWith(t.Context(), userRequest("two"), cursor.StreamOptions{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if out2 := drain(t, stream2); out2.failure != nil || !slices.Equal(*seenIDs, []string{persistedID}) {
		t.Fatalf("second turn out = %+v, seen = %v, want %s", out2, *seenIDs, persistedID)
	}
}

func distinctIDs(ids []string, want int) bool {
	if len(ids) != want {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func TestZeroTokenPoisonCapExhaustedAndPostDeltaNegativeControl(t *testing.T) {
	var mu sync.Mutex
	var seenIDs []string
	_, server := newServer(t, func(c *fakeConn) {
		mu.Lock()
		seenIDs = append(seenIDs, string(c.run.ConversationIDView))
		mu.Unlock()
		frame := connectwire.AppendFrame(nil, connectwire.EndStream, []byte(`{"error":{"code":"resource_exhausted","message":"poisoned"}}`))
		_, _ = c.writer.Write(frame)
		c.flusher.Flush()
	})
	stream, err := newProvider(server, time.Second).Stream(t.Context(), userRequest("poison"))
	if err != nil {
		t.Fatal(err)
	}
	out := drain(t, stream)
	if out.failure == nil || !strings.Contains(out.failure.Err.Error(), "conversation is poisoned for this session; use another provider") {
		t.Fatalf("exhausted failure = %+v", out.failure)
	}
	if len(seenIDs) != 4 {
		t.Fatalf("expected 4 attempts (initial + 3 rotations), got %d: %v", len(seenIDs), seenIDs)
	}

	var postDeltaRuns int
	_, postDeltaServer := newServer(t, func(c *fakeConn) {
		postDeltaRuns++
		c.send(&wire.AgentServerMessage{Interaction: &wire.InteractionUpdate{Text: &wire.TextDelta{TextView: []byte("partial")}}})
		frame := connectwire.AppendFrame(nil, connectwire.EndStream, []byte(`{"error":{"code":"resource_exhausted","message":"mid-stream"}}`))
		_, _ = c.writer.Write(frame)
		c.flusher.Flush()
	})
	postStream, err := newProvider(postDeltaServer, time.Second).Stream(t.Context(), userRequest("partial"))
	if err != nil {
		t.Fatal(err)
	}
	postOut := drain(t, postStream)
	if postOut.failure == nil || postDeltaRuns != 1 || postOut.text != "partial" {
		t.Fatalf("negative control post-delta RE = %+v, runs = %d", postOut, postDeltaRuns)
	}
}

func TestZeroTokenHTTP429RotatesConversationID(t *testing.T) {
	var mu sync.Mutex
	var seenIDs []string
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		convID, ok := readRunConversationID(t, r)
		if !ok {
			return
		}
		mu.Lock()
		attempt := len(seenIDs)
		seenIDs = append(seenIDs, convID)
		mu.Unlock()
		if attempt == 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"resource_exhausted","message":"rate limited"}`))
			return
		}
		writeRecoveredTurn(t, w, "recovered-429")
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	stream, err := newProvider(server, time.Second).Stream(t.Context(), userRequest("http-429"))
	if err != nil {
		t.Fatal(err)
	}
	out := drain(t, stream)
	if out.failure != nil || out.text != "recovered-429" || !distinctIDs(seenIDs, 2) {
		t.Fatalf("out = %+v, seenIDs = %v, want recovered-429 with 2 distinct conversation IDs", out, seenIDs)
	}
}

func readRunConversationID(t *testing.T, r *http.Request) (string, bool) {
	t.Helper()
	frame, err := connectwire.ReadFrame(r.Body, nil, 1<<24)
	if err != nil {
		t.Errorf("read client frame: %v", err)
		return "", false
	}
	var msg wire.AgentClientMessage
	if err := wire.ConsumeAgentClientMessage(frame.Payload, &msg); err != nil || msg.Run == nil {
		t.Errorf("decode client run: %v, msg = %#v", err, msg)
		return "", false
	}
	return string(msg.Run.ConversationIDView), true
}

func writeRecoveredTurn(t *testing.T, w http.ResponseWriter, text string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/connect+proto")
	w.WriteHeader(http.StatusOK)
	flusher := w.(http.Flusher)
	for _, msg := range []*wire.AgentServerMessage{
		{Interaction: &wire.InteractionUpdate{Text: &wire.TextDelta{TextView: []byte(text)}}},
		{Interaction: &wire.InteractionUpdate{Ended: &wire.TurnEndedUpdate{Input: 10, Output: 5}}},
	} {
		frame := connectwire.AppendFrame(nil, 0, wire.AppendAgentServerMessage(nil, msg))
		if _, err := w.Write(frame); err != nil {
			t.Errorf("write server frame: %v", err)
			return
		}
		flusher.Flush()
	}
}
