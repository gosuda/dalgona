package mcp_test

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

type wireCapture struct {
	mu       sync.Mutex
	raws     [][]byte
	messages []map[string]any
}

func (c *wireCapture) record(t *testing.T, body []byte) map[string]any {
	t.Helper()
	if bytes.Contains(body, []byte("\n")) {
		t.Errorf("wire message contains embedded newline: %q", body)
	}
	var msg map[string]any
	if err := json.Unmarshal(body, &msg); err != nil {
		t.Errorf("invalid JSON wire body %q: %v", body, err)
		return nil
	}
	c.mu.Lock()
	c.raws = append(c.raws, append([]byte(nil), body...))
	c.messages = append(c.messages, msg)
	c.mu.Unlock()
	return msg
}

func (c *wireCapture) snapshot() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any(nil), c.messages...)
}

func TestWireHandshakeFramingAndPagination(t *testing.T) {
	t.Parallel()
	var capture wireCapture
	server := newWireCaptureServer(t, &capture)
	client, err := mcp.New(t.Context(), mcp.Config{Name: "wire", URL: server.URL})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Close() }()
	tools, err := client.Tools(t.Context())
	if err != nil || len(tools) != 2 {
		t.Fatalf("tools = %v, err = %v", tools, err)
	}
	assertSchemaParsedEqual(t, tools[0].Spec().Schema)
	result, err := tools[0].Run(t.Context(), tool.Call{}, tool.Env{})
	if err != nil || !result.OK || string(result.Output) != "ok" {
		t.Fatalf("nil args call = (%q, %v, %v)", result.Output, result.OK, err)
	}
	assertInvalidArgsSkipServer(t, tools[0], &capture)
	assertWireSequence(t, capture.snapshot())
}

func assertInvalidArgsSkipServer(t *testing.T, fn tool.Tool, capture *wireCapture) {
	t.Helper()
	beforeInvalid := len(capture.snapshot())
	for _, bad := range []jsontext.Value{jsontext.Value(`[]`), jsontext.Value(`{"text":`)} {
		if _, err := fn.Run(t.Context(), tool.Call{Args: bad}, tool.Env{}); err == nil {
			t.Fatalf("bad args %s succeeded", bad)
		}
	}
	if len(capture.snapshot()) != beforeInvalid {
		t.Fatal("invalid call arguments sent a request to the server")
	}
}

func newWireCaptureServer(t *testing.T, capture *wireCapture) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		msg := capture.record(t, body)
		if msg == nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		var header struct {
			ID     jsontext.Value `json:"id"`
			Method string         `json:"method"`
		}
		_ = json.Unmarshal(body, &header)
		serveWireCaptureMethod(t, writer, header.ID, header.Method, msg["params"])
	}))
	t.Cleanup(server.Close)
	return server
}

func serveWireCaptureMethod(t *testing.T, writer http.ResponseWriter, id jsontext.Value, method string, rawParams any) {
	t.Helper()
	switch method {
	case "initialize":
		writeHTTPJSON(t, writer, id, initResult)
	case "notifications/initialized":
		writer.WriteHeader(http.StatusAccepted)
	case "tools/list":
		params, _ := rawParams.(map[string]any)
		if params["cursor"] == "page2" {
			writeHTTPJSON(t, writer, id, `{"tools":[{"name":"second","inputSchema":{"type":"object"}}]}`)
			return
		}
		padded := `{ "tools" : [ { "name" : "first" , "inputSchema" : { "type" : "object" , "required" : [ "a" , "b" ] } } ] , "nextCursor" : "page2" }`
		writeHTTPJSON(t, writer, id, padded)
	case "tools/call":
		writeHTTPJSON(t, writer, id, `{"content":[{"type":"text","text":"ok"}]}`)
	default:
		writer.WriteHeader(http.StatusBadRequest)
	}
}

func assertSchemaParsedEqual(t *testing.T, raw jsontext.Value) {
	t.Helper()
	var got, want map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("schema %s is invalid JSON: %v", raw, err)
	}
	if err := json.Unmarshal([]byte(`{"type":"object","required":["a","b"]}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("schema = %#v, want %#v", got, want)
	}
}

func assertWireMessage(t *testing.T, index int, msg map[string]any, lastID float64) float64 {
	t.Helper()
	if msg["jsonrpc"] != "2.0" {
		t.Fatalf("message %d jsonrpc = %v, want 2.0", index, msg["jsonrpc"])
	}
	if msg["method"] == "notifications/initialized" {
		if _, hasID := msg["id"]; hasID {
			t.Fatalf("notification carried id: %#v", msg)
		}
		if _, hasParams := msg["params"]; hasParams {
			t.Fatalf("notification carried params: %#v", msg)
		}
		return lastID
	}
	id, ok := msg["id"].(float64)
	if !ok || id <= lastID {
		t.Fatalf("message %d id = %v, want strictly increasing positive number > %v", index, msg["id"], lastID)
	}
	return id
}

func assertWireSequence(t *testing.T, messages []map[string]any) {
	t.Helper()
	if len(messages) != 5 {
		t.Fatalf("recorded %d wire messages, want 5: %#v", len(messages), messages)
	}
	var lastID float64
	for i, msg := range messages {
		lastID = assertWireMessage(t, i, msg, lastID)
	}
	assertInitializeParams(t, messages[0]["params"])
	assertListAndCallParams(t, messages[2]["params"], messages[3]["params"], messages[4]["params"])
}

func assertInitializeParams(t *testing.T, raw any) {
	t.Helper()
	params, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("initialize params = %#v", raw)
	}
	if params["protocolVersion"] != "2025-11-25" {
		t.Fatalf("protocolVersion = %v, want 2025-11-25", params["protocolVersion"])
	}
	caps, ok := params["capabilities"].(map[string]any)
	if !ok || len(caps) != 0 {
		t.Fatalf("capabilities = %#v, want empty object", params["capabilities"])
	}
	info, ok := params["clientInfo"].(map[string]any)
	if !ok || info["name"] != "dalgona" {
		t.Fatalf("clientInfo = %#v, want name dalgona", params["clientInfo"])
	}
	if ver, ok := info["version"].(string); !ok || ver == "" {
		t.Fatalf("clientInfo.version = %#v, want non-empty string", info["version"])
	}
}

func assertListAndCallParams(t *testing.T, list1Raw, list2Raw, callRaw any) {
	t.Helper()
	list1, ok := list1Raw.(map[string]any)
	if !ok {
		t.Fatalf("list1 params = %#v", list1Raw)
	}
	if _, hasCursor := list1["cursor"]; hasCursor {
		t.Fatalf("initial tools/list carried cursor: %#v", list1)
	}
	list2, ok := list2Raw.(map[string]any)
	if !ok || list2["cursor"] != "page2" {
		t.Fatalf("second tools/list params = %#v, want cursor page2", list2Raw)
	}
	call, ok := callRaw.(map[string]any)
	if !ok || call["name"] != "first" {
		t.Fatalf("tools/call params = %#v", callRaw)
	}
	args, ok := call["arguments"].(map[string]any)
	if !ok || len(args) != 0 {
		t.Fatalf("nil tool args encoded as %#v, want empty object", call["arguments"])
	}
}

func TestWireServerRequestWithMatchingIDIsIgnored(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		message, err := decodeRequest(request.Body)
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		switch message.Method {
		case "initialize":
			writeHTTPJSON(t, writer, message.ID, initResult)
		case "notifications/initialized":
			writer.WriteHeader(http.StatusAccepted)
		case "tools/list":
			writer.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(writer, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"method\":\"sampling/createMessage\",\"params\":{}}\n\n", message.ID)
			_, _ = fmt.Fprintf(writer, "data: %s\n\n", encodeResponse(t, message.ID, echoListResult))
		}
	}))
	defer server.Close()
	client, err := mcp.New(t.Context(), mcp.Config{Name: "sse", URL: server.URL})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Close() }()
	tools, err := client.Tools(t.Context())
	if err != nil || len(tools) != 1 || tools[0].Spec().Name != "sse__echo" {
		t.Fatalf("tools = %v, err = %v", tools, err)
	}
}

func TestWireRejectsMalformedResponses(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"wrong version":            `{"jsonrpc":"1.0","id":%s,"result":{"tools":[]}}`,
		"missing version":          `{"id":%s,"result":{"tools":[]}}`,
		"neither result nor error": `{"jsonrpc":"2.0","id":%s}`,
		"both result and error":    `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]},"error":{"code":-32602,"message":"bad"}}`,
		"truncated json":           `{"jsonrpc":`,
		"not an object":            `1`,
		"trailing json":            `{"jsonrpc":"2.0","id":%s,"result":{"tools":[]}} trailing`,
		"negative id":              `{"jsonrpc":"2.0","id":-1,"result":{"tools":[]}}`,
		"string id":                `{"jsonrpc":"2.0","id":"1","result":{"tools":[]}}`,
		"overflow id":              `{"jsonrpc":"2.0","id":18446744073709551616,"result":{"tools":[]}}`,
		"string error code":        `{"jsonrpc":"2.0","id":%s,"error":{"code":"1","message":"bad"}}`,
		"fractional error code":    `{"jsonrpc":"2.0","id":%s,"error":{"code":1.5,"message":"bad"}}`,
	}
	for name, bodyFmt := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertMalformedToolsResponseFails(t, bodyFmt)
		})
	}
	t.Run("non-string initialize protocolVersion", func(t *testing.T) {
		t.Parallel()
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			message, _ := decodeRequest(request.Body)
			writer.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(writer, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":123}}`, message.ID)
		}))
		defer server.Close()
		if client, err := mcp.New(t.Context(), mcp.Config{Name: "bad", URL: server.URL}); err == nil {
			_ = client.Close()
			t.Fatal("non-string protocolVersion accepted")
		}
	})
}

func assertMalformedToolsResponseFails(t *testing.T, bodyFmt string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		message, err := decodeRequest(request.Body)
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		switch message.Method {
		case "initialize":
			writeHTTPJSON(t, writer, message.ID, initResult)
		case "notifications/initialized":
			writer.WriteHeader(http.StatusAccepted)
		case "tools/list":
			writer.Header().Set("Content-Type", "application/json")
			if bytes.Contains([]byte(bodyFmt), []byte("%s")) {
				_, _ = fmt.Fprintf(writer, bodyFmt, message.ID)
				return
			}
			_, _ = io.WriteString(writer, bodyFmt)
		}
	}))
	defer server.Close()
	client, err := mcp.New(t.Context(), mcp.Config{Name: "bad", URL: server.URL})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Close() }()
	if _, err := client.Tools(t.Context()); err == nil {
		t.Fatalf("malformed tools/list response %q accepted", bodyFmt)
	}
}
