package scripthost_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func TestRecipeRecoveryUsesOriginalWriterWorktree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ mode, wantErr string }{
		{mode: "intact"},
		{mode: "missing", wantErr: "missing original worktree"},
		{mode: "outside", wantErr: "wrote outside its claims"},
		{mode: "recreated", wantErr: "not its original creation"},
		{mode: "anonymous", wantErr: "invalid worktree identity"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, func(h *harness) {
				h.cfg.Product = config.ProductDal
				h.cfg.Config.Product = config.ProductDal
			})
			initTestGitRepo(t, h.cwd)
			h.model.routes["Change file"] = []reply{yield("writer", `"done"`)}
			err := recoverYieldedWriter(t, h, tc.mode)
			if got := h.model.requests("Change file"); got != 1 {
				t.Fatalf("writer requests = %d, want one", got)
			}
			data, readErr := os.ReadFile(filepath.Join(h.cwd, "result.txt"))
			checkWriterRecovery(t, tc.wantErr, err, data, readErr)
		})
	}
}

func recoverYieldedWriter(t *testing.T, h *harness, mode string) error {
	t.Helper()
	parent, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	return parent.RunExternalTurn(t.Context(), "run recover", func(ctx context.Context) error {
		if stageErr := stageYieldedWriter(t, ctx, h, parent, mode); stageErr != nil {
			return stageErr
		}
		return scripthost.New(h.scripts)(parent).(agent.ExternalTurnResumer).ResumeExternalTurn(ctx)
	})
}

func checkWriterRecovery(t *testing.T, wantErr string, err error, data []byte, readErr error) {
	t.Helper()
	if wantErr == "" {
		if err != nil || readErr != nil || string(data) != "from writer\n" {
			t.Fatalf("recovery = %v, result = %q, %v", err, data, readErr)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), wantErr) || !errors.Is(readErr, os.ErrNotExist) {
		t.Fatalf("recovery = %v, want %q and no applied file, read = %v", err, wantErr, readErr)
	}
}

func stageYieldedWriter(t *testing.T, ctx context.Context, h *harness, parent *agent.Thread, mode string) error {
	t.Helper()
	ws, err := scripthost.ResolveRecipeWorkspace(h.cwd)
	if err != nil {
		return err
	}
	base, err := scripthost.SnapshotTreeCommit(ctx, ws.Root, t.TempDir())
	if err != nil {
		return err
	}
	wt, err := ws.CreateNodeWorktree(ctx, t.TempDir(), "edit", base)
	if err != nil {
		return err
	}
	recorded := wt
	if mode == "anonymous" {
		recorded.ID = ""
	}
	node := scripthost.Node{ID: "edit", Prompt: "Change file", Writes: []string{"result.txt"}}
	if err = h.recordYieldedWriter(ctx, parent, ws, recorded, node); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(wt.Dir, "result.txt"), []byte("from writer\n"), 0o600); err != nil {
		return err
	}
	return disturbWriterWorktree(ctx, ws, wt, mode)
}

func disturbWriterWorktree(ctx context.Context, ws scripthost.RecipeWorkspace, wt scripthost.NodeWorktree, mode string) error {
	switch mode {
	case "missing":
		wt.Remove(ws)
	case "outside":
		return os.WriteFile(filepath.Join(wt.Dir, "other.txt"), []byte("bad\n"), 0o600)
	case "recreated":
		scripthost.RemoveWorktree(ws.Root, wt.Dir)
		if err := scripthost.CreateWorktree(ctx, ws.Root, wt.Dir, wt.Base); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(wt.Dir, "result.txt"), []byte("from writer\n"), 0o600)
	}
	return nil
}

func (h *harness) recordYieldedWriter(ctx context.Context, parent *agent.Thread, ws scripthost.RecipeWorkspace, wt scripthost.NodeWorktree, node scripthost.Node) error {
	fx := scripthost.NewEffects(parent, h.scripts)
	source, err := json.Marshal(scripthost.CompiledPlan{Recipe: "recover", Graph: scripthost.Graph{Nodes: []scripthost.Node{node}}})
	if err != nil {
		return err
	}
	if _, _, err = fx.Started(script.RunStart{ID: "recover", Source: source, Entry: "recover", Args: jsontext.Value("null")}); err != nil {
		return err
	}
	raw, err := json.Marshal(wt)
	if err != nil {
		return err
	}
	workspace := script.Slot{Run: "recover", N: 65, Op: "worktree", ArgsSHA: script.ArgsSHA(jsontext.Value(quoted(node.ID + "\n" + ws.Root + "\n" + ws.Subdir)))}
	if err = fx.Record(workspace, raw); err != nil {
		return err
	}
	child, err := parent.StartChild(ctx, "recover/1", agent.TaskRequest{Prompt: node.Prompt, Cwd: wt.Workspace(ws)})
	if err != nil {
		return err
	}
	spawn := script.Slot{Run: "recover", N: 1, Op: "spawn", ArgsSHA: script.ArgsSHA(jsontext.Value(quoted(node.ID + "\n" + node.Prompt)))}
	if err = fx.Record(spawn, jsontext.Value(quoted(child))); err != nil {
		return err
	}
	_, err = parent.ChildText(ctx, child)
	return err
}
