package devin_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/connectwire"
	"github.com/gosuda/dalgona/internal/dal/model/devin"
	"github.com/gosuda/dalgona/internal/dal/model/devin/wire"
)

const sessionPrefix = "devin-session-token$"

type chatSeen struct {
	apiKey, jwt, system, model, cascade string
	requestType                         int32
	prompts                             []wire.ChatMessagePrompt
	tools                               []wire.ChatToolDefinition
	raw                                 []byte
}

type fakeDevin struct {
	t            *testing.T
	mu           sync.Mutex
	exchanges    int
	exchangeKeys []string
	rejectPrefix bool
	expiresIn    time.Duration
	chats        []chatSeen
	chatReplies  []func(http.ResponseWriter)
}

func (f *fakeDevin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read body: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/exa.auth_pb.AuthService/GetUserJwt":
		f.serveJWT(w, body)
	case "/exa.api_server_pb.ApiServerService/GetChatMessage":
		f.serveChat(w, r, body)
	case "/exa.api_server_pb.ApiServerService/GetCliModelConfigs":
		serveModels(w)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeDevin) serveJWT(w http.ResponseWriter, body []byte) {
	var request wire.GetUserJWTRequest
	if err := wire.ConsumeGetUserJWTRequest(body, &request); err != nil || request.Metadata == nil {
		f.t.Errorf("decode jwt request: %v", err)
		return
	}
	key := string(request.Metadata.APIKeyView)
	f.exchangeKeys = append(f.exchangeKeys, key)
	if f.rejectPrefix && strings.HasPrefix(key, sessionPrefix) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"bad key"}`)
		return
	}
	f.exchanges++
	_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(f.exchanges, f.expiresIn))}))
}

func testJWT(serial int, expiresIn time.Duration) string {
	claims := `{"sub":"jwt-` + strconv.Itoa(serial) + `","exp":` + strconv.FormatInt(time.Now().Add(expiresIn).Unix(), 10) + `}`
	if expiresIn == 0 {
		claims = `{"sub":"jwt-` + strconv.Itoa(serial) + `"}`
	}
	return "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig"
}

func (f *fakeDevin) serveChat(w http.ResponseWriter, r *http.Request, body []byte) {
	if r.Header.Get("Content-Type") != "application/connect+proto" || r.Header.Get("Connect-Content-Encoding") != "gzip" {
		f.t.Errorf("chat headers = %v", r.Header)
	}
	request, raw := decodeChatRequest(f.t, body)
	f.chats = append(f.chats, chatSeen{
		apiKey: string(request.Metadata.APIKeyView), jwt: string(request.Metadata.UserJWTView),
		system: string(request.PromptView), model: string(request.ChatModelUIDView), cascade: string(request.ConversationIDView),
		requestType: request.RequestType, prompts: request.Prompts, tools: request.Tools, raw: raw,
	})
	reply := f.chatReplies[0]
	if len(f.chatReplies) > 1 {
		f.chatReplies = f.chatReplies[1:]
	}
	w.Header().Set("Content-Type", "application/connect+proto")
	reply(w)
}

func decodeChatRequest(t *testing.T, body []byte) (*wire.GetChatMessageRequest, []byte) {
	t.Helper()
	frame, err := connectwire.ReadFrame(bytes.NewReader(body), nil, 1<<24)
	if err != nil || frame.Flags != connectwire.Compressed {
		t.Fatalf("chat frame flags = %d, err = %v", frame.Flags, err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(frame.Payload))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	var request wire.GetChatMessageRequest
	if err := wire.ConsumeGetChatMessageRequest(raw, &request); err != nil || request.Metadata == nil {
		t.Fatalf("decode chat request: %v", err)
	}
	return &request, raw
}

const (
	chatRequestPromptField = 3
	promptImageField       = 10
	imageDataField         = 1
	imageMimeField         = 2
)

func lengthDelimitedFields(t *testing.T, raw []byte, number protowire.Number) [][]byte {
	t.Helper()
	var out [][]byte
	for len(raw) > 0 {
		field, kind, size := protowire.ConsumeTag(raw)
		if size < 0 {
			t.Fatalf("protobuf tag: %v", protowire.ParseError(size))
		}
		raw = raw[size:]
		if kind != protowire.BytesType {
			if size = protowire.ConsumeFieldValue(field, kind, raw); size < 0 {
				t.Fatalf("protobuf field %d: %v", field, protowire.ParseError(size))
			}
			raw = raw[size:]
			continue
		}
		value, size := protowire.ConsumeBytes(raw)
		if size < 0 {
			t.Fatalf("protobuf bytes field %d: %v", field, protowire.ParseError(size))
		}
		raw = raw[size:]
		if field == number {
			out = append(out, value)
		}
	}
	return out
}

type sentImage struct {
	data []byte
	mime string
}

func sentPromptImages(t *testing.T, raw []byte) [][]sentImage {
	t.Helper()
	var out [][]sentImage
	for _, prompt := range lengthDelimitedFields(t, raw, chatRequestPromptField) {
		var images []sentImage
		for _, image := range lengthDelimitedFields(t, prompt, promptImageField) {
			encoded := lengthDelimitedFields(t, image, imageDataField)
			mime := lengthDelimitedFields(t, image, imageMimeField)
			if len(encoded) != 1 || len(mime) != 1 {
				t.Fatalf("image message holds %d data and %d mime fields, want one each", len(encoded), len(mime))
			}
			data, err := base64.StdEncoding.DecodeString(string(encoded[0]))
			if err != nil {
				t.Fatalf("image data %q is not standard base64: %v", encoded[0], err)
			}
			images = append(images, sentImage{data: data, mime: string(mime[0])})
		}
		out = append(out, images)
	}
	return out
}

func serveModels(w http.ResponseWriter) {
	response := wire.GetCliModelConfigsResponse{Models: []wire.ClientModelConfig{
		{ModelUIDView: []byte("swe-1-6"), LabelView: []byte("SWE-1.6"), ContextWindow: 200000, SupportsImages: true, ModelInfo: &wire.ModelInfo{MaxOutputTokens: 64000}},
		{ModelUIDView: []byte("router"), ModelInfo: &wire.ModelInfo{ModelRouter: true}},
		{ModelUIDView: []byte("old"), Disabled: true},
		{ModelUIDView: []byte("swe-1-6"), ContextWindow: 1},
		{ModelUIDView: []byte("swe-1-6-fast")},
	}}
	_, _ = w.Write(wire.AppendModelConfigResponse(nil, &response))
}

func frame(message *wire.GetChatMessageResponse) []byte {
	return connectwire.AppendFrame(nil, 0, wire.AppendGetChatMessageResponse(nil, message))
}

func gzipFrame(message *wire.GetChatMessageResponse) []byte {
	return gzipPayload(wire.AppendGetChatMessageResponse(nil, message))
}

func endFrame(trailer string) []byte {
	return connectwire.AppendFrame(nil, connectwire.EndStream, []byte(trailer))
}

func toolTurn(w http.ResponseWriter) {
	var out []byte
	out = append(out, frame(&wire.GetChatMessageResponse{DeltaThinkingView: []byte("plan")})...)
	out = append(out, gzipFrame(&wire.GetChatMessageResponse{DeltaTextView: []byte("hel")})...)
	out = append(out, frame(&wire.GetChatMessageResponse{DeltaTextView: []byte("lo")})...)
	out = append(out, frame(&wire.GetChatMessageResponse{ToolCalls: []wire.ChatToolCall{{IDView: []byte("call_9"), NameView: []byte("read"), ArgumentsView: []byte(`{"path":`)}}})...)
	out = append(out, frame(&wire.GetChatMessageResponse{ToolCalls: []wire.ChatToolCall{{ArgumentsView: []byte(`"a.go"}`)}}})...)
	out = append(out, frame(&wire.GetChatMessageResponse{StopReason: 10, Usage: &wire.ModelUsageStats{Input: 11, Output: 5, CacheRead: 3, CacheWrite: 2}})...)
	out = append(out, endFrame(`{}`)...)
	_, _ = w.Write(out)
}

func textTurn(w http.ResponseWriter) {
	out := frame(&wire.GetChatMessageResponse{DeltaTextView: []byte("ok"), StopReason: 2})
	_, _ = w.Write(append(out, endFrame(`{}`)...))
}

func errorTurn(code string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		_, _ = w.Write(endFrame(`{"error":{"code":"` + code + `","message":"try later"}}`))
	}
}

func unauthorizedTurn(w http.ResponseWriter) {
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = io.WriteString(w, `{"code":"unauthenticated","message":"expired jwt"}`)
}

func newFake(t *testing.T, replies ...func(http.ResponseWriter)) (*fakeDevin, *httptest.Server) {
	t.Helper()
	fake := &fakeDevin{t: t, expiresIn: time.Hour, chatReplies: replies}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return fake, server
}

func newProvider(server *httptest.Server, retries *atomic.Int32) *devin.Provider {
	return devin.New(devin.Config{
		BaseURL: server.URL,
		APIKey:  func(context.Context) (string, error) { return "user-key", nil },
		Retry: model.RetryOptions{
			StartTimeout: 2 * time.Second,
			IdleTimeout:  2 * time.Second,
			Sleep:        func(context.Context, time.Duration) error { return nil },
			OnRetry:      func(int, model.Verdict, int, time.Duration) { retries.Add(1) },
		},
	})
}

type summary struct {
	text, reasoning string
	calls           []model.ToolCall
	usage           model.Usage
	stop            string
	failure         *model.Error
}

func drain(t *testing.T, provider *devin.Provider, req model.Request) summary {
	t.Helper()
	stream, err := provider.Stream(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	var out summary
	for event := range stream.Events() {
		switch value := event.(type) {
		case model.TextDelta:
			out.text += value.Text
		case model.ReasoningDelta:
			out.reasoning += value.Text
		case model.ToolCall:
			out.calls = append(out.calls, value)
		case model.Usage:
			out.usage = value
		case model.Done:
			out.stop = value.StopReason
		case model.Error:
			out.failure = &value
		}
	}
	return out
}

func historyRequest() model.Request {
	return model.Request{
		Model:  "swe-1-6",
		System: "be brief",
		Messages: []model.Message{
			{Role: "user", Text: "read it"},
			{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "call|item.7", Name: "read", Args: []byte(`{"path":"x"}`)}}},
			{Role: "user", ToolResults: []model.ToolResult{{ID: "call|item.7", Output: []byte(`"contents"`)}}, Text: "now summarize"},
		},
		Tools: []model.Tool{{Name: "read", Description: "Read a file", Parameters: []byte(`{"type":"object"}`)}},
	}
}

func TestStreamDecodesEventsAndSendsHistory(t *testing.T) {
	var retries atomic.Int32
	fake, server := newFake(t, toolTurn)
	out := drain(t, newProvider(server, &retries), historyRequest())
	checkToolTurn(t, out)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	checkChat(t, fake.chats[0])
	checkPrompts(t, fake.chats[0].prompts)
}

func checkToolTurn(t *testing.T, out summary) {
	t.Helper()
	checkSummaryText(t, out)
	if len(out.calls) != 1 || out.calls[0].ID != "call_9" || out.calls[0].Name != "read" || string(out.calls[0].Args) != `{"path":"a.go"}` {
		t.Fatalf("calls = %+v", out.calls)
	}
	if out.usage != (model.Usage{Input: 11, Output: 5, CacheRead: 3, CacheWrite: 2}) {
		t.Fatalf("usage = %+v", out.usage)
	}
}

func checkSummaryText(t *testing.T, out summary) {
	t.Helper()
	if out.failure != nil || out.text != "hello" || out.reasoning != "plan" || out.stop != "toolUse" {
		t.Fatalf("summary = %+v", out)
	}
}

func checkChat(t *testing.T, seen chatSeen) {
	t.Helper()
	envelope := [...]string{seen.apiKey, seen.jwt[:4], seen.system, seen.model, strconv.Itoa(int(seen.requestType))}
	if envelope != [...]string{sessionPrefix + "user-key", "e30.", "be brief", "swe-1-6", "5"} || seen.cascade == "" {
		t.Fatalf("chat = %+v", seen)
	}
	if len(seen.tools) != 1 || seen.tools[0].Strict {
		t.Fatalf("tools = %+v", seen.tools)
	}
	if tool := seen.tools[0]; string(tool.NameView)+" "+string(tool.JSONSchemaView) != `read {"type":"object"}` {
		t.Fatalf("tool = %s %s", tool.NameView, tool.JSONSchemaView)
	}
}

func checkPrompts(t *testing.T, prompts []wire.ChatMessagePrompt) {
	t.Helper()
	got := make([]string, len(prompts))
	for index, prompt := range prompts {
		got[index] = strconv.Itoa(int(prompt.Source)) + ":" + string(prompt.PromptView) + ":" + string(prompt.ToolCallIDView)
		for _, call := range prompt.ToolCalls {
			got[index] += ":" + string(call.IDView) + "=" + string(call.ArgumentsView)
		}
	}
	want := []string{"1:read it:", `2:::call_item_7={"path":"x"}`, "4:contents:call_item_7", "1:now summarize:"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("prompts = %q, want %q", got, want)
	}
}

func TestBuildPromptsCarriesImages(t *testing.T) {
	var retries atomic.Int32
	fake, server := newFake(t, textTurn, textTurn)
	provider := newProvider(server, &retries)
	png := []byte("\x89PNG\r\n\x1a\n\x00\xff")
	gif := []byte("GIF89a\x01\x00")
	images := []model.Image{{Mime: "image/png", Data: png}, {Mime: "image/gif", Data: gif}}
	drain(t, provider, model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "What is this?", Images: images}}})
	drain(t, provider, model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "What is this?"}}})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.chats) != 2 {
		t.Fatalf("chats = %d, want 2", len(fake.chats))
	}
	sent := sentPromptImages(t, fake.chats[0].raw)
	if len(sent) != 1 || len(sent[0]) != 2 {
		t.Fatalf("sent images per prompt = %+v, want one prompt with two images", sent)
	}
	want := []sentImage{{data: png, mime: "image/png"}, {data: gif, mime: "image/gif"}}
	for index, got := range sent[0] {
		if got.mime != want[index].mime || !bytes.Equal(got.data, want[index].data) {
			t.Fatalf("image %d = %q %x, want %q %x", index, got.mime, got.data, want[index].mime, want[index].data)
		}
	}
	plain := sentPromptImages(t, fake.chats[1].raw)
	if len(plain) != 1 || len(plain[0]) != 0 {
		t.Fatalf("text-only prompts carry images %+v, want one prompt with none", plain)
	}
}

func TestJWTIsCachedThenRenewedAfterExpiryAndRejection(t *testing.T) {
	var retries atomic.Int32
	fake, server := newFake(t, textTurn)
	provider := newProvider(server, &retries)
	request := model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}
	for range 2 {
		if out := drain(t, provider, request); out.text != "ok" {
			t.Fatalf("summary = %+v", out)
		}
	}
	fake.mu.Lock()
	if fake.exchanges != 1 {
		t.Fatalf("exchanges with a valid jwt = %d, want 1", fake.exchanges)
	}
	fake.chatReplies = []func(http.ResponseWriter){unauthorizedTurn, textTurn}
	fake.expiresIn = 30 * time.Second
	fake.mu.Unlock()
	if out := drain(t, provider, request); out.text != "ok" {
		t.Fatalf("after rejection = %+v", out)
	}
	drain(t, provider, request)
	drain(t, provider, request)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.exchanges != 4 {
		t.Fatalf("exchanges = %d, want 1 + 1 after rejection + 1 per stream with a jwt inside the expiry margin", fake.exchanges)
	}
}

func TestExchangeFallsBackToRawKey(t *testing.T) {
	var retries atomic.Int32
	fake, server := newFake(t, textTurn)
	fake.rejectPrefix = true
	out := drain(t, newProvider(server, &retries), model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if out.text != "ok" || strings.Join(fake.exchangeKeys, ",") != sessionPrefix+"user-key,user-key" || fake.chats[0].apiKey != "user-key" {
		t.Fatalf("summary = %+v, exchange keys = %q, chat = %+v", out, fake.exchangeKeys, fake.chats)
	}
}

func TestRetryableTrailerRetries(t *testing.T) {
	var retries atomic.Int32
	_, server := newFake(t, errorTurn("resource_exhausted"), textTurn)
	if out := drain(t, newProvider(server, &retries), historyRequest()); out.text != "ok" || retries.Load() != 1 {
		t.Fatalf("summary = %+v, retries = %d", out, retries.Load())
	}
}

func TestFailedTurnNeverLeaksItsToolCall(t *testing.T) {
	toolThenFail := func(w http.ResponseWriter) {
		out := frame(&wire.GetChatMessageResponse{ToolCalls: []wire.ChatToolCall{{IDView: []byte("c1"), NameView: []byte("read"), ArgumentsView: []byte(`{}`)}}, StopReason: 10})
		_, _ = w.Write(append(out, endFrame(`{"error":{"code":"unavailable","message":"down"}}`)...))
	}
	var retries atomic.Int32
	_, server := newFake(t, toolThenFail, toolTurn)
	out := drain(t, newProvider(server, &retries), historyRequest())
	if out.failure != nil || retries.Load() != 1 || len(out.calls) != 1 || out.calls[0].ID != "call_9" {
		t.Fatalf("failure = %+v, retries = %d, calls = %+v", out.failure, retries.Load(), out.calls)
	}
}

func TestInvalidToolArgumentsFailTheStream(t *testing.T) {
	invalidCall := func(w http.ResponseWriter) {
		out := frame(&wire.GetChatMessageResponse{ToolCalls: []wire.ChatToolCall{{IDView: []byte("c1"), NameView: []byte("read"), ArgumentsView: []byte(`{"path":`)}}, StopReason: 10})
		_, _ = w.Write(append(out, endFrame(`{}`)...))
	}
	var retries atomic.Int32
	fake, server := newFake(t, invalidCall, toolTurn)
	out := drain(t, newProvider(server, &retries), historyRequest())
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if out.failure == nil || len(out.calls) != 0 || out.stop != "" || retries.Load() != 0 || len(fake.chats) != 1 {
		t.Fatalf("summary = %+v, retries = %d, chats = %d", out, retries.Load(), len(fake.chats))
	}
}

func TestUnauthenticatedTrailerAfterTextDoesNotRepeatChat(t *testing.T) {
	textThenExpired := func(w http.ResponseWriter) {
		out := frame(&wire.GetChatMessageResponse{DeltaTextView: []byte("partial")})
		_, _ = w.Write(append(out, endFrame(`{"error":{"code":"unauthenticated","message":"expired jwt"}}`)...))
	}
	var retries atomic.Int32
	fake, server := newFake(t, textTurn)
	provider := newProvider(server, &retries)
	request := model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}
	if out := drain(t, provider, request); out.text != "ok" {
		t.Fatalf("summary = %+v", out)
	}
	fake.mu.Lock()
	fake.chatReplies = []func(http.ResponseWriter){textThenExpired, textTurn}
	fake.mu.Unlock()
	out := drain(t, provider, request)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if out.failure == nil || out.failure.Status != http.StatusUnauthorized || out.text != "partial" || len(fake.chats) != 2 || fake.exchanges != 1 || retries.Load() != 0 {
		t.Fatalf("summary = %+v, chats = %d, exchanges = %d, retries = %d; want one failed chat after the cached one", out, len(fake.chats), fake.exchanges, retries.Load())
	}
}

func TestExchangeFailureKeepsBodyAndIgnoresItsTransientText(t *testing.T) {
	const body = `{"code":"invalid_argument","message":"request timeout"}`
	var exchanges, retries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		exchanges.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	out := drain(t, newProvider(server, &retries), model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
	if out.failure == nil || out.failure.Status != http.StatusBadRequest || string(out.failure.Body) != body || retries.Load() != 0 || exchanges.Load() != 1 {
		t.Fatalf("failure = %+v, retries = %d, exchanges = %d", out.failure, retries.Load(), exchanges.Load())
	}
}

func gzipPayload(payload []byte) []byte {
	var buffer bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&buffer, gzip.BestSpeed)
	_, _ = writer.Write(payload)
	_ = writer.Close()
	return connectwire.AppendFrame(nil, connectwire.Compressed, buffer.Bytes())
}

func failureMessage(out summary) string {
	if out.failure == nil {
		return ""
	}
	return out.failure.Message
}

func TestGunzippedFrameLimitIs16MiB(t *testing.T) {
	const limit = 16 * 1024 * 1024
	const textFieldHeader = 5
	atLimit := wire.AppendGetChatMessageResponse(nil, &wire.GetChatMessageResponse{DeltaTextView: bytes.Repeat([]byte("a"), limit-textFieldHeader)})
	if len(atLimit) != limit {
		t.Fatalf("message = %d bytes, want 16 MiB", len(atLimit))
	}
	cases := []struct {
		name     string
		payload  []byte
		wantText int
		wantStop string
		wantFail string
	}{
		{name: "16 MiB passes", payload: atLimit, wantText: limit - textFieldHeader, wantStop: "stop"},
		{name: "one byte more fails", payload: bytes.Repeat([]byte{0}, limit+1), wantFail: "devin: gunzipped frame exceeds 16 MiB"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			body := append(gzipPayload(test.payload), frame(&wire.GetChatMessageResponse{StopReason: 2})...)
			body = append(body, endFrame(`{}`)...)
			var retries atomic.Int32
			fake, server := newFake(t, func(w http.ResponseWriter) { _, _ = w.Write(body) })
			provider := devin.New(devin.Config{
				BaseURL: server.URL,
				APIKey:  func(context.Context) (string, error) { return "user-key", nil },
				Retry: model.RetryOptions{
					StartTimeout: time.Minute,
					IdleTimeout:  time.Minute,
					Sleep:        func(context.Context, time.Duration) error { return nil },
					OnRetry:      func(int, model.Verdict, int, time.Duration) { retries.Add(1) },
				},
			})
			out := drain(t, provider, model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
			fake.mu.Lock()
			defer fake.mu.Unlock()
			got := [...]any{len(out.text), out.stop, failureMessage(out), len(out.calls), int(retries.Load()), len(fake.chats)}
			if got != [...]any{test.wantText, test.wantStop, test.wantFail, 0, 0, 1} {
				t.Fatalf("text bytes, stop, failure, calls, retries, chats = %v; want %d, %q, %q, 0, 0, 1", got, test.wantText, test.wantStop, test.wantFail)
			}
		})
	}
}

func TestCollidingToolCallIDsGetDistinctWireIDs(t *testing.T) {
	prefix := strings.Repeat("a", 40)
	first, second, third := prefix+"X", prefix+"Y", prefix+"Z"
	request := model.Request{
		Model: "swe-1-6",
		Messages: []model.Message{
			{Role: "user", Text: "go"},
			{Role: "assistant", ToolCalls: []model.ToolCall{
				{ID: first, Name: "read", Args: []byte(`{"n":1}`)},
				{ID: second, Name: "read", Args: []byte(`{"n":2}`)},
				{ID: third, Name: "read", Args: []byte(`{"n":3}`)},
			}},
			{Role: "user", ToolResults: []model.ToolResult{
				{ID: third, Output: []byte(`"three"`)},
				{ID: first, Output: []byte(`"one"`)},
				{ID: second, Output: []byte(`"two"`)},
			}},
		},
	}
	var retries atomic.Int32
	fake, server := newFake(t, textTurn)
	if out := drain(t, newProvider(server, &retries), request); out.text != "ok" {
		t.Fatalf("summary = %+v", out)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	short := strings.Repeat("a", 35)
	var got []string
	for _, prompt := range fake.chats[0].prompts {
		for _, call := range prompt.ToolCalls {
			got = append(got, "call "+string(call.IDView)+" "+string(call.ArgumentsView))
		}
		if len(prompt.ToolCallIDView) != 0 {
			got = append(got, "result "+string(prompt.ToolCallIDView)+" "+string(prompt.PromptView))
		}
	}
	want := []string{
		"call " + prefix + ` {"n":1}`, "call " + short + `_dup2 {"n":2}`, "call " + short + `_dup3 {"n":3}`,
		"result " + short + "_dup3 three", "result " + prefix + " one", "result " + short + "_dup2 two",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("wire ids = %q\nwant       %q", got, want)
	}
}

func TestStreamEndRules(t *testing.T) {
	message := func(text string, stop int32) []byte {
		return frame(&wire.GetChatMessageResponse{DeltaTextView: []byte(text), StopReason: stop})
	}
	cases := []struct {
		name     string
		body     []byte
		wantStop string
		wantFail string
	}{
		{name: "reason 3 is length", body: append(message("cut", 3), endFrame(`{}`)...), wantStop: "length"},
		{name: "reason 0 is stop", body: append(message("cut", 0), endFrame(`{}`)...), wantStop: "stop"},
		{name: "reason 10 without a call is stop", body: append(message("cut", 10), endFrame(`{}`)...), wantStop: "stop"},
		{name: "unknown reason fails", body: append(message("cut", 7), endFrame(`{}`)...), wantFail: "devin: provider stopped with reason 7"},
		{name: "no end frame and no stop reason fails", body: message("cut", 0), wantFail: "devin: stream ended without a stop reason"},
		{name: "no end frame after a stop reason ends", body: message("cut", 2), wantStop: "stop"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var retries atomic.Int32
			fake, server := newFake(t, func(w http.ResponseWriter) { _, _ = w.Write(test.body) })
			out := drain(t, newProvider(server, &retries), model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}})
			fake.mu.Lock()
			defer fake.mu.Unlock()
			got := [...]any{out.text, out.stop, failureMessage(out), len(fake.chats), int(retries.Load())}
			if got != [...]any{"cut", test.wantStop, test.wantFail, 1, 0} {
				t.Fatalf("text, stop, failure, chats, retries = %v; want cut, %q, %q, 1, 0", got, test.wantStop, test.wantFail)
			}
		})
	}
}

func TestToolArgumentDeltasReplaceOrExtend(t *testing.T) {
	call := func(id, args string) []byte {
		return frame(&wire.GetChatMessageResponse{ToolCalls: []wire.ChatToolCall{{IDView: []byte(id), NameView: []byte("read"), ArgumentsView: []byte(args)}}})
	}
	cases := []struct {
		name   string
		deltas []string
		want   string
	}{
		{name: "cumulative deltas replace", deltas: []string{`{"p`, `{"path":`, `{"path":"a.go"}`}, want: `{"path":"a.go"}`},
		{name: "plain deltas extend", deltas: []string{`{"path":`, `"a.go"`, `}`}, want: `{"path":"a.go"}`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var body []byte
			for index, delta := range test.deltas {
				id := ""
				if index == 0 {
					id = "c1"
				}
				body = append(body, call(id, delta)...)
			}
			body = append(body, frame(&wire.GetChatMessageResponse{StopReason: 10})...)
			body = append(body, endFrame(`{}`)...)
			var retries atomic.Int32
			_, server := newFake(t, func(w http.ResponseWriter) { _, _ = w.Write(body) })
			out := drain(t, newProvider(server, &retries), historyRequest())
			if out.failure != nil || out.stop != "toolUse" || len(out.calls) != 1 || out.calls[0].ID != "c1" || string(out.calls[0].Args) != test.want {
				t.Fatalf("summary = %+v, want one call c1 with arguments %s", out, test.want)
			}
		})
	}
}

func chatJWTs(chats []chatSeen) []string {
	jwts := make([]string, len(chats))
	for index, chat := range chats {
		jwts[index] = chat.jwt
	}
	return jwts
}

func TestJWTWithoutExpStaysCachedUntilUnauthorized(t *testing.T) {
	var retries atomic.Int32
	fake, server := newFake(t, textTurn)
	fake.expiresIn = 0
	provider := newProvider(server, &retries)
	request := model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}
	for range 3 {
		if out := drain(t, provider, request); out.text != "ok" {
			t.Fatalf("summary = %+v", out)
		}
	}
	fake.mu.Lock()
	if fake.exchanges != 1 || len(fake.chats) != 3 {
		t.Fatalf("exchanges = %d, chats = %d; want 1 exchange for 3 chats with a jwt that has no exp", fake.exchanges, len(fake.chats))
	}
	fake.chatReplies = []func(http.ResponseWriter){unauthorizedTurn, textTurn}
	fake.mu.Unlock()
	for range 2 {
		if out := drain(t, provider, request); out.text != "ok" {
			t.Fatalf("after rejection = %+v", out)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	jwts := chatJWTs(fake.chats)
	first, second := testJWT(1, 0), testJWT(2, 0)
	want := []string{first, first, first, first, second, second}
	if fake.exchanges != 2 || strings.Join(jwts, " ") != strings.Join(want, " ") {
		t.Fatalf("exchanges = %d, chat jwts = %q; want 2 exchanges and %q", fake.exchanges, jwts, want)
	}
}

func TestTerminalTrailerFailsWithStatus(t *testing.T) {
	var retries atomic.Int32
	_, server := newFake(t, errorTurn("permission_denied"))
	out := drain(t, newProvider(server, &retries), historyRequest())
	if out.failure == nil || out.failure.Status != http.StatusForbidden || retries.Load() != 0 {
		t.Fatalf("failure = %+v, retries = %d", out.failure, retries.Load())
	}
}

func TestModelsSkipRoutersDisabledAndDuplicates(t *testing.T) {
	var retries atomic.Int32
	_, server := newFake(t, textTurn)
	models, err := newProvider(server, &retries).Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "swe-1-6" || models[0].Context != 200000 || models[0].MaxOutput != 64000 || models[1].Context != 128000 {
		t.Fatalf("models = %+v", models)
	}
}

func TestMissingEnvironmentKey(t *testing.T) {
	t.Setenv("DEVIN_API_KEY", "")
	if _, err := devin.APIKeyFromEnv(t.Context()); err == nil || err.Error() != "DEVIN_API_KEY is not set" {
		t.Fatalf("err = %v", err)
	}
	t.Setenv("DEVIN_API_KEY", "k")
	if key, err := devin.APIKeyFromEnv(t.Context()); err != nil || key != "k" {
		t.Fatalf("configured key = %q, error = %v; want k and nil", key, err)
	}
}

func TestListedModelCarriesSupportsImages(t *testing.T) {
	var retries atomic.Int32
	_, server := newFake(t, textTurn)
	provider := newProvider(server, &retries)
	models, err := provider.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %d, want 2", len(models))
	}
	if !models[0].Images || models[1].Images {
		t.Fatalf("images = %v %v, want swe-1-6 true and swe-1-6-fast false", models[0].Images, models[1].Images)
	}
	if _, ok := any(provider).(model.ImageSender); ok {
		t.Fatal("devin must not claim image input for a model outside its listing")
	}
}

func TestDefaultMetadataUsesNonSpoofedDalgonaIdentity(t *testing.T) {
	seen := map[string]*wire.Metadata{}
	server := httptest.NewServer(metadataCaptureHandler(t, seen))
	t.Cleanup(server.Close)

	var retries atomic.Int32
	provider := newProvider(server, &retries)
	if _, err := provider.Models(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out := drain(t, provider, model.Request{Model: "swe-1-6", Messages: []model.Message{{Role: "user", Text: "hi"}}}); out.text != "ok" {
		t.Fatalf("summary = %+v", out)
	}
	for _, label := range []string{"jwt", "models", "chat"} {
		meta := seen[label]
		if meta == nil || string(meta.IdeNameView) != "dalgona" || string(meta.ExtensionNameView) != "dalgona" {
			t.Fatalf("%s metadata = %+v, want non-spoofed dalgona identity", label, meta)
		}
	}
}

func metadataCaptureHandler(t *testing.T, seen map[string]*wire.Metadata) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/exa.auth_pb.AuthService/GetUserJwt":
			var req wire.GetUserJWTRequest
			if err := wire.ConsumeGetUserJWTRequest(body, &req); err != nil {
				t.Errorf("decode jwt: %v", err)
			}
			seen["jwt"] = req.Metadata
			_, _ = w.Write(wire.AppendGetUserJWTResponse(nil, &wire.GetUserJWTResponse{UserJWTView: []byte(testJWT(1, time.Hour))}))
		case "/exa.api_server_pb.ApiServerService/GetCliModelConfigs":
			var req wire.GetCliModelConfigsRequest
			if err := wire.ConsumeModelConfigRequest(body, &req); err != nil {
				t.Errorf("decode models: %v", err)
			}
			seen["models"] = req.Metadata
			serveModels(w)
		case "/exa.api_server_pb.ApiServerService/GetChatMessage":
			req, _ := decodeChatRequest(t, body)
			seen["chat"] = req.Metadata
			w.Header().Set("Content-Type", "application/connect+proto")
			textTurn(w)
		default:
			http.NotFound(w, r)
		}
	}
}

func TestSeatStatusDecodesIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/exa.seat_management_pb.SeatManagementService/GetUserStatus" {
			http.NotFound(w, r)
			return
		}
		var devinInfo []byte
		devinInfo = protowire.AppendTag(devinInfo, 4, protowire.BytesType)
		devinInfo = protowire.AppendString(devinInfo, "org-dev-1")
		devinInfo = protowire.AppendTag(devinInfo, 8, protowire.BytesType)
		devinInfo = protowire.AppendString(devinInfo, "Acme Dev")
		var planInfo []byte
		planInfo = protowire.AppendTag(planInfo, 2, protowire.BytesType)
		planInfo = protowire.AppendString(planInfo, "Pro")
		planInfo = protowire.AppendTag(planInfo, 33, protowire.BytesType)
		planInfo = protowire.AppendBytes(planInfo, devinInfo)
		var userStatus []byte
		userStatus = protowire.AppendTag(userStatus, 7, protowire.BytesType)
		userStatus = protowire.AppendString(userStatus, "alice@devin.example")
		userStatus = protowire.AppendTag(userStatus, 36, protowire.BytesType)
		userStatus = protowire.AppendString(userStatus, "uid-7")
		var resp []byte
		resp = protowire.AppendTag(resp, 1, protowire.BytesType)
		resp = protowire.AppendBytes(resp, userStatus)
		resp = protowire.AppendTag(resp, 2, protowire.BytesType)
		resp = protowire.AppendBytes(resp, planInfo)
		_, _ = w.Write(resp)
	}))
	t.Cleanup(server.Close)

	var retries atomic.Int32
	identity, err := newProvider(server, &retries).SeatStatus(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if identity.Email != "alice@devin.example" || identity.Account != "uid-7" || identity.OrgID != "org-dev-1" || identity.OrgName != "Acme Dev" || identity.PlanName != "Pro" {
		t.Fatalf("identity = %+v", identity)
	}
}
