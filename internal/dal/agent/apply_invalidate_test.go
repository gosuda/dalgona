package agent

import (
	"context"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/patch"
	"github.com/gosuda/dalgona/internal/dal/tool/read"
)

type appliedCutEditor struct {
	patch.Editor
	cut    func()
	output *string
}

func (e appliedCutEditor) Plan(ctx context.Context, call tool.Call, env tool.Env) (tool.Plan, error) {
	plan, err := e.Editor.Plan(ctx, call, env)
	if err != nil || plan.Apply == nil {
		return plan, err
	}
	apply := plan.Apply
	plan.Apply = func(ctx context.Context) (tool.Result, error) {
		result, applyErr := apply(ctx)
		*e.output = string(result.Output)
		e.cut()
		return result, applyErr
	}
	return plan, nil
}

func appliedCutHarness(t *testing.T, output *string) *harness {
	t.Helper()
	editor, ok := patch.New("hashline-light").(patch.Editor)
	if !ok {
		t.Fatal("patch.New did not return a patch.Editor")
	}
	h := newHarness(t, func(h *harness) {
		cut := appliedCutEditor{Editor: editor, cut: func() { _ = h.journal.Close() }, output: output}
		h.cfg.Tools = func(context.Context, string, string) ([]tool.Tool, error) {
			return []tool.Tool{read.New(), cut}, nil
		}
	})
	h.model.route = resolveReferences(h.model)
	return h
}

func TestUnjournaledApplyInvalidatesTouchedPaths(t *testing.T) {
	t.Parallel()
	t.Run("create", func(t *testing.T) {
		t.Parallel()
		var output string
		h := appliedCutHarness(t, &output)
		h.model.push(calls(call{id: "c1", name: "patch", args: createCall}), text("no effect"))
		thread := h.start()
		h.submit(thread, "create the file")
		h.waitIdle(thread)
		requireInvalidated(t, thread, output, "n.txt", h.read("n.txt"))
	})
	t.Run("rename destination", func(t *testing.T) {
		t.Parallel()
		var output string
		h := appliedCutHarness(t, &output)
		h.write("a.txt", threeLines)
		h.model.push(
			calls(call{id: "r1", name: "read", args: `{"path":"a.txt"}`}),
			calls(call{id: "c1", name: "patch", args: `{"input":"[a.txt@{ref:a.txt}]\nMV b.txt\n"}`}),
			text("no effect"),
		)
		thread := h.start()
		h.submit(thread, "rename the file")
		h.waitIdle(thread)
		requireInvalidated(t, thread, output, "b.txt", h.read("b.txt"))
	})
}

func requireInvalidated(t *testing.T, thread *Thread, output, path, current string) {
	t.Helper()
	ref := headerReference([]byte(output), path, "")
	if ref == "" {
		t.Fatalf("applied output %q names no reference for %s", output, path)
	}
	if thread.snapshots.Unchanged(ref, path, []byte(current)) {
		t.Fatalf("reference %s for %s stayed current after the journal refused the result", ref, path)
	}
}
