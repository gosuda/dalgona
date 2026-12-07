package rpcserver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/runner"
)

func nextWorkspaceChange(t *testing.T, w *workspaceWindow, watchID string) workspaceChanged {
	t.Helper()
	select {
	case note := <-w.changes:
		if note.WatchID != watchID {
			t.Fatalf("change %+v, want watch %s", note, watchID)
		}
		return note
	case <-time.After(waitLimit):
		t.Fatal("no change notification")
	}
	return workspaceChanged{}
}

func requireRescan(t *testing.T, note workspaceChanged, revision string) {
	t.Helper()
	absent := note.DirectoryRevision == runner.WorkspaceAbsent
	if !note.RescanRequired || note.Paths == nil || len(note.Paths) != 0 || absent != (revision == runner.WorkspaceAbsent) {
		t.Fatalf("change at revision %s with rescan %v and %d paths, want rescanRequired:true, an empty path list, and directory revision absent=%v", note.DirectoryRevision, note.RescanRequired, len(note.Paths), revision == runner.WorkspaceAbsent)
	}
}

func awaitAbsentDirectory(t *testing.T, w *workspaceWindow, watchID string) {
	t.Helper()
	for {
		note := nextWorkspaceChange(t, w, watchID)
		if note.DirectoryRevision == runner.WorkspaceAbsent {
			requireRescan(t, note, runner.WorkspaceAbsent)
			return
		}
	}
}

type watchedDirectory struct {
	t    *testing.T
	root string
	rel  string
	gone int
}

func (d *watchedDirectory) fill(names []string) []string {
	d.t.Helper()
	next := filepath.Join(d.root, "next")
	if err := os.Mkdir(next, 0o755); err != nil {
		d.t.Fatal(err)
	}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(next, name), nil, 0o644); err != nil {
			d.t.Fatal(err)
		}
		paths = append(paths, d.rel+"/"+name)
	}
	if err := os.Rename(next, filepath.Join(d.root, d.rel)); err != nil {
		d.t.Fatal(err)
	}
	slices.Sort(paths)
	return paths
}

func (d *watchedDirectory) remove() {
	d.t.Helper()
	d.gone++
	if err := os.Rename(filepath.Join(d.root, d.rel), filepath.Join(d.root, fmt.Sprintf("gone%d", d.gone))); err != nil {
		d.t.Fatal(err)
	}
}

func numberedNames(count int, format string) []string {
	names := make([]string, 0, count)
	for index := range count {
		names = append(names, fmt.Sprintf(format, index))
	}
	return names
}

func TestWorkspaceWatchBudgetAndAbsentDirectory(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		writeTree(t, r.cwd, map[string]string{"d/seed": ""})
		w := openWorkspaceWindow(t, r)
		opened := w.open(startWorkspaceThread(t, r, r.cwd), "read")
		var watching workspaceWatching
		w.must("dalgona/workspace/watch", map[string]any{"workspaceId": opened.WorkspaceID, "path": "d", "recursive": false}, &watching)
		dir := &watchedDirectory{t: t, root: r.cwd, rel: "d"}

		dir.remove()
		awaitAbsentDirectory(t, w, watching.WatchID)

		want := dir.fill(numberedNames(1000, "f%03d"))
		if note := nextWorkspaceChange(t, w, watching.WatchID); note.RescanRequired || !slices.Equal(note.Paths, want) || note.DirectoryRevision == runner.WorkspaceAbsent {
			t.Fatalf("change of 1000 short paths reports rescan %v with %d paths, want all 1000 paths", note.RescanRequired, len(note.Paths))
		}
		dir.remove()
		awaitAbsentDirectory(t, w, watching.WatchID)

		dir.fill(numberedNames(1001, "f%04d"))
		requireRescan(t, nextWorkspaceChange(t, w, watching.WatchID), "present")
		dir.remove()
		awaitAbsentDirectory(t, w, watching.WatchID)

		dir.fill(numberedNames(1000, "%062d"))
		requireRescan(t, nextWorkspaceChange(t, w, watching.WatchID), "present")

		closeWorkspace(t, w, opened.WorkspaceID, "closed")
		dir.remove()
		select {
		case note := <-w.changes:
			t.Fatalf("change %+v arrived after the workspace closed", note)
		case <-time.After(4 * workspaceWatchPoll):
		}
	})
}
