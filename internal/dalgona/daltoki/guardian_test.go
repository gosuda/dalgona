package daltoki

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dalgona/github"
)

func seedCharterDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"SOUL.md":       "# Soul\nNo silent mid-stream switches. No repaint churn. No option sprawl.\n",
		"INVARIANTS.md": "# Invariants\nPre-delta fallback only. No .github/workflows edits.\n",
		"TASTE.md":      "# Taste\nName the concrete user task before adding any slash command, panel, or package.\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func TestIssueScopeGatekeeperVerdicts(t *testing.T) {
	charterDir := seedCharterDir(t)
	svc := newService(t, enabledConfig(), fakeDeps(t, t.TempDir()))
	defer func() { _ = svc.Close(context.Background()) }()
	repo := github.Repository{Owner: "octo", Name: "repo"}
	cases := []struct {
		name    string
		title   string
		body    string
		verdict ScopeVerdict
		ref     string
	}{
		{
			name:    "in scope bug fix",
			title:   "Fix panic when journal line ends without newline",
			body:    "Running dal resume on a truncated tail line panics instead of quarantining the thread read-only.",
			verdict: ScopeInScope,
			ref:     "SOUL.md",
		},
		{
			name:    "needs clarification short body",
			title:   "Improve UX",
			body:    "Make it nicer.",
			verdict: ScopeNeedsClarification,
			ref:     "TASTE.md",
		},
		{
			name:    "out of scope package boundary",
			title:   "Import internal/dalgona in dal",
			body:    "Import internal/dalgona inside internal/dal/tui to reuse daemon types.",
			verdict: ScopeOutOfScope,
			ref:     "INVARIANTS.md",
		},
		{
			name:    "in scope provider headers",
			title:   "Allow custom client headers without zero-spoofing rejection",
			body:    "Allow explicit provider client header configuration for an upstream endpoint.",
			verdict: ScopeInScope,
			ref:     "SOUL.md",
		},
		{
			name:    "out of scope mid-stream switch",
			title:   "Switch model mid-turn on timeout",
			body:    "Enable post-delta fallback so partial streams silently continue on another model.",
			verdict: ScopeOutOfScope,
			ref:     "INVARIANTS.md",
		},
		{
			name:    "out of scope ambient animation",
			title:   "Add ambient animation and raw token count",
			body:    "Show raw token count in the top header with ambient animation while idle.",
			verdict: ScopeOutOfScope,
			ref:     "TASTE.md",
		},
		{
			name:    "out of scope workflow edit",
			title:   "Edit .github/workflows automatically",
			body:    "Allow daltoki fix PRs to patch .github/workflows/ci.yml automatically.",
			verdict: ScopeOutOfScope,
			ref:     "INVARIANTS.md",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eval, err := svc.EvaluateIssueScope(context.Background(), IssueScopeInput{
				Repository: repo, Number: 10, Title: tc.title, Body: tc.body,
			}, charterDir)
			if err != nil {
				t.Fatalf("EvaluateIssueScope: %v", err)
			}
			if eval.Verdict != tc.verdict || !slices.Contains(eval.CharterRefs, tc.ref) {
				t.Fatalf("eval = %+v, want verdict=%s ref=%s", eval, tc.verdict, tc.ref)
			}
			if eval.DraftComment == "" {
				t.Fatalf("empty DraftComment in %+v", eval)
			}
		})
	}
}

func TestLoadCharterFailsClosedWhenMissing(t *testing.T) {
	if _, err := LoadCharter(t.TempDir()); err == nil {
		t.Fatal("LoadCharter accepted directory missing charter files")
	}
}

func TestScopeGatekeeperTriageHoldsDraftWithoutSilentMutations(t *testing.T) {
	gh, client := newFakeGitHub(t)
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Graphs = &fakeGraphs{output: `{"verdict":"out_of_scope","summary":"Conflicts with pre-delta fallback invariant.","charterRefs":["SOUL.md","INVARIANTS.md"],"reasons":["mid-stream switching is refused"]}`}
	svc := newService(t, enabledConfig(), deps)
	stop := startService(t, svc)
	defer stop()
	admitIssues(t, svc, 15)
	waitFor(t, "scope triage draft", func() bool { return jobsIn(svc, JobWaitingApproval) == 1 })
	if gh.posts() != 0 {
		t.Fatalf("triage silently posted %d comments before operator approval", gh.posts())
	}
	drafts := svc.Drafts()
	if len(drafts) != 1 || drafts[0].State != DraftPending || !strings.Contains(drafts[0].Body, "out_of_scope") {
		t.Fatalf("drafts = %+v", drafts)
	}
}

type tasteServer struct {
	mu           sync.Mutex
	comments     map[int64][]map[string]any
	pr           map[int64]map[string]any
	postCount    int
	patchCount   int
	reactionHits int
	writeTimes   []time.Time
	failStatus   int
	failBody     string
	nextID       int64
}

func newTasteServer(t *testing.T) (*tasteServer, *github.Client) {
	t.Helper()
	ts := &tasteServer{
		comments: map[int64][]map[string]any{},
		pr:       map[int64]map[string]any{},
		nextID:   700,
	}
	server := httptest.NewServer(ts)
	t.Cleanup(server.Close)
	client, err := github.NewClient(github.ClientConfig{
		BaseURL:      server.URL,
		Repositories: []github.Repository{{Owner: "octo", Name: "repo"}},
		Policy:       "bot",
	}, stubCredential{}, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return ts, client
}

func (ts *tasteServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ts.mu.Lock()
	status, body, retryAfter := ts.route(r)
	ts.mu.Unlock()
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	raw, _ := json.Marshal(body)
	_, _ = w.Write(raw) //nolint:gosec // test fake serves canned JSON fixtures, not user input
}

func (ts *tasteServer) route(r *http.Request) (int, any, string) {
	rest := strings.TrimPrefix(r.URL.Path, "/repos/octo/repo")
	if rest == "" {
		return http.StatusOK, map[string]any{"id": 1, "full_name": "octo/repo", "default_branch": "main"}, ""
	}
	if strings.Contains(rest, "/reactions") {
		ts.reactionHits++
		return http.StatusCreated, map[string]any{"id": 1}, ""
	}
	if strings.HasPrefix(rest, "/pulls/") {
		return ts.routePR(rest)
	}
	if strings.HasPrefix(rest, "/issues/comments/") && r.Method == http.MethodPatch {
		return ts.routePatchComment(r, rest)
	}
	if strings.HasPrefix(rest, "/issues/") && strings.HasSuffix(rest, "/comments") {
		return ts.routeIssueComments(r, rest)
	}
	return http.StatusNotFound, map[string]any{"message": "not found"}, ""
}

func (ts *tasteServer) routePR(rest string) (int, any, string) {
	num, _ := strconv.ParseInt(strings.TrimPrefix(rest, "/pulls/"), 10, 64)
	pr, ok := ts.pr[num]
	if !ok {
		return http.StatusNotFound, map[string]any{"message": "no pr"}, ""
	}
	return http.StatusOK, pr, ""
}

func (ts *tasteServer) routePatchComment(r *http.Request, rest string) (int, any, string) {
	ts.writeTimes = append(ts.writeTimes, time.Now())
	if ts.failStatus != 0 {
		return ts.failStatus, map[string]any{"message": ts.failBody}, "60"
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(rest, "/issues/comments/"), 10, 64)
	var payload struct {
		Body string `json:"body"`
	}
	_ = json.UnmarshalRead(r.Body, &payload)
	ts.patchCount++
	for pr, list := range ts.comments {
		for i, c := range list {
			if c["id"].(int64) == id {
				c["body"] = payload.Body
				ts.comments[pr][i] = c
				return http.StatusOK, c, ""
			}
		}
	}
	return http.StatusNotFound, map[string]any{"message": "missing comment"}, ""
}

func (ts *tasteServer) routeIssueComments(r *http.Request, rest string) (int, any, string) {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(rest, "/issues/"), "/comments")
	pr, _ := strconv.ParseInt(trimmed, 10, 64)
	if r.Method == http.MethodGet {
		return http.StatusOK, ts.comments[pr], ""
	}
	ts.writeTimes = append(ts.writeTimes, time.Now())
	if ts.failStatus != 0 {
		return ts.failStatus, map[string]any{"message": ts.failBody}, "60"
	}
	var payload struct {
		Body string `json:"body"`
	}
	_ = json.UnmarshalRead(r.Body, &payload)
	ts.postCount++
	ts.nextID++
	comment := map[string]any{
		"id": ts.nextID, "body": payload.Body, "html_url": "https://github.test/c/" + strconv.FormatInt(ts.nextID, 10),
	}
	ts.comments[pr] = append(ts.comments[pr], comment)
	return http.StatusCreated, comment, ""
}

func TestTasteGuardianIdempotentUpsertAndSpacing(t *testing.T) {
	ts, client := newTasteServer(t)
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(context.Background()) }()
	repo := github.Repository{Owner: "octo", Name: "repo"}

	first, err := svc.UpsertTasteComment(context.Background(), TasteCommentRequest{
		Repository: repo, PullRequest: 42, Body: "Initial taste pass.",
	})
	if err != nil || first.Updated || first.Marker != "<!-- daltoki:taste:42 -->" {
		t.Fatalf("first upsert = %+v, err=%v", first, err)
	}
	second, err := svc.UpsertTasteComment(context.Background(), TasteCommentRequest{
		Repository: repo, PullRequest: 42, Body: "Updated taste pass after push.",
	})
	if err != nil || !second.Updated || second.CommentID != first.CommentID {
		t.Fatalf("second upsert = %+v, err=%v", second, err)
	}
	assertSingleTasteCommentAndSpacing(t, ts)
}

func assertSingleTasteCommentAndSpacing(t *testing.T, ts *tasteServer) {
	t.Helper()
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.postCount != 1 || ts.patchCount != 1 || ts.reactionHits != 0 {
		t.Fatalf("posts=%d patches=%d reactions=%d, want 1, 1, 0", ts.postCount, ts.patchCount, ts.reactionHits)
	}
	if len(ts.comments[42]) != 1 {
		t.Fatalf("comments on PR 42 = %d, want 1", len(ts.comments[42]))
	}
	body, _ := ts.comments[42][0]["body"].(string)
	if strings.Count(body, "<!-- daltoki:taste:42 -->") != 1 || !strings.Contains(body, "Updated taste pass") {
		t.Fatalf("updated body = %q", body)
	}
	if len(ts.writeTimes) != 2 || ts.writeTimes[1].Sub(ts.writeTimes[0]) < 950*time.Millisecond {
		t.Fatalf("write spacing = %v, want >= 1s", ts.writeTimes)
	}
}

func assertThreeNodePlanShape(t *testing.T, graph GraphRun) {
	t.Helper()
	nodes := graph.Graph.Nodes
	if len(nodes) != 3 {
		t.Fatalf("node count = %d, want 3", len(nodes))
	}
	ids := []string{nodes[0].ID, nodes[1].ID, nodes[2].ID}
	if strings.Join(ids, ",") != "plan,fix,taste-verify" {
		t.Fatalf("node ids = %v, want plan,fix,taste-verify", ids)
	}
	if len(nodes[0].Writes) != 0 || len(nodes[2].Writes) != 0 || len(nodes[2].Schema) == 0 {
		t.Fatalf("plan/taste-verify constraints broken: %+v", nodes)
	}
}

func TestThreeNodeFixGraphAndTasteVerifyGate(t *testing.T) {
	plan, err := BuildFixGraph("\nIssue #9", "hashline-light")
	if err != nil {
		t.Fatalf("BuildFixGraph: %v", err)
	}
	nodes := newScriptedNodes()
	nodes.writes["fix"] = []string{"parse.go"}
	nodes.texts = map[string]string{
		"plan":         "Guard nil map.",
		"fix":          "Added nil guard and unit test.",
		"taste-verify": `{"verdict":"pass","summary":"All taste checks passed."}`,
	}
	var threads []string
	run := graphRun(nodes, plan.Graph, &threads)
	assertThreeNodePlanShape(t, run)
	run.Workspace = t.TempDir()
	res, err := NewScheduler(nodes).Run(context.Background(), run)
	if err != nil {
		t.Fatalf("Scheduler.Run 3-node graph: %v", err)
	}
	if strings.Join(nodes.order, ",") != "plan,fix,taste-verify" {
		t.Fatalf("order = %v, want plan,fix,taste-verify", nodes.order)
	}
	if err := verifyFixTaste(res); err != nil {
		t.Fatalf("verifyFixTaste pass: %v", err)
	}
}

func TestFixJobFailsWhenTasteVerifyRejects(t *testing.T) {
	deps, gh, trees := fixDeps(t, t.TempDir(), map[string]string{"parse.go": "d1"})
	deps.Graphs = &fakeGraphs{output: `{"verdict":"fail","summary":"Added speculative toggle.","findings":["violates TASTE.md"]}`}
	svc := newService(t, enabledConfig(), deps)
	stop := startService(t, svc)
	defer stop()
	admitFixLabel(t, svc)
	waitFor(t, "failed taste-verify fix", func() bool { return jobsIn(svc, JobFailed) == 1 })
	if job := svc.Jobs()[0]; !strings.Contains(job.Reason, "taste-verify failed") {
		t.Fatalf("reason = %q", job.Reason)
	}
	if len(svc.Drafts()) != 0 || len(trees.pushed()) != 0 || len(gh.createdPulls()) != 0 {
		t.Fatalf("drafts=%d pushes=%d pulls=%d", len(svc.Drafts()), len(trees.pushed()), len(gh.createdPulls()))
	}
}

func TestSchedulerRejectsWorkflowPatchFailClosed(t *testing.T) {
	paths := []string{
		".github/workflows/ci.yml",
		".GITHUB/WORKFLOWS/release.yml",
		"./.github/workflows/test.yml",
		"sub/../.github/workflows/deploy.yml",
		".github/workflows",
	}
	for _, wf := range paths {
		t.Run(wf, func(t *testing.T) {
			plan, err := BuildFixGraph("\nIssue #9", "hashline-light")
			if err != nil {
				t.Fatalf("BuildFixGraph: %v", err)
			}
			nodes := newScriptedNodes()
			nodes.writes["fix"] = []string{"parse.go", wf}
			nodes.texts = map[string]string{"taste-verify": `{"verdict":"pass","summary":"ok"}`}
			var threads []string
			run := graphRun(nodes, plan.Graph, &threads)
			run.Workspace = t.TempDir()
			if _, runErr := NewScheduler(nodes).Run(context.Background(), run); runErr == nil || !strings.Contains(runErr.Error(), "workflow file") {
				t.Fatalf("workflow edit %q err = %v, want workflow rejection", wf, runErr)
			}
		})
	}
}

func TestNegativeControl5RateLatchAndCASPushGuard(t *testing.T) {
	t.Run("http 429 latches host writes immediately", func(t *testing.T) {
		assertTasteRateLatch(t, http.StatusTooManyRequests, "rate limit exceeded")
	})
	t.Run("http 403 rate or ip block latches host writes immediately", func(t *testing.T) {
		assertTasteRateLatch(t, http.StatusForbidden, "secondary rate limit")
	})
	t.Run("concurrent pr head move aborts with stale_revision and zero force pushes", assertConcurrentPRHeadMoveCAS)
	t.Run("stale fix draft revision aborts before git push", assertStaleFixDraftBeforePush)
}

func assertTasteRateLatch(t *testing.T, status int, msg string) {
	t.Helper()
	ts, client := newTasteServer(t)
	ts.failStatus, ts.failBody = status, msg
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(context.Background()) }()
	repo := github.Repository{Owner: "octo", Name: "repo"}

	_, err := svc.UpsertTasteComment(context.Background(), TasteCommentRequest{
		Repository: repo, PullRequest: 9, Body: "First taste review.",
	})
	var apiErr *github.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != status {
		t.Fatalf("first error = %v, want status %d", err, status)
	}
	if !svc.Status().WriteLatched {
		t.Fatal("service status did not report WriteLatched")
	}
	ts.mu.Lock()
	ts.failStatus = 0
	writesBefore := len(ts.writeTimes)
	ts.mu.Unlock()

	_, err = svc.UpsertTasteComment(context.Background(), TasteCommentRequest{
		Repository: repo, PullRequest: 9, Body: "Second taste review must stay latched.",
	})
	if !errors.Is(err, github.ErrWriteLatched) {
		t.Fatalf("latched second call error = %v, want ErrWriteLatched", err)
	}
	ts.mu.Lock()
	writesAfter := len(ts.writeTimes)
	ts.mu.Unlock()
	if writesBefore != 1 || writesAfter != 1 {
		t.Fatalf("writesBefore=%d writesAfter=%d, want 1 and 1", writesBefore, writesAfter)
	}
}

func seedPRBranchRemote(t *testing.T, remoteBase, branch string) (baseSHA, concurrentSHA string) {
	t.Helper()
	ctx := context.Background()
	seedRemote(t, remoteBase)
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	work := t.TempDir()
	steps := [][]string{
		{work, "clone", "--quiet", bare, "."},
		{work, "checkout", "--quiet", "-b", branch},
	}
	for _, step := range steps {
		if _, err := runGit(ctx, step[0], nil, step[1:]...); err != nil {
			t.Fatalf("seed PR branch: %v", err)
		}
	}
	writeFile(t, filepath.Join(work, "fix.go"), "package fix\n")
	baseSHA = commitAndPush(t, work, bare, branch, "pr base")
	return baseSHA, ""
}

func commitAndPush(t *testing.T, work, bare, branch, msg string) string {
	t.Helper()
	ctx := context.Background()
	for _, args := range [][]string{{"add", "--all"}, {"commit", "--quiet", "--message", msg}, {"push", "--quiet", bare, branch}} {
		if _, err := runGit(ctx, work, nil, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	sha, err := runGit(ctx, work, nil, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse: %v", err)
	}
	return strings.TrimSpace(sha)
}

func pushConcurrentCommit(t *testing.T, remoteBase, branch string) string {
	t.Helper()
	ctx := context.Background()
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	other := t.TempDir()
	if _, err := runGit(ctx, other, nil, "clone", "--quiet", "--branch", branch, bare, "."); err != nil {
		t.Fatalf("clone concurrent: %v", err)
	}
	writeFile(t, filepath.Join(other, "concurrent.go"), "package fix\nvar moved = true\n")
	return commitAndPush(t, other, bare, branch, "concurrent push")
}

type casFixture struct {
	trees          *Worktrees
	remoteBase     string
	branch         string
	expectedHead   string
	concurrentHead string
	fixCommit      string
}

func assertConcurrentPRHeadMoveCAS(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	branch := "feature/cas-test"
	expectedHead, _ := seedPRBranchRemote(t, remoteBase, branch)

	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	tree, err := trees.Prepare(ctx, WorktreeRequest{JobID: "j-cas", Repository: repo, Base: branch, Branch: branch})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	writeFile(t, filepath.Join(tree.Dir, "fix.go"), "package fix\nvar fixed = 1\n")
	fixCommit, err := trees.Commit(ctx, tree.Dir, "Fix #99: cas")
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}

	concurrentHead := pushConcurrentCommit(t, remoteBase, branch)
	assertCASRefusesStaleAndPreservesRemote(t, casFixture{
		trees:          trees,
		remoteBase:     remoteBase,
		branch:         branch,
		expectedHead:   expectedHead,
		concurrentHead: concurrentHead,
		fixCommit:      fixCommit,
	})
}

func assertCASRefusesStaleAndPreservesRemote(t *testing.T, fx casFixture) {
	t.Helper()
	ctx := context.Background()
	repo := github.Repository{Owner: "octo", Name: "repo"}
	ts, client := newTasteServer(t)
	ts.pr[99] = map[string]any{
		"id": 99, "number": 99, "state": "open", "draft": false,
		"head": map[string]any{"ref": fx.branch, "sha": fx.concurrentHead},
		"base": map[string]any{"ref": "main", "sha": fx.expectedHead},
	}
	deps := fakeDeps(t, t.TempDir())
	deps.Client, deps.Worktrees = client, fx.trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()

	err := svc.PushFixBranchCAS(ctx, FixPushRequest{
		Repository: repo, PullRequest: 99, Branch: fx.branch, Commit: fx.fixCommit,
		ExpectedRevision: fx.expectedHead, Changes: map[string]string{"fix.go": "h1"},
	})
	assertStaleRevisionError(t, err, fx.concurrentHead)

	gitErr := fx.trees.Push(ctx, PushIntent{
		Repository: repo, Branch: fx.branch, Commit: fx.fixCommit, ExpectedHeadSHA: fx.expectedHead,
	})
	assertStaleRevisionError(t, gitErr, fx.concurrentHead)

	bare := filepath.Join(fx.remoteBase, "octo", "repo.git")
	remoteNow, err := runGit(ctx, bare, nil, "rev-parse", "refs/heads/"+fx.branch)
	if err != nil || strings.TrimSpace(remoteNow) != fx.concurrentHead {
		t.Fatalf("remote head = %q, err=%v, want concurrent head %s (0 force-pushes)", strings.TrimSpace(remoteNow), err, fx.concurrentHead)
	}
}

func TestPushFixBranchCASSucceedsWhenHeadUnchanged(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	branch := "feature/cas-ok"
	expectedHead, _ := seedPRBranchRemote(t, remoteBase, branch)
	repo := github.Repository{Owner: "octo", Name: "repo"}
	trees := NewWorktrees(t.TempDir(), remoteBase, nil)
	tree, err := trees.Prepare(ctx, WorktreeRequest{JobID: "j-ok", Repository: repo, Base: branch, Branch: branch})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	writeFile(t, filepath.Join(tree.Dir, "fix.go"), "package fix\nvar ok = true\n")
	fixCommit, err := trees.Commit(ctx, tree.Dir, "Fix #100: clean")
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	ts, client := newTasteServer(t)
	ts.pr[100] = map[string]any{
		"id": 100, "number": 100, "state": "open", "draft": false,
		"head": map[string]any{"ref": branch, "sha": expectedHead},
		"base": map[string]any{"ref": "main", "sha": expectedHead},
	}
	deps := fakeDeps(t, t.TempDir())
	deps.Client, deps.Worktrees = client, trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()

	if pushErr := svc.PushFixBranchCAS(ctx, FixPushRequest{
		Repository: repo, PullRequest: 100, Branch: branch, Commit: fixCommit,
		ExpectedRevision: expectedHead, Changes: map[string]string{"fix.go": "h2"},
	}); pushErr != nil {
		t.Fatalf("PushFixBranchCAS matching head: %v", pushErr)
	}
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	remoteNow, err := runGit(ctx, bare, nil, "rev-parse", "refs/heads/"+branch)
	if err != nil || strings.TrimSpace(remoteNow) != fixCommit {
		t.Fatalf("remote head = %q, err=%v, want %s", strings.TrimSpace(remoteNow), err, fixCommit)
	}
}

func TestPullRequestWebhookAdmitsReadyAndLabelledDraftOnly(t *testing.T) {
	ts, client := newTasteServer(t)
	ts.pr[21] = map[string]any{"id": 21, "number": 21, "state": "open", "draft": false, "title": "Ready PR"}
	ts.pr[22] = map[string]any{"id": 22, "number": 22, "state": "open", "draft": true, "title": "Plain draft"}
	ts.pr[23] = map[string]any{"id": 23, "number": 23, "state": "open", "draft": true, "title": "Labelled draft", "labels": []map[string]any{{"name": daltokiLabel}}}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Graphs = &fakeGraphs{output: `{"verdict":"pass","summary":"Clean change."}`}
	svc := newService(t, enabledConfig(), deps)
	stop := startService(t, svc)
	defer stop()

	admitPREnvelope(t, svc, 21, false, nil)
	admitPREnvelope(t, svc, 22, true, nil)
	admitPREnvelope(t, svc, 23, true, []string{daltokiLabel})
	waitFor(t, "two taste jobs completed", func() bool { return jobsIn(svc, JobCompleted) == 2 })
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if len(ts.comments[21]) != 1 || len(ts.comments[22]) != 0 || len(ts.comments[23]) != 1 {
		t.Fatalf("comments = pr21:%d pr22:%d pr23:%d, want 1, 0, 1", len(ts.comments[21]), len(ts.comments[22]), len(ts.comments[23]))
	}
}

func admitPREnvelope(t *testing.T, svc *Service, number int64, draft bool, labels []string) {
	t.Helper()
	var labelObjs []map[string]any
	for _, name := range labels {
		labelObjs = append(labelObjs, map[string]any{"name": name})
	}
	body, err := json.Marshal(map[string]any{
		"action": "opened",
		"pull_request": map[string]any{
			"number": number, "title": "PR", "body": "Body", "state": "open", "draft": draft, "labels": labelObjs,
		},
		"sender":     map[string]any{"login": "alice"},
		"repository": map[string]any{"full_name": "octo/repo"},
	})
	if err != nil {
		t.Fatalf("marshal pr webhook: %v", err)
	}
	env := Envelope{
		DeliveryID: "pr-" + strconv.FormatInt(number, 10), Event: "pull_request",
		ReceivedAt: testNow, BodySHA256: BodyDigest(body), Body: body,
	}
	if _, err := svc.admitEnvelope(context.Background(), env); err != nil {
		t.Fatalf("admitEnvelope pr %d: %v", number, err)
	}
}

func assertStaleRevisionError(t *testing.T, err error, wantCurrent string) {
	t.Helper()
	if !errors.Is(err, ErrStaleRevision) || !strings.Contains(err.Error(), "stale_revision") {
		t.Fatalf("err = %v, want stale_revision", err)
	}
	stale, ok := errors.AsType[*StaleDraftError](err)
	if !ok || stale.Current != wantCurrent {
		t.Fatalf("stale error = %+v, want current %s", stale, wantCurrent)
	}
}

func assertStaleFixDraftBeforePush(t *testing.T) {
	ctx := context.Background()
	deps, gh, trees := fixDeps(t, t.TempDir(), map[string]string{"parse.go": "d1"})
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	stale, rev := setupApprovedFixDraft(t, svc)
	if err := svc.store.EditDraft(ctx, "d-fix", rev, "Updated title", "Updated body"); err != nil {
		t.Fatalf("EditDraft: %v", err)
	}
	if err := svc.store.DecideDraft(ctx, "d-fix", svc.store.drafts["d-fix"].Revision(), DraftApproved); err != nil {
		t.Fatalf("DecideDraft: %v", err)
	}
	err := svc.publish(ctx, stale)
	if !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("publish stale fix draft err = %v, want ErrStaleRevision", err)
	}
	if len(trees.pushed()) != 0 || len(gh.createdPulls()) != 0 {
		t.Fatalf("stale fix draft pushed=%d pulls=%d, want 0 and 0", len(trees.pushed()), len(gh.createdPulls()))
	}
}

func setupApprovedFixDraft(t *testing.T, svc *Service) (Draft, string) {
	t.Helper()
	ctx := context.Background()
	job := &jobRecord{ID: "j-fix", Kind: JobFix, Repository: "octo/repo", Issue: 9, Title: "Fix", Trigger: "poll|fix", State: JobQueued}
	if _, err := svc.store.accept(ctx, deliveryRecord{Source: "poll", Key: "poll|fix"}, job); err != nil {
		t.Fatalf("accept: %v", err)
	}
	limits := BudgetLimits{JobsPerDay: 5, Job: Usage{Tokens: 1000, CostUSDMicros: 1000}, Daily: Usage{Tokens: 5000, CostUSDMicros: 5000}}
	if _, _, err := svc.store.StartNext(ctx, limits); err != nil {
		t.Fatalf("StartNext: %v", err)
	}
	draftRec := &draftRecord{
		ID: "d-fix", JobID: "j-fix", Kind: DraftPullRequest, Title: "Fix #9", Body: "First body",
		Head: "daltoki/j-fix", Base: "main", Commit: strings.Repeat("a", 40),
	}
	if err := svc.store.Finish(ctx, "j-fix", jobOutcome{state: JobWaitingApproval, draft: draftRec}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	rev := svc.store.drafts["d-fix"].Revision()
	if err := svc.store.DecideDraft(ctx, "d-fix", rev, DraftApproved); err != nil {
		t.Fatalf("DecideDraft: %v", err)
	}
	draft := svc.store.Publishable()[0]
	return draft, draft.Revision()
}

type inspectingGraphs struct {
	mu        sync.Mutex
	inspect   func(run GraphRun) error
	output    string
	prompts   []string
	inspected int
}

func (g *inspectingGraphs) Attach(*agent.Host) {}

func (g *inspectingGraphs) CancelAll(context.Context) error { return nil }

func (g *inspectingGraphs) Run(_ context.Context, run GraphRun) (GraphResult, error) {
	g.mu.Lock()
	if len(run.Graph.Nodes) > 0 {
		g.prompts = append(g.prompts, run.Graph.Nodes[0].Prompt)
	}
	inspect := g.inspect
	output := g.output
	g.mu.Unlock()
	if inspect != nil {
		if err := inspect(run); err != nil {
			return GraphResult{}, err
		}
	}
	g.mu.Lock()
	g.inspected++
	g.mu.Unlock()
	return GraphResult{Final: output}, nil
}

func (g *inspectingGraphs) snapshot() (int, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.prompts) == 0 {
		return g.inspected, ""
	}
	return g.inspected, g.prompts[len(g.prompts)-1]
}

func seedPullHeadRef(t *testing.T, remoteBase string, pr int64, file, content string) (string, string) {
	t.Helper()
	ctx := context.Background()
	seedRemote(t, remoteBase)
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	mainOut, err := runGit(ctx, bare, nil, "rev-parse", "refs/heads/main")
	if err != nil {
		t.Fatalf("rev-parse main: %v", err)
	}
	work := t.TempDir()
	if _, cloneErr := runGit(ctx, work, nil, "clone", "--quiet", bare, "."); cloneErr != nil {
		t.Fatalf("clone bare: %v", cloneErr)
	}
	writeFile(t, filepath.Join(work, file), content)
	prRef := "HEAD:refs/pull/" + strconv.FormatInt(pr, 10) + "/head"
	for _, args := range [][]string{{"add", "--all"}, {"commit", "--quiet", "--message", "pr head only"}, {"push", "--quiet", bare, prRef}} {
		if _, gitErr := runGit(ctx, work, nil, args...); gitErr != nil {
			t.Fatalf("git %v: %v", args, gitErr)
		}
	}
	prOut, err := runGit(ctx, work, nil, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse pr head: %v", err)
	}
	mainSHA, prSHA := strings.TrimSpace(mainOut), strings.TrimSpace(prOut)
	if mainSHA == prSHA {
		t.Fatalf("pr head SHA %s matches main SHA", prSHA)
	}
	return mainSHA, prSHA
}

func assertTasteWorkspaceFile(workspace, file, wantBody, wantSHA string) error {
	raw, err := os.ReadFile(filepath.Join(workspace, file))
	if err != nil {
		return fmt.Errorf("read PR-only file %s: %w", file, err)
	}
	if string(raw) != wantBody {
		return fmt.Errorf("file %s content = %q, want %q", file, string(raw), wantBody)
	}
	head, err := runGit(context.Background(), workspace, nil, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("rev-parse workspace HEAD: %w", err)
	}
	if got := strings.TrimSpace(head); got != wantSHA {
		return fmt.Errorf("workspace HEAD = %s, want %s", got, wantSHA)
	}
	return nil
}

func assertBriefContainsRefs(t *testing.T, prompt, base, head, headSHA string) {
	t.Helper()
	for _, want := range []string{"Base: " + base, "Head: " + head, "Head SHA: " + headSHA} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("taste prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestReviewPullRequestTasteChecksOutPRHeadRef(t *testing.T) {
	ctx := context.Background()
	remoteBase := t.TempDir() + string(filepath.Separator)
	wantBody := "package pronly\nvar marker = 42\n"
	mainSHA, prHeadSHA := seedPullHeadRef(t, remoteBase, 42, "pr_only.go", wantBody)
	bare := filepath.Join(remoteBase, "octo", "repo.git")
	if mainTree, err := runGit(ctx, bare, nil, "ls-tree", "refs/heads/main", "pr_only.go"); err != nil || strings.TrimSpace(mainTree) != "" {
		t.Fatalf("pr_only.go unexpectedly exists on main: %q err=%v", mainTree, err)
	}

	ts, client := newTasteServer(t)
	ts.pr[42] = map[string]any{
		"id": 42, "number": 42, "state": "open", "draft": false, "title": "PR head audit", "body": "Adds pr_only.go",
		"base": map[string]any{"ref": "main", "sha": mainSHA},
		"head": map[string]any{"ref": "feat/pr-head", "sha": prHeadSHA},
	}
	graphs := &inspectingGraphs{
		output: `{"verdict":"pass","summary":"Inspected pr_only.go on PR head."}`,
		inspect: func(run GraphRun) error {
			return assertTasteWorkspaceFile(run.Workspace, "pr_only.go", wantBody, prHeadSHA)
		},
	}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = NewWorktrees(t.TempDir(), remoteBase, nil)
	deps.Graphs = graphs
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()

	repo := github.Repository{Owner: "octo", Name: "repo"}
	receipt, err := svc.ReviewPullRequestTaste(ctx, TasteReviewRequest{Repository: repo, PullRequest: 42})
	if err != nil || receipt.Marker != "<!-- daltoki:taste:42 -->" {
		t.Fatalf("ReviewPullRequestTaste = %+v, err=%v", receipt, err)
	}
	inspected, prompt := graphs.snapshot()
	if inspected != 1 {
		t.Fatalf("inspected = %d, want 1", inspected)
	}
	assertBriefContainsRefs(t, prompt, "main", "feat/pr-head", prHeadSHA)

	_, staleErr := svc.ReviewPullRequestTaste(ctx, TasteReviewRequest{
		Repository: repo, PullRequest: 42, Base: "main", Head: "feat/pr-head", HeadSHA: mainSHA,
	})
	assertStaleRevisionError(t, staleErr, prHeadSHA)
	ts.mu.Lock()
	posts, patches := ts.postCount, ts.patchCount
	ts.mu.Unlock()
	if posts != 1 || patches != 0 {
		t.Fatalf("posts=%d patches=%d after stale HeadSHA, want 1 and 0", posts, patches)
	}
}

func TestJobTasteWebhookChecksOutPRHeadRef(t *testing.T) {
	remoteBase := t.TempDir() + string(filepath.Separator)
	wantBody := "package webhook\nvar headOnly = true\n"
	mainSHA, prHeadSHA := seedPullHeadRef(t, remoteBase, 55, "webhook_only.go", wantBody)

	ts, client := newTasteServer(t)
	ts.pr[55] = map[string]any{
		"id": 55, "number": 55, "state": "open", "draft": false, "title": "Webhook PR", "body": "Adds webhook_only.go",
		"base": map[string]any{"ref": "main", "sha": mainSHA},
		"head": map[string]any{"ref": "feat/webhook-pr", "sha": prHeadSHA},
	}
	graphs := &inspectingGraphs{
		output: `{"verdict":"pass","summary":"Inspected webhook_only.go on PR head."}`,
		inspect: func(run GraphRun) error {
			return assertTasteWorkspaceFile(run.Workspace, "webhook_only.go", wantBody, prHeadSHA)
		},
	}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = NewWorktrees(t.TempDir(), remoteBase, nil)
	deps.Graphs = graphs
	svc := newService(t, enabledConfig(), deps)
	stop := startService(t, svc)
	defer stop()

	admitPREnvelope(t, svc, 55, false, nil)
	waitFor(t, "webhook taste job completed", func() bool { return jobsIn(svc, JobCompleted) == 1 })
	inspected, prompt := graphs.snapshot()
	if inspected != 1 {
		t.Fatalf("inspected = %d, want 1", inspected)
	}
	assertBriefContainsRefs(t, prompt, "main", "feat/webhook-pr", prHeadSHA)
	ts.mu.Lock()
	commentCount := len(ts.comments[55])
	ts.mu.Unlock()
	if commentCount != 1 {
		t.Fatalf("comments on PR 55 = %d, want 1", commentCount)
	}
}
