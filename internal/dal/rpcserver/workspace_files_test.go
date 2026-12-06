package rpcserver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func requireWorkspaceContent(t *testing.T, root string, want map[string]string) {
	t.Helper()
	for rel, content := range want {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || string(got) != content {
			t.Fatalf("%s holds %q (%v), want %q", rel, got, err, content)
		}
	}
}

func requireWorkspaceAbsent(t *testing.T, root, rel string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s still exists: %v", rel, err)
	}
}

func linkOutside(t *testing.T, root string) string {
	t.Helper()
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"secret.txt": "secret"})
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	return outside
}

func closeWorkspace(t *testing.T, w *workspaceWindow, id, want string) {
	t.Helper()
	var closed workspaceClosed
	w.must("dalgona/workspace/close", map[string]any{"workspaceId": id}, &closed)
	if closed.Status != want {
		t.Fatalf("close status %q, want %s", closed.Status, want)
	}
}

func listingNames(page workspaceListing) []string {
	names := make([]string, 0, len(page.Entries))
	for _, entry := range page.Entries {
		if entry.Kind != "file" {
			entry.Size = ""
		}
		names = append(names, entry.Name+":"+entry.Kind+":"+entry.Size)
	}
	return names
}

func requireListing(t *testing.T, page workspaceListing, more bool, want ...string) {
	t.Helper()
	if got := listingNames(page); !slices.Equal(got, want) || (page.NextCursor != "") != more {
		t.Fatalf("listing %v with cursor %q, want %v and a next cursor %v", got, page.NextCursor, want, more)
	}
}

func TestWorkspaceListPagesOneDirectoryState(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		writeTree(t, r.cwd, map[string]string{"a.txt": "alpha\n", "b.txt": "be", "c.txt": "", "d/inner.txt": "inner", "e.txt": "e"})
		w := openWorkspaceWindow(t, r)
		id := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID
		first := w.list(map[string]any{"workspaceId": id, "path": "", "limit": 2})
		requireListing(t, first, true, "a.txt:file:6", "b.txt:file:2")
		second := w.list(map[string]any{"workspaceId": id, "path": "", "limit": 2, "cursor": first.NextCursor})
		requireListing(t, second, true, "c.txt:file:0", "d:directory:")
		if second.DirectoryRevision != first.DirectoryRevision {
			t.Fatalf("directory revision changed between pages of an unchanged directory")
		}
		writeTree(t, r.cwd, map[string]string{"b.txt": "BE"})
		stale := refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "", "limit": 2, "cursor": second.NextCursor}, nil), rpc.ErrorStaleRevision)
		if stale.CurrentRevision == "" || stale.CurrentRevision == first.DirectoryRevision {
			t.Fatalf("stale listing reports current revision %q, want a new directory revision", stale.CurrentRevision)
		}
		nested := w.list(map[string]any{"workspaceId": id, "path": "d"})
		requireListing(t, nested, false, "inner.txt:file:5")
	})
}

func TestWorkspaceListRefusesPathsOutsideItsScope(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		writeTree(t, r.cwd, map[string]string{"a.txt": "alpha\n", "d/inner.txt": "inner"})
		linkOutside(t, r.cwd)
		w := openWorkspaceWindow(t, r)
		id := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "../" + filepath.Base(r.cwd)}, nil), rpc.ErrorInvalidParams)
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "d/../d"}, nil), rpc.ErrorInvalidParams)
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "escape"}, nil), rpc.ErrorPermissionDenied)
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "a.txt"}, nil), rpc.ErrorInvalidParams)
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "absent"}, nil), rpc.ErrorNotFound)
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "", "limit": 501}, nil), rpc.ErrorInvalidParams)
		closeWorkspace(t, w, id, "closed")
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": ""}, nil), rpc.ErrorExpired)
	})
}

func TestWorkspaceRenameGuardsRevisionDestinationAndRoot(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		before := map[string]string{"a.txt": "alpha\n", "b.txt": "beta\n"}
		writeTree(t, r.cwd, before)
		outside := linkOutside(t, r.cwd)
		threadID := startWorkspaceThread(t, r, r.cwd)
		w := openWorkspaceWindow(t, r)
		opened := w.open(threadID, "read", "write")
		reader := w.open(threadID, "read")
		revision := w.stat(opened.WorkspaceID, "a.txt").Revision
		rename := func(id, from, to, expected string, replace any) error {
			params := map[string]any{"workspaceId": id, "from": from, "to": to, "expectedRevision": expected, "operationId": rpc.NewOperationID()}
			if replace != nil {
				params["replace"] = replace
			}
			return w.call("dalgona/workspace/rename", params, nil)
		}
		if data := refusedWith(t, rename(opened.WorkspaceID, "a.txt", "c.txt", strings.Repeat("0", 64), false), rpc.ErrorStaleRevision); data.CurrentRevision != revision {
			t.Fatalf("stale rename reports current revision %q, want %q", data.CurrentRevision, revision)
		}
		refusedWith(t, rename(opened.WorkspaceID, "a.txt", "b.txt", revision, false), rpc.ErrorStaleRevision)
		refusedWith(t, rename(opened.WorkspaceID, "a.txt", "c.txt", revision, nil), rpc.ErrorInvalidParams)
		refusedWith(t, rename(opened.WorkspaceID, "a.txt", "../c.txt", revision, false), rpc.ErrorInvalidParams)
		refusedWith(t, rename(opened.WorkspaceID, "../a.txt", "c.txt", revision, false), rpc.ErrorInvalidParams)
		refusedWith(t, rename(opened.WorkspaceID, "", "c.txt", revision, false), rpc.ErrorInvalidParams)
		refusedWith(t, rename(opened.WorkspaceID, "a.txt", "", revision, true), rpc.ErrorInvalidParams)
		refusedWith(t, rename(opened.WorkspaceID, "a.txt", "escape/c.txt", revision, false), rpc.ErrorPermissionDenied)
		refusedWith(t, rename(reader.WorkspaceID, "a.txt", "c.txt", revision, false), rpc.ErrorPermissionDenied)
		requireWorkspaceContent(t, r.cwd, before)
		requireWorkspaceAbsent(t, r.cwd, "c.txt")
		requireWorkspaceAbsent(t, outside, "c.txt")

		var moved workspaceMetadataResult
		w.must("dalgona/workspace/rename", map[string]any{
			"workspaceId": opened.WorkspaceID, "from": "a.txt", "to": "c.txt", "expectedRevision": revision, "replace": false, "operationId": rpc.NewOperationID(),
		}, &moved)
		if moved.Metadata.Name != "c.txt" || moved.Metadata.Kind != "file" || moved.Metadata.Size != "6" {
			t.Fatalf("rename metadata %+v, want file c.txt of 6 bytes", moved.Metadata)
		}
		requireWorkspaceAbsent(t, r.cwd, "a.txt")
		requireWorkspaceContent(t, r.cwd, map[string]string{"c.txt": "alpha\n", "b.txt": "beta\n"})
		if err := rename(opened.WorkspaceID, "c.txt", "b.txt", w.stat(opened.WorkspaceID, "c.txt").Revision, true); err != nil {
			t.Fatalf("rename with replace: %v", err)
		}
		requireWorkspaceAbsent(t, r.cwd, "c.txt")
		requireWorkspaceContent(t, r.cwd, map[string]string{"b.txt": "alpha\n"})

		current := w.stat(opened.WorkspaceID, "b.txt").Revision
		closeWorkspace(t, w, opened.WorkspaceID, "closed")
		refusedWith(t, rename(opened.WorkspaceID, "b.txt", "e.txt", current, false), rpc.ErrorExpired)
		requireWorkspaceContent(t, r.cwd, map[string]string{"b.txt": "alpha\n"})
		requireWorkspaceAbsent(t, r.cwd, "e.txt")
	})
}

func TestWorkspaceRemoveGuardsRevisionAndRecursiveScope(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		before := map[string]string{"a.txt": "alpha\n", "d/inner.txt": "inner", "d/sub/deep.txt": "deep"}
		writeTree(t, r.cwd, before)
		outside := linkOutside(t, r.cwd)
		threadID := startWorkspaceThread(t, r, r.cwd)
		w := openWorkspaceWindow(t, r)
		opened := w.open(threadID, "read", "write")
		reader := w.open(threadID, "read")
		fileRevision := w.stat(opened.WorkspaceID, "a.txt").Revision
		dirRevision := w.stat(opened.WorkspaceID, "d").Revision
		stale := strings.Repeat("0", 64)

		if data := refusedWith(t, w.remove(opened.WorkspaceID, "a.txt", stale, false), rpc.ErrorStaleRevision); data.CurrentRevision != fileRevision {
			t.Fatalf("stale remove reports current revision %q, want %q", data.CurrentRevision, fileRevision)
		}
		refusedWith(t, w.remove(opened.WorkspaceID, "a.txt", fileRevision, nil), rpc.ErrorInvalidParams)
		refusedWith(t, w.remove(opened.WorkspaceID, "", fileRevision, false), rpc.ErrorInvalidParams)
		refusedWith(t, w.remove(opened.WorkspaceID, "d/../a.txt", fileRevision, false), rpc.ErrorInvalidParams)
		refusedWith(t, w.remove(opened.WorkspaceID, "escape/secret.txt", fileRevision, false), rpc.ErrorPermissionDenied)
		refusedWith(t, w.remove(reader.WorkspaceID, "a.txt", fileRevision, false), rpc.ErrorPermissionDenied)
		refusedWith(t, w.remove(opened.WorkspaceID, "d", dirRevision, false), rpc.ErrorInvalidParams)
		if len(w.asked) != 0 {
			t.Fatalf("a remove without recursion asked for %d decisions, want none", len(w.asked))
		}

		w.decisions <- "decline"
		refusedWith(t, w.remove(opened.WorkspaceID, "d", dirRevision, true), rpc.ErrorPermissionDenied)
		if asked := string(<-w.asked); !strings.Contains(asked, "Delete d and everything inside it") {
			t.Fatalf("recursive removal decision %s does not name the destructive scope", asked)
		}
		w.decisions <- workspaceAllowOnce
		if data := refusedWith(t, w.remove(opened.WorkspaceID, "d", stale, true), rpc.ErrorStaleRevision); data.CurrentRevision != dirRevision {
			t.Fatalf("stale recursive remove reports current revision %q, want %q", data.CurrentRevision, dirRevision)
		}
		<-w.asked
		requireWorkspaceContent(t, r.cwd, before)
		requireWorkspaceContent(t, outside, map[string]string{"secret.txt": "secret"})

		w.decisions <- workspaceAllowOnce
		if err := w.remove(opened.WorkspaceID, "d", dirRevision, true); err != nil {
			t.Fatalf("recursive remove at the current revision: %v", err)
		}
		<-w.asked
		requireWorkspaceAbsent(t, r.cwd, "d")
		requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "alpha\n"})

		closeWorkspace(t, w, opened.WorkspaceID, "closed")
		refusedWith(t, w.remove(opened.WorkspaceID, "a.txt", fileRevision, false), rpc.ErrorExpired)
		requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "alpha\n"})

		mustRemoveFile(t, w, w.open(threadID, "read", "write").WorkspaceID, "a.txt", fileRevision)
		requireWorkspaceAbsent(t, r.cwd, "a.txt")
	})
}

func mustRemoveFile(t *testing.T, w *workspaceWindow, workspaceID, rel, revision string) {
	t.Helper()
	var removed struct {
		Removed bool `json:"removed"`
	}
	w.must("dalgona/workspace/remove", map[string]any{
		"workspaceId": workspaceID, "path": rel, "expectedRevision": revision, "recursive": false, "operationId": rpc.NewOperationID(),
	}, &removed)
	if !removed.Removed {
		t.Fatal("remove result does not report removed:true")
	}
}

func awaitWorkspaceChange(t *testing.T, w *workspaceWindow, watchID, rel string) {
	t.Helper()
	if note := nextWorkspaceChange(t, w, watchID); !slices.Equal(note.Paths, []string{rel}) {
		t.Fatalf("change %+v, want %s on watch %s", note, rel, watchID)
	}
}

func TestWorkspaceUnwatchStopsNotifications(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		threadID := startWorkspaceThread(t, r, r.cwd)
		w := openWorkspaceWindow(t, r)
		opened := w.open(threadID, "read")
		var stopped, kept workspaceWatching
		w.must("dalgona/workspace/watch", map[string]any{"workspaceId": opened.WorkspaceID, "path": "", "recursive": false}, &stopped)
		writeTree(t, r.cwd, map[string]string{"first.txt": "1"})
		awaitWorkspaceChange(t, w, stopped.WatchID, "first.txt")

		var removed struct {
			Removed bool `json:"removed"`
		}
		w.must("dalgona/workspace/unwatch", map[string]any{"watchId": stopped.WatchID}, &removed)
		if !removed.Removed {
			t.Fatal("unwatch result does not report removed:true")
		}
		w.must("dalgona/workspace/watch", map[string]any{"workspaceId": opened.WorkspaceID, "path": "", "recursive": false}, &kept)
		writeTree(t, r.cwd, map[string]string{"second.txt": "2"})
		awaitWorkspaceChange(t, w, kept.WatchID, "second.txt")
		select {
		case note := <-w.changes:
			t.Fatalf("change %+v arrived after unwatch of %s", note, stopped.WatchID)
		case <-time.After(4 * workspaceWatchPoll):
		}

		w.must("dalgona/workspace/unwatch", map[string]any{"watchId": stopped.WatchID}, &removed)
		refusedWith(t, w.call("dalgona/workspace/unwatch", map[string]any{"watchId": ""}, nil), rpc.ErrorInvalidParams)
		for range workspaceWatchLimit - 1 {
			w.must("dalgona/workspace/watch", map[string]any{"workspaceId": opened.WorkspaceID, "path": "", "recursive": false}, nil)
		}
		refusedWith(t, w.call("dalgona/workspace/watch", map[string]any{"workspaceId": opened.WorkspaceID, "path": "", "recursive": false}, nil), rpc.ErrorLimitExceeded)
		w.must("dalgona/workspace/unwatch", map[string]any{"watchId": kept.WatchID}, &removed)
		w.must("dalgona/workspace/watch", map[string]any{"workspaceId": opened.WorkspaceID, "path": "", "recursive": false}, nil)
	})
}

func seedNumberedFiles(t *testing.T, dir string, count int) []string {
	t.Helper()
	names := make([]string, 0, count)
	for index := range count {
		name := fmt.Sprintf("f%03d", index)
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return names
}

func walkListing(t *testing.T, w *workspaceWindow, id string, limit int) ([]string, []int) {
	t.Helper()
	names, sizes := []string{}, []int{}
	params := map[string]any{"workspaceId": id, "path": "", "limit": limit}
	for {
		page := w.list(params)
		sizes = append(sizes, len(page.Entries))
		for _, entry := range page.Entries {
			names = append(names, entry.Name)
		}
		if page.NextCursor == "" {
			return names, sizes
		}
		params = map[string]any{"workspaceId": id, "path": "", "limit": limit, "cursor": page.NextCursor}
	}
}

func TestWorkspaceListWalksEveryNameOnce(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		want := append(seedNumberedFiles(t, r.cwd, 600), "zdir")
		writeTree(t, r.cwd, map[string]string{"zdir/inner.txt": "inner"})
		w := openWorkspaceWindow(t, r)
		id := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID

		page := w.list(map[string]any{"workspaceId": id, "path": ""})
		if len(page.Entries) != 100 || page.Entries[0].Name != "f000" || page.Entries[99].Name != "f099" || page.NextCursor == "" {
			t.Fatalf("default page holds %d entries with cursor %q, want f000 to f099 and a next cursor", len(page.Entries), page.NextCursor)
		}
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "zdir", "cursor": page.NextCursor}, nil), rpc.ErrorExpired)
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "", "limit": -1}, nil), rpc.ErrorInvalidParams)

		if got, sizes := walkListing(t, w, id, 500); !slices.Equal(sizes, []int{500, 101}) || !slices.Equal(got, want) {
			t.Fatalf("walk returned pages %v with %d names, want pages [500 101] holding each of the 601 names once in order", sizes, len(got))
		}

		first := w.list(map[string]any{"workspaceId": id, "path": "", "limit": 500})
		writeTree(t, r.cwd, map[string]string{"g-new.txt": ""})
		stale := refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "", "limit": 500, "cursor": first.NextCursor}, nil), rpc.ErrorStaleRevision)
		if stale.CurrentRevision == "" || stale.CurrentRevision == first.DirectoryRevision {
			t.Fatalf("a listing page after a created file reports current revision %q, want a new directory revision", stale.CurrentRevision)
		}
	})
}

func TestWorkspacePathGrammar(t *testing.T) {
	long := strings.Repeat("a", 4096)
	cases := []struct {
		name, path, style string
		rootAllowed, ok   bool
	}{
		{"plain name", "a.txt", "posix", false, true},
		{"nested name", "a/b/c.txt", "posix", false, true},
		{"dot inside a name", "a/.hidden/..b", "posix", false, true},
		{"4096 bytes", long, "posix", false, true},
		{"4097 bytes", long + "a", "posix", false, false},
		{"root for a read", "", "posix", true, true},
		{"root for a write", "", "posix", false, false},
		{"absolute", "/etc/passwd", "posix", true, false},
		{"lone slash", "/", "posix", true, false},
		{"drive prefix", "C:/Users", "posix", true, false},
		{"lower drive prefix", "c:file", "windows", true, false},
		{"NUL", "a\x00b", "posix", true, false},
		{"empty interior component", "a//b", "posix", true, false},
		{"trailing slash", "a/", "posix", true, false},
		{"leading dot component", "./a", "posix", true, false},
		{"interior dot component", "a/./b", "posix", true, false},
		{"lone dot", ".", "posix", true, false},
		{"leading parent", "../a", "posix", true, false},
		{"interior parent", "a/../b", "posix", true, false},
		{"trailing parent", "a/..", "posix", true, false},
		{"not UTF-8", "a\xffb", "posix", true, false},
		{"backslash on Windows", "a\\b", "windows", true, false},
		{"UNC form on Windows", "\\\\host\\share", "windows", true, false},
		{"backslash as a POSIX name byte", "a\\b", "posix", false, true},
	}
	for _, tc := range cases {
		err := checkWorkspacePath(tc.path, tc.rootAllowed, tc.style)
		if tc.ok {
			if err != nil {
				t.Errorf("%s: %q refused with %v", tc.name, tc.path, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: %q accepted", tc.name, tc.path)
		} else if kind := nativeKindOf(t, err); kind != rpc.ErrorInvalidParams {
			t.Errorf("%s: %q refused with %s, want invalid_params", tc.name, tc.path, kind)
		}
	}
}
