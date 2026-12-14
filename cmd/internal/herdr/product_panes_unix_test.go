//go:build unix

package herdr

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/app"
)

func TestWrapRejectsDalPaneOptInWithoutLosingChildEvent(t *testing.T) {
	binary, record := fakeExecutable(t, `if [ "$2" = split ]; then printf '%s' '{"result":{"pane":{"pane_id":"p1"}}}'; fi`)
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_BIN_PATH", binary)
	t.Setenv("HERDR_SOCKET_PATH", "/socket")
	t.Setenv("HERDR_PANE_ID", "parent")
	var child string
	backend := Wrap(Dal, true, func(_ context.Context, opts app.TUIOptions) error {
		opts.OnStatus(app.Status{ThreadID: "main", State: "running"})
		opts.OnChildSpawned("child", "/workspace")
		return nil
	})
	opts := app.TUIOptions{OnChildSpawned: func(id, _ string) { child = id }}
	if err := backend(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	var commands []string
	for _, args := range readRecords(t, record) {
		commands = append(commands, args[1])
	}
	if child != "child" || !slices.Equal(commands, []string{"report-agent", "release-agent"}) {
		t.Fatalf("dal cannot attach another process: child=%q, commands=%v", child, commands)
	}
}

func TestWrapOmitsOnlyOverBudgetMultibyteResume(t *testing.T) {
	for _, size := range []int{8191, 8192, 8193} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			checkRemoteResumeSize(t, size)
		})
	}
}

func checkRemoteResumeSize(t *testing.T, size int) {
	t.Helper()
	binary, record := fakeExecutable(t, "")
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_BIN_PATH", binary)
	t.Setenv("HERDR_SOCKET_PATH", "/socket")
	t.Setenv("HERDR_PANE_ID", "parent")
	thread := strings.Repeat("a", size-26)
	backend := func(_ context.Context, opts app.TUIOptions) error {
		opts.OnStatus(app.Status{ThreadID: thread, Remote: "星", Endpoint: "east", State: "running"})
		return nil
	}
	if err := Wrap(Dalgona, false, backend)(t.Context(), app.TUIOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := readRecords(t, record)
	if len(calls) != 2 || calls[0][1] != "report-agent" || calls[1][1] != "release-agent" {
		t.Fatalf("size=%d: calls=%d", size, len(calls))
	}
	want := []string{"remote:3:星" + thread}
	if size <= 8192 {
		want = append(want, "--", "dalgona", "--remote", "星", "--resume", thread)
	}
	idx := slices.Index(calls[0], "--agent-session-id")
	if idx < 0 {
		t.Fatalf("size=%d: --agent-session-id not found in %d arguments", size, len(calls[0]))
	}
	got := calls[0][idx+1:]
	if !slices.Equal(got, want) {
		t.Fatalf("size=%d: got %d arguments after --agent-session-id, want %d", size, len(got), len(want))
	}
}
