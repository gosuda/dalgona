package report

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/github"
)

type spyBundleGitHub struct {
	creates []github.CreateIssue
}

func (s *spyBundleGitHub) Repository(context.Context, github.Repository) (github.RepositoryInfo, github.ResponseMeta, error) {
	return github.RepositoryInfo{}, github.ResponseMeta{}, nil
}

func (s *spyBundleGitHub) SearchIssues(context.Context, github.IssueSearch) (github.SearchResult, github.ResponseMeta, error) {
	return github.SearchResult{}, github.ResponseMeta{}, nil
}

func (s *spyBundleGitHub) CreateIssue(_ context.Context, input github.CreateIssue) (github.Issue, github.ResponseMeta, error) {
	s.creates = append(s.creates, input)
	return github.Issue{Number: 42, URL: "https://github.com/gosuda/dalgona/issues/42"}, github.ResponseMeta{Status: 201}, nil
}

func (s *spyBundleGitHub) ReactIssue(context.Context, github.IssueReaction) (github.ResponseMeta, error) {
	return github.ResponseMeta{}, nil
}

func TestSubmitBugBundleGatesConsentAndSecrets(t *testing.T) {
	spy := &spyBundleGitHub{}
	assertBundleRejected(t, spy, BugBundleSubmitOptions{
		Submit: false,
		Title:  "bug",
		Body:   "clean diagnostic report",
		Client: spy,
	}, "Submit=false")

	fakeToken := "ghp_" + strings.Repeat("a", 36)
	assertBundleRejected(t, spy, BugBundleSubmitOptions{
		Submit: true,
		Title:  "bug",
		Body:   "leaked token " + fakeToken,
		Client: spy,
	}, "unredacted secret")

	url, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Submit: true,
		Title:  "[dalgona] test bug",
		Body:   "redacted diagnostic body",
		Client: spy,
	})
	if err != nil {
		t.Fatalf("SubmitBugBundle: %v", err)
	}
	if url != "https://github.com/gosuda/dalgona/issues/42" || len(spy.creates) != 1 {
		t.Fatalf("url=%q creates=%+v", url, spy.creates)
	}
	created := spy.creates[0]
	if created.Owner != "gosuda" || created.Repo != "dalgona" || len(created.Labels) != 0 {
		t.Fatalf("create input = %+v, want gosuda/dalgona title+body only", created)
	}
}

func assertBundleRejected(t *testing.T, spy *spyBundleGitHub, opts BugBundleSubmitOptions, label string) {
	t.Helper()
	if _, err := SubmitBugBundle(t.Context(), opts); err == nil || len(spy.creates) != 0 {
		t.Fatalf("%s: err=%v creates=%d, want refusal and 0 creates", label, err, len(spy.creates))
	}
}

func TestSubmitBugBundleRequiresStoredConsentWhenUsingLiveClient(t *testing.T) {
	home := t.TempDir()
	_, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Home:   home,
		Method: consentMethodGH,
		Submit: true,
		Title:  "bug",
		Body:   "clean body",
	})
	if err == nil || !strings.Contains(err.Error(), "consent") {
		t.Fatalf("missing consent err = %v, want consent error", err)
	}

	if writeErr := WriteConsent(home, consentMethodGH, time.Now()); writeErr != nil {
		t.Fatal(writeErr)
	}
	spy := &spyBundleGitHub{}
	url, err := SubmitBugBundle(t.Context(), BugBundleSubmitOptions{
		Home:        home,
		Method:      consentMethodGH,
		Version:     "test",
		Submit:      true,
		Title:       "bug",
		Body:        "clean body",
		Credentials: &staticBundleCred{access: "tok"},
		NewClient:   func(string, CredentialSource) (GitHub, error) { return spy, nil },
	})
	if err != nil || url == "" || len(spy.creates) != 1 {
		t.Fatalf("consented submit: url=%q err=%v creates=%d", url, err, len(spy.creates))
	}
}

type staticBundleCred struct{ access string }

func (s *staticBundleCred) Credential(context.Context) (Credential, error) {
	return Credential{Access: s.access}, nil
}
