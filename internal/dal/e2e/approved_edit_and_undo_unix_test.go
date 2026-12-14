//go:build unix

package e2e

import (
	"context"
	json "encoding/json/v2"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/llmstub"
)

func TestApprovedEditAndUndo(t *testing.T) {
	bin := buildPTYBinaries(t)
	stub := httptest.NewServer(llmstub.NewHandler(loadFixture(t), llmstub.Options{Key: ptyStubKey}))
	t.Cleanup(stub.Close)
	ws := t.TempDir()
	path := filepath.Join(ws, "notes.md")
	const original = "old line\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := ptyLaunchOpts{
		bin: bin, baseURL: stub.URL + "/v1", wsDir: ws, term: "xterm-256color", cols: 120, rows: 36,
	}
	s := startPTYSession(t, opts)
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	s.sendInput(t, "edit notes\r")
	s.waitUntil(t, "armed patch approval", ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, "notes.md", "y accept") && !strings.Contains(screen, "arming…")
	})
	assertNotesBytes(t, path, original)
	s.sendInput(t, "y")
	s.waitUntil(t, "patch response", ptyWaitTimeout, func(history, screen, _ string) bool {
		return strings.Contains(history+screen, "Edited notes.md.")
	})
	s.waitSettled(t, ptySettleQuiet, ptyWaitTimeout)
	assertNotesBytes(t, path, "new line\n")
	if code := s.quitCleanly(t); code != 0 {
		t.Fatalf("dal exited with %d", code)
	}
	home, id := notesSession(t, s)
	assertExportedNotesEdit(t, s, id)
	opts.extraEnv = []string{"DAL_HOME=" + home}
	s = startPTYSession(t, opts)
	waitForStartupDock(t, s, filepath.Base(ws), 36)
	s.sendInput(t, "/resume "+id+"\r")
	s.waitUntil(t, "resumed edit", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Edited notes.md.")
	})
	s.sendInput(t, "/undo-files\r")
	s.waitUntil(t, "restore preview", ptyWaitTimeout, func(_, screen, _ string) bool {
		return containsAll(screen, "Restore 1 file from last turn?", "notes.md", "Enter restore")
	})
	s.waitSettled(t, 500*time.Millisecond, ptyWaitTimeout)
	s.sendInput(t, "\r")
	s.waitUntil(t, "restore completed", ptyWaitTimeout, func(_, screen, _ string) bool {
		return strings.Contains(screen, "Restored 1 file from turn")
	})
	assertNotesBytes(t, path, original)
	if code := s.quitCleanly(t); code != 0 {
		t.Fatalf("dal exited with %d", code)
	}
}

func assertNotesBytes(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("notes.md = %q, want %q", got, want)
	}
}

func notesSession(t *testing.T, s *ptySession) (string, string) {
	t.Helper()
	var home string
	for _, entry := range s.cmd.Env {
		if value, ok := strings.CutPrefix(entry, "DAL_HOME="); ok {
			home = value
		}
	}
	sessions, err := os.ReadDir(filepath.Join(home, "sessions"))
	if err != nil || len(sessions) != 1 {
		t.Fatalf("expected one session, got %v: %v", sessions, err)
	}
	return home, sessions[0].Name()
}

func assertExportedNotesEdit(t *testing.T, s *ptySession, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), ptyWaitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cmd.Path, "export", "--format", "json", id)
	cmd.Dir, cmd.Env = s.cmd.Dir, s.cmd.Env
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dal export: %v: %s", err, raw)
	}
	checkNotesJournal(t, raw)
}

func checkNotesJournal(t *testing.T, raw []byte) {
	t.Helper()
	var thread struct {
		Turns []struct {
			Status string `json:"status"`
			Items  []struct {
				Type    string `json:"type"`
				Status  string `json:"status"`
				Changes []struct {
					Path string `json:"path"`
				} `json:"changes"`
			} `json:"items"`
		} `json:"turns"`
	}
	if err := json.Unmarshal(raw, &thread); err != nil {
		t.Fatal(err)
	}
	if len(thread.Turns) != 1 || thread.Turns[0].Status != "completed" {
		t.Fatalf("expected one completed turn: %s", raw)
	}
	var paths []string
	for _, item := range thread.Turns[0].Items {
		if item.Type != "fileChange" {
			continue
		}
		if item.Status != "completed" {
			t.Fatalf("expected completed file change: %s", raw)
		}
		for _, change := range item.Changes {
			paths = append(paths, change.Path)
		}
	}
	if !slices.Equal(paths, []string{"notes.md"}) {
		t.Fatalf("expected one file change: %s", raw)
	}
}
