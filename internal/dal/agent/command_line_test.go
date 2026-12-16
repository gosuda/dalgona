package agent

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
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

func requireCutFieldsMasked(t *testing.T, started event.ToolStarted, prefix string) {
	t.Helper()
	for _, field := range []string{started.Command, started.Cwd} {
		if !strings.HasPrefix(field, prefix+"{{secret:") || len(field) > event.MaxCommandBytes {
			t.Fatal("command or directory cut exposed an unmasked prefix or dropped safe text")
		}
	}
}

func TestExecStartMasksBeforeCutAndKeepsPreparedInput(t *testing.T) {
	t.Parallel()
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`boundary-[a-z]{30}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	w := worker{t: h.start(), turnID: "turn"}
	prefix := strings.Repeat("x", event.MaxCommandBytes-28) + "/"
	probe := `boundary-\u0061` + strings.Repeat("a", 29)
	for _, tail := range []string{"", strings.Repeat("x", event.MaxInlineBytes)} {
		input := `{"command":"` + prefix + probe + tail + `","cwd":"` + prefix + probe + `"}`
		p := &prepared{call: event.ToolCall{ID: "c", Name: "exec"}, class: tool.ClassExec, args: jsontext.Value(input)}
		started, err := w.started(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		requireCutFieldsMasked(t, started, prefix)
		retained, err := w.t.LoadRaw(started.Args, started.ArgsBlob)
		if err != nil || string(retained) != input || string(p.toolCall().Args) != input {
			t.Fatalf("display masking changed the prepared invocation or stored arguments: %v", err)
		}
	}
}

func TestExecStartMaskFailurePublishesNoCommand(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	store, err := auth.NewWithPatterns(home, []string{`boundary-[a-z]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	w := worker{t: h.start(), turnID: "turn"}
	breakAuthHome(t, home)
	p := &prepared{call: event.ToolCall{ID: "c", Name: "exec"}, class: tool.ClassExec, args: jsontext.Value(`{"command":"run","cwd":"boundary-abcdefgh"}`)}
	started, err := w.started(p, nil)
	if err == nil || started.Command != "" || started.Cwd != "" || started.ArgsBlob != nil || len(started.Args) != 0 {
		t.Fatal("failed directory mask allowed the start record to escape")
	}
}
