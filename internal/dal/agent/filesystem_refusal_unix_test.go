//go:build unix

package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func revokePublication(t *testing.T, dir string) func() {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, info.Mode().Perm()&^0o222); err != nil {
		t.Fatal(err)
	}
	restore := func() {
		if err := os.Chmod(dir, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(restore)
	return restore
}

func requireDiskText(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v; want %q", path, got, err, want)
	}
}

func displaceEditTarget(t *testing.T, kind, path string) func() {
	t.Helper()
	if kind == "read-only" {
		if err := os.Chmod(path, 0o400); err != nil {
			t.Fatal(err)
		}
		restore := revokePublication(t, filepath.Dir(path))
		return func() {
			restore()
			requireDiskText(t, path, "old\n")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	return checkReplacement(t, kind, path)
}

func checkReplacement(t *testing.T, kind, path string) func() {
	t.Helper()
	switch kind {
	case "directory":
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return func() {
			if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
				t.Fatalf("expected empty directory, got %v, %v", entries, err)
			}
		}
	case "external link":
		return substituteExternalLink(t, path)
	default:
		return func() {
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("expected absent edit target, got %v", err)
			}
		}
	}
}

func substituteExternalLink(t *testing.T, path string) func() {
	t.Helper()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	return func() {
		requireDiskText(t, outside, "old\n")
		if target, err := os.Readlink(path); err != nil || target != outside {
			t.Fatalf("link replaced: %q, %v", target, err)
		}
	}
}

func TestApprovedPatchRefusesDisplacedTargetWithoutPartialWrites(t *testing.T) {
	for _, kind := range []string{"missing", "directory", "external link", "read-only"} {
		t.Run(kind, func(t *testing.T) {
			checkDisplacedPatch(t, kind)
		})
	}
}

func checkDisplacedPatch(t *testing.T, kind string) {
	t.Helper()
	h := newHarness(t, withApproval(config.ApprovalAsk))
	h.write("first.txt", "before\n")
	h.write("sub/target.txt", "old\n")
	const args = `{"changes":[{"path":"first.txt","old":"before","new":"after"},{"path":"sub/target.txt","old":"old","new":"new"}]}`
	h.model.push(calls(call{id: "edit", name: "patch", args: args}), text("refused"), text("recovered"))
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	h.submit(thread, "edit both files")
	prompt := nextApprovalPrompt(t, updates)
	if prompt.CallID != "edit" {
		t.Fatalf("unexpected prompt: %+v", prompt)
	}
	check := displaceEditTarget(t, kind, filepath.Join(h.cwd, "sub", "target.txt"))
	if err := thread.Answer(prompt.RequestID, ReplyAccept); err != nil {
		t.Fatal(err)
	}
	h.waitIdle(thread)
	check()
	requireDiskText(t, filepath.Join(h.cwd, "first.txt"), "before\n")
	events := h.events(thread.ID())
	result := completedOutputs(events)["edit"]
	if !started(events, "edit") || result.OK || !strings.Contains(result.Output, "target.txt") {
		t.Fatalf("want failed apply naming target, got %+v", result)
	}
	h.submit(thread, "continue")
	h.waitIdle(thread)
	if turn := lastTurn(h.events(thread.ID())); turn.Status != "completed" || turn.TurnID == lastTurn(events).TurnID {
		t.Fatalf("no successful next turn: %+v", turn)
	}
}

func TestDeniedOutputSpillLeavesNoBlobAndAllowsRetry(t *testing.T) {
	filler := strings.Repeat("filler row of text\n", 4000)
	h := evidenceHarness(t, deliverFake{name: "deliver", class: tool.ClassRead, log: newEvidenceLog(), filler: filler})
	h.model.push(calls(call{id: "denied", name: "deliver", args: "{}"}))
	thread := h.start()
	dir := filepath.Join(h.home, "blobs")
	restore := revokePublication(t, dir)
	h.submit(thread, "deliver output")
	h.waitIdle(thread)
	restore()
	events := h.events(thread.ID())
	turn := lastTurn(events)
	result := completedOutputs(events)["denied"]
	if !started(events, "denied") || result.Spill != nil || result.OK || !strings.Contains(turn.Error+result.Output, syscall.EACCES.Error()) {
		t.Fatalf("want spill permission refusal, got turn %+v, result %+v", turn, result)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("failed spill left files: %v, %v", files, err)
	}
	requireSpillRetry(t, h, thread, filler)
}

func requireSpillRetry(t *testing.T, h *harness, thread *Thread, filler string) {
	t.Helper()
	h.model.push(calls(call{id: "retry", name: "deliver", args: "{}"}), text("done"))
	h.submit(thread, "retry read")
	h.waitIdle(thread)
	retry := completedOutputs(h.events(thread.ID()))["retry"]
	if !retry.OK || retry.Spill == nil {
		t.Fatalf("retry ok=%v, spill=%v", retry.OK, retry.Spill)
	}
	raw, err := os.ReadFile(filepath.Join(h.home, retry.Spill.Path))
	if err != nil || !strings.HasPrefix(string(raw), filler) {
		t.Fatalf("retry spill content mismatch: len=%d, err=%v", len(raw), err)
	}
}
