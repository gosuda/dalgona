//go:build unix

package herdr

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
)

func fakeExecutable(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "argv.log")
	binary := filepath.Join(dir, "herdr")
	script := "#!/bin/sh\n{ printf '%s\\n' \"$@\"; printf '%s\\n' --end--; } >> '" + record + "'\n" + body
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary, record
}

func executableSetup(binary string, limit time.Duration) setup {
	_, now := clockAt(clockStart)
	return setup{
		product: Dalgona, getenv: herdrEnv(map[string]string{"HERDR_BIN_PATH": binary}), run: execute,
		seq: &sequence{now: now}, limit: limit, logf: func(string, ...any) {},
	}
}

func readRecords(t *testing.T, record string) [][]string {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var calls [][]string
	for chunk := range strings.SplitSeq(string(data), "--end--\n") {
		if chunk != "" {
			calls = append(calls, strings.Split(strings.TrimSuffix(chunk, "\n"), "\n"))
		}
	}
	return calls
}

func waitRecords(t *testing.T, record string, want int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for len(readRecords(t, record)) < want {
		if time.Now().After(deadline) {
			t.Fatalf("herdr executable recorded fewer than %d calls", want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestExecutableReceivesEachArgumentWhole(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, "")
	runTUI(t, executableSetup(binary, callLimit), func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "e", Remote: "build box", State: "running", Seq: 1, ThreadID: "thread-a"})
	})
	requireArgv(t, readRecords(t, record), [][]string{
		{
			"pane", "report-agent", testPane, "--source", "dalgona", "--agent", "dalgona", "--state", "working", "--seq", seqArg(0),
			"--agent-session-id", "remote:9:build boxthread-a", "--", "dalgona", "--remote", "build box", "--resume", "thread-a",
		},
		{"pane", "release-agent", testPane, "--source", "dalgona", "--agent", "dalgona", "--seq", seqArg(1)},
	})
}

func TestHungExecutableIsStoppedAtTheLimit(t *testing.T) {
	t.Parallel()
	binary, record := fakeExecutable(t, "if [ \"$2\" = report-agent ]; then exec sleep 30; fi\n")
	limit := 2 * time.Second
	var begin time.Time
	runTUI(t, executableSetup(binary, limit), func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
		waitRecords(t, record, 1)
		begin = time.Now()
	})
	if waited := time.Since(begin); waited >= 20*time.Second {
		t.Fatalf("a hung herdr held the exit for %v; the %v limit never stopped it", waited, limit)
	}
	calls := readRecords(t, record)
	if !slices.Equal(calls[len(calls)-1][:2], []string{"pane", "release-agent"}) {
		t.Fatalf("hung report blocked the release:\n%s", formatArgv(calls))
	}
}
