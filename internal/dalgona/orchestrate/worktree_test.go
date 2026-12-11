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
