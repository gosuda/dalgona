package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	servingPrefix = "llmstub: serving http://"
	scriptPath    = "../../testdata/script.json"
	helloBody     = `{"messages":[{"role":"user","content":"hello"}]}`
)

type serveWatch struct {
	mu    sync.Mutex
	buf   []byte
	found chan string
	once  sync.Once
}

func (w *serveWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		line := string(w.buf[:i])
		w.buf = w.buf[i+1:]
		if strings.HasPrefix(line, servingPrefix) {
			w.once.Do(func() { w.found <- line })
		}
	}
}

func TestRunHelp(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"--help"}, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
	for _, want := range []string{"Usage of llmstub:", "-listen", "-script", "-key", "-record"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("missing %q in %q", want, stdout.String())
		}
	}
}

func TestRunVersion(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"--version"}, &stdout, &stderr)
	fields := strings.Fields(stdout.String())
	if code != 0 || stderr.Len() != 0 || len(fields) != 2 || fields[0] != "llmstub" {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
}

func TestRunRequiresKey(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	code := run(t.Context(), []string{"-script", scriptPath}, io.Discard, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "-key") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
}

func TestRunRequiresScript(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	code := run(t.Context(), []string{"-key", "dummy"}, io.Discard, &stderr)
	if code != 2 || stderr.String() != "llmstub: -script is required\n" {
		t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
	}
}

func TestListenDefaultsToTheLoopbackPort(t *testing.T) {
	t.Parallel()
	cfg, err := parseArgs([]string{"-script", scriptPath, "-key", "dummy"}, io.Discard)
	if err != nil || cfg.listen != "127.0.0.1:18080" {
		t.Fatalf("listen = %q, error = %v, want 127.0.0.1:18080", cfg.listen, err)
	}
}

func TestRunExitsOneOnScriptRecordAndListenErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{"models":[],"turns":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = busy.Close() })
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing script", []string{"-script", filepath.Join(dir, "none.json")}, "none.json"},
		{"broken script", []string{"-script", broken}, "models needs 1 to 8 items, got 0"},
		{"record in a missing directory", []string{"-script", scriptPath, "-record", filepath.Join(dir, "none", "requests.jsonl")}, "requests.jsonl"},
		{"busy listen address", []string{"-script", scriptPath, "-listen", busy.Addr().String()}, "listen tcp " + busy.Addr().String()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			code := run(t.Context(), append([]string{"-listen", "127.0.0.1:0", "-key", "dummy"}, c.args...), io.Discard, &stderr)
			text := stderr.String()
			if code != 1 || !strings.HasPrefix(text, "llmstub: ") || !strings.Contains(text, c.want) || strings.Contains(text, servingPrefix) {
				t.Fatalf("exit = %d, stderr = %q, want 1 and an error that holds %q", code, text, c.want)
			}
		})
	}
}

func startRun(ctx context.Context, t *testing.T, args ...string) (string, <-chan int) {
	t.Helper()
	watch := &serveWatch{found: make(chan string, 1)}
	result := make(chan int, 1)
	go func() {
		result <- run(ctx, append([]string{"-listen", "127.0.0.1:0", "-key", "dummy"}, args...), io.Discard, watch)
	}()
	return awaitAddress(t, watch.found), result
}

func TestRunServesAndStopsOnCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	addr, result := startRun(ctx, t, "-script", scriptPath)
	fetchModels(ctx, t, addr)
	cancel()
	awaitExit(t, result, 0)
}

func postChat(ctx context.Context, t *testing.T, addr string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/chat/completions", strings.NewReader(helloBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer dummy")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestRunAppendsToARecordFileWithMode0600(t *testing.T) {
	t.Parallel()
	const line = `{"seq":1,"path":"/v1/chat/completions","turn":"t-hello","body":{"messages":[{"role":"user","content":"hello"}]}}` + "\n"
	record := filepath.Join(t.TempDir(), "requests.jsonl")
	for runs := 1; runs <= 2; runs++ {
		ctx, cancel := context.WithCancel(t.Context())
		addr, result := startRun(ctx, t, "-script", scriptPath, "-record", record)
		if _, err := io.ReadAll(postChat(ctx, t, addr).Body); err != nil {
			t.Fatal(err)
		}
		cancel()
		awaitExit(t, result, 0)
		got, err := os.ReadFile(record)
		if err != nil || string(got) != strings.Repeat(line, runs) {
			t.Fatalf("after run %d the record = %q, error = %v, want %d lines %q", runs, got, err, runs, line)
		}
	}
	info, err := os.Stat(record)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("record mode = %v, want a regular file with 0600 where supported", info.Mode())
	}
}

func TestRunExitsOneWhenARequestOutlivesTheShutdownLimit(t *testing.T) {
	t.Parallel()
	script := filepath.Join(t.TempDir(), "slow.json")
	const slow = `{"models":[{"id":"qwen-test"}],"turns":[{"id":"slow","when":{"user":"hello"},"steps":[{"text":"start"},{"delay_ms":60000},{"finish":"stop"}]}]}`
	if err := os.WriteFile(script, []byte(slow), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	addr, result := startRun(ctx, t, "-script", script)
	resp := postChat(t.Context(), t, addr)
	if _, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	cancel()
	start := time.Now()
	awaitExit(t, result, 1)
	if waited := time.Since(start); waited < 4900*time.Millisecond {
		t.Fatalf("the command waited %v for the open request, want 5 s", waited)
	}
}

func TestRunClosesAConnectionThatSendsNoHeadersInTenSeconds(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	addr, result := startRun(ctx, t, "-script", scriptPath)
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	start := time.Now()
	if _, err = conn.Write([]byte("GET /v1/models HTTP/1.1\r\n")); err != nil {
		t.Fatal(err)
	}
	if err = conn.SetReadDeadline(start.Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadAll(conn); err != nil {
		t.Fatalf("the server kept the connection open: %v", err)
	}
	if waited := time.Since(start); waited < 9900*time.Millisecond {
		t.Fatalf("the server closed the connection after %v, want 10 s", waited)
	}
	cancel()
	awaitExit(t, result, 0)
}

func awaitAddress(t *testing.T, found <-chan string) string {
	t.Helper()
	select {
	case line := <-found:
		return strings.TrimSuffix(strings.TrimPrefix(line, servingPrefix), "/v1")
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not print its address")
		return ""
	}
}

func fetchModels(ctx context.Context, t *testing.T, addr string) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer dummy")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err = resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("models status = %d, want 200", resp.StatusCode)
	}
}

func awaitExit(t *testing.T, result <-chan int, want int) {
	t.Helper()
	select {
	case code := <-result:
		if code != want {
			t.Fatalf("exit = %d, want %d", code, want)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the command did not return after cancel")
	}
}
