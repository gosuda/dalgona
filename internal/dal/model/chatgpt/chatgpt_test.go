package chatgpt_test

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	json "encoding/json/v2"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/model/chatgpt"
)

const codexStream = "event: response.output_text.delta\n" +
	"data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"h\"}\n\n" +
	"event: response.output_text.delta\n" +
	"data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"i\"}\n\n" +
	"event: response.completed\n" +
	"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":4,\"output_tokens\":2}}}\n\n"

type codexBody struct {
	Model        string         `json:"model"`
	Instructions string         `json:"instructions"`
	Store        bool           `json:"store"`
	Stream       bool           `json:"stream"`
	Input        jsontext.Value `json:"input"`
}

type seenRequest struct {
	path, auth, account, beta, originator string
	version, routing, session, requestID  string
	residency                             string
	hasResidency                          bool
	body                                  codexBody
}

func codexServer(t *testing.T, seen chan<- seenRequest) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		_, hasResidency := r.Header[http.CanonicalHeaderKey("x-openai-internal-codex-residency")]
		request := seenRequest{
			path:         r.URL.Path,
			auth:         r.Header.Get("Authorization"),
			account:      r.Header.Get("chatgpt-account-id"),
			beta:         r.Header.Get("OpenAI-Beta"),
			originator:   r.Header.Get("originator"),
			version:      r.Header.Get("version"),
			routing:      r.Header.Get("x-codex-routing-hint"),
			session:      r.Header.Get("session-id"),
			requestID:    r.Header.Get("x-client-request-id"),
			residency:    r.Header.Get("x-openai-internal-codex-residency"),
			hasResidency: hasResidency,
		}
		if err := json.Unmarshal(raw, &request.body); err != nil {
			t.Errorf("decode body %s: %v", raw, err)
		}
		seen <- request
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, codexStream)
	}))
	t.Cleanup(server.Close)
	return server
}

func tokenServer(t *testing.T, calls *atomic.Int32, wantClientID string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !validRefreshForm(r, wantClientID) {
			http.Error(w, "bad refresh", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"fresh-access","refresh_token":"fresh-refresh","expires_in":3600}`)
	}))
	t.Cleanup(server.Close)
	return server
}

func validRefreshForm(r *http.Request, wantClientID string) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		return false
	}
	if err := r.ParseForm(); err != nil {
		return false
	}
	return r.PostForm.Get("grant_type") == "refresh_token" &&
		r.PostForm.Get("refresh_token") == "stale-refresh" &&
		r.PostForm.Get("client_id") == wantClientID
}

func drain(t *testing.T, stream model.Stream) (string, []model.Event) {
	t.Helper()
	var text string
	var events []model.Event
	for event := range stream.Events() {
		events = append(events, event)
		if delta, ok := event.(model.TextDelta); ok {
			text += delta.Text
		}
	}
	return text, events
}

func TestStreamRefreshesExpiredTokenAndSendsAccountHeaders(t *testing.T) {
	provider, ok := oauth.ProviderByID("chatgpt")
	if !ok {
		t.Fatal("ProviderByID has no chatgpt entry")
	}
	var refreshes atomic.Int32
	tokens := tokenServer(t, &refreshes, provider.ClientID)
	seen := make(chan seenRequest, 2)
	codex := codexServer(t, seen)
	provider.TokenURL = tokens.URL
	source := oauth.NewSource(provider, func(context.Context) (oauth.Token, error) {
		return oauth.Token{Access: "stale-access", Refresh: "stale-refresh", Expires: time.Now().Add(-time.Minute), Account: "acct-9"}, nil
	}, nil)
	adapter := chatgpt.New(chatgpt.Config{BaseURL: codex.URL + "/backend-api/codex", Token: source.Token})
	for range 2 {
		stream, err := adapter.Stream(t.Context(), model.Request{Model: "gpt-6.1-sol", Messages: []model.Message{{Role: "user", Text: "hello"}}})
		if err != nil {
			t.Fatal(err)
		}
		text, events := drain(t, stream)
		if text != "hi" || !slices.Contains(events, model.Event(model.Done{StopReason: "stop"})) {
			t.Fatalf("text = %q, events = %#v", text, events)
		}
		checkRequest(t, <-seen)
	}
	if refreshes.Load() != 1 {
		t.Fatalf("refreshes = %d, want 1 across two streams", refreshes.Load())
	}
}

func checkRequest(t *testing.T, request seenRequest) {
	t.Helper()
	headers := [...]string{request.path, request.auth, request.account, request.beta, request.originator}
	want := [...]string{"/backend-api/codex/responses", "Bearer fresh-access", "acct-9", "responses=experimental", "codex_cli_rs"}
	if headers != want {
		t.Fatalf("path and headers = %q, want %q", headers, want)
	}
	body := request.body
	if body.Model != "gpt-6.1-sol" || body.Instructions != "You are a helpful assistant." || body.Store || !body.Stream {
		t.Fatalf("body = %+v", body)
	}
}

func TestStreamWithoutAccountFailsBeforeSending(t *testing.T) {
	seen := make(chan seenRequest, 1)
	codex := codexServer(t, seen)
	var retries atomic.Int32
	adapter := chatgpt.New(chatgpt.Config{BaseURL: codex.URL, Token: func(context.Context) (oauth.Token, error) {
		return oauth.Token{Access: "access"}, nil
	}, Retry: model.RetryOptions{
		Sleep:   func(context.Context, time.Duration) error { return nil },
		OnRetry: func(int, model.Verdict, int, time.Duration) { retries.Add(1) },
	}})
	stream, err := adapter.Stream(t.Context(), model.Request{Model: "gpt-6-luna", System: "rules"})
	if err != nil {
		t.Fatal(err)
	}
	_, events := drain(t, stream)
	if len(events) != 1 || retries.Load() != 0 {
		t.Fatalf("events = %#v, retries = %d; want one error and no retry", events, retries.Load())
	}
	if failure, ok := events[0].(model.Error); !ok || failure.Status != http.StatusUnauthorized {
		t.Fatalf("event = %#v, want an auth model.Error", events[0])
	}
	if len(seen) != 0 {
		t.Fatal("request without an account id reached the server")
	}
}

func makeJWT(t *testing.T, payload any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

func TestStreamResidencyHeaderFromJWT(t *testing.T) {
	cases := []struct {
		name      string
		token     string
		wantSet   bool
		wantValue string
	}{
		{
			name: "data residency sends header",
			token: makeJWT(t, map[string]any{
				"https://api.openai.com/auth": map[string]any{"chatgpt_data_residency": "us"},
			}),
			wantSet:   true,
			wantValue: "us",
		},
		{
			name: "no_constraint strictly omitted even when compute residency exists",
			token: makeJWT(t, map[string]any{
				"https://api.openai.com/auth": map[string]any{
					"chatgpt_data_residency":    "no_constraint",
					"chatgpt_compute_residency": "eu",
				},
			}),
			wantSet: false,
		},
		{
			name: "compute residency fallback when data residency absent",
			token: makeJWT(t, map[string]any{
				"https://api.openai.com/auth": map[string]any{"chatgpt_compute_residency": "eu"},
			}),
			wantSet:   true,
			wantValue: "eu",
		},
		{
			name: "case-insensitive NO_CONSTRAINT omitted",
			token: makeJWT(t, map[string]any{
				"https://api.openai.com/auth": map[string]any{"chatgpt_compute_residency": "NO_CONSTRAINT"},
			}),
			wantSet: false,
		},
		{
			name:    "non-jwt token omits residency",
			token:   "opaque-access-token",
			wantSet: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seen := make(chan seenRequest, 1)
			codex := codexServer(t, seen)
			adapter := chatgpt.New(chatgpt.Config{
				BaseURL: codex.URL + "/backend-api/codex",
				Token: func(context.Context) (oauth.Token, error) {
					return oauth.Token{Access: tc.token, Account: "acct-1"}, nil
				},
			})
			stream, err := adapter.Stream(t.Context(), model.Request{Model: "gpt-6.1-sol", Messages: []model.Message{{Role: "user", Text: "hi"}}})
			if err != nil {
				t.Fatal(err)
			}
			drain(t, stream)
			req := <-seen
			if req.hasResidency != tc.wantSet || req.residency != tc.wantValue {
				t.Fatalf("residency present=%v value=%q, want present=%v value=%q", req.hasResidency, req.residency, tc.wantSet, tc.wantValue)
			}
		})
	}
}

func TestStreamSendsVersionRoutingAndSessionHeaders(t *testing.T) {
	seen := make(chan seenRequest, 2)
	codex := codexServer(t, seen)
	adapter := chatgpt.New(chatgpt.Config{
		BaseURL: codex.URL + "/backend-api/codex",
		Token: func(context.Context) (oauth.Token, error) {
			return oauth.Token{Access: "access-1", Account: "acct-1"}, nil
		},
	})
	for range 2 {
		stream, err := adapter.Stream(t.Context(), model.Request{Model: "gpt-6.1-sol", Messages: []model.Message{{Role: "user", Text: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		drain(t, stream)
	}
	first := <-seen
	second := <-seen
	if first.version != "0.172.0" || first.routing != "model=gpt-6.1-sol" {
		t.Fatalf("version=%q routing=%q, want 0.172.0 and model=gpt-6.1-sol", first.version, first.routing)
	}
	if first.session == "" || first.requestID != first.session {
		t.Fatalf("session=%q requestID=%q, want matching non-empty session headers", first.session, first.requestID)
	}
	if second.session != first.session || second.requestID != first.requestID {
		t.Fatalf("second session=%q requestID=%q, want stable %q across turns", second.session, second.requestID, first.session)
	}
}

func TestProviderImplementsImageSenderAndEncodesImages(t *testing.T) {
	seen := make(chan seenRequest, 1)
	codex := codexServer(t, seen)
	adapter := chatgpt.New(chatgpt.Config{
		BaseURL: codex.URL + "/backend-api/codex",
		Token: func(context.Context) (oauth.Token, error) {
			return oauth.Token{Access: "access-1", Account: "acct-1"}, nil
		},
	})
	sender, ok := any(adapter).(model.ImageSender)
	if !ok || !sender.SendsImages() {
		t.Fatalf("chatgpt.Provider ImageSender ok=%v sends=%v, want true", ok, ok && sender.SendsImages())
	}
	stream, err := adapter.Stream(t.Context(), model.Request{
		Model: "gpt-6.1-sol",
		Messages: []model.Message{{
			Role:   "user",
			Text:   "describe",
			Images: []model.Image{{Mime: "image/png", Data: []byte("raw-png")}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	drain(t, stream)
	checkEncodedImageInput(t, (<-seen).body.Input, "image/png", []byte("raw-png"), "describe")
}

func checkEncodedImageInput(t *testing.T, raw jsontext.Value, mime string, data []byte, text string) {
	t.Helper()
	var input []struct {
		Role    string `json:"role"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL string `json:"image_url"`
			Detail   string `json:"detail"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatalf("decode input %s: %v", raw, err)
	}
	if len(input) != 1 || len(input[0].Content) != 2 {
		t.Fatalf("input = %+v, want 1 message with image and text parts", input)
	}
	wantURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	img, txt := input[0].Content[0], input[0].Content[1]
	if img.Type != "input_image" || img.ImageURL != wantURL || img.Detail != "auto" {
		t.Fatalf("image part = %+v, want input_image with %q", img, wantURL)
	}
	if txt.Type != "input_text" || txt.Text != text {
		t.Fatalf("text part = %+v, want input_text %q", txt, text)
	}
}

func TestConfigResidencyAndSessionID(t *testing.T) {
	jwtUS := makeJWT(t, map[string]any{
		"https://api.openai.com/auth": map[string]any{"chatgpt_data_residency": "us"},
	})
	cases := []struct {
		name      string
		residency string
		sessionID string
		wantSet   bool
		wantValue string
	}{
		{"configured residency overrides jwt", "jp", "sess-fixed", true, "jp"},
		{"configured no_constraint suppresses jwt", "no_constraint", "sess-fixed", false, ""},
		{"configured whitespace falls back to jwt", "   ", "sess-fixed", true, "us"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seen := make(chan seenRequest, 1)
			codex := codexServer(t, seen)
			adapter := chatgpt.New(chatgpt.Config{
				BaseURL:   codex.URL + "/backend-api/codex",
				Residency: tc.residency,
				SessionID: tc.sessionID,
				Token: func(context.Context) (oauth.Token, error) {
					return oauth.Token{Access: jwtUS, Account: "acct-1"}, nil
				},
			})
			stream, err := adapter.Stream(t.Context(), model.Request{Model: "gpt-6.1-sol", Messages: []model.Message{{Role: "user", Text: "hi"}}})
			if err != nil {
				t.Fatal(err)
			}
			drain(t, stream)
			req := <-seen
			if req.hasResidency != tc.wantSet || req.residency != tc.wantValue {
				t.Fatalf("residency present=%v value=%q, want present=%v value=%q", req.hasResidency, req.residency, tc.wantSet, tc.wantValue)
			}
			if req.session != tc.sessionID || req.requestID != tc.sessionID {
				t.Fatalf("session=%q requestID=%q, want %q", req.session, req.requestID, tc.sessionID)
			}
		})
	}
}
