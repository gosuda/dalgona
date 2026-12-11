package rpcserver

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/failure"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/secrets"
)

const (
	bugBundleDirName  = "bug-bundles"
	bugBundleMaxFails = 5
	bugBundleMaxTitle = 180
)

var (
	secretPlaceholderRe = regexp.MustCompile(`\{\{secret:[^}]+\}\}`)
	urlCredentialRe     = regexp.MustCompile(`https?://[^/\s:@]+:[^/\s@]+@`)
	bearerTokenRe       = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`)
	emailAddressRe      = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	userHomePathRe      = regexp.MustCompile(`(?:/Users/|/home/|C:\\Users\\)[A-Za-z0-9._-]+`)
)

type BugSubmitRequest struct {
	Title      string
	Body       string
	BundlePath string
	ThreadID   string
}

type bugBundleDraft struct {
	path          string
	body          string
	redactedCount int
	digest        string
}

func (s *server) bugBundle(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeBugBundleParams(params)
	if err != nil {
		return nil, err
	}
	if err = s.requireOptionalThread(p.ThreadID); err != nil {
		return nil, err
	}
	cfg := s.host.Config()
	if p.Submit && s.opts.BugSubmit == nil {
		return nil, invalidRequest("bug submission requires dalgona daemon with failure reporting configured")
	}
	draft, err := s.prepareBugBundleDraft(ctx, cfg, p)
	if err != nil {
		return nil, err
	}
	if !p.Submit {
		return rpc.Marshal(rpc.BugBundleResult{
			BundlePath:    draft.path,
			RedactedCount: draft.redactedCount,
			Digest:        draft.digest,
		})
	}
	return s.submitBugBundle(ctx, p, draft)
}

func (s *server) prepareBugBundleDraft(ctx context.Context, cfg config.Config, p rpc.BugBundleParams) (bugBundleDraft, error) {
	if p.Submit && (p.BundlePath != "" || p.Digest != "") {
		return readVerifiedBugBundle(cfg.Home, p.BundlePath, p.Digest)
	}
	raw := s.buildRawBugBundle(ctx, cfg, p)
	redacted, redactedCount, err := redactBugBundle(raw, s.host.Auth(), cfg)
	if err != nil {
		return bugBundleDraft{}, internalError(err)
	}
	bundlePath, err := writeBugBundleFile(cfg.Home, redacted)
	if err != nil {
		return bugBundleDraft{}, internalError(err)
	}
	return bugBundleDraft{
		path:          bundlePath,
		body:          redacted,
		redactedCount: redactedCount,
		digest:        bugBundleDigest(redacted),
	}, nil
}

func (s *server) submitBugBundle(ctx context.Context, p rpc.BugBundleParams, draft bugBundleDraft) (jsontext.Value, error) {
	title := bugBundleTitle(s.host.Config(), s.host.Auth(), p.Note, draft.redactedCount)
	issueURL, err := s.opts.BugSubmit(ctx, BugSubmitRequest{
		Title:      title,
		Body:       draft.body,
		BundlePath: draft.path,
		ThreadID:   p.ThreadID,
	})
	if err != nil {
		return nil, internalError(err)
	}
	return rpc.Marshal(rpc.BugBundleResult{
		BundlePath:    draft.path,
		IssueURL:      issueURL,
		RedactedCount: draft.redactedCount,
		Digest:        draft.digest,
	})
}

func readVerifiedBugBundle(home, rawPath, wantDigest string) (bugBundleDraft, error) {
	trimmedDigest := strings.ToLower(strings.TrimSpace(wantDigest))
	if trimmedDigest == "" {
		return bugBundleDraft{}, invalidParams("bundlePath and digest are required together")
	}
	targetReal, err := verifyBugBundlePath(home, rawPath)
	if err != nil {
		return bugBundleDraft{}, err
	}
	data, err := os.ReadFile(targetReal)
	if err != nil {
		return bugBundleDraft{}, internalError(err)
	}
	gotDigest := bugBundleDigest(string(data))
	if !digestsEqual(gotDigest, trimmedDigest) {
		return bugBundleDraft{}, invalidParams("bug bundle digest mismatch")
	}
	return bugBundleDraft{path: targetReal, body: string(data), digest: gotDigest}, nil
}

func verifyBugBundlePath(home, rawPath string) (string, error) {
	trimmedPath := strings.TrimSpace(rawPath)
	if trimmedPath == "" {
		return "", invalidParams("bundlePath and digest are required together")
	}
	dirReal, err := evalAbsPath(filepath.Join(home, bugBundleDirName))
	if err != nil {
		return "", invalidParams("bug bundle directory unavailable")
	}
	info, err := os.Lstat(trimmedPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", invalidParams("invalid bundlePath")
	}
	targetReal, err := evalAbsPath(trimmedPath)
	if err != nil || !withinAuthorizedRoot(dirReal, targetReal) {
		return "", invalidParams("bundlePath must be inside bug-bundles")
	}
	return targetReal, nil
}

func digestsEqual(got, want string) bool {
	return len(got) == len(want) && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func bugBundleDigest(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func decodeBugBundleParams(params jsontext.Value) (rpc.BugBundleParams, error) {
	var p rpc.BugBundleParams
	err := decodeParams(params, func(name string, d *jsontext.Decoder) error {
		var readErr error
		switch name {
		case "threadId":
			p.ThreadID, readErr = rpc.ReadString(d)
		case "submit":
			p.Submit, readErr = rpc.ReadBool(d)
		case "note":
			p.Note, readErr = rpc.ReadString(d)
		case "bundlePath":
			p.BundlePath, readErr = rpc.ReadString(d)
		case "digest":
			p.Digest, readErr = rpc.ReadString(d)
		default:
			readErr = d.SkipValue()
		}
		return readErr
	})
	return p, err
}

func (s *server) buildRawBugBundle(ctx context.Context, cfg config.Config, p rpc.BugBundleParams) string {
	var b strings.Builder
	b.WriteString("# Dalgona Bug Bundle\n\n")
	fmt.Fprintf(&b, "- Product: %s\n", cfg.Product)
	fmt.Fprintf(&b, "- Version: %s\n", config.Version())
	fmt.Fprintf(&b, "- Build: %s\n", config.Build())
	fmt.Fprintf(&b, "- OS: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(&b, "- Go: %s\n", runtime.Version())
	fmt.Fprintf(&b, "- Time: %s\n", time.Now().UTC().Format(time.RFC3339))
	if note := strings.TrimSpace(p.Note); note != "" {
		fmt.Fprintf(&b, "\n## Note\n\n%s\n", note)
	}
	s.appendThreadBundleSummary(&b, ctx, p.ThreadID)
	s.appendFailureBundleSummary(&b, ctx)
	return b.String()
}

func (s *server) appendThreadBundleSummary(b *strings.Builder, ctx context.Context, threadID string) {
	if threadID == "" {
		return
	}
	info, ok := s.info(threadID)
	if !ok {
		return
	}
	b.WriteString("\n## Thread Summary\n\n")
	fmt.Fprintf(b, "- ThreadID: %s\n", info.ID)
	fmt.Fprintf(b, "- Model: %s\n", info.Model)
	fmt.Fprintf(b, "- Cwd: %s\n", info.Cwd)
	thread, err := s.open(ctx, threadID)
	if err != nil {
		return
	}
	if snap, snapErr := s.snapshot(thread, (*tracker).replayAll); snapErr == nil {
		fmt.Fprintf(b, "- Turns: %d\n", len(snap.turns))
	}
}

func (s *server) appendFailureBundleSummary(b *strings.Builder, ctx context.Context) {
	records, err := s.failureRecords(ctx, failure.Query{Limit: bugBundleMaxFails})
	if err != nil || len(records) == 0 {
		return
	}
	b.WriteString("\n## Recent Failures\n\n")
	for _, rec := range records {
		fmt.Fprintf(b, "- %s %s %s (%s): %s\n", rec.Time.UTC().Format(time.RFC3339), rec.Class, rec.Tool, rec.ID, rec.Error)
	}
}

func redactBugBundle(raw string, store *auth.Store, cfg config.Config) (string, int, error) {
	text := raw
	count := 0
	text, n := replacePathRoots(text, cfg)
	count += n
	if store != nil {
		masked, err := store.MaskWithError(text)
		if err != nil {
			return "", 0, fmt.Errorf("bug bundle mask secrets: %w", err)
		}
		text = masked
	}
	text, n = replaceAllRegex(text, secretPlaceholderRe, "[REDACTED:secret]")
	count += n
	text, n = redactScannedSecrets(text)
	count += n
	text, n = redactPII(text)
	count += n
	return text, count, nil
}

type pathAlias struct {
	prefix string
	label  string
}

func replacePathRoots(text string, cfg config.Config) (string, int) {
	aliases := buildPathAliases(cfg)
	count := 0
	for _, alias := range aliases {
		hits := strings.Count(text, alias.prefix)
		if hits > 0 {
			text = strings.ReplaceAll(text, alias.prefix, alias.label)
			count += hits
		}
	}
	return text, count
}

func buildPathAliases(cfg config.Config) []pathAlias {
	var out []pathAlias
	add := func(dir, label string) {
		clean := filepath.Clean(dir)
		if clean == "" || clean == "." || clean == string(filepath.Separator) {
			return
		}
		out = append(out, pathAlias{prefix: clean, label: label})
	}
	add(cfg.Home, "<PRODUCT_HOME>")
	add(cfg.Cwd, "<WORKSPACE>")
	if userHome, err := os.UserHomeDir(); err == nil {
		add(userHome, "<HOME>")
	}
	slices.SortFunc(out, func(a, b pathAlias) int {
		return cmp.Compare(len(b.prefix), len(a.prefix))
	})
	return out
}

func redactScannedSecrets(text string) (string, int) {
	hits := secrets.Scan(text)
	if len(hits) == 0 {
		return text, 0
	}
	var out strings.Builder
	pos := 0
	for _, hit := range hits {
		out.WriteString(text[pos:hit.Start])
		out.WriteString("[REDACTED:")
		out.WriteString(hit.Type)
		out.WriteByte(']')
		pos = hit.End
	}
	out.WriteString(text[pos:])
	return out.String(), len(hits)
}

func redactPII(text string) (string, int) {
	rules := []struct {
		re          *regexp.Regexp
		replacement string
	}{
		{urlCredentialRe, "https://[REDACTED:url_cred]@"},
		{bearerTokenRe, "Bearer [REDACTED:token]"},
		{emailAddressRe, "[REDACTED:email]"},
		{userHomePathRe, "<USER_HOME>"},
	}
	total := 0
	for _, rule := range rules {
		var n int
		text, n = replaceAllRegex(text, rule.re, rule.replacement)
		total += n
	}
	return text, total
}

func replaceAllRegex(text string, re *regexp.Regexp, replacement string) (string, int) {
	matches := re.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text, 0
	}
	return re.ReplaceAllString(text, replacement), len(matches)
}

func writeBugBundleFile(home, content string) (string, error) {
	dir := filepath.Join(home, bugBundleDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create bug bundle dir: %w", err)
	}
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return "", fmt.Errorf("bug bundle id: %w", err)
	}
	name := fmt.Sprintf("bug-%s-%s.md", time.Now().UTC().Format("20060102T150405Z"), hex.EncodeToString(suffix))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("write bug bundle: %w", err)
	}
	return path, nil
}

func bugBundleTitle(cfg config.Config, store *auth.Store, note string, redactedCount int) string {
	return bugBundleTitleWith(cfg, note, redactedCount, func(raw string) (string, int, error) {
		return redactBugBundle(raw, store, cfg)
	})
}

func bugBundleTitleWith(cfg config.Config, note string, redactedCount int, redact func(string) (string, int, error)) string {
	firstLine, _, _ := strings.Cut(strings.TrimSpace(note), "\n")
	if firstLine != "" {
		clean, _, err := redact(firstLine)
		if err != nil {
			firstLine = ""
		} else {
			firstLine = strings.TrimSpace(clean)
		}
	}
	title := fmt.Sprintf("[%s %s] bug report", cfg.Product, config.Version())
	if firstLine != "" {
		title += ": " + firstLine
	} else if redactedCount > 0 {
		title += " (redacted bundle)"
	}
	return truncateRunes(title, bugBundleMaxTitle)
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
