package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/testdir"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
)

func writeLSPTestMessage(w io.Writer, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(raw), raw)
	return err
}

func startPipeLSPSession(t *testing.T, handler func(lspMessage, io.Writer)) *lspSession {
	t.Helper()
	srvR, cliW := io.Pipe()
	cliR, srvW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = srvW.Close() }()
		reader := bufio.NewReader(srvR)
		for {
			frame, err := readLSPFrame(reader)
			if err != nil {
				return
			}
			var msg lspMessage
			if err = json.Unmarshal(frame, &msg); err != nil {
				continue
			}
			handler(msg, srvW)
		}
	}()
	sess := newLSPSession(nil, cliW, cliR)
	sess.diagWait = 120 * time.Millisecond
	t.Cleanup(func() {
		sess.close()
		_ = srvR.Close()
		<-done
	})
	return sess
}

func TestLSPQueryDiagnosticsWaitsForPushAfterMethodNotFound(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testLSPDiagnosticsPush)
}

func testLSPDiagnosticsPush(t *testing.T) {
	targetURI := "file:///workspace/main.go"
	otherURI := "file:///workspace/other.go"
	sess := startPipeLSPSession(t, func(msg lspMessage, w io.Writer) {
		if msg.Method != "textDocument/diagnostic" {
			return
		}
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": lspMethodNotFoundErr, "message": "method not found"},
		})
		synctest.Wait()
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri": otherURI,
				"diagnostics": []map[string]any{
					{"range": map[string]any{"start": map[string]int{"line": 0, "character": 0}}, "message": "other error"},
				},
			},
		})
		synctest.Wait()
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri": targetURI,
				"diagnostics": []map[string]any{
					{"range": map[string]any{"start": map[string]int{"line": 4, "character": 1}}, "message": "undefined: foo"},
				},
			},
		})
	})

	res, err := sess.queryDiagnostics(t.Context(), targetURI)
	if err != nil {
		t.Fatalf("queryDiagnostics: %v", err)
	}
	if !res.Available {
		t.Fatalf("Available = false, want true")
	}
	if want := []string{"5:2 undefined: foo"}; !slices.Equal(res.Diagnostics, want) {
		t.Fatalf("Diagnostics = %v, want %v", res.Diagnostics, want)
	}
}

func TestLSPQueryDiagnosticsEmptyPushRemainsAvailable(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testLSPEmptyDiagnosticsPush)
}

func testLSPEmptyDiagnosticsPush(t *testing.T) {
	targetURI := "file:///workspace/clean.go"
	var pushed atomic.Bool
	sess := startPipeLSPSession(t, func(msg lspMessage, w io.Writer) {
		if msg.Method != "textDocument/diagnostic" {
			return
		}
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": lspMethodNotFoundErr, "message": "method not found"},
		})
		synctest.Wait()
		pushed.Store(true)
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri":         targetURI,
				"diagnostics": []map[string]any{},
			},
		})
	})

	res, err := sess.queryDiagnostics(t.Context(), targetURI)
	if err != nil {
		t.Fatalf("queryDiagnostics: %v", err)
	}
	if !pushed.Load() {
		t.Fatal("queryDiagnostics returned before publishDiagnostics arrived")
	}
	if !res.Available || len(res.Diagnostics) != 0 {
		t.Fatalf("result = %+v, want Available=true and empty Diagnostics", res)
	}
}

func TestLSPQueryDiagnosticsReturnsUnavailableOnPushTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testLSPDiagnosticsPushTimeout)
}

func testLSPDiagnosticsPushTimeout(t *testing.T) {
	targetURI := "file:///workspace/silent.go"
	otherURI := "file:///workspace/other.go"
	sess := startPipeLSPSession(t, func(msg lspMessage, w io.Writer) {
		if msg.Method != "textDocument/diagnostic" {
			return
		}
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": lspMethodNotFoundErr, "message": "method not found"},
		})
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"method":  "textDocument/publishDiagnostics",
			"params": map[string]any{
				"uri": otherURI,
				"diagnostics": []map[string]any{
					{"range": map[string]any{"start": map[string]int{"line": 0, "character": 0}}, "message": "unrelated"},
				},
			},
		})
	})

	res, err := sess.queryDiagnostics(t.Context(), targetURI)
	if err != nil {
		t.Fatalf("queryDiagnostics: %v", err)
	}
	if res.Available {
		t.Fatalf("Available = true on timeout, want false (result=%+v)", res)
	}
}

func TestLSPHandlesServerRequestsWithCollidingIDs(t *testing.T) {
	t.Parallel()
	t.Run("awaits_replies_for_colliding_server_requests", testLSPCollidingServerRequestsAwaited)
	t.Run("nonblocking_blast_with_colliding_id", testLSPCollidingServerRequestBlast)
}

func testLSPCollidingServerRequestsAwaited(t *testing.T) {
	t.Parallel()
	srvR, cliW := io.Pipe()
	cliR, srvW := io.Pipe()
	serverErr := make(chan error, 1)
	go func() {
		defer func() { _ = srvW.Close() }()
		serverErr <- runCollidingLSPTestServer(bufio.NewReader(srvR), srvW)
	}()
	sess := newLSPSession(nil, cliW, cliR)
	t.Cleanup(func() {
		sess.close()
		_ = srvR.Close()
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	res, err := sess.queryHover(ctx, "file:///workspace/main.go", map[string]int{"line": 0, "character": 0})
	if err != nil {
		t.Fatalf("queryHover: %v", err)
	}
	if !res.Available || res.Hover != "func Collide()" {
		t.Fatalf("hover = %+v, want func Collide()", res)
	}
	if err = <-serverErr; err != nil {
		t.Fatalf("server validation: %v", err)
	}
}

func testLSPCollidingServerRequestBlast(t *testing.T) {
	t.Parallel()
	sess := startPipeLSPSession(t, func(msg lspMessage, w io.Writer) {
		if msg.Method != "textDocument/hover" {
			return
		}
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"method":  "window/workDoneProgress/create",
			"params":  map[string]any{"token": "tok-blast"},
		})
		_ = writeLSPTestMessage(w, map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"result":  map[string]any{"contents": "func Blast()"},
		})
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	res, err := sess.queryHover(ctx, "file:///workspace/main.go", map[string]int{"line": 0, "character": 0})
	if err != nil {
		t.Fatalf("queryHover: %v", err)
	}
	if !res.Available || res.Hover != "func Blast()" {
		t.Fatalf("hover = %+v, want func Blast()", res)
	}
}

func runCollidingLSPTestServer(r *bufio.Reader, w io.Writer) error {
	frame, err := readLSPFrame(r)
	if err != nil {
		return fmt.Errorf("read hover request: %w", err)
	}
	var req lspMessage
	if err = json.Unmarshal(frame, &req); err != nil {
		return err
	}
	checks := []struct {
		payload map[string]any
		verify  func(lspMessage) error
	}{
		{
			payload: map[string]any{"jsonrpc": "2.0", "id": req.ID, "method": "window/workDoneProgress/create", "params": map[string]any{"token": "tok-1"}},
			verify:  expectNullLSPResult,
		},
		{
			payload: map[string]any{"jsonrpc": "2.0", "id": 2, "method": "client/registerCapability", "params": map[string]any{"registrations": []any{}}},
			verify:  expectNullLSPResult,
		},
		{
			payload: map[string]any{"jsonrpc": "2.0", "id": "cfg-1", "method": "workspace/configuration", "params": map[string]any{"items": []map[string]string{{"section": "gopls"}, {"section": "fmt"}}}},
			verify:  expectTwoNullConfigResult,
		},
		{
			payload: map[string]any{"jsonrpc": "2.0", "id": 99, "method": "custom/unsupported", "params": map[string]any{}},
			verify:  expectMethodNotFoundLSP,
		},
	}
	for _, check := range checks {
		if err = writeLSPTestMessage(w, check.payload); err != nil {
			return err
		}
		replyFrame, readErr := readLSPFrame(r)
		if readErr != nil {
			return fmt.Errorf("read client reply for %v: %w", check.payload["method"], readErr)
		}
		var reply lspMessage
		if err = json.Unmarshal(replyFrame, &reply); err != nil {
			return err
		}
		if err = check.verify(reply); err != nil {
			return fmt.Errorf("%v: %w", check.payload["method"], err)
		}
	}
	return writeLSPTestMessage(w, map[string]any{
		"jsonrpc": "2.0",
		"id":      req.ID,
		"result":  map[string]any{"contents": "func Collide()"},
	})
}

func expectNullLSPResult(reply lspMessage) error {
	if reply.Error != nil {
		return fmt.Errorf("unexpected error: %w", reply.Error)
	}
	if !bytes.Equal(bytes.TrimSpace(reply.Result), []byte("null")) {
		return fmt.Errorf("reply result = %s, want null", reply.Result)
	}
	return nil
}

func expectTwoNullConfigResult(reply lspMessage) error {
	if reply.Error != nil {
		return fmt.Errorf("unexpected error: %w", reply.Error)
	}
	var items []any
	if err := json.Unmarshal(reply.Result, &items); err != nil {
		return fmt.Errorf("decode config reply %s: %w", reply.Result, err)
	}
	if len(items) != 2 || items[0] != nil || items[1] != nil {
		return fmt.Errorf("config items = %#v, want [nil nil]", items)
	}
	return nil
}

func expectMethodNotFoundLSP(reply lspMessage) error {
	if reply.Error == nil {
		return fmt.Errorf("reply result = %s without error, want -32601", reply.Result)
	}
	if reply.Error.Code != lspMethodNotFoundErr {
		return fmt.Errorf("reply error = %w, want -32601", reply.Error)
	}
	return nil
}

func newFakeLSPPoolRig(t *testing.T, logPath string) (*daemonSurfaceRig, func() error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfgTOML := fmt.Sprintf("[lsp]\nenabled = true\n[lsp.servers.fakego]\ncommand = %q\nlanguages = [\"go\"]\n[lsp.servers.fakego.env]\nDALGONA_TEST_FAKE_LSP = \"1\"\nDALGONA_TEST_FAKE_LSP_ECHO = \"1\"\nDALGONA_TEST_FAKE_LSP_LOG = %q\n", exe, logPath)
	home, userHome, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	if err = os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfgTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithHome(config.ProductDalgona, home, cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	batteries := &battery.Daemon{}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product:   config.ProductDalgona,
		Config:    &cfg,
		Logger:    slog.New(slog.DiscardHandler),
		Batteries: batteries.Load,
	})
	if err != nil {
		t.Fatal(err)
	}
	native := NewNative(NativeOptions{Home: home, Batteries: batteries, Logger: slog.New(slog.DiscardHandler), LoopbackAuth: true, HomeOverridden: true})
	return &daemonSurfaceRig{t: t, home: home, cwd: cwd, host: host, batteries: batteries, native: native}, closeHost
}

func TestLSPPoolReusesWarmSessionAndSyncsDidChange(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "lsp.log")
	rig, closeHost := newFakeLSPPoolRig(t, logPath)
	mainPath := filepath.Join(rig.cwd, "main.go")
	writeFileStrict(t, mainPath, "package main // v1\n")
	peer := rig.connect()

	first := mustQueryLSP(t, peer, rpc.LSPQueryParams{Cwd: rig.cwd, Op: "hover", Path: "main.go", Line: 1, Col: 1})
	second := mustQueryLSP(t, peer, rpc.LSPQueryParams{Cwd: rig.cwd, Op: "hover", Path: "main.go", Line: 1, Col: 1})
	assertWarmHoverReused(t, first, second, "v1")

	writeFileStrict(t, mainPath, "package main // v2\n")
	third := mustQueryLSP(t, peer, rpc.LSPQueryParams{Cwd: rig.cwd, Op: "hover", Path: "main.go", Line: 1, Col: 1})
	assertDidChangeHover(t, first, third, "v2")

	if err := closeHost(); err != nil {
		t.Fatalf("closeHost: %v", err)
	}
	assertFakeLSPLogCounts(t, logPath, map[string]int{
		"start:":       1,
		"initialize":   1,
		"didOpen:1:":   1,
		"didChange:2:": 1,
		"shutdown":     1,
		"exit":         1,
	})
}

func writeFileStrict(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertWarmHoverReused(t *testing.T, first, second rpc.LSPQueryResult, wantMarker string) {
	t.Helper()
	if !first.Available || first.Hover != second.Hover || !strings.Contains(first.Hover, wantMarker) {
		t.Fatalf("warm reuse hover mismatch: first=%+v second=%+v", first, second)
	}
}

func assertDidChangeHover(t *testing.T, first, third rpc.LSPQueryResult, wantMarker string) {
	t.Helper()
	firstPID, _, _ := strings.Cut(first.Hover, " ")
	thirdPID, _, _ := strings.Cut(third.Hover, " ")
	if !third.Available || firstPID != thirdPID || !strings.Contains(third.Hover, wantMarker) {
		t.Fatalf("didChange hover = %+v (first=%+v), want same pid and %s text", third, first, wantMarker)
	}
}

func assertFakeLSPLogCounts(t *testing.T, logPath string, want map[string]int) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read lsp log: %v", err)
	}
	for prefix, wantCount := range want {
		if got := countFakeLSPLogPrefix(raw, prefix); got != wantCount {
			t.Fatalf("lsp log prefix %q count = %d, want %d\nlog:\n%s", prefix, got, wantCount, raw)
		}
	}
}

func countFakeLSPLogPrefix(raw []byte, prefix string) int {
	got := 0
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		if strings.HasPrefix(line, prefix) {
			got++
		}
	}
	return got
}

func TestLSPPoolEvictsIdleSessionsAndClosesCleanly(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(t.TempDir(), "idle-lsp.log")
	cwd := t.TempDir()
	if err = os.WriteFile(filepath.Join(cwd, "main.go"), []byte("package main // idle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.LSPConfig{
		Enabled: true,
		Servers: map[string]config.LSPServerSpec{
			"fakego": {
				Command:   exe,
				Languages: []string{"go"},
				Env: map[string]string{
					"DALGONA_TEST_FAKE_LSP":      "1",
					"DALGONA_TEST_FAKE_LSP_ECHO": "1",
					"DALGONA_TEST_FAKE_LSP_LOG":  logPath,
				},
			},
		},
	}
	pool := newLSPPool(80*time.Millisecond, 2)
	defer func() { _ = pool.close() }()

	q := rpc.LSPQueryParams{Cwd: cwd, Op: "hover", Path: "main.go", Line: 1, Col: 1}
	first, err := pool.query(t.Context(), cfg, q)
	if err != nil || !first.Available {
		t.Fatalf("first query: res=%+v err=%v", first, err)
	}
	waitForFakeLSPLogCount(t, logPath, "exit", 1, 2*time.Second)

	second, err := pool.query(t.Context(), cfg, q)
	if err != nil || !second.Available {
		t.Fatalf("second query after idle eviction: res=%+v err=%v", second, err)
	}
	if first.Hover == second.Hover {
		t.Fatalf("expected fresh process after idle eviction, got same hover %q", second.Hover)
	}
	if err = pool.close(); err != nil {
		t.Fatalf("pool.close: %v", err)
	}
	assertFakeLSPLogCounts(t, logPath, map[string]int{
		"start:":   2,
		"shutdown": 2,
		"exit":     2,
	})
}

func waitForFakeLSPLogCount(t *testing.T, logPath, prefix string, want int, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		raw, err := os.ReadFile(logPath)
		if err == nil && countFakeLSPLogPrefix(raw, prefix) >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d %q lines in %s:\n%s", want, prefix, logPath, raw)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestFakeLSPHelperProcess(t *testing.T) {
	if os.Getenv("DALGONA_TEST_LSP_HELPER") != "1" {
		return
	}
	if os.Getenv("DALGONA_TEST_LSP_HANG_STDIN") == "1" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	helper := fakeLSPHelper{
		logPath:     os.Getenv("DALGONA_TEST_LSP_LOG"),
		startedPath: os.Getenv("DALGONA_TEST_LSP_STARTED"),
		releasePath: os.Getenv("DALGONA_TEST_LSP_RELEASE"),
	}
	helper.logLine(fmt.Sprintf("start:%d", os.Getpid()))
	reader := bufio.NewReader(os.Stdin)
	for {
		frame, err := readLSPFrame(reader)
		if err != nil {
			os.Exit(0)
		}
		var msg lspMessage
		if json.Unmarshal(frame, &msg) == nil {
			helper.handle(msg)
		}
	}
}

type fakeLSPHelper struct {
	logPath     string
	startedPath string
	releasePath string
	hoverCount  int
}

func (h *fakeLSPHelper) logLine(line string) {
	f, err := os.OpenFile(h.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(f, line)
	_ = f.Close()
}

func (h *fakeLSPHelper) handle(msg lspMessage) {
	switch msg.Method {
	case "initialize":
		h.logLine("initialize")
		_ = writeLSPTestMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"capabilities": map[string]any{"hoverProvider": true}}})
	case "textDocument/didOpen":
		h.logLine("didOpen:" + extractDocURI(msg.Params))
	case "textDocument/didChange":
		h.logLine("didChange:" + extractDocURI(msg.Params))
	case "textDocument/didClose":
		h.logLine("didClose:" + extractDocURI(msg.Params))
	case "textDocument/hover":
		if os.Getenv("DALGONA_TEST_LSP_FAST_HOVER") == "1" {
			h.logLine("hover:" + extractDocURI(msg.Params))
			_ = writeLSPTestMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"contents": "ok"}})
			return
		}
		h.handleHover(msg.ID)
	case "shutdown":
		h.logLine("shutdown")
		_ = writeLSPTestMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
	case "exit":
		h.logLine("exit")
		os.Exit(0)
	}
}

func (h *fakeLSPHelper) handleHover(id jsontext.Value) {
	h.hoverCount++
	if h.hoverCount != 1 {
		_ = writeLSPTestMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"contents": "func Recovered()"}})
		return
	}
	_ = os.WriteFile(h.startedPath, []byte("1"), 0o600)
	waitForReleaseFlag(h.releasePath)
	_ = writeLSPTestMessage(os.Stdout, map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32603, "message": "synthetic hover failure"}})
}

func waitForReleaseFlag(path string) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLSPPoolEvictsBrokenEntryWithQueuedCallerWithoutLeakingProcess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "lsp.log")
	startedPath := filepath.Join(tmp, "started")
	releasePath := filepath.Join(tmp, "release")
	cwd := t.TempDir()
	writeFileStrict(t, filepath.Join(cwd, "main.go"), "package main\n")
	cfg := config.LSPConfig{
		Enabled: true,
		Servers: map[string]config.LSPServerSpec{
			"fakego": {
				Command:   exe,
				Args:      []string{"-test.run=^TestFakeLSPHelperProcess$"},
				Languages: []string{"go"},
				Env: map[string]string{
					"DALGONA_TEST_LSP_HELPER":  "1",
					"DALGONA_TEST_LSP_LOG":     logPath,
					"DALGONA_TEST_LSP_STARTED": startedPath,
					"DALGONA_TEST_LSP_RELEASE": releasePath,
				},
			},
		},
	}
	pool := newLSPPool(5*time.Minute, 2)
	defer func() { _ = pool.close() }()

	q := rpc.LSPQueryParams{Cwd: cwd, Op: "hover", Path: "main.go", Line: 1, Col: 1}
	run := func() {
		res, queryErr := pool.query(t.Context(), cfg, q)
		if queryErr != nil || res.Available {
			t.Errorf("query on failed server = %+v, %v, want unavailable", res, queryErr)
		}
	}
	var wg sync.WaitGroup
	wg.Go(run)

	waitForFileExists(t, startedPath, 3*time.Second)
	wg.Go(run)

	waitForPoolInUse(t, pool, 2, 3*time.Second)
	writeFileStrict(t, releasePath, "go")
	wg.Wait()

	if err = pool.close(); err != nil {
		t.Fatalf("pool.close: %v", err)
	}
	assertFakeLSPLogCounts(t, logPath, map[string]int{
		"start:":   1,
		"shutdown": 1,
		"exit":     1,
	})
}

func TestLSPSessionBlockedStdinWriteCancelsAndClosesPromptly(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	sess, err := startLSPSession(exe, config.LSPServerSpec{
		Command: exe,
		Args:    []string{"-test.run=^TestFakeLSPHelperProcess$"},
		Env: map[string]string{
			"DALGONA_TEST_LSP_HELPER":     "1",
			"DALGONA_TEST_LSP_HANG_STDIN": "1",
		},
	}, t.TempDir())
	if err != nil {
		t.Fatalf("startLSPSession: %v", err)
	}
	largeDoc := strings.Repeat("x", 512<<10)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = sess.syncDocument(ctx, "/workspace/huge.go", "file:///workspace/huge.go", "go", largeDoc)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("syncDocument err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("syncDocument blocked for %v, want prompt deadline abort", elapsed)
	}
	closeDone := make(chan struct{})
	go func() {
		sess.close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("sess.close() hung after blocked stdin write timeout")
	}
}

func waitForFileExists(t *testing.T, path string, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func waitForPoolInUse(t *testing.T, pool *lspPool, want int, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		pool.mu.Lock()
		total := 0
		for _, entry := range pool.entries {
			total += entry.inUse
		}
		pool.mu.Unlock()
		if total >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pool inUse >= %d", want)
}

func extractDocURI(raw jsontext.Value) string {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return ""
	}
	return p.TextDocument.URI
}

func TestLSPPoolRefreshesEditedAndClosedOpenDocsBeforeReusingSession(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "lsp.log")
	cwd := testdir.Canonical(t)
	fileA := filepath.Join(cwd, "a.go")
	fileB := filepath.Join(cwd, "b.go")
	writeFileStrict(t, fileA, "package main\nfunc A() int { return 1 }\n")
	writeFileStrict(t, fileB, "package main\nfunc B() int { return A() }\n")
	cfg := config.LSPConfig{
		Enabled: true,
		Servers: map[string]config.LSPServerSpec{
			"fakego": {
				Command:   exe,
				Args:      []string{"-test.run=^TestFakeLSPHelperProcess$"},
				Languages: []string{"go"},
				Env: map[string]string{
					"DALGONA_TEST_LSP_HELPER":     "1",
					"DALGONA_TEST_LSP_FAST_HOVER": "1",
					"DALGONA_TEST_LSP_LOG":        logPath,
				},
			},
		},
	}
	pool := newLSPPool(5*time.Minute, 2)
	defer func() { _ = pool.close() }()

	mustHoverPooledLSP(t, pool, cfg, cwd, "a.go")
	writeFileStrict(t, fileA, "package main\nfunc A() int { return 2 }\n")
	mustHoverPooledLSP(t, pool, cfg, cwd, "b.go")
	if rmErr := os.Remove(fileA); rmErr != nil {
		t.Fatal(rmErr)
	}
	mustHoverPooledLSP(t, pool, cfg, cwd, "b.go")
	if err = pool.close(); err != nil {
		t.Fatalf("pool.close: %v", err)
	}
	assertLSPRefreshOrder(t, logPath, pathToFileURI(fileA), pathToFileURI(fileB))
}

func mustHoverPooledLSP(t *testing.T, pool *lspPool, cfg config.LSPConfig, cwd, rel string) {
	t.Helper()
	if _, err := pool.query(t.Context(), cfg, rpc.LSPQueryParams{Cwd: cwd, Op: "hover", Path: rel, Line: 1, Col: 1}); err != nil {
		t.Fatalf("query %s: %v", rel, err)
	}
}

func assertLSPRefreshOrder(t *testing.T, logPath, uriA, uriB string) {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(raw)
	changeIdx := strings.Index(logText, "didChange:"+uriA)
	hoverBIdx := strings.Index(logText, "hover:"+uriB)
	closeIdx := strings.Index(logText, "didClose:"+uriA)
	lastHoverBIdx := strings.LastIndex(logText, "hover:"+uriB)
	if changeIdx < 0 || hoverBIdx < 0 || changeIdx > hoverBIdx {
		t.Fatalf("expected didChange for A before hover B; log:\n%s", logText)
	}
	if closeIdx < 0 || lastHoverBIdx < 0 || closeIdx > lastHoverBIdx {
		t.Fatalf("expected didClose for deleted A before second hover B; log:\n%s", logText)
	}
}
