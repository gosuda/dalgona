package agent

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func journaledStart(t *testing.T, events []event.Seqd, callID string) event.ToolStarted {
	t.Helper()
	for _, item := range events {
		if value, ok := item.Event.(event.ToolStarted); ok && value.CallID == callID {
			return value
		}
	}
	t.Fatalf("no tool.started for %s", callID)
	return event.ToolStarted{}
}

func TestExecStartJournalsItsCommandLine(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	events := runCalls(t, h,
		call{id: "x", name: "exec", args: `{"command":"echo hi","cwd":"."}`},
		call{id: "r", name: "read", args: `{"path":"a.txt"}`},
	)
	if got := journaledStart(t, events, "x"); got.Command != "echo hi" || got.Cwd != "." {
		t.Fatalf("exec start = %+v, want command echo hi in cwd .", got)
	}
	if got := journaledStart(t, events, "r"); got.Command != "" || got.Cwd != "" {
		t.Fatalf("read start = %+v, want no command line", got)
	}
}

func TestLongExecStartKeepsArgumentsInABlob(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	command := "true #" + strings.Repeat("x", event.MaxInlineBytes)
	events := runCalls(t, h, call{id: "x", name: "exec", args: `{"command":"` + command + `"}`})
	got := journaledStart(t, events, "x")
	if got.ArgsBlob == nil || len(got.Args) != 0 {
		t.Fatalf("exec start = %d inline argument bytes, blob %v; want the arguments in a blob", len(got.Args), got.ArgsBlob)
	}
	if len(got.Command) > event.MaxCommandBytes || !strings.HasSuffix(got.Command, "[truncated]") || !strings.HasPrefix(command, strings.TrimSuffix(got.Command, "[truncated]")) {
		t.Fatalf("journaled command = %d bytes, want a cut prefix of at most %d bytes", len(got.Command), event.MaxCommandBytes)
	}
}
