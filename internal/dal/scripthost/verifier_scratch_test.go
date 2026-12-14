package scripthost_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/hosttest"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func TestCompileGrantsScratchOnlyToBuiltinBoostVerifier(t *testing.T) {
	t.Parallel()
	boost := boostSource(t)
	lookalike := scripthost.Node{ID: "verify", Role: "verifier", Prompt: "Verify", Writes: []string{".dalgona-verify/**"}, Scratch: true}
	reporter := scripthost.SliceSpec{ID: "report", Role: "verifier", Writes: []string{".dalgona-verify/**"}}
	for _, tc := range []struct {
		name  string
		input scripthost.CompileInput
		want  []string
	}{
		{name: "builtin", input: scripthost.CompileInput{Recipe: "boost", Slices: []scripthost.SliceSpec{reporter}}, want: []string{"verify"}},
		{name: "custom source", input: scripthost.CompileInput{Recipe: "boost", Source: boost}},
		{name: "custom graph", input: scripthost.CompileInput{Recipe: "boost", Graph: &scripthost.Graph{Nodes: []scripthost.Node{lookalike}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan, err := scripthost.Compile(tc.input)
			if err != nil {
				t.Fatal(err)
			}
			if got := scratchNodeIDs(plan); !slices.Equal(got, tc.want) {
				t.Fatalf("scratch nodes = %v, want %v", got, tc.want)
			}
		})
	}
}

func scratchNodeIDs(plan scripthost.CompiledPlan) []string {
	var ids []string
	for _, node := range plan.Graph.Nodes {
		if node.Scratch {
			ids = append(ids, node.ID)
		}
	}
	return ids
}

func TestCustomRecipeCannotDeclareScratch(t *testing.T) {
	t.Parallel()
	source := []byte(`def build(spec):
    return {"recipe": "boost", "nodes": [{"id": "verify", "role": "verifier", "prompt": "Verify", "needs": [], "writes": [".dalgona-verify/**"], "scratch": True}]}
`)
	_, err := scripthost.Compile(scripthost.CompileInput{Recipe: "boost", Source: source})
	if err == nil || !strings.Contains(err.Error(), `unknown member "scratch"`) {
		t.Fatalf("Compile(scratch member) = %v, want unknown member error", err)
	}
}

func TestCustomBoostVerifierPublishesScratchClaim(t *testing.T) {
	t.Parallel()
	report := hosttest.Command(t, "append", ".dalgona-verify/check.log", "report")
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
		h.cfg.Config.Advisor.Enabled = true
		h.cfg.Config.Advisor.Subagents = true
		h.scripts.Mode = config.ToolModeNormal
		h.cfg.OnChildStarted = func(_ *agent.Thread, req agent.TaskRequest) {
			if strings.HasPrefix(req.Prompt, "Run independent oracle verification") {
				h.model.push(toolCall("report", "exec", fmt.Sprintf(`{"command":%q}`, report)), yield("result", `"reported"`))
			}
		}
	})
	initTestGitRepo(t, h.cwd)
	plan, err := scripthost.Compile(scripthost.CompileInput{Recipe: "boost", Source: boostSource(t)})
	if err != nil {
		t.Fatal(err)
	}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{}); err != nil {
		t.Fatalf("Run = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(h.cwd, ".dalgona-verify", "check.log"))
	if err != nil || string(data) != "report\n" {
		t.Fatalf("custom verifier report = %q, %v; want published report", data, err)
	}
}

func TestRecoveredVerifierKeepsCompiledScratchPolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		source    []byte
		published bool
	}{
		{name: "builtin"},
		{name: "custom", source: boostSource(t), published: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			node := compiledVerifyNode(t, tc.source)
			h := newHarness(t, func(h *harness) {
				h.cfg.Product = config.ProductDal
				h.cfg.Config.Product = config.ProductDal
			})
			initTestGitRepo(t, h.cwd)
			h.model.routes[node.Prompt] = []reply{yield("verify", `"checked"`)}
			if err := recoverScratchVerifier(t, h, node); err != nil {
				t.Fatalf("recovery = %v", err)
			}
			_, statErr := os.Stat(filepath.Join(h.cwd, ".dalgona-verify", "check.log"))
			if published := statErr == nil; published != tc.published {
				t.Fatalf("scratch published = %v (%v), want %v", published, statErr, tc.published)
			}
		})
	}
}

func boostSource(t *testing.T) []byte {
	t.Helper()
	source, err := scripthost.RecipeSource("boost")
	if err != nil {
		t.Fatal(err)
	}
	return source
}

func compiledVerifyNode(t *testing.T, source []byte) scripthost.Node {
	t.Helper()
	plan, err := scripthost.Compile(scripthost.CompileInput{Recipe: "boost", Source: source})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(plan.Graph.Nodes, func(node scripthost.Node) bool { return node.ID == "verify" })
	if i < 0 {
		t.Fatal("boost compiled without a verify node")
	}
	node := plan.Graph.Nodes[i]
	node.Needs = nil
	return node
}

func recoverScratchVerifier(t *testing.T, h *harness, node scripthost.Node) error {
	t.Helper()
	parent, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	return parent.RunExternalTurn(t.Context(), "run recover", func(ctx context.Context) error {
		if stageErr := stageScratchVerifier(t, ctx, h, parent, node); stageErr != nil {
			return stageErr
		}
		return scripthost.New(h.scripts)(parent).(agent.ExternalTurnResumer).ResumeExternalTurn(ctx)
	})
}

func stageScratchVerifier(t *testing.T, ctx context.Context, h *harness, parent *agent.Thread, node scripthost.Node) error {
	t.Helper()
	ws, err := scripthost.ResolveRecipeWorkspace(h.cwd)
	if err != nil {
		return err
	}
	base, err := scripthost.SnapshotTreeCommit(ctx, ws.Root, t.TempDir())
	if err != nil {
		return err
	}
	wt, err := ws.CreateNodeWorktree(ctx, t.TempDir(), node.ID, base)
	if err != nil {
		return err
	}
	if err = h.recordYieldedWriter(ctx, parent, ws, wt, node); err != nil {
		return err
	}
	scratch := filepath.Join(wt.Workspace(ws), ".dalgona-verify")
	if err = os.MkdirAll(scratch, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(scratch, "check.log"), []byte("checked\n"), 0o600)
}
