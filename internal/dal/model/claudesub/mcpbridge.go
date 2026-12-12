package claudesub

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/dal/model"
)

const (
	mcpServerName       = "dalgona"
	mcpToolPrefix       = "mcp__" + mcpServerName + "__"
	mcpProtocolVersion  = "2025-03-26"
	mcpMaxRequestBytes  = 4 << 20
	mcpReadHeaderTimout = 10 * time.Second
)

type mcpBridge struct {
	url        string
	nonce      string
	callPrefix string
	configPath string
	configDir  string
	server     *http.Server
	tools      []model.Tool
	freeform   map[string]bool
	inBand     func(context.Context, model.ToolCall) (model.ToolResult, error)
	idleMu     sync.Mutex
	onPause    func()
	onResume   func()
	onResolved func(model.ToolCall)
	callSeq    atomic.Uint64
	callCtx    context.Context
	closeOnce  sync.Once
}

func startMCPBridge(
	ctx context.Context,
	tools []model.Tool,
	inBand func(context.Context, model.ToolCall) (model.ToolResult, error),
	onResolved func(model.ToolCall),
) (*mcpBridge, error) {
	nonce, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	callPrefix, err := randomHex(8)
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("claudesub: listen mcp bridge: %w", err)
	}
	bridge := &mcpBridge{
		url:        "http://" + listener.Addr().String() + "/mcp",
		nonce:      nonce,
		callPrefix: callPrefix,
		tools:      tools,
		freeform:   model.FreeformToolNames(tools),
		inBand:     inBand,
		onResolved: onResolved,
		callCtx:    ctx,
	}
	if err := bridge.writeConfigFile(); err != nil {
		_ = listener.Close()
		return nil, err
	}
	bridge.server = &http.Server{
		Handler:           bridge,
		ReadHeaderTimeout: mcpReadHeaderTimout,
	}
	go func() { _ = bridge.server.Serve(listener) }()
	return bridge, nil
}

func (b *mcpBridge) setIdleControl(pause, resume func()) {
	b.idleMu.Lock()
	b.onPause = pause
	b.onResume = resume
	b.idleMu.Unlock()
}

func (b *mcpBridge) pauseIdle() {
	b.idleMu.Lock()
	fn := b.onPause
	b.idleMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (b *mcpBridge) resumeIdle() {
	b.idleMu.Lock()
	fn := b.onResume
	b.idleMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (b *mcpBridge) writeConfigFile() error {
	dir, err := os.MkdirTemp("", "dalgona-claudesub-mcp-*")
	if err != nil {
		return fmt.Errorf("claudesub: mcp temp dir: %w", err)
	}
	if chmodErr := os.Chmod(dir, 0o700); chmodErr != nil { //nolint:gosec // G302: MCP config temp dir requires 0700 directory permissions
		_ = os.RemoveAll(dir)
		return fmt.Errorf("claudesub: chmod mcp dir: %w", chmodErr)
	}
	payload, err := encodeMCPConfig(b.url, b.nonce)
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	path := filepath.Join(dir, "mcp.json")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return fmt.Errorf("claudesub: write mcp config: %w", err)
	}
	b.configDir = dir
	b.configPath = path
	return nil
}

func encodeMCPConfig(endpoint, nonce string) ([]byte, error) {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.Key("mcpServers")
	enc.BeginObject()
	enc.Key(mcpServerName)
	enc.BeginObject()
	enc.StringKey("type", "http")
	enc.StringKey("url", endpoint)
	enc.Key("headers")
	enc.BeginObject()
	enc.StringKey("Authorization", "Bearer "+nonce)
	enc.EndObject()
	enc.EndObject()
	enc.EndObject()
	enc.EndObject()
	if err := enc.Err(); err != nil {
		return nil, fmt.Errorf("claudesub: encode mcp config: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (b *mcpBridge) Close() {
	b.closeOnce.Do(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if b.server != nil {
			_ = b.server.Shutdown(shutdownCtx)
		}
		if b.configDir != "" {
			_ = os.RemoveAll(b.configDir)
		}
	})
}

func (b *mcpBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if status := b.authorize(r); status != 0 {
		writeJSONError(w, status, http.StatusText(status))
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxRequestBytes+1))
	if err != nil || len(body) > mcpMaxRequestBytes {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	b.handleRPC(w, r.Context(), body)
}

func (b *mcpBridge) authorize(r *http.Request) int {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	nonceHeader := strings.TrimSpace(r.Header.Get("X-Dalgona-Nonce"))
	if auth == "" && nonceHeader == "" {
		return http.StatusUnauthorized
	}
	if auth != "" {
		scheme, token, ok := strings.Cut(auth, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
			return http.StatusForbidden
		}
		if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), []byte(b.nonce)) != 1 {
			return http.StatusForbidden
		}
		return 0
	}
	if subtle.ConstantTimeCompare([]byte(nonceHeader), []byte(b.nonce)) != 1 {
		return http.StatusForbidden
	}
	return 0
}

type rpcRequest struct {
	JSONRPC string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id"`
	Method  string         `json:"method"`
	Params  jsontext.Value `json:"params"`
}

func (b *mcpBridge) handleRPC(w http.ResponseWriter, reqCtx context.Context, body []byte) {
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		writeRPCError(w, req.ID, -32600, "invalid JSON-RPC 2.0 request")
		return
	}
	if len(bytes.TrimSpace(req.ID)) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	result, rpcErr := b.dispatchMethod(reqCtx, req.Method, req.Params)
	if rpcErr != nil {
		writeRPCError(w, req.ID, rpcErr.code, rpcErr.message)
		return
	}
	writeRPCResult(w, req.ID, result)
}

type rpcErr struct {
	code    int
	message string
}

func (b *mcpBridge) dispatchMethod(ctx context.Context, method string, params jsontext.Value) (jsontext.Value, *rpcErr) {
	switch method {
	case "initialize":
		return encodeInitializeResult(params), nil
	case "ping":
		return jsontext.Value(`{}`), nil
	case "tools/list":
		res, err := encodeToolsList(b.tools)
		if err != nil {
			return nil, &rpcErr{code: -32603, message: err.Error()}
		}
		return res, nil
	case "tools/call":
		res, err := b.callTool(ctx, params)
		if err != nil {
			return nil, err
		}
		return res, nil
	default:
		return nil, &rpcErr{code: -32601, message: "method not found: " + method}
	}
}

func encodeInitializeResult(params jsontext.Value) jsontext.Value {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := cmp.Or(p.ProtocolVersion, mcpProtocolVersion)
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.StringKey("protocolVersion", version)
	enc.Key("capabilities")
	enc.BeginObject()
	enc.Key("tools")
	enc.BeginObject()
	enc.EndObject()
	enc.EndObject()
	enc.Key("serverInfo")
	enc.BeginObject()
	enc.StringKey("name", mcpServerName)
	enc.StringKey("version", "1.0.0")
	enc.EndObject()
	enc.EndObject()
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func encodeToolsList(tools []model.Tool) (jsontext.Value, error) {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.Key("tools")
	enc.BeginArray()
	for _, tool := range tools {
		enc.BeginObject()
		enc.StringKey("name", tool.Name)
		if tool.Description != "" {
			enc.StringKey("description", tool.Description)
		}
		enc.Key("inputSchema")
		if tool.Freeform {
			enc.FreeformSchema()
		} else {
			schema := tool.JSONSchema()
			if len(schema) == 0 {
				schema = jsontext.Value(`{"type":"object","properties":{}}`)
			}
			enc.Value(schema)
		}
		enc.EndObject()
	}
	enc.EndArray()
	enc.EndObject()
	if err := enc.Err(); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (b *mcpBridge) callTool(reqCtx context.Context, params jsontext.Value) (jsontext.Value, *rpcErr) {
	var p struct {
		Name      string         `json:"name"`
		Arguments jsontext.Value `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.Name) == "" {
		return nil, &rpcErr{code: -32602, message: "invalid tools/call params"}
	}
	name := strings.TrimPrefix(p.Name, mcpToolPrefix)
	if b.inBand == nil {
		return encodeMCPToolResult("in-band tool execution is unavailable", true), nil
	}
	call, err := b.buildToolCall(name, p.Arguments)
	if err != nil {
		return encodeMCPToolResult(err.Error(), true), nil
	}
	b.pauseIdle()
	defer b.resumeIdle()
	mergedCtx, cancel := mergeCancel(reqCtx, b.callCtx)
	defer cancel()
	result, err := b.inBand(mergedCtx, call)
	if err != nil {
		return encodeMCPToolResult(err.Error(), true), nil
	}
	call.Resolved = true
	if b.onResolved != nil {
		b.onResolved(call)
	}
	return encodeMCPToolResult(model.ToolResultText(result.Output), result.IsError), nil
}

func (b *mcpBridge) buildToolCall(name string, rawArgs jsontext.Value) (model.ToolCall, error) {
	args := rawArgs
	if len(bytes.TrimSpace(args)) == 0 {
		args = jsontext.Value(`{}`)
	}
	prefix := b.callPrefix
	if prefix == "" {
		var err error
		prefix, err = randomHex(8)
		if err != nil {
			return model.ToolCall{}, err
		}
	}
	call := model.ToolCall{
		ID:   "claudesub-" + prefix + "-" + strconv.FormatUint(b.callSeq.Add(1), 10),
		Name: name,
		Args: args,
	}
	if b.freeform[name] {
		input, err := model.DecodeFreeformInput(args)
		if err != nil {
			return model.ToolCall{}, err
		}
		call.Args = input
		call.Freeform = true
	}
	return call, nil
}

func encodeMCPToolResult(text string, isError bool) jsontext.Value {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.Key("content")
	enc.BeginArray()
	enc.BeginObject()
	enc.StringKey("type", "text")
	enc.StringKey("text", text)
	enc.EndObject()
	enc.EndArray()
	enc.BoolKey("isError", isError)
	enc.EndObject()
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func writeRPCResult(w http.ResponseWriter, id, result jsontext.Value) {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.StringKey("jsonrpc", "2.0")
	enc.ValueKey("id", id)
	enc.ValueKey("result", result)
	enc.EndObject()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(buf.Bytes())
}

func writeRPCError(w http.ResponseWriter, id jsontext.Value, code int, message string) {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.StringKey("jsonrpc", "2.0")
	if len(bytes.TrimSpace(id)) == 0 {
		enc.Key("id")
		enc.Null()
	} else {
		enc.ValueKey("id", id)
	}
	enc.Key("error")
	enc.BeginObject()
	enc.IntKey("code", code)
	enc.StringKey("message", message)
	enc.EndObject()
	enc.EndObject()
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(buf.Bytes())
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	var buf bytes.Buffer
	enc := model.NewJSONEncoder(&buf)
	enc.BeginObject()
	enc.StringKey("error", msg)
	enc.EndObject()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func mergeCancel(reqCtx, parentCtx context.Context) (context.Context, context.CancelFunc) {
	merged, cancel := context.WithCancel(reqCtx)
	stop := context.AfterFunc(parentCtx, cancel)
	return merged, func() {
		stop()
		cancel()
	}
}

func randomHex(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("claudesub: random bytes: %w", err)
	}
	return hex.EncodeToString(raw), nil
}
