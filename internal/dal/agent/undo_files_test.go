package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/journal"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func TestUndoFilesRestoresPurePatchTurnAndSupportsDryRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	origA := "alpha one\n"
	origB := "beta one\n"
	h.write("a.txt", origA)
	h.write("b.txt", origB)
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"alpha one", "alpha two"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"beta one", "beta two"})}),
		text("patched both"),
	)
	thread := h.start()
	h.submit(thread, "update a and b")
	h.waitIdle(thread)

	dry, err := thread.UndoFiles(t.Context(), true)
	if err != nil {
		t.Fatalf("dry-run UndoFiles: %v", err)
	}
	if len(dry.Files) != 2 || dry.TurnID == "" {
		t.Fatalf("dry-run result = %+v", dry)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "alpha two\n")

	res, err := thread.UndoFiles(t.Context(), false)
	if err != nil {
		t.Fatalf("UndoFiles: %v", err)
	}
	if len(res.Files) != 2 || res.Files[0].RestoredSHA != snapshot.Digest([]byte(origA)) {
		t.Fatalf("UndoFiles result = %+v", res)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), origA)
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), origB)
}

func assertDiskContent(t *testing.T, path, want string) {
	t.Helper()
	if got := mustReadDisk(t, path); got != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func TestUndoFilesNegativeControl4RefusesDriftedFileAtomically(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before-a\n")
	h.write("b.txt", "before-b\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "p2", name: "patch", args: patchArgs("b.txt", [2]string{"before-b", "after-b"})}),
		text("edited both"),
	)
	thread := h.start()
	h.submit(thread, "edit a and b")
	h.waitIdle(thread)

	h.write("b.txt", "externally drifted\n")

	_, err := thread.UndoFiles(t.Context(), false)
	if !errors.Is(err, ErrUndoFileDrift) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoFileDrift", err)
	}
	if got := mustReadDisk(t, filepath.Join(h.cwd, "a.txt")); got != "after-a\n" {
		t.Fatalf("a.txt was partially written on drift refusal: %q", got)
	}
	if got := mustReadDisk(t, filepath.Join(h.cwd, "b.txt")); got != "externally drifted\n" {
		t.Fatalf("b.txt changed on drift refusal: %q", got)
	}
}

func TestUndoFilesNegativeControl4RefusesWhenExecRan(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before-a\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "e1", name: "exec", args: `{"command":"echo side-effect > side.txt"}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "patch and run exec")
	h.waitIdle(thread)

	_, err := thread.UndoFiles(t.Context(), false)
	if !errors.Is(err, ErrUndoExecRan) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoExecRan", err)
	}
	if got := mustReadDisk(t, filepath.Join(h.cwd, "a.txt")); got != "after-a\n" {
		t.Fatalf("a.txt was restored despite exec: %q", got)
	}
}

func TestUndoFilesFailsClosedWhenPreBlobWasSecretMasked(t *testing.T) {
	t.Parallel()
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`secret-[a-z0-9]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) { h.cfg.Auth = store })
	h.write("cfg.txt", "token=secret-abcd1234\nline=old\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("cfg.txt", [2]string{"line=old", "line=new"})}),
		text("updated"),
	)
	thread := h.start()
	h.submit(thread, "edit secret file")
	h.waitIdle(thread)

	_, err = thread.UndoFiles(t.Context(), false)
	if !errors.Is(err, ErrUndoMissingPreImage) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoMissingPreImage", err)
	}
	if got := mustReadDisk(t, filepath.Join(h.cwd, "cfg.txt")); got != "token=secret-abcd1234\nline=new\n" {
		t.Fatalf("cfg.txt corrupted on masked pre-image refusal: %q", got)
	}
}

func TestUndoFilesSkipsCreateThenDeleteNoopInSameTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	origA := "alpha one\n"
	h.write("a.txt", origA)
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"alpha one", "alpha two"})}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"scratch.txt","create":"temp\n"}]}`}),
		calls(call{id: "p3", name: "patch", args: `{"changes":[{"path":"scratch.txt","delete":true}]}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "edit a and create then delete scratch")
	h.waitIdle(thread)

	res, err := thread.UndoFiles(t.Context(), false)
	if err != nil {
		t.Fatalf("UndoFiles: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0].Path != "a.txt" {
		t.Fatalf("UndoFiles result = %+v, want only a.txt", res)
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), origA)
	if _, statErr := os.Stat(filepath.Join(h.cwd, "scratch.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("scratch.txt stat = %v, want ErrNotExist", statErr)
	}
}

func TestUndoFilesReturnsNothingWhenOnlyCreateThenDelete(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.model.push(
		calls(call{id: "p1", name: "patch", args: `{"changes":[{"path":"scratch.txt","create":"temp\n"}]}`}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"scratch.txt","delete":true}]}`}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "create then delete scratch")
	h.waitIdle(thread)

	if _, err := thread.UndoFiles(t.Context(), false); !errors.Is(err, ErrUndoNothing) {
		t.Fatalf("UndoFiles err = %v, want ErrUndoNothing", err)
	}
}

func mustReadDisk(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

type interceptUndoRunner struct {
	runner.Runner
	onWrite  func(path string, data []byte, perm fs.FileMode) error
	onRemove func(path string) error
}

func (r interceptUndoRunner) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	if r.onWrite != nil {
		if err := r.onWrite(path, data, perm); err != nil {
			return err
		}
	}
	return r.Runner.WriteFile(ctx, path, data, perm)
}

func (r interceptUndoRunner) Remove(ctx context.Context, path string) error {
	if r.onRemove != nil {
		if err := r.onRemove(path); err != nil {
			return err
		}
	}
	return r.Runner.Remove(ctx, path)
}

func (interceptUndoRunner) LinkFile(_ context.Context, oldpath, newpath string) error {
	return os.Link(oldpath, newpath)
}

func newBlockingUndoHarness(t *testing.T, hookActive *bool, applying, release chan struct{}) *harness {
	t.Helper()
	return newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{
				Runner: base,
				onWrite: func(string, []byte, fs.FileMode) error {
					return waitBlockingUndoWrite(*hookActive, applying, release)
				},
			}, nil
		}
	})
}

func waitBlockingUndoWrite(active bool, applying, release chan struct{}) error {
	if !active {
		return nil
	}
	close(applying)
	select {
	case <-release:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("timed out waiting for release")
	}
}

func TestUndoFilesBlocksConcurrentSubmitDuringApply(t *testing.T) {
	t.Parallel()
	applying := make(chan struct{})
	release := make(chan struct{})
	hookActive := false
	h := newBlockingUndoHarness(t, &hookActive, applying, release)
	h.write("a.txt", "before\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before", "after"})}),
		text("patched"),
		text("after undo"),
	)
	thread := h.start()
	h.submit(thread, "update a")
	h.waitIdle(thread)

	hookActive = true
	undoErr := make(chan error, 1)
	go func() {
		_, err := thread.UndoFiles(t.Context(), false)
		undoErr <- err
	}()
	select {
	case <-applying:
	case <-time.After(5 * time.Second):
		t.Fatal("UndoFiles did not enter apply phase")
	}
	err := thread.Submit(t.Context(), Input{Kind: InputPrompt, Text: "concurrent"})
	close(release)
	if err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("concurrent Submit during UndoFiles err = %v, want running refusal", err)
	}
	if uerr := <-undoErr; uerr != nil {
		t.Fatalf("UndoFiles: %v", uerr)
	}
	hookActive = false
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "before\n")
	h.submit(thread, "follow up")
	h.waitIdle(thread)
}

func TestUndoFilesPartialFailureRollsBackModifiedAndRemovedFiles(t *testing.T) {
	t.Parallel()
	failWrite := false
	h := newHarness(t, withApproval(config.ApprovalYolo), func(h *harness) {
		h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
			base, err := h.runner(ctx, id, name)
			if err != nil {
				return nil, err
			}
			return interceptUndoRunner{
				Runner: base,
				onWrite: func(path string, _ []byte, _ fs.FileMode) error {
					if failWrite && filepath.Base(path) == "c.txt" {
						return errors.New("injected write error")
					}
					return nil
				},
			}, nil
		}
	})
	h.write("a.txt", "before-a\n")
	h.write("c.txt", "before-c\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		calls(call{id: "p2", name: "patch", args: `{"changes":[{"path":"b.txt","create":"created-b\n"}]}`}),
		calls(call{id: "p3", name: "patch", args: patchArgs("c.txt", [2]string{"before-c", "after-c"})}),
		text("done"),
	)
	thread := h.start()
	h.submit(thread, "edit a create b edit c")
	h.waitIdle(thread)

	failWrite = true
	_, err := thread.UndoFiles(t.Context(), false)
	if err == nil {
		t.Fatal("UndoFiles succeeded despite injected write failure")
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
	assertDiskContent(t, filepath.Join(h.cwd, "b.txt"), "created-b\n")
	assertDiskContent(t, filepath.Join(h.cwd, "c.txt"), "after-c\n")
}

func TestUndoFilesRefusesDamagedThreadWithValidEditPrefix(t *testing.T) {
	t.Parallel()
	h := newHarness(t, withApproval(config.ApprovalYolo))
	h.write("a.txt", "before-a\n")
	h.model.push(
		calls(call{id: "p1", name: "patch", args: patchArgs("a.txt", [2]string{"before-a", "after-a"})}),
		text("patched"),
	)
	thread := h.start()
	h.submit(thread, "edit a")
	h.waitIdle(thread)
	id := thread.ID()
	closeThread(t, thread)

	if _, err := h.journal.Append(t.Context(), id, []byte(`{"type":"user.message"}`)); err != nil {
		t.Fatalf("append undecodable event: %v", err)
	}
	resumed := resumeOrFail(t, h.host, id)
	defer closeThread(t, resumed)

	for _, dryRun := range []bool{true, false} {
		_, err := resumed.UndoFiles(t.Context(), dryRun)
		if !errors.Is(err, ErrDamaged) {
			t.Fatalf("UndoFiles(dryRun=%v) err = %v, want ErrDamaged", dryRun, err)
		}
		if _, damaged := errors.AsType[*journal.DamageError](err); !damaged {
			t.Fatalf("UndoFiles(dryRun=%v) err = %v, want wrapped *journal.DamageError", dryRun, err)
		}
	}
	assertDiskContent(t, filepath.Join(h.cwd, "a.txt"), "after-a\n")
}
