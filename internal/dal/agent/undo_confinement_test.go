package agent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/hosttest"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

func outsideUndoRoot(t *testing.T) string {
	t.Helper()
	outside := t.TempDir()
	hosttest.SetDirs(t, hosttest.Dirs{Temp: t.TempDir()})
	return outside
}

func TestUndoFilesRefusesPreviouslyApprovedEditAfterSandboxTightens(t *testing.T) {
	outside := outsideUndoRoot(t)
	for _, mode := range []config.SandboxMode{config.SandboxWorkspaceWrite, config.SandboxReadOnly} {
		t.Run(string(mode), func(t *testing.T) {
			var mutations []string
			h := newHarness(t, func(h *harness) {
				h.cfg.Runner = func(ctx context.Context, id, name string) (runner.Runner, error) {
					base, err := h.runner(ctx, id, name)
					return interceptUndoRunner{Runner: base, onWrite: func(path string, _ []byte, _ fs.FileMode) error {
						mutations = append(mutations, path)
						return nil
					}, onRemove: func(path string) error {
						mutations = append(mutations, path)
						return nil
					}}, err
				}
			})
			path := filepath.Join(outside, "outside.txt")
			if mode == config.SandboxReadOnly {
				path = filepath.Join(h.cwd, "inside.txt")
			}
			thread := journalApprovedUndoEdit(t, h, path, mode)
			requireUnsafeUndo(t, thread, path)
			if len(mutations) != 0 {
				t.Fatalf("undo reached runner after sandbox tightened: %v", mutations)
			}
		})
	}
}

func requireUnsafeUndo(t *testing.T, thread *Thread, path string) {
	t.Helper()
	for _, dry := range []bool{true, false} {
		_, err := thread.UndoFiles(t.Context(), dry)
		if !errors.Is(err, ErrUndoUnsafePath) || !strings.Contains(err.Error(), path) {
			t.Errorf("dry=%t: expected refusal naming %s, got %v", dry, path, err)
		}
	}
}

func TestUndoFilesRestoresEditUnderMaskedWritableGrant(t *testing.T) {
	root := outsideUndoRoot(t)
	component := filepath.Base(filepath.Dir(root))
	store, err := auth.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SetAPIKey("anthropic", component); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) { h.cfg.Auth = store })
	path := filepath.Join(root, "outside.txt")
	thread := journalApprovedUndoEdit(t, h, path, config.SandboxWorkspaceWrite)
	masked, err := thread.host.mask(root)
	if err != nil || masked == root {
		t.Fatalf("grant not masked: %v", err)
	}
	if err = thread.Append(t.Context(), event.SandboxRootGranted{RequestID: "grant", Root: masked, Reason: "approved"}); err != nil {
		t.Fatal(err)
	}
	if _, err = thread.UndoFiles(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "before" {
		t.Fatalf("granted file = %q, err = %v", data, err)
	}
}

func journalApprovedUndoEdit(t *testing.T, h *harness, path string, mode config.SandboxMode) *Thread {
	t.Helper()
	thread := h.start()
	pre, err := h.journal.PutBlob([]byte("before"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.write("local.txt", "new")
	files := []event.FileChange{
		{Path: path, PreSHA: pre, PreBlob: &event.BlobRef{Blob: pre, Bytes: 6}, PostSHA: snapshot.Digest([]byte("after"))},
		{Path: "local.txt", PostSHA: snapshot.Digest([]byte("new"))},
	}
	err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: "turn"},
		event.ToolStarted{TurnID: "turn", CallID: "edit", Tool: "write", Class: "edit", Args: []byte(`{}`), Files: files},
		event.ApprovalRequested{RequestID: "request", CallID: "edit", Summary: "write files"},
		event.ApprovalResolved{RequestID: "request", Decision: "accept", By: "user"},
		event.ToolCompleted{CallID: "edit", OK: true, Output: "edited", Recovered: "none"},
		event.UserMessage{TurnID: "turn", ItemID: "tighten", Kind: "steer", Text: "tighten", Sandbox: string(mode)},
		event.TurnCompleted{TurnID: "turn", Status: "completed"},
	)
	if err != nil {
		t.Fatal(err)
	}
	return thread
}
