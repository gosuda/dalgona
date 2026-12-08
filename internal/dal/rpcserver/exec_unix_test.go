//go:build !windows

package rpcserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestCommandExecTerminate(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	finished := make(chan message, 1)
	go func() {
		finished <- c.call("command/exec", map[string]any{
			"command": []string{os.Args[0]}, "processId": "p2", "streamStdoutStderr": true,
			"env": map[string]any{"RPC_TEST_SLEEP": "1", "RPC_TEST_PRINT_PID": "1"},
		})
	}()
	pid := awaitShimPid(t, c)
	c.ok("command/exec/terminate", map[string]any{"processId": "p2"}, nil)
	select {
	case m := <-finished:
		expect(t, m.Error == nil, "terminated command/exec error", m.Error)
		var response rpc.CommandExecResponse
		expect(t, json.Unmarshal(m.Result, &response) == nil, "decode terminated result", string(m.Result))
		expect(t, response.ExitCode != 0, "terminated exit code", response.ExitCode)
	case <-time.After(waitLimit):
		t.Fatal("terminated command/exec did not answer")
	}
	requireProcessGone(t, pid)
}

func startNativeCall(c *nativeClient, method string, params any) (string, <-chan message) {
	c.t.Helper()
	c.mu.Lock()
	c.next++
	id := strconv.Itoa(c.next)
	ch := make(chan message, 1)
	c.waiting[id] = ch
	c.mu.Unlock()
	raw, err := json.Marshal(params)
	if err != nil {
		c.t.Fatal(err)
	}
	c.send(message{ID: jsontext.Value(id), Method: method, Params: raw})
	return id, ch
}

func awaitNativePlainPid(t *testing.T, c *nativeClient) int {
	t.Helper()
	var streamed []byte
	timer := time.NewTimer(waitLimit)
	defer timer.Stop()
	for {
		select {
		case note := <-c.plain:
			if note.Method != "command/exec/outputDelta" {
				continue
			}
			chunk, err := base64.StdEncoding.DecodeString(fieldOf(t, note.Params, "deltaBase64"))
			if err != nil {
				t.Fatalf("decode output delta %s: %v", note.Params, err)
			}
			streamed = append(streamed, chunk...)
			if fields := strings.Fields(string(streamed)); len(fields) == 2 && fields[0] == "ready" {
				return parseShimPid(t, fields[1])
			}
		case <-timer.C:
			t.Fatal("timed out waiting for streamed command pid")
		}
	}
}

func awaitNativeCall(t *testing.T, ch <-chan message, desc string) message {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(waitLimit):
		t.Fatalf("timed out waiting for %s", desc)
		return message{}
	}
}

func TestCommandExecCancelRequestStopsProcess(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connectNative(ServeOptions{})
	id, done := startNativeCall(c, "command/exec", map[string]any{
		"command": []string{os.Args[0]}, "processId": "p-cancel", "streamStdoutStderr": true,
		"env": map[string]any{"RPC_TEST_SLEEP": "1", "RPC_TEST_PRINT_PID": "1"},
	})
	pid := awaitNativePlainPid(t, c)
	rawCancel, _ := json.Marshal(map[string]any{"id": jsontext.Value(id)})
	c.send(message{Method: rpc.MethodCancelRequest, Params: rawCancel})
	m := awaitNativeCall(t, done, "cancelled command/exec")
	if m.Error == nil || m.Error.Code != -32019 || m.Error.Message != "cancelled" {
		t.Fatalf("cancelled command/exec = %+v, want -32019 cancelled", m.Error)
	}
	requireProcessGone(t, pid)
}

func awaitAnonymousExecRun(t *testing.T, execRoot string) (string, int) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for time.Now().Before(deadline) {
		if id, pid, ok := findAnonymousExecRun(execRoot); ok {
			return id, pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for anonymous exec run dir")
	return "", 0
}

func findAnonymousExecRun(execRoot string) (string, int, bool) {
	entries, err := os.ReadDir(execRoot)
	if err != nil {
		return "", 0, false
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "exec-") {
			continue
		}
		if pid, ok := readRunPid(filepath.Join(execRoot, entry.Name(), "pid")); ok {
			return entry.Name(), pid, true
		}
	}
	return "", 0, false
}

func readRunPid(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0, false
	}
	pid, err := strconv.Atoi(fields[0])
	return pid, err == nil && pid > 0
}

func TestCommandExecAnonymousIDIsIsolatedFromTerminate(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connectNative(ServeOptions{})
	id, done := startNativeCall(c, "command/exec", map[string]any{
		"command": []string{os.Args[0]}, "timeoutMs": 30000,
		"env": map[string]any{"RPC_TEST_SLEEP": "1"},
	})
	execID, pid := awaitAnonymousExecRun(t, filepath.Join(r.home, "exec"))

	_, termDone := startNativeCall(c, "command/exec/terminate", map[string]any{"processId": execID})
	terminateRes := awaitNativeCall(t, termDone, "terminate anonymous id")
	if terminateRes.Error == nil || terminateRes.Error.Code != -32602 || terminateRes.Error.Message != "unknown process "+execID {
		t.Fatalf("terminate anonymous = %+v, want -32602 unknown process %s", terminateRes.Error, execID)
	}

	rawCancel, _ := json.Marshal(map[string]any{"id": jsontext.Value(id)})
	c.send(message{Method: rpc.MethodCancelRequest, Params: rawCancel})
	m := awaitNativeCall(t, done, "cancelled anonymous command/exec")
	if m.Error == nil || m.Error.Code != -32019 {
		t.Fatalf("cancelled anonymous command/exec = %+v, want -32019", m.Error)
	}
	requireProcessGone(t, pid)
}

func TestCommandExecShutdownCancelsAndDrainsActiveProcess(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	serveCtx, cancelServe := context.WithCancel(t.Context())
	defer cancelServe()
	left, right := net.Pipe()
	served := make(chan error, 1)
	go func() { served <- ServeWith(serveCtx, left, r.host, ServeOptions{}) }()

	c := &wireClient{
		t: t, conn: right, waiting: map[string]chan message{}, methods: map[string]string{},
		seqs: map[string]uint64{}, notes: make(chan message, 128), requests: make(chan message, 8), served: served,
	}
	var readers sync.WaitGroup
	readers.Go(c.read)
	defer func() {
		_ = right.Close()
		readers.Wait()
	}()

	raw, err := json.Marshal(map[string]any{
		"command": []string{os.Args[0]}, "processId": "p-shutdown", "streamStdoutStderr": true,
		"env": map[string]any{"RPC_TEST_SLEEP": "1", "RPC_TEST_PRINT_PID": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c.send(message{ID: jsontext.Value("1"), Method: "command/exec", Params: raw})
	pid := awaitShimPid(t, c)

	cancelServe()
	select {
	case serveErr := <-served:
		if serveErr != nil {
			t.Fatalf("ServeWith returned %v", serveErr)
		}
	case <-time.After(waitLimit):
		t.Fatal("ServeWith did not drain active command/exec")
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("process %d still alive after ServeWith returned: err=%v", pid, err)
	}
}

func TestCommandExecStreamsOverOneMebibyteInChunks(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	payload := bytes.Repeat([]byte("chunkdata!"), ((1<<20)+(64<<10))/10)
	path := filepath.Join(t.TempDir(), "stream.bin")
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	var response rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{
		"command": []string{"/bin/sh", "-c", "cat \"$1\"", "sh", path}, "processId": "big-stream",
		"streamStdoutStderr": true, "outputBytesCap": len(payload) + 1024,
	}, &response)
	if response.ExitCode != 0 || response.Stdout != "" {
		t.Fatalf("streamed response = %+v", response)
	}
	var streamed []byte
	chunks := 0
	for _, note := range drainNotes(c) {
		if note.Method != "command/exec/outputDelta" {
			continue
		}
		chunk, err := base64.StdEncoding.DecodeString(fieldOf(t, note.Params, "deltaBase64"))
		expect(t, err == nil, "delta base64", err)
		expect(t, len(chunk) <= execStreamChunkBytes, "delta chunk exceeds 1 MiB", len(chunk))
		if len(chunk) > 0 {
			chunks++
		}
		streamed = append(streamed, chunk...)
	}
	if chunks < 2 || !bytes.Equal(streamed, payload) {
		t.Fatalf("chunks=%d len=%d want len=%d", chunks, len(streamed), len(payload))
	}
}

func TestCommandExecBufferedFrameLimitKeepsConnectionAlive(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	huge := bytes.Repeat([]byte("A"), rpc.FrameLimit)
	path := filepath.Join(t.TempDir(), "huge.bin")
	if err := os.WriteFile(path, huge, 0o600); err != nil {
		t.Fatal(err)
	}
	c.fails("command/exec", map[string]any{
		"command": []string{"/bin/sh", "-c", "cat \"$1\"", "sh", path}, "disableOutputCap": true,
	}, -32014, "limit_exceeded")

	var response rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{
		"command": []string{os.Args[0]}, "env": map[string]any{"RPC_TEST_PRINT": "alive"},
	}, &response)
	if response.ExitCode != 3 || response.Stdout != "alive" {
		t.Fatalf("follow-up command after limit_exceeded = %+v", response)
	}
}

func writeRepeatedFile(t *testing.T, dir, name string, b byte, n int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, bytes.Repeat([]byte{b}, n), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func callWithRawID(t *testing.T, c *wireClient, rawID, method string, params any) message {
	t.Helper()
	ch := make(chan message, 1)
	c.mu.Lock()
	c.waiting[rawID] = ch
	c.methods[rawID] = method
	c.mu.Unlock()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	c.send(message{ID: jsontext.Value(rawID), Method: method, Params: raw})
	select {
	case m := <-ch:
		return m
	case <-time.After(waitLimit):
		t.Fatalf("timed out waiting for %s (%s)", method, rawID)
		return message{}
	}
}

func TestCommandExecEnvelopeJustOverFrameLimitKeepsConnectionAlive(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	dir := t.TempDir()

	near := writeRepeatedFile(t, dir, "near.bin", 'B', rpc.FrameLimit-55)
	c.fails("command/exec", map[string]any{
		"command": []string{"/bin/sh", "-c", "cat \"$1\"", "sh", near}, "disableOutputCap": true,
	}, -32014, "limit_exceeded")

	idNear := writeRepeatedFile(t, dir, "idnear.bin", 'C', rpc.FrameLimit-120)
	longID := `"` + strings.Repeat("r", 200) + `"`
	m := callWithRawID(t, c, longID, "command/exec", map[string]any{
		"command": []string{"/bin/sh", "-c", "cat \"$1\"", "sh", idNear}, "disableOutputCap": true,
	})
	if m.Error == nil || m.Error.Code != -32014 || m.Error.Message != "limit_exceeded" {
		t.Fatalf("long-id near-limit reply = (%+v, %s), want -32014 limit_exceeded", m.Error, m.Result)
	}

	var response rpc.CommandExecResponse
	c.ok("command/exec", map[string]any{
		"command": []string{os.Args[0]}, "env": map[string]any{"RPC_TEST_PRINT": "alive"},
	}, &response)
	if response.ExitCode != 3 || response.Stdout != "alive" {
		t.Fatalf("follow-up command after envelope limit_exceeded = %+v", response)
	}
}

func awaitShimPid(t *testing.T, c *wireClient) int {
	t.Helper()
	var streamed []byte
	for {
		delta := c.await("command/exec/outputDelta", nil)
		chunk, err := base64.StdEncoding.DecodeString(fieldOf(t, delta.Params, "deltaBase64"))
		if err != nil {
			t.Fatalf("decode output delta %s: %v", delta.Params, err)
		}
		streamed = append(streamed, chunk...)
		fields := strings.Fields(string(streamed))
		if len(fields) == 2 && fields[0] == "ready" {
			return parseShimPid(t, fields[1])
		}
	}
}

func parseShimPid(t *testing.T, raw string) int {
	t.Helper()
	pid, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("decode shim pid %q: %v", raw, err)
	}
	return pid
}

func requireProcessGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
	}
	t.Fatalf("process %d outlived command/exec/terminate", pid)
}
