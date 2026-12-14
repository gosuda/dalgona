package scripthost_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func initTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.name", "Test"},
		{"config", "user.email", "test@example.invalid"},
		{"commit", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func TestScriptRunMasksRegisteredSecretsInJournalAndBlobs(t *testing.T) {
	t.Parallel()
	secretVal := strings.Join([]string{"sk", "ant", "api03", "recipepromptsecret987654"}, "-")
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if setErr := store.SetAPIKey("anthropic", secretVal); setErr != nil {
		t.Fatal(setErr)
	}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
	})
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "secret-check",
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "inspect", Role: "explorer", Prompt: "inspect token=" + secretVal},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawArgs := jsontext.Value(`{"token":"` + secretVal + `"}`)
	_, err = scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{
		Args: rawArgs,
		Worker: func(_ context.Context, _ scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
			return scripthost.WorkerOutput{Text: "echo:" + secretVal}, nil
		},
	})
	if err != nil {
		t.Fatalf("Run = %v", err)
	}
	assertNoSecretInScriptEvents(t, h, thread, secretVal)
}

func assertNoSecretInScriptEvents(t *testing.T, h *harness, thread *agent.Thread, secretVal string) {
	t.Helper()
	sawStart, sawDone := false, false
	for _, item := range h.events(thread.ID()) {
		switch ev := item.Event.(type) {
		case event.ScriptStarted:
			sawStart = true
			assertScriptStartedMasked(t, thread, ev, secretVal)
		case event.ScriptCompleted:
			sawDone = true
			assertScriptCompletedMasked(t, thread, ev, secretVal)
		}
	}
	if !sawStart || !sawDone {
		t.Fatalf("expected ScriptStarted and ScriptCompleted, got start=%v done=%v", sawStart, sawDone)
	}
}

func assertScriptStartedMasked(t *testing.T, thread *agent.Thread, ev event.ScriptStarted, secretVal string) {
	t.Helper()
	src, err := thread.Blob(ev.SourceBlob)
	if err != nil || strings.Contains(string(src), secretVal) {
		t.Fatalf("ScriptStarted source blob leaked secret: err=%v", err)
	}
	args, err := thread.LoadRaw(ev.Args, ev.ArgsBlob)
	if err != nil || strings.Contains(string(args), secretVal) {
		t.Fatalf("ScriptStarted args leaked secret: %q err=%v", string(args), err)
	}
}

func assertScriptCompletedMasked(t *testing.T, thread *agent.Thread, ev event.ScriptCompleted, secretVal string) {
	t.Helper()
	val, err := thread.LoadRaw(ev.Value, ev.ValueBlob)
	if err != nil || strings.Contains(string(val), secretVal) || strings.Contains(ev.Error, secretVal) {
		t.Fatalf("ScriptCompleted leaked secret: val=%q errText=%q err=%v", string(val), ev.Error, err)
	}
}

func TestEmptyWritesDAGNodeRunsWithReadOnlyChildAuthority(t *testing.T) {
	t.Parallel()
	var (
		mu   sync.Mutex
		reqs []agent.TaskRequest
	)
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
		h.cfg.Config.Advisor.Enabled = true
		h.cfg.Config.Advisor.Subagents = true
		h.cfg.OnChildStarted = func(_ *agent.Thread, req agent.TaskRequest) {
			mu.Lock()
			reqs = append(reqs, req)
			mu.Unlock()
		}
	})
	initTestGitRepo(t, h.cwd)
	h.model.routes["Inspect code"] = []reply{yield("y1", `"read-ok"`)}
	h.model.routes["Write code\n\nResult of read_only:\nread-ok"] = []reply{yield("y2", `"write-ok"`)}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "ro-check",
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "read_only", Role: "explorer", Prompt: "Inspect code"},
			{ID: "writer", Role: "builder", Needs: []string{"read_only"}, Prompt: "Write code", Writes: []string{"pkg/**"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{}); err != nil {
		t.Fatalf("Run = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != 2 || !reqs[0].ReadOnly || reqs[1].ReadOnly {
		t.Fatalf("child TaskRequests ReadOnly = [%v, %v], want [true, false]", reqs[0].ReadOnly, reqs[1].ReadOnly)
	}
	if reqs[1].Cwd == "" || reqs[1].Cwd == h.cwd {
		t.Fatalf("writer child Cwd = %q, want isolated worktree", reqs[1].Cwd)
	}
}

func TestBoostVerifierExecutesAgainstIsolatedSnapshot(t *testing.T) {
	t.Parallel()
	var verifierID string
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
		h.cfg.Config.Advisor.Enabled = true
		h.cfg.Config.Advisor.Subagents = true
		h.scripts.Mode = config.ToolModeNormal
		h.cfg.OnChildStarted = func(child *agent.Thread, req agent.TaskRequest) {
			if !strings.HasPrefix(req.Prompt, "Run independent oracle verification") {
				return
			}
			verifierID = child.ID()
			h.model.push(toolCall("check", "exec", `{"command":"mkdir -p .dalgona-verify && git show HEAD:pending.txt > .dalgona-verify/check.log && cat .dalgona-verify/check.log"}`), yield("result", `"checked"`))
		}
	})
	initTestGitRepo(t, h.cwd)
	if err := os.WriteFile(filepath.Join(h.cwd, "pending.txt"), []byte("pending change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scripthost.Compile(scripthost.CompileInput{Recipe: "boost"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scripthost.Run(t.Context(), thread, h.scripts, plan, scripthost.RunSpec{}); err != nil {
		t.Fatal(err)
	}
	assertIsolatedVerification(t, h, verifierID)
}

func assertIsolatedVerification(t *testing.T, h *harness, verifierID string) {
	t.Helper()
	if verifierID == "" {
		t.Fatal("boost did not start a verifier")
	}
	check := outputs(h.events(verifierID))["check"]
	if !check.OK || !strings.Contains(check.Output, "pending change") {
		t.Fatalf("verifier could not inspect the uncommitted change in its worktree snapshot: %+v", check)
	}
	if _, err := os.Stat(filepath.Join(h.cwd, ".dalgona-verify", "check.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verifier scratch escaped its worktree: %v", err)
	}
}

func TestBoostLimitsVerificationWritesToScratch(t *testing.T) {
	t.Parallel()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "boost",
		Slices: []scripthost.SliceSpec{{ID: "inspect", Role: "verifier"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var writes []string
	for _, node := range plan.Graph.Nodes {
		if node.ID == "verify" {
			writes = node.Writes
		} else if len(node.Writes) != 0 {
			t.Errorf("read-only node %q gained writes %v", node.ID, node.Writes)
		}
	}
	if !scripthost.ClaimedByWrites(writes, ".dalgona-verify/check.log") {
		t.Errorf("verifier has no scratch space: %v", writes)
	}
	for _, path := range []string{"internal/core.go", "docs/guide.md", "go.mod"} {
		if scripthost.ClaimedByWrites(writes, path) {
			t.Errorf("verifier may publish changes to %q", path)
		}
	}
}

type cancelOnTurnStart struct {
	mu      sync.Mutex
	updates <-chan agent.Update
	cancel  context.CancelFunc
}

func (c *cancelOnTurnStart) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case update := <-c.updates:
		if _, started := update.Event.(event.TurnStarted); started {
			c.cancel()
			c.updates = nil
		}
	default:
	}
	return time.Now()
}

func TestSuperviseYieldInterruptsAndDrainsChildOnCancel(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	defer close(gate)
	var clock cancelOnTurnStart
	childCreated := make(chan string, 1)
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
		h.cfg.Clock = clock.now
	})
	h.model.routes["Hold forever"] = []reply{{body: text("late").body, gate: gate}}
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	doneErr := startCancelledSuperviseYield(t.Context(), thread, h, &clock, childCreated)
	childID := awaitChildOrError(t, childCreated, doneErr)
	awaitCancelResult(t, doneErr)
	assertChildDrained(t, h.host, childID)
}

func startCancelledSuperviseYield(parentCtx context.Context, thread *agent.Thread, h *harness, clock *cancelOnTurnStart, childCreated chan<- string) <-chan error {
	doneErr := make(chan error, 1)
	go func() {
		doneErr <- thread.RunExternalTurn(parentCtx, "run cancel-check", func(turnCtx context.Context) error {
			fx := scripthost.NewEffects(thread, h.scripts)
			if _, _, startErr := fx.Started(script.RunStart{ID: "cancel-check", Source: []byte("1"), Entry: "cancel-check", Args: jsontext.Value("null")}); startErr != nil {
				return startErr
			}
			innerCtx, innerCancel := context.WithCancel(turnCtx)
			defer innerCancel()
			req := agent.TaskRequest{
				Prompt: "Hold forever",
				OnChildCreated: func(id string) {
					child, err := h.host.Resume(innerCtx, id)
					if err != nil {
						h.t.Error(err)
						innerCancel()
						return
					}
					updates := child.Subscribe()
					h.t.Cleanup(func() { child.Unsubscribe(updates) })
					clock.mu.Lock()
					clock.updates, clock.cancel = updates, innerCancel
					clock.mu.Unlock()
					childCreated <- id
				},
			}
			_, supErr := scripthost.SuperviseYield(innerCtx, thread, "cancel-check/1", req, scripthost.Node{})
			return supErr
		})
	}()
	return doneErr
}

func awaitChildOrError(t *testing.T, childCreated <-chan string, doneErr <-chan error) string {
	t.Helper()
	select {
	case id := <-childCreated:
		return id
	case runErr := <-doneErr:
		t.Fatalf("RunExternalTurn exited before child started: %v", runErr)
	case <-time.After(5 * time.Second):
		t.Fatal("child thread did not start")
	}
	return ""
}

func awaitCancelResult(t *testing.T, doneErr <-chan error) {
	t.Helper()
	select {
	case err := <-doneErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RunExternalTurn = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled SuperviseYield did not return")
	}
}

func assertChildDrained(t *testing.T, host *agent.Host, childID string) {
	t.Helper()
	child, err := host.Resume(t.Context(), childID)
	if err != nil {
		t.Fatal(err)
	}
	status, err := child.Status()
	if err != nil {
		t.Fatal(err)
	}
	if status.Busy || status.Turn != "" {
		t.Fatalf("child still running after cancelled SuperviseYield: %+v", status)
	}
}

func TestRecipeRecoveryPreservesRecordedScriptFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
	})
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	srcBlob, err := thread.PutBlob([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	turnID := "turn-failed-recipe"
	runID := "run-failed-recipe"
	if err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: turnID},
		event.UserMessage{TurnID: turnID, ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: "run broken", Verbatim: true},
		event.ScriptStarted{RunID: runID, SourceBlob: srcBlob, Entry: "broken", Args: jsontext.Value("null")},
		event.ScriptCompleted{RunID: runID, OK: false, Status: string(script.StatusFailed), Error: "node build failed"},
	); err != nil {
		t.Fatal(err)
	}
	ext := scripthost.New(h.scripts)(thread)
	rec, ok := ext.(agent.ExternalTurnResumer)
	if !ok {
		t.Fatal("scripthost extension does not implement ExternalTurnResumer")
	}
	matched, err := rec.MatchExternalTurn(t.Context(), turnID)
	if err != nil || !matched {
		t.Fatalf("MatchExternalTurn = (%v, %v), want (true, nil)", matched, err)
	}
	resumeErr := rec.ResumeExternalTurn(t.Context())
	if resumeErr == nil || !strings.Contains(resumeErr.Error(), "node build failed") {
		t.Fatalf("ResumeExternalTurn = %v, want recorded failure error", resumeErr)
	}
}

func TestScripthostRunEnforcesWriteClaimsAndRejectsNonGitWriters(t *testing.T) {
	t.Parallel()
	plan, err := scripthost.Compile(scripthost.CompileInput{
		Recipe: "claims",
		Graph: &scripthost.Graph{Nodes: []scripthost.Node{
			{ID: "edit", Role: "builder", Prompt: "edit pkg", Writes: []string{"pkg/**"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	nonGit := t.TempDir()
	_, err = scripthost.Run(t.Context(), nil, scripthost.Config{}, plan, scripthost.RunSpec{
		RepoDir: nonGit,
		Worker: func(_ context.Context, _ scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
			return scripthost.WorkerOutput{Text: "ok"}, nil
		},
	})
	if !errors.Is(err, scripthost.ErrNotGitRepo) {
		t.Fatalf("non-git Run = %v, want ErrNotGitRepo", err)
	}

	repo := t.TempDir()
	initTestGitRepo(t, repo)
	_, err = scripthost.Run(t.Context(), nil, scripthost.Config{}, plan, scripthost.RunSpec{
		RepoDir: repo,
		Worker: func(_ context.Context, in scripthost.WorkerInput) (scripthost.WorkerOutput, error) {
			if writeErr := os.WriteFile(filepath.Join(in.Workspace, "outside.txt"), []byte("bad\n"), 0o600); writeErr != nil {
				return scripthost.WorkerOutput{}, writeErr
			}
			return scripthost.WorkerOutput{Text: "bad"}, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "wrote outside its claims") {
		t.Fatalf("out-of-claim Run = %v, want wrote outside its claims", err)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "outside.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("outside.txt leaked to live repo: %v", statErr)
	}
}
