package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func TestMain(m *testing.M) {
	if os.Getenv(boxFixtureEnvironment) != "" {
		main()
	}
	if len(os.Args) > 1 && os.Args[1] == "__shim" {
		os.Exit(runner.ShimMain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "daemon" && os.Getenv("DALGONA_TEST_BACKEND") != "" {
		os.Exit(serveTestBackend(os.Getenv("DALGONA_HOME")))
	}
	os.Exit(m.Run())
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

func startDaemon(t *testing.T, home string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	logs := &lockedBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"daemon"}, stdio{in: strings.NewReader(""), out: logs, errOut: logs})
	}()
	t.Cleanup(func() {
		cancel()
		if code := <-done; code != 0 {
			t.Errorf("daemon exit = %d, logs:\n%s", code, logs.String())
		}
	})
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(client.SocketPath(home)); err == nil {
			return
		}
	}
	t.Fatalf("daemon did not listen; logs:\n%s", logs.String())
}

func journalLines(t *testing.T, home string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(home, "sessions", "*", "journal.jsonl"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("journals = %v, %v", paths, err)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func countLines(lines []string, parts ...string) int {
	count := 0
	for _, line := range lines {
		matched := true
		for _, part := range parts {
			matched = matched && strings.Contains(line, part)
		}
		if matched {
			count++
		}
	}
	return count
}

func shortDaemonHome(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dalgona-home-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestRunWorkflowExecsTwiceThroughTheDaemon(t *testing.T) {
	home, work := shortDaemonHome(t), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("DALGONA_HOME", home)
	config := "model = \"openai/gpt-test\"\napproval = \"yolo\"\nsandbox = \"off\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	workflow := "a = ctx.tools.exec(command = \"echo one-%d\" % args[\"n\"])\n" +
		"b = ctx.tools.exec(command = \"echo two\")\nprint(a)\nprint(b)\n{\"n\": args[\"n\"], \"label\": args[\"label\"]}\n"
	if err := os.WriteFile(filepath.Join(work, "flow.star"), []byte(workflow), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	startDaemon(t, home)

	var out, errOut bytes.Buffer
	code := run(t.Context(), []string{"run", "flow.star", "--arg", "n=2", "--arg", "label=plain text"}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut})
	if code != 0 {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "one-2") || !strings.Contains(out.String(), "two") ||
		!strings.Contains(out.String(), `{"n":2,"label":"plain text"}`) {
		t.Fatalf("stdout = %q", out.String())
	}
	lines := journalLines(t, home)
	if got := countLines(lines, `"type":"tool.started"`, `"tool":"exec"`); got != 2 {
		t.Fatalf("exec starts = %d, journal:\n%s", got, strings.Join(lines, "\n"))
	}
	if got := countLines(lines, `"type":"script.completed"`, `"ok":true`); got != 1 {
		t.Fatalf("script.completed ok = %d, journal:\n%s", got, strings.Join(lines, "\n"))
	}
}

func TestRunRejectsMalformedArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{}, {"--arg", "a=1"}, {"flow.star", "--arg"}, {"flow.star", "--arg", "novalue"}, {"flow.star", "extra"}} {
		var out, errOut bytes.Buffer
		if code := runWorkflow(t.Context(), args, stdio{out: &out, errOut: &errOut}); code != 2 {
			t.Fatalf("args %q: exit = %d, stderr = %q", args, code, errOut.String())
		}
	}
}

func TestWorkflowTopologyRecordedAndClearedThroughDaemon(t *testing.T) {
	work, peer := setupWorkflowTopologyDaemon(t)
	seen := map[string]bool{}
	verifyDaemonWorkflowTopology(t, daemonWorkflowCase{
		peer: peer, work: work, entry: "flow.star",
		started: "started-ok", release: "release-ok",
		body:     "{\"ok\": True}\n",
		wantCode: 0,
	}, seen)
	verifyDaemonWorkflowTopology(t, daemonWorkflowCase{
		peer: peer, work: work, entry: "fail.star",
		started: "started-fail", release: "release-fail",
		body:     "fail(\"boom\")\n",
		wantCode: 1,
	}, seen)
}

type daemonWorkflowCase struct {
	peer     *rpc.Conn
	work     string
	entry    string
	started  string
	release  string
	body     string
	wantCode int
}

type workflowRunResult struct {
	code   int
	out    string
	errOut string
}

func setupWorkflowTopologyDaemon(t *testing.T) (string, *rpc.Conn) {
	t.Helper()
	home, work := shortDaemonHome(t), t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	t.Setenv("DALGONA_HOME", home)
	cfg := "model = \"openai/gpt-test\"\napproval = \"yolo\"\nsandbox = \"off\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	startDaemon(t, home)
	conn, err := net.DialTimeout("unix", client.SocketPath(home), 5*time.Second)
	if err != nil {
		t.Fatalf("dial daemon: %v", err)
	}
	peer := rpc.Dial(t.Context(), conn, quietClient{})
	t.Cleanup(func() { _ = peer.Close() })
	var initialized rpc.InitializeResult
	initParams := rpc.InitializeParams{ClientInfo: rpc.ClientInfo{Name: "test", Version: config.Version()}}
	if err := peer.Initialize(t.Context(), initParams, &initialized); err != nil {
		t.Fatalf("initialize daemon peer: %v", err)
	}
	return work, peer
}

func verifyDaemonWorkflowTopology(t *testing.T, tc daemonWorkflowCase, seen map[string]bool) {
	t.Helper()
	script := "ctx.tools.exec(command = \"printf ok > " + tc.started + " && while [ ! -f " + tc.release + " ]; do sleep 0.02; done\")\n" + tc.body
	if err := os.WriteFile(filepath.Join(tc.work, tc.entry), []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	releasePath := filepath.Join(tc.work, tc.release)
	done := make(chan workflowRunResult, 1)
	go func() {
		var out, errOut bytes.Buffer
		code := run(t.Context(), []string{"run", tc.entry}, stdio{in: strings.NewReader(""), out: &out, errOut: &errOut})
		done <- workflowRunResult{code: code, out: out.String(), errOut: errOut.String()}
	}()
	defer func() { _ = os.WriteFile(releasePath, []byte("go"), 0o600) }()

	waitForWorkflowFile(t, filepath.Join(tc.work, tc.started), done)
	threadID := nextDaemonThreadID(t, tc.peer, seen)
	active := readDaemonTopology(t, tc.peer, threadID)
	assertActiveWorkflowTopology(t, active, threadID, tc.entry)

	if err := os.WriteFile(releasePath, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res.code != tc.wantCode {
		t.Fatalf("%s exit = %d, want %d (stdout=%q stderr=%q)", tc.entry, res.code, tc.wantCode, res.out, res.errOut)
	}
	cleared := readDaemonTopology(t, tc.peer, threadID)
	assertClearedWorkflowTopology(t, cleared, threadID, tc.entry)
}

func waitForWorkflowFile(t *testing.T, path string, done <-chan workflowRunResult) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		select {
		case res := <-done:
			t.Fatalf("workflow exited before creating %s: exit=%d stdout=%q stderr=%q", path, res.code, res.out, res.errOut)
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for %s", path)
}

func nextDaemonThreadID(t *testing.T, peer *rpc.Conn, seen map[string]bool) string {
	t.Helper()
	var list rpc.ThreadListResponse
	if err := peer.Call(t.Context(), "thread/list", rpc.ThreadListParams{}, &list); err != nil {
		t.Fatalf("thread/list: %v", err)
	}
	for _, th := range list.Data {
		if !seen[th.ID] {
			seen[th.ID] = true
			return th.ID
		}
	}
	t.Fatalf("no new workflow thread in thread/list: %+v", list.Data)
	return ""
}

func readDaemonTopology(t *testing.T, peer *rpc.Conn, threadID string) rpc.TopologyReadResult {
	t.Helper()
	var topo rpc.TopologyReadResult
	if err := peer.Call(t.Context(), rpc.MethodTopologyRead, rpc.TopologyReadParams{ThreadID: threadID}, &topo); err != nil {
		t.Fatalf("dalgona/topology/read(%s): %v", threadID, err)
	}
	return topo
}

func assertActiveWorkflowTopology(t *testing.T, topo rpc.TopologyReadResult, threadID, entry string) {
	t.Helper()
	if topo.Recipe != entry || topo.ActiveCount != 1 {
		t.Fatalf("active topology header = %+v, want recipe=%q activeCount=1", topo, entry)
	}
	hasNode := slices.ContainsFunc(topo.Nodes, func(n rpc.TopologyNode) bool {
		return n.ID == entry && n.Role == "workflow" && n.State == "running"
	})
	if !hasNode {
		t.Fatalf("active topology missing workflow node %q: %+v", entry, topo.Nodes)
	}
	wantEdge := rpc.TopologyEdge{From: threadID, To: entry, Kind: "needs"}
	if !slices.Contains(topo.Edges, wantEdge) {
		t.Fatalf("active topology missing edge %+v: %+v", wantEdge, topo.Edges)
	}
	if !strings.Contains(topo.D2Source, threadID) || !strings.Contains(topo.D2Source, entry) {
		t.Fatalf("active topology d2Source = %q, want %q and %q", topo.D2Source, threadID, entry)
	}
}

func assertClearedWorkflowTopology(t *testing.T, topo rpc.TopologyReadResult, threadID, entry string) {
	t.Helper()
	if topo.Recipe != "" || topo.ActiveCount != 0 {
		t.Fatalf("cleared topology header = %+v, want empty recipe and activeCount=0", topo)
	}
	if slices.ContainsFunc(topo.Nodes, func(n rpc.TopologyNode) bool { return n.ID == entry }) {
		t.Fatalf("cleared topology still contains workflow node %q: %+v", entry, topo.Nodes)
	}
	if len(topo.Nodes) != 1 || topo.Nodes[0].ID != threadID || len(topo.Edges) != 0 {
		t.Fatalf("cleared topology = %+v, want root node %q only", topo, threadID)
	}
}
