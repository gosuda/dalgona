package agent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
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
