package daltoki

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type latchTestServer struct {
	mu         sync.Mutex
	failStatus int
	prs        []map[string]any
}

func newLatchTestServer(t *testing.T) (*latchTestServer, *github.Client) {
	t.Helper()
	srv := &latchTestServer{}
	httpSrv := httptest.NewServer(srv)
	t.Cleanup(httpSrv.Close)

	client, err := github.NewClient(github.ClientConfig{
		BaseURL:      httpSrv.URL,
		Repositories: []github.Repository{{Owner: "octo", Name: "repo"}},
		Policy:       "bot",
	}, stubCredential{}, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return srv, client
}

func (s *latchTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	failStatus := s.failStatus
	prs := s.prs
	s.mu.Unlock()

	if failStatus != 0 && r.Method != http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(failStatus)
		_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/pulls") && r.Method == http.MethodGet {
		raw, _ := json.Marshal(prs)
		_, _ = w.Write(raw) //nolint:gosec // test fake serves canned JSON fixtures, not user input
		return
	}
	if strings.HasSuffix(r.URL.Path, "/comments") && r.Method == http.MethodPost {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1,"html_url":"https://github.test/c/1"}`))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`[]`))
}

type latchedPushWorktrees struct {
	fakeWorktrees
	pushErr error
}

func (w *latchedPushWorktrees) Push(ctx context.Context, intent PushIntent) error {
	if w.pushErr != nil {
		return w.pushErr
	}
	return w.fakeWorktrees.Push(ctx, intent)
}

func setupWaitingFixDraft(t *testing.T, svc *Service, repo github.Repository, expectedHeadSHA string) Draft {
	t.Helper()
	ctx := context.Background()
	job := &jobRecord{
		ID: "j-fix", Kind: JobFix, Repository: repositoryName(repo),
		Issue: 9, Title: "Fix", Trigger: "poll|fix", State: JobQueued,
	}
	if _, err := svc.store.accept(ctx, deliveryRecord{Source: "poll", Key: "poll|fix"}, job); err != nil {
		t.Fatalf("accept: %v", err)
	}
	limits := BudgetLimits{JobsPerDay: 5, Job: Usage{Tokens: 1000, CostUSDMicros: 1000}, Daily: Usage{Tokens: 5000, CostUSDMicros: 5000}}
	if _, _, err := svc.store.StartNext(ctx, limits); err != nil {
		t.Fatalf("StartNext: %v", err)
	}
	draftRec := &draftRecord{
		ID: "d-fix", JobID: "j-fix", Kind: DraftPullRequest, Title: "Fix #9", Body: "Fix body",
		Head: "daltoki/j-fix", Base: "main", Commit: strings.Repeat("a", 40),
		ExpectedHeadSHA: expectedHeadSHA,
	}
	if err := svc.store.Finish(ctx, "j-fix", jobOutcome{state: JobWaitingApproval, draft: draftRec}); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	rev := svc.store.drafts["d-fix"].Revision()
	if err := svc.store.DecideDraft(ctx, "d-fix", rev, DraftApproved); err != nil {
		t.Fatalf("DecideDraft: %v", err)
	}
	return svc.store.Publishable()[0]
}

func assertJobWaiting(t *testing.T, svc *Service, jobID string) {
	t.Helper()
	job, ok := svc.store.Job(jobID)
	if !ok || job.State != JobWaitingApproval {
		t.Fatalf("job state = %v (ok=%v), want JobWaitingApproval", job.State, ok)
	}
}

func TestPushDraftWriteLatchPreservesWaitingJobState(t *testing.T) {
	ctx := context.Background()
	srv, client := newLatchTestServer(t)
	srv.failStatus = http.StatusTooManyRequests

	trees := &latchedPushWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	repo := github.Repository{Owner: "octo", Name: "repo"}
	draft := setupWaitingFixDraft(t, svc, repo, "")

	_, latchErr := svc.UpsertTasteComment(ctx, TasteCommentRequest{
		Repository: repo, PullRequest: 9, Body: "Trigger latch.",
	})
	if latchErr == nil {
		t.Fatal("expected rate-limit error to trip WriteLatch")
	}
	srv.mu.Lock()
	srv.failStatus = 0
	srv.mu.Unlock()

	err := svc.pushDraft(ctx, draft)
	if !errors.Is(err, github.ErrWriteLatched) {
		t.Fatalf("pushDraft while latched err = %v, want ErrWriteLatched", err)
	}
	if len(trees.pushed()) != 0 {
		t.Fatalf("pushed = %d while latched, want 0", len(trees.pushed()))
	}
	assertJobWaiting(t, svc, draft.JobID)

	svc.ClearWriteLatch()
	trees.pushErr = &github.WriteLatchedError{Latch: github.WriteLatchState{Host: "127.0.0.1"}}
	if err := svc.pushDraft(ctx, draft); !errors.Is(err, github.ErrWriteLatched) {
		t.Fatalf("pushDraft with latched worktree err = %v, want ErrWriteLatched", err)
	}
	assertJobWaiting(t, svc, draft.JobID)

	trees.pushErr = nil
	if err := svc.pushDraft(ctx, draft); err != nil {
		t.Fatalf("pushDraft retry after ClearWriteLatch: %v", err)
	}
	if len(trees.pushed()) != 1 {
		t.Fatalf("pushed = %d after retry, want 1", len(trees.pushed()))
	}
}

func TestPushDraftRejectsDisallowedRepositoryBeforePush(t *testing.T) {
	ctx := context.Background()
	_, client := newLatchTestServer(t)
	trees := &fakeWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	disallowed := github.Repository{Owner: "other", Name: "forbidden"}
	draft := setupWaitingFixDraft(t, svc, disallowed, "")

	err := svc.pushDraft(ctx, draft)
	if err == nil || !strings.Contains(err.Error(), "not allowlisted") {
		t.Fatalf("pushDraft disallowed repo err = %v, want not allowlisted", err)
	}
	if len(trees.pushed()) != 0 {
		t.Fatalf("pushed = %d for disallowed repo, want 0", len(trees.pushed()))
	}
	job, ok := svc.store.Job(draft.JobID)
	if !ok || job.State != JobWaitingApproval {
		t.Fatalf("job state = %v (ok=%v), want JobWaitingApproval", job.State, ok)
	}
}

func TestPushDraftStalePRHeadTriggersStaleDraftErrorWithoutPushing(t *testing.T) {
	ctx := context.Background()
	expectedHead := strings.Repeat("a", 40)
	concurrentHead := strings.Repeat("b", 40)

	srv, client := newLatchTestServer(t)
	srv.prs = []map[string]any{
		{
			"id":     99,
			"number": 99,
			"state":  "open",
			"head":   map[string]any{"ref": "daltoki/j-fix", "sha": concurrentHead},
		},
	}

	trees := &fakeWorktrees{}
	deps := fakeDeps(t, t.TempDir())
	deps.Client = client
	deps.Worktrees = trees
	svc := newService(t, enabledConfig(), deps)
	defer func() { _ = svc.Close(ctx) }()
	svc.publishing = true

	repo := github.Repository{Owner: "octo", Name: "repo"}
	draft := setupWaitingFixDraft(t, svc, repo, expectedHead)

	err := svc.pushDraft(ctx, draft)
	if !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("pushDraft stale PR head err = %v, want ErrStaleRevision", err)
	}
	stale, ok := errors.AsType[*StaleDraftError](err)
	if !ok || stale.Expected != expectedHead || stale.Current != concurrentHead {
		t.Fatalf("stale error = %+v, want expected=%s current=%s", stale, expectedHead, concurrentHead)
	}
	if len(trees.pushed()) != 0 {
		t.Fatalf("pushed = %d on stale PR head, want 0", len(trees.pushed()))
	}
	job, _ := svc.store.Job(draft.JobID)
	if job.State != JobWaitingApproval {
		t.Fatalf("job state = %v, want JobWaitingApproval", job.State)
	}
}
