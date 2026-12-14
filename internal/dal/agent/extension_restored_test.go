package agent

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type nestedEcho struct {
	baseExtension
	thread *Thread
	header string
	result chan error
}

func (e nestedEcho) TurnEnd(ctx context.Context, _, _ string) error {
	err := e.echo(ctx)
	e.result <- err
	return err
}

func (e nestedEcho) echo(ctx context.Context) error {
	source, err := e.thread.PutBlob([]byte("echo the header"))
	if err != nil {
		return err
	}
	started := event.ScriptStarted{RunID: "run-1", SourceBlob: source, Entry: "main", Args: jsontext.Value("{}")}
	if err := e.thread.Append(ctx, started); err != nil {
		return err
	}
	args, _ := jsontext.AppendQuote([]byte(`{"command":`), echoReferenceHeader(e.header))
	nested := e.thread.RunNestedCall(ctx, event.ToolCall{ID: "run-1/1", Name: "exec", Args: jsontext.Value(append(args, '}'))})
	completed := event.ScriptCompleted{RunID: "run-1", OK: true, Value: jsontext.Value("null")}
	return errors.Join(nested, e.thread.Append(ctx, completed))
}

func TestRestoredReferenceIsNotBoundByNestedEcho(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("f.txt", "one\ntwo\n")
	h.model.push(calls(call{id: "r1", name: "read", args: `{"path":"f.txt"}`}), text("read"))
	thread := h.start()
	h.submit(thread, "read the file")
	h.waitIdle(thread)
	old := soleDeliveredRef(t, h.events(thread.ID()), "r1")
	if err := h.host.Close(); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	h.cfg.Extension = func(th *Thread) Extension {
		return nestedEcho{thread: th, header: "[f.txt@" + old + "]", result: result}
	}
	h.host = h.newHost()
	reopened, err := h.host.Resume(t.Context(), thread.ID())
	if err != nil {
		t.Fatal(err)
	}
	h.model.push(text("done"))
	h.submit(reopened, "go")
	awaitHook(t, result)
	h.waitIdle(reopened)
	events := h.events(thread.ID())
	if echoed := completedOutputs(events)["run-1/1"].Output; !slices.Contains(deliveredRefs(echoed), old) {
		t.Fatalf("agent: precondition failed: the nested exec output holds no header for the old reference: %q", echoed)
	}
	horizon := snapshot.Evidence{Consumer: snapshot.ConsumerEvaluator, Cutoff: uint64(len(events))}
	requireUnknownReference(t, reopened.snapshots.Eligible(old, horizon), "old-boot reference after a nested exec echo of its header")
}
