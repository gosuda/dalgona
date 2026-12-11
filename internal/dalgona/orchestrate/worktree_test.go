package orchestrate

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func writeWorktreeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func initIgnoredTrackedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runTestGit(t, dir, "init")
	runTestGit(t, dir, "config", "user.name", "Test")
	runTestGit(t, dir, "config", "user.email", "test@example.invalid")
	writeWorktreeFile(t, dir, ".gitignore", "*.secret\n")
	writeWorktreeFile(t, dir, "README.md", "hello\n")
	writeWorktreeFile(t, dir, "tracked.secret", "initial-secret\n")
	runTestGit(t, dir, "add", ".gitignore", "README.md")
	runTestGit(t, dir, "add", "-f", "tracked.secret")
	runTestGit(t, dir, "commit", "-m", "initial")
	return dir
}

func TestSnapshotTreeCommitPreservesForceAddedIgnoredFiles(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	writeWorktreeFile(t, dir, "tracked.secret", "updated-secret\n")
	writeWorktreeFile(t, dir, "untracked.secret", "ignored-only\n")

	commitSHA, err := snapshotTreeCommit(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatalf("snapshotTreeCommit: %v", err)
	}
	treeEntries := strings.Fields(runTestGit(t, dir, "ls-tree", "-r", "--name-only", commitSHA))
	if !slices.Contains(treeEntries, "tracked.secret") {
		t.Fatalf("snapshot tree %v dropped force-added ignored file tracked.secret", treeEntries)
	}
	if slices.Contains(treeEntries, "untracked.secret") {
		t.Fatalf("snapshot tree %v unexpectedly included untracked ignored file", treeEntries)
	}
	if got := runTestGit(t, dir, "show", commitSHA+":tracked.secret"); got != "updated-secret\n" {
		t.Fatalf("snapshot tracked.secret = %q, want %q", got, "updated-secret\n")
	}
}

func TestApplyPatchAtomicModifiesForceAddedIgnoredFile(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	patch := []byte("diff --git a/tracked.secret b/tracked.secret\n--- a/tracked.secret\n+++ b/tracked.secret\n@@ -1 +1 @@\n-initial-secret\n+patched-secret\n")
	if err := ApplyPatchAtomic(t.Context(), dir, patch); err != nil {
		t.Fatalf("ApplyPatchAtomic: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tracked.secret"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "patched-secret\n" {
		t.Fatalf("tracked.secret = %q, want %q", string(data), "patched-secret\n")
	}
}

func envMap(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

func TestHardenedGitEnvSanitizesAndAppendsConfig(t *testing.T) {
	t.Parallel()
	base := []string{
		"PATH=/usr/bin",
		"HOME=/tmp/home",
		"GIT_DIR=/evil/git",
		"GIT_WORK_TREE=/evil/wt",
		"GIT_INDEX_FILE=/evil/idx",
		"GIT_CONFIG_GLOBAL=/evil/cfg",
		"GIT_CONFIG_PARAMETERS='core.hooksPath=/evil'",
		"GIT_SSH_COMMAND=evil-ssh",
	}
	extraEnv := []string{"GIT_INDEX_FILE=/tmp/snap.index", "GIT_AUTHOR_NAME=dalgona"}
	extraCfg := [2]string{"http.https://example.invalid.extraHeader", "Authorization: Basic abc"}
	got := envMap(HardenedGitEnv(base, extraEnv, extraCfg))

	for _, stripped := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_CONFIG_PARAMETERS", "GIT_SSH_COMMAND"} {
		if _, ok := got[stripped]; ok {
			t.Fatalf("HardenedGitEnv leaked %s=%q", stripped, got[stripped])
		}
	}
	want := map[string]string{
		"PATH":                "/usr/bin",
		"HOME":                "/tmp/home",
		"GIT_TERMINAL_PROMPT": "0",
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_COUNT":    "4",
		"GIT_CONFIG_KEY_0":    "credential.helper",
		"GIT_CONFIG_VALUE_0":  "",
		"GIT_CONFIG_KEY_1":    "core.hooksPath",
		"GIT_CONFIG_VALUE_1":  os.DevNull,
		"GIT_CONFIG_KEY_2":    "commit.gpgSign",
		"GIT_CONFIG_VALUE_2":  "false",
		"GIT_CONFIG_KEY_3":    extraCfg[0],
		"GIT_CONFIG_VALUE_3":  extraCfg[1],
		"GIT_INDEX_FILE":      "/tmp/snap.index",
		"GIT_AUTHOR_NAME":     "dalgona",
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("HardenedGitEnv[%s] = %q, want %q", k, got[k], v)
		}
	}
}

func TestWorktreeGitRunDisablesRepoHooks(t *testing.T) {
	t.Parallel()
	dir := initIgnoredTrackedRepo(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hookPath := filepath.Join(dir, ".git", "hooks", "post-checkout")
	script := "#!/bin/sh\necho ran > " + marker + "\n"
	if err := os.WriteFile(hookPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	wtDir := filepath.Join(t.TempDir(), "wt")
	if err := createWorktree(t.Context(), dir, wtDir, "HEAD"); err != nil {
		t.Fatalf("createWorktree: %v", err)
	}
	t.Cleanup(func() { removeWorktree(dir, wtDir) })
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("post-checkout hook executed despite HardenedGitEnv")
	}
}
