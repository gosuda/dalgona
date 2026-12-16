package mcp_test

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

type toolResultCase struct {
	name       string
	raw        string
	wantOutput string
	wantOK     bool
	wantError  bool
}

func TestDecodeToolResult(t *testing.T) {
	t.Parallel()
	cases := []toolResultCase{
		{name: "text blocks join", raw: `{"content":[{"type":"text","text":"a"},{"type":"text","text":"b"}],"isError":false}`, wantOutput: "a\nb", wantOK: true},
		{name: "empty text blocks stay separate", raw: `{"content":[{"type":"text","text":""},{"type":"text","text":""}]}`, wantOutput: "\n", wantOK: true},
		{name: "empty first text block keeps separator", raw: `{"content":[{"type":"text","text":""},{"type":"text","text":"b"}]}`, wantOutput: "\nb", wantOK: true},
		{name: "unnamed link", raw: `{"content":[{"type":"resource_link","uri":"file:///x"}]}`, wantOutput: "[resource file:///x]", wantOK: true},
		{name: "unknown block type", raw: `{"content":[{"type":"audio","data":"x","mimeType":"audio/wav"}]}`, wantOutput: "[unsupported content audio]", wantOK: true},
		{name: "empty content", raw: `{"content":[]}`, wantOK: true},
		{name: "missing content", raw: `{"isError":false}`, wantError: true},
		{name: "non boolean isError", raw: `{"content":[],"isError":"yes"}`, wantError: true},
		{name: "non string block type", raw: `{"content":[{"type":42}]}`, wantError: true},
		{name: "array is not a result", raw: `[]`, wantError: true},
	}
	payloads := make(map[string]string, len(cases))
	for _, tc := range cases {
		payloads[tc.name] = tc.raw
	}
	server := newResultServer(t, payloads)
	client, err := mcp.New(t.Context(), mcp.Config{Name: "res", URL: server.URL})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	tools, err := client.Tools(t.Context())
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools = %v, err = %v", tools, err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args, err := json.Marshal(map[string]string{"case": tc.name})
			if err != nil {
				t.Fatal(err)
			}
			result, runErr := tools[0].Run(t.Context(), tool.Call{Args: jsontext.Value(args)}, tool.Env{})
			assertToolResultCase(t, tc, result, runErr)
		})
	}
}

type resultRPCMessage struct {
	ID     jsontext.Value `json:"id"`
	Method string         `json:"method"`
	Params jsontext.Value `json:"params"`
}

func newResultServer(t *testing.T, payloads map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		var msg resultRPCMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		serveResultMethod(t, writer, msg, payloads)
	}))
	t.Cleanup(server.Close)
	return server
}

func serveResultMethod(t *testing.T, writer http.ResponseWriter, msg resultRPCMessage, payloads map[string]string) {
	t.Helper()
	switch msg.Method {
	case "initialize":
		writeHTTPJSON(t, writer, msg.ID, initResult)
	case "notifications/initialized":
		writer.WriteHeader(http.StatusAccepted)
	case "tools/list":
		writeHTTPJSON(t, writer, msg.ID, echoListResult)
	case "tools/call":
		var call struct {
			Arguments struct {
				Case string `json:"case"`
			} `json:"arguments"`
		}
		if err := json.Unmarshal(msg.Params, &call); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		writeHTTPJSON(t, writer, msg.ID, payloads[call.Arguments.Case])
	default:
		writer.WriteHeader(http.StatusBadRequest)
	}
}

func assertToolResultCase(t *testing.T, tc toolResultCase, result tool.Result, err error) {
	t.Helper()
	if tc.wantError {
		if err == nil {
			t.Fatalf("result = (%q, %v), want an error", result.Output, result.OK)
		}
		return
	}
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if result.OK != tc.wantOK || string(result.Output) != tc.wantOutput {
		t.Fatalf("result = (%q, %v), want (%q, %v)", result.Output, result.OK, tc.wantOutput, tc.wantOK)
	}
}

func newRewrittenToolServer(t *testing.T) (*httptest.Server, func() string) {
	t.Helper()
	var mu sync.Mutex
	var calledName string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		var msg struct {
			ID     jsontext.Value `json:"id"`
			Method string         `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.Unmarshal(body, &msg); err != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		switch msg.Method {
		case "initialize":
			writeHTTPJSON(t, writer, msg.ID, initResult)
		case "notifications/initialized":
			writer.WriteHeader(http.StatusAccepted)
		case "tools/list":
			writeHTTPJSON(t, writer, msg.ID, `{"tools":[{"name":"a:b","inputSchema":{"type":"object"}}]}`)
		case "tools/call":
			mu.Lock()
			calledName = msg.Params.Name
			mu.Unlock()
			writeHTTPJSON(t, writer, msg.ID, `{"content":[{"type":"text","text":"ok"}]}`)
		}
	}))
	t.Cleanup(server.Close)
	return server, func() string {
		mu.Lock()
		defer mu.Unlock()
		return calledName
	}
}

func assertRewrittenToolName(t *testing.T, fn tool.Tool) {
	t.Helper()
	safePattern := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,63}$`)
	if got := fn.Spec().Name; !safePattern.MatchString(got) || len(got) > 64 || got == "plug:srv__a:b" {
		t.Fatalf("spec name = %q, want rewritten provider-safe name", got)
	}
	if got := mcp.LocalToolName(fn); got != "a:b" {
		t.Fatalf("local name = %q, want a:b", got)
	}
}

func TestRewrittenToolKeepsOriginalCallName(t *testing.T) {
	t.Parallel()
	server, calledName := newRewrittenToolServer(t)
	client, err := mcp.New(t.Context(), mcp.Config{Name: "plug:srv", URL: server.URL})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Close() }()
	tools, err := client.Tools(t.Context())
	if err != nil || len(tools) != 1 {
		t.Fatalf("tools = %v, err = %v", tools, err)
	}
	assertRewrittenToolName(t, tools[0])
	result, err := tools[0].Run(t.Context(), tool.Call{Args: jsontext.Value(`{}`)}, tool.Env{})
	if err != nil || !result.OK || string(result.Output) != "ok" {
		t.Fatalf("run = (%q, %v, %v), want (ok, true, nil)", result.Output, result.OK, err)
	}
	if got := calledName(); got != "a:b" {
		t.Fatalf("tools/call params.name = %q, want a:b", got)
	}
}
