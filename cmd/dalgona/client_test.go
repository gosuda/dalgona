//go:build unix

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func fakeHerdr(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n" +
		"if [ \"$2\" = split ]; then printf '{\"result\":{\"pane\":{\"pane_id\":\"pane-child\"}}}'; fi\n"
	if err := os.WriteFile(filepath.Join(dir, "herdr"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func herdrEnv(key string) string {
	return map[string]string{"HERDR_ENV": "1", "HERDR_PANE_ID": "pane-main"}[key]
}

func TestHerdrReportsStatusChildrenAndRelease(t *testing.T) {
	log := fakeHerdr(t)
	var env app.CLIEnv
	release := attachHerdr(t.Context(), &env, config.HerdrConfig{SubagentPanes: true}, herdrEnv)
	for _, status := range []app.Status{
		{State: "idle"},
		{State: "running", Seq: 3, ThreadID: "thread-a"},
		{State: "awaiting approval", Seq: 7, ThreadID: "thread-a"},
		{State: "running", Seq: 9, ThreadID: "thread-a"},
		{State: "running", Seq: 9, ThreadID: "thread-a"},
		{State: "idle", Seq: 4, ThreadID: "thread-a"},
		{State: "idle", Seq: 2, ThreadID: "thread-b"},
	} {
		env.OnStatus(status)
	}
	env.OnChildSpawned("thread-child", "/work")
	release()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(data)), "\n")
	report := func(state, seq, thread string) string {
		return "pane report-agent pane-main --source dalgona --agent dalgona --state " + state + " --seq " + seq +
			" --agent-session-id " + thread + " -- dalgona --local --resume " + thread
	}
	allowed := map[string]bool{
		report("working", "3", "thread-a"): true, report("blocked", "7", "thread-a"): true,
		report("working", "9", "thread-a"): true, report("idle", "2", "thread-b"): true,
		"pane split --current --direction right --cwd /work --no-focus": true,
		"pane run pane-child dalgona --local --resume thread-child":     true,
	}
	for _, line := range got[:len(got)-1] {
		if !allowed[line] {
			t.Fatalf("unexpected herdr call %q in:\n%s", line, data)
		}
	}
	for _, want := range []string{report("working", "9", "thread-a"), report("idle", "2", "thread-b"), "pane run pane-child dalgona --local --resume thread-child"} {
		if !slices.Contains(got, want) {
			t.Fatalf("herdr calls lack %q:\n%s", want, data)
		}
	}
	if last := got[len(got)-1]; last != "pane release-agent pane-main --source dalgona --agent dalgona" {
		t.Fatalf("last herdr call = %q, want the release", last)
	}
	requireMonotonicSeq(t, got)
}

func requireMonotonicSeq(t *testing.T, lines []string) {
	t.Helper()
	last := map[string]uint64{}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 13 || fields[1] != "report-agent" {
			continue
		}
		seq, err := strconv.ParseUint(fields[10], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		thread := fields[12]
		if seq < last[thread] {
			t.Fatalf("seq for %s went from %d to %d", thread, last[thread], seq)
		}
		last[thread] = seq
	}
}

func TestHerdrResetsSequenceWhenTheThreadChanges(t *testing.T) {
	log := fakeHerdr(t)
	var env app.CLIEnv
	release := attachHerdr(t.Context(), &env, config.HerdrConfig{}, herdrEnv)
	env.OnStatus(app.Status{State: "running", Seq: 9, ThreadID: "thread-a"})
	waitForCalls(t, log, 1)
	env.OnStatus(app.Status{State: "idle", Seq: 2, ThreadID: "thread-b"})
	waitForCalls(t, log, 2)
	env.OnStatus(app.Status{State: "working", Seq: 3, ThreadID: "thread-a"})
	release()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 || !strings.Contains(lines[2], "--seq 3 --agent-session-id thread-a") {
		t.Fatalf("herdr calls after switching back to thread-a:\n%s", data)
	}
}

func TestHerdrReportsTheMostRecentlySelectedMachineLast(t *testing.T) {
	t.Parallel()
	worker := &herdrWorker{wake: make(chan struct{}, 1), pending: make(map[[2]string]app.Status)}
	a := app.Status{Endpoint: "local", State: "running", Seq: 3, ThreadID: "same-thread"}
	b := app.Status{Endpoint: "remote", Remote: "remote", State: "awaiting approval", Seq: 9, ThreadID: "same-thread"}
	aNew := app.Status{Endpoint: "local", State: "idle", Seq: 4, ThreadID: "same-thread"}
	worker.status(a)
	worker.status(b)
	worker.status(aNew)
	reports, _ := worker.take()
	if want := []app.Status{b, aNew}; !slices.Equal(reports, want) {
		t.Fatalf("queued reports = %+v, want B then current machine A: %+v", reports, want)
	}
}

func waitForCalls(t *testing.T, log string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(log)
		if err == nil && strings.Count(string(data), "\n") >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("herdr never received %d calls", want)
}

func hangingHerdr(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n" +
		"if [ \"$2\" = report-agent ]; then exec sleep 30; fi\n" +
		"if [ \"$2\" = split ]; then printf '{\"result\":{\"pane\":{\"pane_id\":\"pane-child\"}}}'; fi\n"
	if err := os.WriteFile(filepath.Join(dir, "herdr"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func shortenHerdrTimeout(t *testing.T, limit time.Duration) {
	t.Helper()
	saved := herdrCallTimeout
	herdrCallTimeout = limit
	t.Cleanup(func() { herdrCallTimeout = saved })
}

func TestHerdrCommandTimesOut(t *testing.T) {
	log := hangingHerdr(t)
	shortenHerdrTimeout(t, 300*time.Millisecond)
	var env app.CLIEnv
	release := attachHerdr(t.Context(), &env, config.HerdrConfig{SubagentPanes: true}, herdrEnv)
	defer release()
	env.OnStatus(app.Status{State: "running", Seq: 1, ThreadID: "thread-a"})
	waitForCalls(t, log, 1)
	env.OnChildSpawned("thread-child", "/work")
	waitForCalls(t, log, 3)
}

func TestHerdrExitWaitsThenCancelsThenReleases(t *testing.T) {
	log := hangingHerdr(t)
	limit := 300 * time.Millisecond
	shortenHerdrTimeout(t, limit)
	var env app.CLIEnv
	release := attachHerdr(t.Context(), &env, config.HerdrConfig{}, herdrEnv)
	const threads = 20
	for i := range threads {
		env.OnStatus(app.Status{State: "running", Seq: 1, ThreadID: "thread-" + strconv.Itoa(i)})
	}
	waitForCalls(t, log, 1)
	begin := time.Now()
	release()
	waited := time.Since(begin)
	if waited < limit || waited >= threads*limit/2 {
		t.Fatalf("release took %v, want at least the %v wait and far less than %v of queued reports", waited, limit, threads*limit)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if last := lines[len(lines)-1]; last != "pane release-agent pane-main --source dalgona --agent dalgona" {
		t.Fatalf("last herdr call = %q, want the release:\n%s", last, data)
	}
}

func TestHerdrDropsPaneRequestsBeyondSixtyFour(t *testing.T) {
	t.Parallel()
	worker := &herdrWorker{wake: make(chan struct{}, 1), pending: make(map[[2]string]app.Status)}
	for i := range 65 {
		worker.childSpawned("child-"+strconv.Itoa(i), "/work")
	}
	_, panes := worker.take()
	if len(panes) != 64 || panes[0] != [2]string{"child-0", "/work"} || panes[63] != [2]string{"child-63", "/work"} {
		t.Fatalf("queued %d panes (first %v, last %v), want child-0 through child-63", len(panes), panes[:min(1, len(panes))], panes[max(0, len(panes)-1):])
	}
}

func TestHerdrSubagentPanesOffSkipsSplit(t *testing.T) {
	fakeHerdr(t)
	var env app.CLIEnv
	release := attachHerdr(t.Context(), &env, config.HerdrConfig{}, herdrEnv)
	defer release()
	if env.OnChildSpawned != nil {
		t.Fatal("child panes wired although [herdr] subagent_panes is false")
	}
	if env.OnStatus == nil {
		t.Fatal("status reports not wired inside herdr")
	}
}

func TestHerdrOutsideHerdrWiresNothing(t *testing.T) {
	var env app.CLIEnv
	release := attachHerdr(t.Context(), &env, config.HerdrConfig{SubagentPanes: true}, func(string) string { return "" })
	release()
	if env.OnStatus != nil || env.OnChildSpawned != nil {
		t.Fatal("herdr hooks wired outside herdr")
	}
}

func TestLocalSessionStartsOnlyBeforeItsFirstConnection(t *testing.T) {
	home := shortDaemonHome(t)
	marker := filepath.Join(home, "started")
	exe := filepath.Join(home, "start-daemon")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nprintf started > \"$DALGONA_HOME/started\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DALGONA_HOME", home)
	session := client.Local(home, client.Backend{Path: exe, Build: config.Build()})
	defer func() { _ = session.Close() }()
	dial := sessionDialer(session)
	initial, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if conn, err := dial(initial); err == nil {
		_ = conn.Close()
		t.Fatal("startup without a listening daemon succeeded")
	}
	stop, done := startFakeDaemon(t, home, config.Build(), os.Getpid(), nil)
	requireDaemonMarker(t, marker, "initial connection did not start the daemon")
	conn := dialDaemon(t, dial)
	_ = conn.Close()
	conn = dialDaemon(t, dial)
	_ = conn.Close()
	stopFakeDaemon(t, stop, done)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	conn, err := dial(ctx)
	if conn != nil {
		_ = conn.Close()
		t.Fatal("reconnect succeeded with daemon down")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reconnect error = %v, want missing socket without startup", err)
	}
	requireNoDaemonMarker(t, marker)
	stop, done = startFakeDaemon(t, home, config.Build(), os.Getpid(), nil)
	defer stopFakeDaemon(t, stop, done)
	conn, err = dial(t.Context())
	if err != nil {
		t.Fatalf("reconnect after external restart: %v", err)
	}
	_ = conn.Close()
}

func dialDaemon(t *testing.T, dial func(context.Context) (net.Conn, error)) net.Conn {
	t.Helper()
	conn, err := dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func requireDaemonMarker(t *testing.T, marker, failure string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(failure)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireNoDaemonMarker(t *testing.T, marker string) {
	t.Helper()
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reconnect started a replacement daemon: marker error = %v", err)
	}
}
