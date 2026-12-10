package report

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/secrets"
	"github.com/gosuda/dalgona/internal/dalgona/github"
)

const maxBugBundleBodyBytes = 32768

type BugBundleSubmitOptions struct {
	Home           string
	Method         string
	Version        string
	Submit         bool
	HomeOverridden bool
	Title          string
	Body           string
	Client         GitHub
	Credentials    CredentialSource
	NewGHSource    func() CredentialSource
	NewAppSource   func(home string, now func() time.Time) (CredentialSource, error)
	NewClient      func(version string, source CredentialSource) (GitHub, error)
	Now            func() time.Time
}

func SubmitBugBundle(ctx context.Context, opts BugBundleSubmitOptions) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !opts.Submit {
		return "", errors.New("bug bundle: submission requires explicit submit consent")
	}
	title, body, err := sanitizeBugBundlePayload(opts.Title, opts.Body)
	if err != nil {
		return "", err
	}
	client, err := resolveBugBundleClient(opts)
	if err != nil {
		return "", err
	}
	issue, _, err := client.CreateIssue(ctx, github.CreateIssue{
		Owner: reportOwner,
		Repo:  reportRepo,
		Title: title,
		Body:  body,
	})
	if err != nil {
		return "", err
	}
	return cmp.Or(issue.URL, fmt.Sprintf("https://github.com/%s/%s/issues/%d", reportOwner, reportRepo, issue.Number)), nil
}

func sanitizeBugBundlePayload(rawTitle, rawBody string) (string, string, error) {
	title := cmp.Or(strings.TrimSpace(rawTitle), "dalgona bug bundle")
	body := strings.TrimSpace(rawBody)
	if body == "" {
		return "", "", errors.New("bug bundle: empty body")
	}
	if len(secrets.Scan(title)) > 0 || len(secrets.Scan(body)) > 0 {
		return "", "", errors.New("bug bundle: refused unredacted secret in issue payload")
	}
	if len(title) > maxTitleBytes {
		title = title[:maxTitleBytes]
	}
	if len(body) > maxBugBundleBodyBytes {
		body = body[:maxBugBundleBodyBytes]
	}
	return title, body, nil
}

func resolveBugBundleClient(opts BugBundleSubmitOptions) (GitHub, error) {
	if opts.Client != nil {
		return opts.Client, nil
	}
	if opts.HomeOverridden {
		return nil, errors.New("bug bundle submission is off for an overridden home")
	}
	method := cmp.Or(opts.Method, consentMethodGH)
	if !ConsentValid(opts.Home, method) {
		return nil, errors.New("bug bundle submission requires failure reporting consent")
	}
	source, err := resolveBugBundleSource(opts, method)
	if err != nil {
		return nil, err
	}
	newClient := opts.NewClient
	if newClient == nil {
		newClient = func(version string, cred CredentialSource) (GitHub, error) {
			return NewReporterClient("https://api.github.com", nil, version, cred)
		}
	}
	return newClient(opts.Version, source)
}

func resolveBugBundleSource(opts BugBundleSubmitOptions, method string) (CredentialSource, error) {
	if opts.Credentials != nil {
		return opts.Credentials, nil
	}
	source, err := buildSource(OpenParams{
		Home:         opts.Home,
		Method:       method,
		Now:          opts.Now,
		NewGHSource:  opts.NewGHSource,
		NewAppSource: opts.NewAppSource,
	}, io.Discard)
	if err != nil {
		return nil, err
	}
	if source == nil {
		return nil, errors.New("bug bundle submission credential unavailable")
	}
	return source, nil
}
