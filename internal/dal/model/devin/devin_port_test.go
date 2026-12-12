package devin_test

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/devin"
	"github.com/gosuda/dalgona/internal/dal/model/devin/wire"
)

type keyProbeRecorder struct {
	mu         sync.Mutex
	jwtKeys    []string
	chatKeys   []string
	modelKeys  []string
	statusKeys []string
}

func (k *keyProbeRecorder) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		k.mu.Lock()
		defer k.mu.Unlock()
		switch r.URL.Path {
		case "/exa.auth_pb.AuthService/GetUserJwt":
			k.recordJWT(t, w, body)
		case "/exa.api_server_pb.ApiServerService/GetChatMessage":
			req, _ := decodeChatRequest(t, body)
			k.chatKeys = append(k.chatKeys, string(req.Metadata.APIKeyView))
			w.Header().Set("Content-Type", "application/connect+proto")
			textTurn(w)
		case "/exa.api_server_pb.ApiServerService/GetCliModelConfigs":
			var req wire.GetCliModelConfigsRequest
			_ = wire.ConsumeModelConfigRequest(body, &req)
			k.modelKeys = append(k.modelKeys, string(req.Metadata.APIKeyView))
			serveModels(w)
		case "/exa.seat_management_pb.SeatManagementService/GetUserStatus":
			k.recordStatus(t, w, body)
		default:
			http.NotFound(w, r)
		}
	}
}

func (k *keyProbeRecorder) recordJWT(t *testing.T, w http.ResponseWriter, body []byte) {
	var req wire.GetUserJWTRequest
	if err := wire.ConsumeGetUserJWTRequest(body, &req); err != nil {
		t.Errorf("decode jwt req: %v", err)
		return
	}
	k.jwtKeys = append(k.jwtKeys, string(req.Metadata.APIKeyView))
	_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
}

func (k *keyProbeRecorder) recordStatus(t *testing.T, w http.ResponseWriter, body []byte) {
	metaBytes := lengthDelimitedFields(t, body, 1)
	if len(metaBytes) == 1 {
		var meta wire.Metadata
		_ = wire.ConsumeMetadata(metaBytes[0], &meta)
		k.statusKeys = append(k.statusKeys, string(meta.APIKeyView))
	}
	_, _ = w.Write(seatStatusReply())
}

func (k *keyProbeRecorder) assertAll(t *testing.T, want string) {
	t.Helper()
	k.mu.Lock()
	defer k.mu.Unlock()
	for label, got := range map[string][]string{"jwt": k.jwtKeys, "chat": k.chatKeys, "models": k.modelKeys, "status": k.statusKeys} {
		if !slices.Equal(got, []string{want}) {
			t.Fatalf("%s keys = %q, want [%q]", label, got, want)
		}
	}
}

func TestNegativeControlJWTvsLegacyKeyPrefixing(t *testing.T) {
	t.Parallel()
	const bareJWT = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1MSJ9.c2ln"
	legacy := "sk-" + "ws-01-legacy"
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "bare 3-part JWT gets prefixed", input: bareJWT, want: sessionPrefix + bareJWT},
		{name: "prefixed JWT is not double-prefixed", input: sessionPrefix + bareJWT, want: sessionPrefix + bareJWT},
		{name: "sk-ws legacy key stays bare", input: legacy, want: legacy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &keyProbeRecorder{}
			server := httptest.NewServer(rec.handler(t))
			t.Cleanup(server.Close)
			provider := devin.New(devin.Config{
				BaseURL: server.URL,
				APIKey:  func(context.Context) (string, error) { return tc.input, nil },
			})
			if out := drain(t, provider, model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}); out.failure != nil || out.text != "ok" {
				t.Fatalf("stream = %+v", out)
			}
			if _, err := provider.Models(t.Context()); err != nil {
				t.Fatalf("models: %v", err)
			}
			if _, err := provider.SeatStatus(t.Context()); err != nil {
				t.Fatalf("seat status: %v", err)
			}
			rec.assertAll(t, tc.want)
		})
	}
}

type identityRecorder struct {
	mu            sync.Mutex
	jwtMeta       *wire.Metadata
	chatMeta      *wire.Metadata
	modelMeta     *wire.Metadata
	statusMeta    *wire.Metadata
	chatUserAgent string
	modelHeaders  http.Header
}

func (id *identityRecorder) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		id.mu.Lock()
		defer id.mu.Unlock()
		switch r.URL.Path {
		case "/exa.auth_pb.AuthService/GetUserJwt":
			var req wire.GetUserJWTRequest
			_ = wire.ConsumeGetUserJWTRequest(body, &req)
			id.jwtMeta = req.Metadata
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
		case "/exa.api_server_pb.ApiServerService/GetChatMessage":
			req, _ := decodeChatRequest(t, body)
			id.chatMeta = req.Metadata
			id.chatUserAgent = r.Header.Get("User-Agent")
			w.Header().Set("Content-Type", "application/connect+proto")
			textTurn(w)
		case "/exa.api_server_pb.ApiServerService/GetCliModelConfigs":
			var req wire.GetCliModelConfigsRequest
			_ = wire.ConsumeModelConfigRequest(body, &req)
			id.modelMeta = req.Metadata
			id.modelHeaders = r.Header.Clone()
			serveModels(w)
		case "/exa.seat_management_pb.SeatManagementService/GetUserStatus":
			id.statusMeta = decodeStatusMeta(t, body)
			_, _ = w.Write(seatStatusReply())
		default:
			http.NotFound(w, r)
		}
	}
}

func decodeStatusMeta(t *testing.T, body []byte) *wire.Metadata {
	t.Helper()
	metaBytes := lengthDelimitedFields(t, body, 1)
	if len(metaBytes) != 1 {
		return nil
	}
	var meta wire.Metadata
	_ = wire.ConsumeMetadata(metaBytes[0], &meta)
	return &meta
}

func TestNegativeControlReleasedCLIvsDevDiscoveryIdentityAndTimeout(t *testing.T) {
	t.Parallel()
	rec := &identityRecorder{}
	server := httptest.NewServer(rec.handler(t))
	t.Cleanup(server.Close)

	var discoveryDeadline time.Time
	var hasDiscoveryDeadline bool
	baseTransport := server.Client().Transport
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/exa.api_server_pb.ApiServerService/GetCliModelConfigs" {
				discoveryDeadline, hasDiscoveryDeadline = req.Context().Deadline()
			}
			return baseTransport.RoundTrip(req)
		}),
	}
	provider := devin.New(devin.Config{
		BaseURL: server.URL,
		Client:  client,
		APIKey:  func(context.Context) (string, error) { return "sk-ws-01", nil },
	})
	if out := drain(t, provider, model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}); out.failure != nil {
		t.Fatalf("stream: %+v", out.failure)
	}
	if _, err := provider.Models(context.Background()); err != nil {
		t.Fatalf("models: %v", err)
	}
	if _, err := provider.SeatStatus(t.Context()); err != nil {
		t.Fatalf("seat status: %v", err)
	}
	assertRecordedIdentities(t, rec, discoveryDeadline, hasDiscoveryDeadline)
}

func assertRecordedIdentities(t *testing.T, rec *identityRecorder, deadline time.Time, hasDeadline bool) {
	t.Helper()
	rec.mu.Lock()
	defer rec.mu.Unlock()
	checkReleasedCLIMetadata(t, "jwt", rec.jwtMeta)
	checkReleasedCLIMetadata(t, "chat", rec.chatMeta)
	checkReleasedCLIMetadata(t, "status", rec.statusMeta)
	if rec.chatUserAgent != "connect-go/1.18.1 (go1.26.3)" {
		t.Fatalf("chat User-Agent = %q", rec.chatUserAgent)
	}
	checkDiscoveryIdentity(t, rec.modelMeta, rec.modelHeaders)
	if !hasDeadline || time.Until(deadline) < 13*time.Second {
		t.Fatalf("discovery deadline present=%v remaining=%v, want >= 15s", hasDeadline, time.Until(deadline))
	}
}

func checkDiscoveryIdentity(t *testing.T, meta *wire.Metadata, headers http.Header) {
	t.Helper()
	if meta == nil {
		t.Fatal("missing discovery metadata")
	}
	got := [5]string{string(meta.IdeNameView), string(meta.IdeVersionView), string(meta.ExtensionNameView), string(meta.ExtensionVersionView), string(meta.IdeTypeView)}
	want := [5]string{"chisel", "0.0.0-dev", "chisel", "0.0.0-dev", ""}
	if got != want {
		t.Fatalf("discovery metadata = %q, want %q", got, want)
	}
	if !slices.Equal(meta.SupportedModelDisplays, []int32{3, 4, 6, 7, 8}) {
		t.Fatalf("supported displays = %v", meta.SupportedModelDisplays)
	}
	if headers.Get("Content-Type") != "application/proto" || headers.Get("Connect-Protocol-Version") != "1" {
		t.Fatalf("discovery headers = %v", headers)
	}
}

func TestNegativeControlCustomAPIServerURLView(t *testing.T) {
	t.Parallel()
	var customHits, primaryChatHits atomic.Int32
	customServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/exa.api_server_pb.ApiServerService/GetChatMessage" {
			http.NotFound(w, r)
			return
		}
		customHits.Add(1)
		w.Header().Set("Content-Type", "application/connect+proto")
		textTurn(w)
	}))
	t.Cleanup(customServer.Close)
	primaryServer := newRedirectPrimaryServer(t, customServer.URL+"/", &primaryChatHits)
	provider := devin.New(devin.Config{
		BaseURL: primaryServer.URL,
		APIKey:  func(context.Context) (string, error) { return "sk-ws-01", nil },
	})
	for range 2 {
		if out := drain(t, provider, model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}); out.failure != nil || out.text != "ok" {
			t.Fatalf("stream = %+v", out)
		}
	}
	if customHits.Load() != 2 || primaryChatHits.Load() != 0 {
		t.Fatalf("custom=%d primary=%d, want 2 and 0", customHits.Load(), primaryChatHits.Load())
	}
}

func newRedirectPrimaryServer(t *testing.T, customURL string, chatHits *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/exa.auth_pb.AuthService/GetUserJwt" {
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{
				UserJWTView:            []byte(testJWT(1, time.Hour)),
				CustomAPIServerURLView: []byte(customURL),
			}))
			return
		}
		chatHits.Add(1)
		http.Error(w, "wrong host", http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	return server
}

func filteringFixtureResponse() []byte {
	resp := wire.GetCliModelConfigsResponse{Models: []wire.ClientModelConfig{
		{ModelUIDView: []byte("quick-review-1"), ModelInfo: &wire.ModelInfo{DisplayOption: 4}},
		{ModelUIDView: []byte("internal-default-1"), ModelInfo: &wire.ModelInfo{DisplayOption: 6}},
		{ModelUIDView: []byte("fusion-gpt-6-sol-high-sidekick-swe-2-high"), ModelInfo: &wire.ModelInfo{ModelRouter: true, HarnessUIDs: [][]byte{[]byte("fusion")}}},
		{ModelUIDView: []byte("fusion-sidekick-swe-2-high"), ModelInfo: &wire.ModelInfo{ModelRouter: true, HarnessUIDs: [][]byte{[]byte("fusion")}}},
		{ModelUIDView: []byte("fusion"), ModelInfo: &wire.ModelInfo{ModelRouter: true, DisplayOption: 3, HarnessUIDs: [][]byte{[]byte("fusion")}}},
		{ModelUIDView: []byte("adaptive"), ModelInfo: &wire.ModelInfo{ModelRouter: true, DisplayOption: 3}, ModelFamilyMetadataView: encodeFamilyMeta("Adaptive", false, familyEntry("Reasoning Effort", "Medium", 1))},
		{ModelUIDView: []byte("gemini-3-7-flash-low"), ContextWindow: 400000, ModelInfo: &wire.ModelInfo{MaxOutputTokens: 64000, DisplayOption: 8, ModelFeaturesView: encodeModelFeatures(true, true, true, true)}, ModelFamilyMetadataView: encodeFamilyMeta("Gemini 3.7 Flash", false, familyEntry("Reasoning Effort", "Low", 0))},
		{ModelUIDView: []byte("gemini-3-7-flash-high"), ContextWindow: 400000, DefaultModelInFamily: true, ModelInfo: &wire.ModelInfo{MaxOutputTokens: 64000, DisplayOption: 8, ModelFeaturesView: encodeModelFeatures(true, true, true, true)}, ModelFamilyMetadataView: encodeFamilyMeta("Gemini 3.7 Flash", false, familyEntry("Reasoning Effort", "High", 1))},
		{ModelUIDView: []byte("claude-sonnet-4-6"), ContextWindow: 200000, ModelInfo: &wire.ModelInfo{MaxOutputTokens: 64000, DisplayOption: 8}, ModelFamilyMetadataView: encodeFamilyMeta("Claude Sonnet 4.6", false, familyEntry("Reasoning Effort", "High", 1), familyEntry("Thinking", "No Thinking", 0))},
		{ModelUIDView: []byte("claude-sonnet-4-6-thinking"), ContextWindow: 200000, DefaultModelInFamily: true, ModelInfo: &wire.ModelInfo{MaxOutputTokens: 64000, DisplayOption: 8}, ModelFamilyMetadataView: encodeFamilyMeta("Claude Sonnet 4.6", false, familyEntry("Reasoning Effort", "High", 1), familyEntry("Thinking", "Thinking", 1))},
		{ModelUIDView: []byte("claude-sonnet-4-6-thinking-1m"), ContextWindow: 1000000, DefaultModelInFamily: true, ModelInfo: &wire.ModelInfo{MaxOutputTokens: 64000, DisplayOption: 8}, ModelFamilyMetadataView: encodeFamilyMeta("Claude Sonnet 4.6", false, familyEntry("Reasoning Effort", "High", 1), familyEntry("Thinking", "Thinking", 1), familyEntry("1M Context", "1M Context", 1))},
	}}
	return wire.AppendModelConfigResponse(nil, &resp)
}

func TestNegativeControlModelFilteringAndFamilyCollapse(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/exa.api_server_pb.ApiServerService/GetCliModelConfigs" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(filteringFixtureResponse())
	}))
	t.Cleanup(server.Close)
	provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	assertFilteredCatalog(t, models)
}

func assertFilteredCatalog(t *testing.T, models []model.Model) {
	t.Helper()
	byID := make(map[string]model.Model, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}
	for _, hidden := range []string{"quick-review-1", "internal-default-1", "fusion-gpt-6-sol-high-sidekick-swe-2-high", "gemini-3-7-flash-low", "gemini-3-7-flash-high"} {
		if _, exists := byID[hidden]; exists {
			t.Fatalf("model %q must be filtered or collapsed, got %+v", hidden, models)
		}
	}
	for _, kept := range []string{"adaptive", "fusion", "fusion-sidekick-swe-2-high", "gemini-3-7-flash", "claude-sonnet-4-6", "claude-sonnet-4-6-1m"} {
		if _, exists := byID[kept]; !exists {
			t.Fatalf("missing expected model %q in %+v", kept, models)
		}
	}
	if !slices.Equal(byID["gemini-3-7-flash"].Efforts, []string{"low", "high"}) || byID["claude-sonnet-4-6-1m"].Context != 1000000 {
		t.Fatalf("unexpected efforts or context: %+v", byID)
	}
}

type routingRecorder struct {
	mu                  sync.Mutex
	paths               []string
	assignRouterUID     string
	assignCascade       string
	assignMeta          *wire.Metadata
	chatModels          []string
	chatAssignJWTs      []string
	chatCascades        []string
	chatDisableParallel []bool
}

func (rec *routingRecorder) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.paths = append(rec.paths, r.URL.Path)
		switch r.URL.Path {
		case "/exa.api_server_pb.ApiServerService/GetCliModelConfigs":
			rec.serveConfigs(w)
		case "/exa.auth_pb.AuthService/GetUserJwt":
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
		case "/exa.api_server_pb.ApiServerService/AssignModel":
			rec.serveAssign(t, w, body)
		case "/exa.api_server_pb.ApiServerService/GetChatMessage":
			rec.serveChat(t, w, body)
		default:
			http.NotFound(w, r)
		}
	}
}

func (rec *routingRecorder) serveConfigs(w http.ResponseWriter) {
	resp := wire.GetCliModelConfigsResponse{Models: []wire.ClientModelConfig{
		{ModelUIDView: []byte("adaptive"), ModelInfo: &wire.ModelInfo{ModelRouter: true, DisplayOption: 3}},
		{ModelUIDView: []byte("fusion"), ModelInfo: &wire.ModelInfo{ModelRouter: true, DisplayOption: 3, HarnessUIDs: [][]byte{[]byte("fusion")}, ModelFeaturesView: encodeModelFeatures(false, true, false, true)}},
		{ModelUIDView: []byte("serial-only"), ModelInfo: &wire.ModelInfo{ModelFeaturesView: encodeModelFeatures(false, true, false, false)}},
	}}
	_, _ = w.Write(wire.AppendModelConfigResponse(nil, &resp))
}

func (rec *routingRecorder) serveAssign(t *testing.T, w http.ResponseWriter, body []byte) {
	var req wire.AssignModelRequest
	if err := wire.ConsumeAssignModelRequest(body, &req); err != nil {
		t.Errorf("decode assign: %v", err)
		return
	}
	rec.assignMeta = req.Metadata
	rec.assignRouterUID = string(req.ModelRouterUIDView)
	rec.assignCascade = string(req.CascadeIDView)
	resp := wire.AssignModelResponse{Assignment: &wire.ModelAssignment{
		AssignmentJWTView: []byte("assign-jwt-99"),
		ModelUIDView:      []byte("claude-sonnet-4-5"),
	}}
	_, _ = w.Write(wire.AppendAssignModelResponse(nil, &resp))
}

func (rec *routingRecorder) serveChat(t *testing.T, w http.ResponseWriter, body []byte) {
	req, raw := decodeChatRequest(t, body)
	rec.chatModels = append(rec.chatModels, string(req.ChatModelUIDView))
	rec.chatAssignJWTs = append(rec.chatAssignJWTs, string(req.ModelAssignmentJWTView))
	rec.chatCascades = append(rec.chatCascades, string(req.ConversationIDView))
	rec.chatDisableParallel = append(rec.chatDisableParallel, readProtoBoolField(t, raw, 11))
	w.Header().Set("Content-Type", "application/connect+proto")
	textTurn(w)
}

func TestNegativeControlAdaptiveAssignModelVsFusionDirectAndParallelTools(t *testing.T) {
	t.Parallel()
	rec := &routingRecorder{}
	server := httptest.NewServer(rec.handler(t))
	t.Cleanup(server.Close)

	provider := devin.New(devin.Config{
		BaseURL: server.URL,
		APIKey:  func(context.Context) (string, error) { return "sk-ws-01", nil },
	})
	if _, err := provider.Models(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, modelID := range []string{"adaptive", "fusion", "serial-only"} {
		if out := drain(t, provider, model.Request{Model: modelID, Messages: []model.Message{{Role: "user", Text: "route me"}}}); out.failure != nil || out.text != "ok" {
			t.Fatalf("model %s stream = %+v", modelID, out)
		}
	}
	assertRoutingResults(t, rec)
}

func assertRoutingResults(t *testing.T, rec *routingRecorder) {
	t.Helper()
	rec.mu.Lock()
	defer rec.mu.Unlock()
	checkReleasedCLIMetadata(t, "assign", rec.assignMeta)
	if rec.assignRouterUID != "adaptive" || rec.assignCascade == "" || rec.chatCascades[0] != rec.assignCascade {
		t.Fatalf("assign router=%q cascade=%q chatCascade=%v", rec.assignRouterUID, rec.assignCascade, rec.chatCascades)
	}
	wantPaths := []string{
		"/exa.api_server_pb.ApiServerService/GetCliModelConfigs",
		"/exa.auth_pb.AuthService/GetUserJwt",
		"/exa.api_server_pb.ApiServerService/AssignModel",
		"/exa.api_server_pb.ApiServerService/GetChatMessage",
		"/exa.api_server_pb.ApiServerService/GetChatMessage",
		"/exa.api_server_pb.ApiServerService/GetChatMessage",
	}
	if !slices.Equal(rec.paths, wantPaths) || !slices.Equal(rec.chatModels, []string{"claude-sonnet-4-5", "fusion", "serial-only"}) {
		t.Fatalf("paths=%v chatModels=%v", rec.paths, rec.chatModels)
	}
	if !slices.Equal(rec.chatAssignJWTs, []string{"assign-jwt-99", "", ""}) || !slices.Equal(rec.chatDisableParallel, []bool{true, false, true}) {
		t.Fatalf("jwts=%v disableParallel=%v", rec.chatAssignJWTs, rec.chatDisableParallel)
	}
}

func signedToolTurnReply() []byte {
	var out []byte
	out = append(out, frame(&wire.GetChatMessageResponse{DeltaThinkingView: []byte("plan"), DeltaSignatureView: []byte("SIG-A")})...)
	out = append(out, frame(&wire.GetChatMessageResponse{ToolCalls: []wire.ChatToolCall{{IDView: []byte("call_1"), NameView: []byte("read"), ArgumentsView: []byte(`{}`)}}})...)
	out = append(out, frame(&wire.GetChatMessageResponse{DeltaSignatureView: []byte("SIG-B"), SignatureTypeView: []byte("gemini"), StopReason: 10})...)
	return append(out, endFrame(`{}`)...)
}

func newTwoTurnRawServer(t *testing.T, firstReply []byte) (*httptest.Server, *sync.Mutex, *[][]byte) {
	t.Helper()
	var mu sync.Mutex
	var rawChats [][]byte
	turn := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/exa.auth_pb.AuthService/GetUserJwt" {
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
			return
		}
		_, raw := decodeChatRequest(t, body)
		rawChats = append(rawChats, raw)
		w.Header().Set("Content-Type", "application/connect+proto")
		turn++
		if turn == 1 {
			_, _ = w.Write(firstReply)
			return
		}
		textTurn(w)
	}))
	t.Cleanup(server.Close)
	return server, &mu, &rawChats
}

func TestNegativeControlThoughtSignatureCaptureAndField22Replay(t *testing.T) {
	t.Parallel()
	server, mu, rawChats := newTwoTurnRawServer(t, signedToolTurnReply())
	provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	readTool := []model.Tool{{Name: "read", Parameters: jsontext.Value(`{"type":"object"}`)}}
	first := drain(t, provider, model.Request{Model: "gemini-3-7-flash", Messages: []model.Message{{Role: "user", Text: "start"}}, Tools: readTool})
	if first.failure != nil || len(first.calls) != 1 || first.calls[0].Signature == "" {
		t.Fatalf("first turn = %+v", first)
	}
	second := drain(t, provider, model.Request{
		Model: "gemini-3-7-flash",
		Messages: []model.Message{
			{Role: "user", Text: "start"},
			{Role: "assistant", Reasoning: first.reasoning, Text: first.text, ToolCalls: first.calls},
			{Role: "user", ToolResults: []model.ToolResult{{ID: "call_1", Output: jsontext.Value(`"done"`)}}, Text: "next"},
		},
		Tools: readTool,
	})
	if second.failure != nil || second.text != "ok" {
		t.Fatalf("second turn = %+v", second)
	}
	mu.Lock()
	defer mu.Unlock()
	prompts := lengthDelimitedFields(t, (*rawChats)[1], chatRequestPromptField)
	assertReplayedSigFields(t, prompts[1], [4]string{"plan", "SIG-ASIG-B", "gemini", "gemini-3-7-flash"})
}

func assertReplayedSigFields(t *testing.T, prompt []byte, want [4]string) {
	t.Helper()
	got := [4]string{firstBytesField(t, prompt, 11), firstBytesField(t, prompt, 12), firstBytesField(t, prompt, 18), firstBytesField(t, prompt, 22)}
	if got != want {
		t.Fatalf("replayed signature fields = %q, want %q", got, want)
	}
}

func TestNegativeControlGeminiSchemaNormalization(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	schemas := make(map[string]string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/exa.auth_pb.AuthService/GetUserJwt" {
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
			return
		}
		req, _ := decodeChatRequest(t, body)
		schemas[string(req.ChatModelUIDView)] = string(req.Tools[0].JSONSchemaView)
		w.Header().Set("Content-Type", "application/connect+proto")
		textTurn(w)
	}))
	t.Cleanup(server.Close)

	provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	tool := model.Tool{
		Name: "grep", Description: "Search",
		Parameters: jsontext.Value(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"skip":{"type":["number","null"],"minimum":0},"mode":{"const":"fast"}},"additionalProperties":false}`),
	}
	for _, id := range []string{"gemini-3-7-flash", "claude-sonnet-4-5"} {
		if out := drain(t, provider, model.Request{Model: id, Messages: []model.Message{{Role: "user", Text: "hi"}}, Tools: []model.Tool{tool}}); out.failure != nil {
			t.Fatalf("model %s: %+v", id, out.failure)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	assertGeminiVsClaudeSchema(t, schemas["gemini-3-7-flash"], schemas["claude-sonnet-4-5"])
}

func assertGeminiVsClaudeSchema(t *testing.T, geminiRaw, claudeRaw string) {
	t.Helper()
	var parsed map[string]any
	if err := json.Unmarshal([]byte(geminiRaw), &parsed); err != nil {
		t.Fatalf("unmarshal gemini schema: %v", err)
	}
	if _, has := parsed["$schema"]; has {
		t.Fatalf("gemini kept $schema: %s", geminiRaw)
	}
	if _, has := parsed["additionalProperties"]; has {
		t.Fatalf("gemini kept additionalProperties: %s", geminiRaw)
	}
	props, _ := parsed["properties"].(map[string]any)
	skip, _ := props["skip"].(map[string]any)
	mode, _ := props["mode"].(map[string]any)
	if skip["type"] != "number" || skip["nullable"] != true || mode["const"] != nil {
		t.Fatalf("gemini props = skip:%#v mode:%#v", skip, mode)
	}
	if !strings.Contains(claudeRaw, `["number","null"]`) {
		t.Fatalf("claude schema modified: %s", claudeRaw)
	}
}

func TestNegativeControlLargeHistoryInvalidArgumentOverflow(t *testing.T) {
	t.Parallel()
	const huge = 520 * 1024
	const opaque = `{"error":{"code":"invalid_argument","message":"an internal error occurred (trace ID: large)"}}`
	cases := []struct {
		name         string
		req          model.Request
		trailer      string
		wantOverflow bool
	}{
		{name: "large prior tool history overflows", req: model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", ToolResults: []model.ToolResult{{ID: "c1", Output: jsontext.Value(`"` + strings.Repeat("x", huge) + `"`)}}}, {Role: "user", Text: "summarize"}}}, trailer: opaque, wantOverflow: true},
		{name: "small request does not overflow", req: model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}, trailer: opaque, wantOverflow: false},
		{name: "large active user prompt alone does not overflow", req: model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: strings.Repeat("u", huge)}}}, trailer: opaque, wantOverflow: false},
		{name: "specific invalid argument does not overflow", req: model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", ToolResults: []model.ToolResult{{ID: "c1", Output: jsontext.Value(`"` + strings.Repeat("x", huge) + `"`)}}}, {Role: "user", Text: "summarize"}}}, trailer: `{"error":{"code":"invalid_argument","message":"unknown chat model uid"}}`, wantOverflow: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newTrailerReplyServer(t, endFrame(tc.trailer))
			provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
			out := drain(t, provider, tc.req)
			if out.failure == nil {
				t.Fatal("expected failure")
			}
			if got := model.Classify(out.failure.Status, out.failure.Body) == model.Overflow; got != tc.wantOverflow {
				t.Fatalf("overflow = %v (status=%d), want %v", got, out.failure.Status, tc.wantOverflow)
			}
		})
	}
}

func newTrailerReplyServer(t *testing.T, chatBody []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/exa.auth_pb.AuthService/GetUserJwt" {
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
			return
		}
		w.Header().Set("Content-Type", "application/connect+proto")
		_, _ = w.Write(chatBody)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAssignModelIncompleteFailsWithoutChat(t *testing.T) {
	t.Parallel()
	var chatCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/exa.auth_pb.AuthService/GetUserJwt":
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
		case "/exa.api_server_pb.ApiServerService/AssignModel":
			_, _ = w.Write(wire.AppendAssignModelResponse(nil, &wire.AssignModelResponse{Assignment: &wire.ModelAssignment{}}))
		case "/exa.api_server_pb.ApiServerService/GetChatMessage":
			chatCalls.Add(1)
			textTurn(w)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	out := drain(t, provider, model.Request{Model: "adaptive", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if out.failure == nil || chatCalls.Load() != 0 {
		t.Fatalf("failure = %+v, chat calls = %d", out.failure, chatCalls.Load())
	}
}

func TestRoutedGeminiNormalizesSchemaAndUsesCustomBaseURL(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var customPaths []string
	var sentSchema string
	customServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		customPaths = append(customPaths, r.URL.Path)
		switch r.URL.Path {
		case "/exa.api_server_pb.ApiServerService/AssignModel":
			resp := wire.AssignModelResponse{Assignment: &wire.ModelAssignment{AssignmentJWTView: []byte("assign-gem"), ModelUIDView: []byte("MODEL_GOOGLE_GEMINI_3_0_FLASH_LOW")}}
			_, _ = w.Write(wire.AppendAssignModelResponse(nil, &resp))
		case "/exa.api_server_pb.ApiServerService/GetChatMessage":
			req, _ := decodeChatRequest(t, body)
			sentSchema = string(req.Tools[0].JSONSchemaView)
			w.Header().Set("Content-Type", "application/connect+proto")
			textTurn(w)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(customServer.Close)
	var primaryHits atomic.Int32
	primary := newRedirectPrimaryServer(t, customServer.URL, &primaryHits)
	provider := devin.New(devin.Config{BaseURL: primary.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	complexTool := model.Tool{
		Name:       "complex",
		Parameters: jsontext.Value(`{"$defs":{"Tag":{"type":"string","minLength":2}},"type":"object","properties":{"tag":{"$ref":"#/$defs/Tag"},"multi":{"type":["string","array","null"],"items":{"type":"string"},"minLength":1},"emptyObj":{"type":"object"},"flag":{"anyOf":[{"type":"boolean"},{"type":"null"}]},"numEnum":{"enum":[1,2,3]},"allowAny":true,"denyAll":false}}`),
	}
	if out := drain(t, provider, model.Request{Model: "adaptive", Messages: []model.Message{{Role: "user", Text: "go"}}, Tools: []model.Tool{complexTool}}); out.failure != nil || out.text != "ok" {
		t.Fatalf("stream = %+v", out)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(customPaths, []string{"/exa.api_server_pb.ApiServerService/AssignModel", "/exa.api_server_pb.ApiServerService/GetChatMessage"}) {
		t.Fatalf("custom paths = %v", customPaths)
	}
	assertComplexGoogleSchema(t, sentSchema)
}

func assertComplexGoogleSchema(t *testing.T, raw string) {
	t.Helper()
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	if _, hasDefs := parsed["$defs"]; hasDefs || parsed["propertyOrdering"] == nil {
		t.Fatalf("root schema invalid: %s", raw)
	}
	props, _ := parsed["properties"].(map[string]any)
	assertGoogleRefAndMultiProps(t, props)
	assertGoogleLeafProps(t, props)
}

func assertGoogleRefAndMultiProps(t *testing.T, props map[string]any) {
	t.Helper()
	tag, _ := props["tag"].(map[string]any)
	desc, _ := tag["description"].(string)
	if tag["type"] != "string" || !strings.Contains(desc, "minLength") {
		t.Fatalf("tag = %#v", tag)
	}
	multi, _ := props["multi"].(map[string]any)
	branches, _ := multi["anyOf"].([]any)
	if multi["nullable"] != true || len(branches) != 2 {
		t.Fatalf("multi = %#v", multi)
	}
}

func assertGoogleLeafProps(t *testing.T, props map[string]any) {
	t.Helper()
	emptyObj, _ := props["emptyObj"].(map[string]any)
	flag, _ := props["flag"].(map[string]any)
	numEnum, _ := props["numEnum"].(map[string]any)
	denyAll, _ := props["denyAll"].(map[string]any)
	if emptyObj["properties"] == nil || flag["type"] != "boolean" || flag["nullable"] != true {
		t.Fatalf("emptyObj=%#v flag=%#v", emptyObj, flag)
	}
	if numEnum["enum"] != nil || numEnum["type"] != "number" || denyAll["not"] == nil {
		t.Fatalf("numEnum=%#v denyAll=%#v", numEnum, denyAll)
	}
}

func TestTextOnlyThoughtSignatureReplayAndForeignDemotion(t *testing.T) {
	t.Parallel()
	firstReply := append(
		frame(&wire.GetChatMessageResponse{DeltaTextView: []byte("answer"), DeltaSignatureView: []byte("TEXT-SIG"), SignatureTypeView: []byte("gemini"), StopReason: 2}),
		endFrame(`{}`)...,
	)
	server, mu, rawChats := newTwoTurnRawServer(t, firstReply)
	provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	if first := drain(t, provider, model.Request{Model: "gemini-3-7-flash", Messages: []model.Message{{Role: "user", Text: "q1"}}}); first.failure != nil || first.text != "answer" {
		t.Fatalf("first = %+v", first)
	}
	second := drain(t, provider, model.Request{
		Model: "gemini-3-7-flash",
		Messages: []model.Message{
			{Role: "user", Text: "q1"},
			{Role: "assistant", Text: "answer"},
			{Role: "user", Text: "q2"},
			{Role: "assistant", Reasoning: "foreign thought", Text: "foreign reply"},
			{Role: "user", Text: "q3"},
		},
	})
	if second.failure != nil || second.text != "ok" {
		t.Fatalf("second = %+v", second)
	}
	mu.Lock()
	defer mu.Unlock()
	prompts := lengthDelimitedFields(t, (*rawChats)[1], chatRequestPromptField)
	assertReplayedSigFields(t, prompts[1], [4]string{"", "TEXT-SIG", "gemini", "gemini-3-7-flash"})
	assertForeignDemotedPrompt(t, prompts[3])
}

func assertForeignDemotedPrompt(t *testing.T, prompt []byte) {
	t.Helper()
	gotPrompt := firstBytesField(t, prompt, 3)
	if firstBytesField(t, prompt, 11) != "" || firstBytesField(t, prompt, 12) != "" || !strings.Contains(gotPrompt, "foreign thought") {
		t.Fatalf("foreign prompt invalid: prompt=%q", gotPrompt)
	}
}

func TestCollapsedLaneRoutesReasoningEffort(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var chatModels []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/exa.api_server_pb.ApiServerService/GetCliModelConfigs":
			resp := wire.GetCliModelConfigsResponse{Models: []wire.ClientModelConfig{
				{ModelUIDView: []byte("gemini-3-7-flash-low"), ModelFamilyMetadataView: encodeFamilyMeta("Gemini 3.7 Flash", false, familyEntry("Reasoning Effort", "Low", 0))},
				{ModelUIDView: []byte("gemini-3-7-flash-high"), DefaultModelInFamily: true, ModelFamilyMetadataView: encodeFamilyMeta("Gemini 3.7 Flash", false, familyEntry("Reasoning Effort", "High", 1))},
			}}
			_, _ = w.Write(wire.AppendModelConfigResponse(nil, &resp))
		case "/exa.auth_pb.AuthService/GetUserJwt":
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
		case "/exa.api_server_pb.ApiServerService/GetChatMessage":
			req, _ := decodeChatRequest(t, body)
			chatModels = append(chatModels, string(req.ChatModelUIDView))
			w.Header().Set("Content-Type", "application/connect+proto")
			textTurn(w)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	if _, err := provider.Models(t.Context()); err != nil {
		t.Fatal(err)
	}
	drain(t, provider, model.Request{Model: "gemini-3-7-flash", Reasoning: "low", Messages: []model.Message{{Role: "user", Text: "a"}}})
	drain(t, provider, model.Request{Model: "gemini-3-7-flash", Messages: []model.Message{{Role: "user", Text: "b"}}})
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(chatModels, []string{"gemini-3-7-flash-low", "gemini-3-7-flash-high"}) {
		t.Fatalf("chat models = %v", chatModels)
	}
}

func TestLargeHistoryOverflowEdgeCases(t *testing.T) {
	t.Parallel()
	const huge = 520 * 1024
	const opaque = `{"error":{"code":"invalid_argument","message":"an internal error occurred"}}`
	largeToolReq := model.Request{
		Model:    "swe-1-6",
		Messages: []model.Message{{Role: "user", ToolResults: []model.ToolResult{{ID: "c1", Output: jsontext.Value(`"` + strings.Repeat("x", huge) + `"`)}}}},
	}
	t.Run("partial output prevents overflow", func(t *testing.T) {
		t.Parallel()
		chatBody := append(frame(&wire.GetChatMessageResponse{DeltaTextView: []byte("partial")}), endFrame(opaque)...)
		assertOverflowVerdict(t, newTrailerReplyServer(t, chatBody), largeToolReq, false)
	})
	t.Run("large system prompt alone does not overflow", func(t *testing.T) {
		t.Parallel()
		req := model.Request{Model: "swe-1-6", System: strings.Repeat("s", huge), Messages: []model.Message{{Role: "user", Text: "hi"}}}
		assertOverflowVerdict(t, newTrailerReplyServer(t, endFrame(opaque)), req, false)
	})
	t.Run("http 400 invalid argument on large history overflows", func(t *testing.T) {
		t.Parallel()
		server := newBadRequestServer(t, `{"code":"invalid_argument","message":"an internal error occurred"}`)
		assertOverflowVerdict(t, server, largeToolReq, true)
	})
}

func newBadRequestServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/exa.auth_pb.AuthService/GetUserJwt" {
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

func assertOverflowVerdict(t *testing.T, server *httptest.Server, req model.Request, wantOverflow bool) {
	t.Helper()
	provider := devin.New(devin.Config{BaseURL: server.URL, APIKey: func(context.Context) (string, error) { return "sk-ws-01", nil }})
	out := drain(t, provider, req)
	if out.failure == nil {
		t.Fatal("expected failure")
	}
	if got := model.Classify(out.failure.Status, out.failure.Body) == model.Overflow; got != wantOverflow {
		t.Fatalf("overflow = %v (status=%d), want %v", got, out.failure.Status, wantOverflow)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func checkReleasedCLIMetadata(t *testing.T, label string, meta *wire.Metadata) {
	t.Helper()
	if meta == nil {
		t.Fatalf("%s: missing metadata", label)
	}
	if string(meta.IdeNameView) != "devin-cli" || string(meta.IdeTypeView) != "chisel" ||
		string(meta.IdeVersionView) != "3000.12.57" || string(meta.ExtensionNameView) != "chisel" ||
		string(meta.ExtensionVersionView) != "3000.12.57" {
		t.Fatalf("%s metadata = %+v", label, meta)
	}
}

func seatStatusReply() []byte {
	var devinInfo []byte
	devinInfo = appendProtoBytes(devinInfo, 4, []byte("org-1"))
	devinInfo = appendProtoBytes(devinInfo, 8, []byte("Acme"))
	var planInfo []byte
	planInfo = appendProtoBytes(planInfo, 2, []byte("Pro"))
	planInfo = appendProtoBytes(planInfo, 33, devinInfo)
	var userStatus []byte
	userStatus = appendProtoBytes(userStatus, 7, []byte("alice@example.com"))
	userStatus = appendProtoBytes(userStatus, 36, []byte("uid-1"))
	var resp []byte
	resp = appendProtoBytes(resp, 1, userStatus)
	return appendProtoBytes(resp, 2, planInfo)
}

func appendProtoBytes(dst []byte, field protowire.Number, value []byte) []byte {
	dst = protowire.AppendTag(dst, field, protowire.BytesType)
	return protowire.AppendBytes(dst, value)
}

func appendProtoBool(dst []byte, field protowire.Number, value bool) []byte {
	if !value {
		return dst
	}
	dst = protowire.AppendTag(dst, field, protowire.VarintType)
	return protowire.AppendVarint(dst, 1)
}

func encodeModelFeatures(images, tools, thinking, parallel bool) []byte {
	var out []byte
	out = appendProtoBool(out, 11, images)
	out = appendProtoBool(out, 12, tools)
	out = appendProtoBool(out, 15, thinking)
	return appendProtoBool(out, 21, parallel)
}

func familyEntry(key, name string, order uint64) []byte {
	var val []byte
	if order != 0 {
		val = protowire.AppendTag(val, 1, protowire.VarintType)
		val = protowire.AppendVarint(val, order)
	}
	val = appendProtoBytes(val, 2, []byte(name))
	var entry []byte
	entry = appendProtoBytes(entry, 1, []byte(key))
	return appendProtoBytes(entry, 2, val)
}

func encodeFamilyMeta(label string, isDefault bool, entries ...[]byte) []byte {
	var out []byte
	out = appendProtoBytes(out, 1, []byte(label))
	for _, e := range entries {
		out = appendProtoBytes(out, 2, e)
	}
	return appendProtoBool(out, 3, isDefault)
}

func readProtoBoolField(t *testing.T, raw []byte, number protowire.Number) bool {
	t.Helper()
	var found bool
	for len(raw) > 0 {
		field, kind, size := protowire.ConsumeTag(raw)
		if size < 0 {
			t.Fatalf("tag: %v", protowire.ParseError(size))
		}
		raw = raw[size:]
		if kind == protowire.VarintType {
			v, n := protowire.ConsumeVarint(raw)
			if n < 0 {
				t.Fatalf("varint: %v", protowire.ParseError(n))
			}
			raw = raw[n:]
			if field == number {
				found = v != 0
			}
			continue
		}
		n := protowire.ConsumeFieldValue(field, kind, raw)
		if n < 0 {
			t.Fatalf("field %d: %v", field, protowire.ParseError(n))
		}
		raw = raw[n:]
	}
	return found
}

func firstBytesField(t *testing.T, raw []byte, number protowire.Number) string {
	t.Helper()
	fields := lengthDelimitedFields(t, raw, number)
	if len(fields) == 0 {
		return ""
	}
	return string(fields[0])
}
