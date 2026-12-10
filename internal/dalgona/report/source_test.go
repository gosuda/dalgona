package report

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGHTokenParse(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  string
		want string
		ok   bool
	}{
		"newline":      {"tok123\n", "tok123", true},
		"crlf":         {"tok123\r\n", "tok123", true},
		"no newline":   {"tok123", "tok123", true},
		"empty":        {"", "", false},
		"newline only": {"\n", "", false},
		"embedded nl":  {"a\nb\n", "", false},
		"control":      {"a\x01b\n", "", false},
		"oversized":    {strings.Repeat("a", ghTokenMaxBytes+1) + "\n", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			source := &GHSource{
				lookPath: func(string) (string, error) { return "/bin/gh", nil },
				run: func(context.Context, string) ([]byte, error) {
					calls++
					return []byte(tc.raw), nil
				},
			}
			got, err := source.Credential(context.Background())
			if tc.ok != (err == nil) || got.Access != tc.want {
				t.Fatalf("Credential(%q) = %q, %v; want %q, ok=%v", tc.raw, got.Access, err, tc.want, tc.ok)
			}
			if !tc.ok {
				_, _ = source.Credential(context.Background())
				if calls != 2 {
					t.Fatalf("rejected token cached: calls = %d, want 2", calls)
				}
			}
		})
	}
}

func TestGHSourceCachesWithinRun(t *testing.T) {
	calls := 0
	source := &GHSource{
		lookPath: func(string) (string, error) { return "/bin/gh", nil },
		run: func(context.Context, string) ([]byte, error) {
			calls++
			return []byte("tok\n"), nil
		},
	}
	ctx := context.Background()
	first, err := source.Credential(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := source.Credential(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || first.Access != "tok" || second.Access != "tok" {
		t.Fatalf("calls = %d, access = %q/%q", calls, first.Access, second.Access)
	}
	source.BeginRun()
	if _, err := source.Credential(ctx); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 after BeginRun", calls)
	}
}

func TestGHSourceEnvStrippedAndCapped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script test")
	}
	dir := t.TempDir()
	argvFile, envFile := filepath.Join(dir, "argv"), filepath.Join(dir, "env")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$TEST_GH_ARGV\"\nenv > \"$TEST_GH_ENV\"\nprintf '%s' \"$TEST_GH_OUT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_GH_ARGV", argvFile)
	t.Setenv("TEST_GH_ENV", envFile)
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(key, "leaked-"+key)
	}
	t.Setenv("TEST_GH_OUT", "tok-live\n")
	cred, err := NewGHSource().Credential(context.Background())
	if err != nil || cred.Access != "tok-live" {
		t.Fatalf("Credential = %+v, err = %v", cred, err)
	}
	assertFakeGHInvocation(t, argvFile, envFile)
	t.Setenv("TEST_GH_OUT", strings.Repeat("z", ghTokenMaxBytes+2)+"\n")
	if _, err := NewGHSource().Credential(context.Background()); err == nil {
		t.Fatal("oversized gh stdout accepted")
	}
}

func assertFakeGHInvocation(t *testing.T, argvFile, envFile string) {
	t.Helper()
	argv, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(argv)); got != "auth token --hostname github.com --no-refresh" {
		t.Fatalf("gh argv = %q", got)
	}
	envData, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(envData)
	for _, leaked := range []string{"GH_TOKEN=", "GITHUB_TOKEN=", "GH_ENTERPRISE_TOKEN=", "GITHUB_ENTERPRISE_TOKEN="} {
		if strings.Contains(envText, leaked) {
			t.Fatalf("child env leaked %s", leaked)
		}
	}
	if !strings.Contains(envText, "PATH=") {
		t.Fatal("child env lost PATH")
	}
}

func mustWriteCredential(t *testing.T, home, access string, expires time.Time) {
	t.Helper()
	if err := writeCredential(home, access, expires); err != nil {
		t.Fatal(err)
	}
}

func assertAppCredentialExpired(t *testing.T, source *AppSource, label string) {
	t.Helper()
	if _, err := source.Credential(context.Background()); err == nil || !strings.Contains(err.Error(), "failure reporting authorization expired; run dalgona failures reporting login") {
		t.Fatalf("%s error = %v", label, err)
	}
}

func TestAppSourceExpired(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mustWriteCredential(t, home, "expired-tok", now)
	source, err := NewAppSource(home, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	assertAppCredentialExpired(t, source, "expired on-disk credential")
	mustWriteCredential(t, home, "live-tok", now.Add(time.Hour))
	cred, err := source.Credential(context.Background())
	if err != nil || cred.Access != "live-tok" {
		t.Fatalf("before expiry = %+v, err = %v", cred, err)
	}
	now = now.Add(time.Hour)
	assertAppCredentialExpired(t, source, "after clock advance")
	mustWriteCredential(t, home, "fresh-tok", now.Add(2*time.Hour))
	cred, err = source.Credential(context.Background())
	if err != nil || cred.Access != "fresh-tok" {
		t.Fatalf("after fresh login = %+v, err = %v", cred, err)
	}
}

func TestOpenConsentedDisabledSilent(t *testing.T) {
	var notice bytes.Buffer
	opened, err := OpenConsented(context.Background(), OpenParams{Home: t.TempDir(), Method: "gh", Enabled: false, Notice: &notice})
	if err != nil || opened != nil || notice.Len() != 0 {
		t.Fatalf("disabled: opened=%v err=%v notice=%q", opened, err, notice.String())
	}
}

func TestOpenConsentedOverriddenHome(t *testing.T) {
	var notice bytes.Buffer
	opened, err := OpenConsented(context.Background(), OpenParams{Home: t.TempDir(), Method: "gh", Enabled: true, HomeOverridden: true, Notice: &notice})
	if err != nil || opened != nil || !strings.Contains(notice.String(), "off for an overridden home") {
		t.Fatalf("overridden: opened=%v err=%v notice=%q", opened, err, notice.String())
	}
}

func TestOpenConsentedConsentGates(t *testing.T) {
	home := t.TempDir()
	var notice bytes.Buffer
	params := OpenParams{Home: home, Method: "gh", Enabled: true, Notice: &notice}
	opened, err := OpenConsented(context.Background(), params)
	if err != nil || opened != nil || !strings.Contains(notice.String(), "automatic failure reporting is off: consent is required") {
		t.Fatalf("no consent: opened=%v err=%v notice=%q", opened, err, notice.String())
	}
	if writeErr := WriteConsent(home, "app", time.Now()); writeErr != nil {
		t.Fatal(writeErr)
	}
	notice.Reset()
	opened, err = OpenConsented(context.Background(), params)
	if err != nil || opened != nil || !strings.Contains(notice.String(), "authentication changed") {
		t.Fatalf("method switch: opened=%v err=%v notice=%q", opened, err, notice.String())
	}
}

func TestOpenConsentedValidConsent(t *testing.T) {
	home := t.TempDir()
	if err := WriteConsent(home, "gh", time.Now()); err != nil {
		t.Fatal(err)
	}
	opened, err := OpenConsented(context.Background(), OpenParams{Home: home, Method: "gh", Enabled: true, Notice: &bytes.Buffer{}})
	if err != nil || opened == nil {
		t.Fatalf("valid consent: opened=%v err=%v", opened, err)
	}
	defer func() { _ = opened.Close(context.Background()) }()
}

func TestAppSourceReloadsCredential(t *testing.T) {
	home := t.TempDir()
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := NewAppSource(home, func() time.Time { return clock })
	if err != nil {
		t.Fatalf("NewAppSource: %v", err)
	}
	if _, err = s.Credential(context.Background()); err == nil {
		t.Fatal("Credential before login: expected error")
	}
	if err = writeCredential(home, "token-two", clock.Add(time.Hour)); err != nil {
		t.Fatalf("writeCredential: %v", err)
	}
	cred, err := s.Credential(context.Background())
	if err != nil {
		t.Fatalf("Credential after login: %v", err)
	}
	if cred.Access != "token-two" {
		t.Fatalf("access = %q, want token-two", cred.Access)
	}
}
