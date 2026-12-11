package daemon

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type fakeLSPState struct {
	writer    io.Writer
	openedURI string
	docText   string
	logPath   string
	echoMode  bool
}

func runFakeLSPServer() {
	reader := bufio.NewReader(os.Stdin)
	state := &fakeLSPState{
		writer:   os.Stdout,
		logPath:  os.Getenv("DALGONA_TEST_FAKE_LSP_LOG"),
		echoMode: os.Getenv("DALGONA_TEST_FAKE_LSP_ECHO") == "1",
	}
	state.logEvent(fmt.Sprintf("start:%d", os.Getpid()))
	for {
		frame, err := readLSPFrame(reader)
		if err != nil {
			return
		}
		var msg lspMessage
		if err = json.Unmarshal(frame, &msg); err != nil {
			continue
		}
		if !state.handle(msg) {
			return
		}
	}
}

func (f *fakeLSPState) logEvent(line string) {
	if f.logPath == "" {
		return
	}
	file, err := os.OpenFile(f.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(file, line)
	_ = file.Close()
}

func (f *fakeLSPState) send(payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(f.writer, "Content-Length: %d\r\n\r\n%s", len(raw), raw)
}

func (f *fakeLSPState) handle(msg lspMessage) bool {
	switch msg.Method {
	case "initialize":
		f.logEvent("initialize")
		f.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"capabilities": map[string]any{"hoverProvider": true}}})
	case "textDocument/didOpen":
		f.handleDidOpen(msg.Params)
	case "textDocument/didChange":
		f.handleDidChange(msg.Params)
	case "shutdown":
		f.logEvent("shutdown")
		f.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
	case "exit":
		f.logEvent("exit")
		return false
	default:
		f.handleQuery(msg)
	}
	return true
}

func (f *fakeLSPState) handleQuery(msg lspMessage) {
	switch msg.Method {
	case "textDocument/hover":
		hover := "func Helper() int"
		if f.echoMode {
			hover = fmt.Sprintf("pid=%d text=%s", os.Getpid(), strings.TrimSpace(f.docText))
		}
		f.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"contents": map[string]any{"kind": "markdown", "value": hover}}})
	case "textDocument/definition":
		f.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"uri": f.openedURI, "range": map[string]any{"start": map[string]int{"line": 0, "character": 5}}}})
	case "textDocument/references":
		f.send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": []map[string]any{{"uri": f.openedURI, "range": map[string]any{"start": map[string]int{"line": 1, "character": 2}}}}})
	case "textDocument/diagnostic":
		f.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"result": map[string]any{
				"kind": "full",
				"items": []map[string]any{
					{"range": map[string]any{"start": map[string]int{"line": 0, "character": 0}}, "message": "pull diag"},
				},
			},
		})
	}
}

func (f *fakeLSPState) handleDidOpen(params jsontext.Value) {
	var open struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
			Text    string `json:"text"`
		} `json:"textDocument"`
	}
	_ = json.Unmarshal(params, &open)
	f.openedURI = open.TextDocument.URI
	f.docText = open.TextDocument.Text
	f.logEvent(fmt.Sprintf("didOpen:%d:%s", open.TextDocument.Version, strings.TrimSpace(open.TextDocument.Text)))
	f.send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/publishDiagnostics",
		"params": map[string]any{
			"uri": f.openedURI,
			"diagnostics": []map[string]any{
				{"range": map[string]any{"start": map[string]int{"line": 2, "character": 4}}, "message": "unused variable"},
			},
		},
	})
}

func (f *fakeLSPState) handleDidChange(params jsontext.Value) {
	var change struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
		} `json:"textDocument"`
		ContentChanges []struct {
			Text string `json:"text"`
		} `json:"contentChanges"`
	}
	_ = json.Unmarshal(params, &change)
	f.openedURI = change.TextDocument.URI
	if len(change.ContentChanges) > 0 {
		f.docText = change.ContentChanges[len(change.ContentChanges)-1].Text
	}
	f.logEvent(fmt.Sprintf("didChange:%d:%s", change.TextDocument.Version, strings.TrimSpace(f.docText)))
}

type daemonSurfaceRig struct {
	t         *testing.T
	home      string
	cwd       string
	host      *agent.Host
	batteries *battery.Daemon
	native    *Native
	logBuf    *lockedBuffer
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newDaemonSurfaceRig(t *testing.T, configTOML string, plugins map[string]string) *daemonSurfaceRig {
	t.Helper()
	home, userHome, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if configTOML != "" {
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(configTOML), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if len(plugins) > 0 {
		pluginDir := filepath.Join(home, "plugins")
		if err := os.MkdirAll(pluginDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, src := range plugins {
			if err := os.WriteFile(filepath.Join(pluginDir, name), []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	cfg, err := config.LoadWithHome(config.ProductDalgona, home, cwd, config.Flags{})
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logBuf, nil))
	batteries := &battery.Daemon{}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product:   config.ProductDalgona,
		Config:    &cfg,
		Logger:    logger,
		Batteries: batteries.Load,
	})
	if err != nil {
		t.Fatalf("new host: %v", err)
	}
	t.Cleanup(func() { _ = closeHost() })
	native := NewNative(NativeOptions{
		Home:           home,
		Batteries:      batteries,
		Logger:         logger,
		LoopbackAuth:   true,
		HomeOverridden: true,
	})
	return &daemonSurfaceRig{t: t, home: home, cwd: cwd, host: host, batteries: batteries, native: native, logBuf: logBuf}
}

func (r *daemonSurfaceRig) connect() *rpc.Conn {
	r.t.Helper()
	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	options := rpcserver.ServeOptions{}
	r.native.Register(r.host, &options)
	go func() {
		defer close(done)
		_ = rpcserver.ServeWith(r.t.Context(), serverConn, r.host, options)
	}()
	peer := rpc.Dial(r.t.Context(), clientConn, quietClient{})
	r.t.Cleanup(func() {
		_ = peer.Close()
		_ = clientConn.Close()
		<-done
	})
	params := rpc.InitializeParams{
		ClientInfo:   rpc.ClientInfo{Name: "daemon-surface-test", Version: "1"},
		Capabilities: &rpc.InitializeCapabilities{DalgonaNative: &rpc.NativeCapability{Version: rpc.NativeVersion, Delivery: rpc.NativeDelivery}},
	}
	if err := peer.Initialize(r.t.Context(), params, &rpc.InitializeResult{}); err != nil {
		r.t.Fatalf("initialize: %v", err)
	}
	return peer
}

func TestLSPBridgeDisabledAbsentAndLiveReadOnlyOps(t *testing.T) {
	assertLSPUnavailable(t, "", false)
	absentConfig := "[lsp]\nenabled = true\n[lsp.servers.missing]\ncommand = \"nonexistent-dalgona-lsp-binary-xyz\"\nlanguages = [\"go\"]\n"
	assertLSPUnavailable(t, absentConfig, true)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	liveConfig := fmt.Sprintf("[lsp]\nenabled = true\n[lsp.servers.fakego]\ncommand = %q\nlanguages = [\"go\"]\n[lsp.servers.fakego.env]\nDALGONA_TEST_FAKE_LSP = \"1\"\n", exe)
	liveRig := newDaemonSurfaceRig(t, liveConfig, nil)
	if err := os.WriteFile(filepath.Join(liveRig.cwd, "main.go"), []byte("package main\nfunc Helper() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	assertLiveLSPOps(t, liveRig.connect(), liveRig.cwd)
}

func assertLSPUnavailable(t *testing.T, configTOML string, writeGoFile bool) {
	t.Helper()
	rig := newDaemonSurfaceRig(t, configTOML, nil)
	if writeGoFile {
		if err := os.WriteFile(filepath.Join(rig.cwd, "main.go"), []byte("package main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	peer := rig.connect()
	var res rpc.LSPQueryResult
	if err := peer.Call(t.Context(), rpc.MethodLSPQuery, rpc.LSPQueryParams{Cwd: rig.cwd, Op: "hover", Path: "main.go", Line: 1, Col: 1}, &res); err != nil {
		t.Fatalf("lsp/query: %v", err)
	}
	if res.Available {
		t.Fatalf("lsp/query = %+v, want available=false", res)
	}
}

func assertLiveLSPOps(t *testing.T, peer *rpc.Conn, cwd string) {
	t.Helper()
	hover := mustQueryLSP(t, peer, rpc.LSPQueryParams{Cwd: cwd, Op: "hover", Path: "main.go", Line: 2, Col: 6})
	if !hover.Available || hover.Hover != "func Helper() int" {
		t.Fatalf("hover = %+v, want func Helper() int", hover)
	}
	def := mustQueryLSP(t, peer, rpc.LSPQueryParams{Cwd: cwd, Op: "definition", Path: "main.go", Line: 2, Col: 6})
	if !def.Available || len(def.Locations) != 1 || def.Locations[0].Path != "main.go" || def.Locations[0].Line != 1 {
		t.Fatalf("definition = %+v", def)
	}
	assertLiveLSPRefsAndDiag(t, peer, cwd)
}

func assertLiveLSPRefsAndDiag(t *testing.T, peer *rpc.Conn, cwd string) {
	t.Helper()
	refs := mustQueryLSP(t, peer, rpc.LSPQueryParams{Cwd: cwd, Op: "references", Path: "main.go", Line: 2, Col: 6})
	if !refs.Available || len(refs.Locations) != 1 || refs.Locations[0].Line != 2 {
		t.Fatalf("references = %+v", refs)
	}
	diag := mustQueryLSP(t, peer, rpc.LSPQueryParams{Cwd: cwd, Op: "diagnostics", Path: "main.go"})
	if !diag.Available || len(diag.Diagnostics) < 2 {
		t.Fatalf("diagnostics = %+v, want pull + published diagnostics", diag)
	}
}

func mustQueryLSP(t *testing.T, peer *rpc.Conn, params rpc.LSPQueryParams) rpc.LSPQueryResult {
	t.Helper()
	var res rpc.LSPQueryResult
	if err := peer.Call(t.Context(), rpc.MethodLSPQuery, params, &res); err != nil {
		t.Fatalf("lsp/query %s: %v", params.Op, err)
	}
	return res
}

func TestDaemonTopologyMergesOrchestrateSnapshot(t *testing.T) {
	rig := newDaemonSurfaceRig(t, "", nil)
	peer := rig.connect()
	threadID := mustStartDaemonThread(t, peer, rig.cwd)
	rig.native.RecordTopology(threadID, orchestrate.TopologySnapshot{
		Recipe: "swarm",
		Nodes: []orchestrate.TopologyNode{
			{ID: "lane-a", Label: "lane-a", Role: "worker", State: "running", Needs: []string{threadID}},
			{ID: "lane-b", Label: "lane-b", Role: "verifier", State: "done", Needs: []string{"lane-a"}},
		},
		Edges: []orchestrate.TopologyEdge{
			{From: threadID, To: "lane-a", Kind: "needs"},
			{From: "lane-a", To: "lane-b", Kind: "needs"},
		},
	})
	topo := mustReadTopology(t, peer, threadID)
	if topo.Recipe != "swarm" || topo.ActiveCount != 1 || topo.DoneCount != 1 || len(topo.Nodes) != 3 {
		t.Fatalf("merged daemon topology = %+v", topo)
	}
	rig.native.ClearTopology(threadID)
	plain := mustReadTopology(t, peer, threadID)
	if plain.Recipe != "" || len(plain.Nodes) != 1 {
		t.Fatalf("cleared topology = %+v, want root only", plain)
	}
}

func mustStartDaemonThread(t *testing.T, peer *rpc.Conn, cwd string) string {
	t.Helper()
	var started rpc.ThreadStartResponse
	if err := peer.Call(t.Context(), "thread/start", rpc.ThreadStartParams{Cwd: cwd, Model: "openai/gpt-test"}, &started); err != nil {
		t.Fatalf("thread/start: %v", err)
	}
	return started.Thread.ID
}

func mustReadTopology(t *testing.T, peer *rpc.Conn, threadID string) rpc.TopologyReadResult {
	t.Helper()
	var topo rpc.TopologyReadResult
	if err := peer.Call(t.Context(), rpc.MethodTopologyRead, rpc.TopologyReadParams{ThreadID: threadID}, &topo); err != nil {
		t.Fatalf("topology/read: %v", err)
	}
	return topo
}

func TestDaemonPluginCommandsRunAndSessionStart(t *testing.T) {
	pluginSrc := `
def on_start(ctx, ev):
    ctx.log("plugin_started:" + ev["thread"])

def run_greet(ctx, args):
    return {"hello": args}

on("session_start", on_start)
command("greet", "Return a greeting payload.", run_greet)
`
	rig := newDaemonSurfaceRig(t, "", map[string]string{"wired.star": pluginSrc})
	peer := rig.connect()

	var cmds struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"commands"`
	}
	if err := peer.Call(t.Context(), methodPluginCommands, map[string]any{}, &cmds); err != nil {
		t.Fatalf("plugin/commands: %v", err)
	}
	if len(cmds.Commands) != 1 || cmds.Commands[0].Name != "greet" {
		t.Fatalf("plugin/commands = %+v, want greet", cmds)
	}

	var started rpc.ThreadStartResponse
	if err := peer.Call(t.Context(), "thread/start", rpc.ThreadStartParams{Cwd: rig.cwd, Model: "openai/gpt-test"}, &started); err != nil {
		t.Fatalf("thread/start: %v", err)
	}
	if !strings.Contains(rig.logBuf.String(), "plugin_started:"+started.Thread.ID) {
		t.Fatalf("session_start hook did not run; logs:\n%s", rig.logBuf.String())
	}

	var ran struct {
		Status string         `json:"status"`
		Value  jsontext.Value `json:"value"`
	}
	if err := peer.Call(t.Context(), methodPluginRun, map[string]any{
		"threadId": started.Thread.ID,
		"name":     "greet",
		"args":     "world",
	}, &ran); err != nil {
		t.Fatalf("plugin/run: %v", err)
	}
	if ran.Status != "completed" || !strings.Contains(string(ran.Value), `"world"`) {
		t.Fatalf("plugin/run = status:%q value:%s", ran.Status, ran.Value)
	}
}

func TestDaemonMCPHealthToggleAndReconnect(t *testing.T) {
	var initHits atomic.Int32
	mcpServer := newFakeMCPHTTPServer(t, &initHits)
	rig := newDaemonSurfaceRig(t, "", nil)
	peer := rig.connect()
	registerHTTPMCPServer(t, peer, "localhttp", mcpServer.URL)

	health := mustMCPHealth(t, peer, "localhttp", true)
	if len(health.Servers) != 1 || !health.Servers[0].Enabled || !health.Servers[0].Healthy {
		t.Fatalf("mcp/health probe = %+v, want enabled & healthy", health)
	}
	assertMCPToggleCycle(t, peer, "localhttp")
	assertMCPReconnectCycle(t, peer, "localhttp", &initHits)
}

type daemonMCPHealthView struct {
	Version string `json:"version"`
	Servers []struct {
		Name          string `json:"name"`
		Enabled       bool   `json:"enabled"`
		Healthy       bool   `json:"healthy"`
		RuntimeStatus string `json:"runtimeStatus"`
	} `json:"servers"`
}

func newFakeMCPHTTPServer(t *testing.T, initHits *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			ID     jsontext.Value `json:"id"`
			Method string         `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		writeFakeMCPReply(w, req.Method, string(req.ID), initHits)
	}))
	t.Cleanup(server.Close)
	return server
}

func writeFakeMCPReply(w http.ResponseWriter, method, id string, initHits *atomic.Int32) {
	switch method {
	case "initialize":
		initHits.Add(1)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{"protocolVersion":"2025-11-25","capabilities":{}}}`))
	case "tools/list":
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{"tools":[]}}`))
	case "ping":
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{}}`))
	default:
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"error":{"code":-32601,"message":"Method not found"}}`))
	}
}

func registerHTTPMCPServer(t *testing.T, peer *rpc.Conn, name, url string) {
	t.Helper()
	var inv rpc.MCPConfigInventory
	if err := peer.Call(t.Context(), rpc.MethodMCPConfigRead, map[string]any{}, &inv); err != nil {
		t.Fatalf("mcp/config/read: %v", err)
	}
	if err := peer.Call(t.Context(), rpc.MethodMCPConfigWrite, rpc.MCPConfigWriteParams{
		ExpectedVersion: inv.Version,
		OperationID:     rpc.NewOperationID(),
		Edits: []rpc.MCPEdit{{
			Name:   name,
			Action: "put",
			Config: &rpc.MCPConfig{Kind: rpc.MCPKindHTTP, URL: url},
		}},
	}, &rpc.MCPConfigWriteResult{}); err != nil {
		t.Fatalf("mcp/config/write: %v", err)
	}
}

func mustMCPHealth(t *testing.T, peer *rpc.Conn, name string, probe bool) daemonMCPHealthView {
	t.Helper()
	var health daemonMCPHealthView
	if err := peer.Call(t.Context(), methodMCPHealth, map[string]any{"name": name, "probe": probe}, &health); err != nil {
		t.Fatalf("mcp/health: %v", err)
	}
	return health
}

func assertMCPToggleCycle(t *testing.T, peer *rpc.Conn, name string) {
	t.Helper()
	var toggled struct {
		Enabled       bool   `json:"enabled"`
		RuntimeStatus string `json:"runtimeStatus"`
	}
	if err := peer.Call(t.Context(), methodMCPToggle, map[string]any{"name": name, "enabled": false}, &toggled); err != nil {
		t.Fatalf("mcp/toggle disable: %v", err)
	}
	if toggled.Enabled || toggled.RuntimeStatus != "disabled" {
		t.Fatalf("disabled toggle = %+v", toggled)
	}
	health := mustMCPHealth(t, peer, name, false)
	if len(health.Servers) != 1 || health.Servers[0].Enabled || health.Servers[0].RuntimeStatus != "disabled" {
		t.Fatalf("disabled health = %+v", health)
	}
	if err := peer.Call(t.Context(), methodMCPToggle, map[string]any{"name": name, "enabled": true}, &toggled); err != nil {
		t.Fatalf("mcp/toggle enable: %v", err)
	}
	if !toggled.Enabled {
		t.Fatalf("reenabled toggle = %+v", toggled)
	}
}

func assertMCPReconnectCycle(t *testing.T, peer *rpc.Conn, name string, initHits *atomic.Int32) {
	t.Helper()
	beforeHits := initHits.Load()
	var reconnected struct {
		Reconnected []string `json:"reconnected"`
	}
	if err := peer.Call(t.Context(), methodMCPReconnect, map[string]any{"name": name}, &reconnected); err != nil {
		t.Fatalf("mcp/reconnect: %v", err)
	}
	if len(reconnected.Reconnected) != 1 || reconnected.Reconnected[0] != name {
		t.Fatalf("reconnected = %+v", reconnected)
	}
	health := mustMCPHealth(t, peer, name, true)
	if initHits.Load() <= beforeHits || !health.Servers[0].Healthy {
		t.Fatalf("reconnect hits=%d (before=%d) health=%+v", initHits.Load(), beforeHits, health)
	}
}

func TestDaemonBugBundleTier1LocalAndTier2Gate(t *testing.T) {
	rig := newDaemonSurfaceRig(t, "", nil)
	peer := rig.connect()

	var local rpc.BugBundleResult
	if err := peer.Call(t.Context(), rpc.MethodBugBundle, rpc.BugBundleParams{
		Note:   "secret sk-proj-abc1234567890XYZ987654321 from dev@example.com",
		Submit: false,
	}, &local); err != nil {
		t.Fatalf("bug/bundle local: %v", err)
	}
	if local.IssueURL != "" || local.BundlePath == "" || local.RedactedCount < 2 {
		t.Fatalf("local bug/bundle = %+v", local)
	}
	raw, err := os.ReadFile(local.BundlePath)
	if err != nil {
		t.Fatalf("read bundle: %v", err)
	}
	if strings.Contains(string(raw), "sk-proj-abc1234567890XYZ987654321") || strings.Contains(string(raw), "dev@example.com") {
		t.Fatalf("bundle leaked secret or PII:\n%s", raw)
	}

	err = peer.Call(t.Context(), rpc.MethodBugBundle, rpc.BugBundleParams{
		Note:   "submit attempt without consent",
		Submit: true,
	}, &rpc.BugBundleResult{})
	if err == nil {
		t.Fatal("submit=true succeeded on overridden home without consent, want failure")
	}
}

func TestLSPBridgeRejectsSymlinkEscapeOutsideWorkspace(t *testing.T) {
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.go")
	if err := os.WriteFile(outsideFile, []byte("package secret\nconst Token = \"leaked\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	liveConfig := fmt.Sprintf("[lsp]\nenabled = true\n[lsp.servers.fakego]\ncommand = %q\nlanguages = [\"go\"]\n[lsp.servers.fakego.env]\nDALGONA_TEST_FAKE_LSP = \"1\"\n", exe)
	rig := newDaemonSurfaceRig(t, liveConfig, nil)
	if err = os.Symlink(outsideFile, filepath.Join(rig.cwd, "escape.go")); err != nil {
		t.Fatal(err)
	}
	peer := rig.connect()

	var res rpc.LSPQueryResult
	err = peer.Call(t.Context(), rpc.MethodLSPQuery, rpc.LSPQueryParams{
		Cwd:  rig.cwd,
		Op:   "hover",
		Path: "escape.go",
		Line: 1,
		Col:  1,
	}, &res)
	if err == nil || !strings.Contains(err.Error(), "escapes workspace root") {
		t.Fatalf("symlink escape lsp/query: res=%+v err=%v, want workspace root escape refusal", res, err)
	}
}
