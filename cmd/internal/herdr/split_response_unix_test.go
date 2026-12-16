//go:build unix

package herdr

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIncompleteSplitNeverStartsPane(t *testing.T) {
	t.Parallel()
	const valid = `{"result":{"pane":{"pane_id":"p1"}}}`
	for end := range len(valid) {
		t.Run("prefix-"+strconv.Itoa(end), func(t *testing.T) {
			t.Parallel()
			checkSplitCommand(t, valid[:end], "")
		})
	}
	for name, reply := range map[string]string{
		"second-object":    valid + "\n{}",
		"junk":             valid + "x",
		"duplicate-result": valid[:len(valid)-1] + `,"result":{}}`,
		"over-limit":       valid + strings.Repeat(" ", 65537-len(valid)),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkSplitCommand(t, reply, "")
		})
	}
	t.Run("at-limit", func(t *testing.T) {
		t.Parallel()
		checkSplitCommand(t, valid+strings.Repeat(" ", 65536-len(valid)), "p1")
	})
	t.Run("siblings", func(t *testing.T) {
		t.Parallel()
		checkSplitCommand(t, `{"pane_id":"wrong","result":{"pane":{"other":[],"pane_id":"p1","more":{}},"extra":true},"last":0}`, "p1")
	})
}

func checkSplitCommand(t *testing.T, reply, wantID string) {
	t.Helper()
	binary, record := fakeExecutable(t, `if [ "$2" = split ]; then printf '%s' '`+reply+`'; fi`)
	f := newFakeHerdr()
	s := executableSetup(binary, time.Second)
	s.logf = f.logf
	s.reporter().subagentPane(t.Context(), "child-1", "/workspace")
	want := [][]string{{"pane", "split", testPane, "--direction", "right", "--cwd", "/workspace", "--no-focus"}}
	wantFailures := int32(1)
	if wantID != "" {
		wantFailures = 0
		want = append(want, []string{"pane", "run", wantID, "dalgona --local --resume child-1"})
	}
	requireArgv(t, readRecords(t, record), want)
	if got := f.failures.Load(); got != wantFailures {
		t.Fatalf("logged %d failures for %d expected commands", got, len(want))
	}
}
