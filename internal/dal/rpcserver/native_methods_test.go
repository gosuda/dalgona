package rpcserver

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestHistoryCloseExpiresOnlyTheNamedSnapshot(t *testing.T) {
	r := newRig(t, config.ApprovalYolo)
	a := r.connectNative(ServeOptions{})
	b := r.connectNative(ServeOptions{})
	threadID := a.startThread(r)
	var closing, foreign rpc.HistorySnapshot
	a.ok("dalgona/history/open", map[string]string{"threadId": threadID}, &closing)
	b.ok("dalgona/history/open", map[string]string{"threadId": threadID}, &foreign)
	a.ok("dalgona/history/page", map[string]string{"historyId": closing.HistoryID}, nil)

	_ = a.failsWith("dalgona/history/close", map[string]string{}, rpc.ErrorInvalidParams)
	a.ok("dalgona/history/page", map[string]string{"historyId": closing.HistoryID}, nil)

	var closed struct {
		Closed bool `json:"closed"`
	}
	a.ok("dalgona/history/close", map[string]string{"historyId": foreign.HistoryID}, &closed)
	b.ok("dalgona/history/page", map[string]string{"historyId": foreign.HistoryID}, nil)

	closed.Closed = false
	a.ok("dalgona/history/close", map[string]string{"historyId": closing.HistoryID}, &closed)
	if !closed.Closed {
		t.Fatal("history/close did not answer closed:true")
	}
	_ = a.failsWith("dalgona/history/page", map[string]string{"historyId": closing.HistoryID}, rpc.ErrorExpired)
	b.ok("dalgona/history/page", map[string]string{"historyId": foreign.HistoryID}, nil)
}

func (w *workspaceWindow) list(params map[string]any) workspaceListing {
	w.t.Helper()
	var page workspaceListing
	w.must("dalgona/workspace/list", params, &page)
	return page
}

func describeEntries(t *testing.T, entries []workspaceMetadata) []string {
	t.Helper()
	described := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Revision == "" {
			t.Fatalf("entry %+v carries no revision", entry)
		}
		text := entry.Name + " " + entry.Kind
		if entry.Kind == "file" {
			text += " " + entry.Size
		}
		described = append(described, text)
	}
	slices.Sort(described)
	return described
}

func seedListing(t *testing.T, root string) {
	t.Helper()
	tree := map[string]string{"a.txt": "aa", "b.txt": "b", "c.txt": "c", "d/inner.txt": "x"}
	for i := range 101 {
		tree[fmt.Sprintf("many/%03d", i)] = ""
	}
	writeTree(t, root, tree)
}

func TestWorkspaceListPagesOneFrozenDirectory(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		seedListing(t, r.cwd)
		threadID := startWorkspaceThread(t, r, r.cwd)
		w := openWorkspaceWindow(t, r)
		id := w.open(threadID, "read").WorkspaceID
		checkListingPages(t, w, id)
		checkListingLimits(t, w, id)
		checkListingStale(t, r, w, id)
		blind := w.open(threadID, "write")
		refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": blind.WorkspaceID, "path": ""}, nil), rpc.ErrorPermissionDenied)
	})
}

func checkListingPages(t *testing.T, w *workspaceWindow, id string) {
	t.Helper()
	first := w.list(map[string]any{"workspaceId": id, "path": "", "limit": 3})
	if len(first.Entries) != 3 || first.NextCursor == "" || first.DirectoryRevision == "" {
		t.Fatalf("first page %+v, want 3 entries, a cursor, and a revision", first)
	}
	second := w.list(map[string]any{"workspaceId": id, "path": "", "limit": 3, "cursor": first.NextCursor})
	if len(second.Entries) != 2 || second.NextCursor != "" || second.DirectoryRevision != first.DirectoryRevision {
		t.Fatalf("second page %+v, want the last 2 entries of revision %s and no cursor", second, first.DirectoryRevision)
	}
	got := describeEntries(t, slices.Concat(first.Entries, second.Entries))
	if want := []string{"a.txt file 2", "b.txt file 1", "c.txt file 1", "d directory", "many directory"}; !slices.Equal(got, want) {
		t.Fatalf("pages hold %v, want each of %v once", got, want)
	}
}

func checkListingLimits(t *testing.T, w *workspaceWindow, id string) {
	t.Helper()
	byDefault := w.list(map[string]any{"workspaceId": id, "path": "many"})
	if len(byDefault.Entries) != 100 || byDefault.NextCursor == "" {
		t.Fatalf("default page holds %d entries, cursor %q; want 100 and a cursor", len(byDefault.Entries), byDefault.NextCursor)
	}
	atCeiling := w.list(map[string]any{"workspaceId": id, "path": "many", "limit": 500})
	if len(atCeiling.Entries) != 101 || atCeiling.NextCursor != "" {
		t.Fatalf("limit 500 holds %d entries, cursor %q; want 101 and none", len(atCeiling.Entries), atCeiling.NextCursor)
	}
	refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "many", "limit": 501}, nil), rpc.ErrorInvalidParams)
}

func checkListingStale(t *testing.T, r *rig, w *workspaceWindow, id string) {
	t.Helper()
	frozen := w.list(map[string]any{"workspaceId": id, "path": "", "limit": 3})
	if err := os.WriteFile(filepath.Join(r.cwd, "e.txt"), []byte("e"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := refusedWith(t, w.call("dalgona/workspace/list", map[string]any{"workspaceId": id, "path": "", "limit": 3, "cursor": frozen.NextCursor}, nil), rpc.ErrorStaleRevision)
	current := w.list(map[string]any{"workspaceId": id, "path": "", "limit": 500})
	if stale.CurrentRevision != current.DirectoryRevision || stale.CurrentRevision == frozen.DirectoryRevision {
		t.Fatalf("stale page names revision %q; frozen %q, current %q", stale.CurrentRevision, frozen.DirectoryRevision, current.DirectoryRevision)
	}
}

func TestWorkspaceRenameMovesOnlyAtTheExpectedRevision(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		from := filepath.Join(r.cwd, "a.txt")
		writeTree(t, r.cwd, map[string]string{"a.txt": "first", "b.txt": "taken"})
		threadID := startWorkspaceThread(t, r, r.cwd)
		w := openWorkspaceWindow(t, r)
		id := w.open(threadID, "read", "write").WorkspaceID
		rename := func(workspaceID, source, expected string, replace any) error {
			params := map[string]any{"workspaceId": workspaceID, "from": source, "to": "b.txt", "expectedRevision": expected, "operationId": rpc.NewOperationID()}
			if replace != nil {
				params["replace"] = replace
			}
			return w.call("dalgona/workspace/rename", params, nil)
		}
		unmoved := func(step string) {
			t.Helper()
			t.Log(step)
			requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "other", "b.txt": "taken"})
		}

		old := w.stat(id, "a.txt")
		if err := os.WriteFile(from, []byte("other"), 0o600); err != nil {
			t.Fatal(err)
		}
		current := w.stat(id, "a.txt")
		if stale := refusedWith(t, rename(id, "a.txt", old.Revision, true), rpc.ErrorStaleRevision); stale.CurrentRevision != current.Revision {
			t.Fatalf("stale rename names revision %q, want %q", stale.CurrentRevision, current.Revision)
		}
		unmoved("after a stale rename")
		refusedWith(t, rename(id, "a.txt", current.Revision, nil), rpc.ErrorInvalidParams)
		unmoved("after a rename without replace")
		if err := rename(id, "a.txt", current.Revision, false); err == nil {
			t.Fatal("rename without replace overwrote an existing target")
		}
		unmoved("after a rename onto an existing target")
		refusedWith(t, rename(id, "", current.Revision, true), rpc.ErrorInvalidParams)
		reader := w.open(threadID, "read").WorkspaceID
		refusedWith(t, rename(reader, "a.txt", current.Revision, true), rpc.ErrorPermissionDenied)
		unmoved("after a rename on a read-only handle")

		var moved workspaceMetadataResult
		w.must("dalgona/workspace/rename", map[string]any{
			"workspaceId": id, "from": "a.txt", "to": "b.txt", "expectedRevision": current.Revision, "replace": true, "operationId": rpc.NewOperationID(),
		}, &moved)
		requireWorkspaceAbsent(t, r.cwd, "a.txt")
		requireWorkspaceContent(t, r.cwd, map[string]string{"b.txt": "other"})
		if got := w.stat(id, "b.txt"); moved.Metadata.Name != "b.txt" || moved.Metadata.Kind != "file" || moved.Metadata.Size != "5" || moved.Metadata.Revision != got.Revision {
			t.Fatalf("rename metadata %+v, want b.txt, a 5-byte file at revision %s", moved.Metadata, got.Revision)
		}
	})
}

func (w *workspaceWindow) remove(workspaceID, rel, expected string, recursive any) error {
	w.t.Helper()
	params := map[string]any{"workspaceId": workspaceID, "path": rel, "expectedRevision": expected, "operationId": rpc.NewOperationID()}
	if recursive != nil {
		params["recursive"] = recursive
	}
	return w.call("dalgona/workspace/remove", params, nil)
}

func TestWorkspaceRemoveAsksBeforeRecursiveDeletion(t *testing.T) {
	eachWorkspaceRunner(t, func(t *testing.T, r *rig) {
		writeTree(t, r.cwd, map[string]string{"a.txt": "first", "d/x.txt": "kept"})
		threadID := startWorkspaceThread(t, r, r.cwd)
		w := openWorkspaceWindow(t, r)
		id := w.open(threadID, "read", "write").WorkspaceID
		checkRemoveAtRevision(t, r, w, id, w.open(threadID, "read").WorkspaceID)
		checkRemoveDecision(t, r, w, id, threadID)
	})
}

func checkRemoveAtRevision(t *testing.T, r *rig, w *workspaceWindow, id, reader string) {
	t.Helper()
	file := filepath.Join(r.cwd, "a.txt")
	old := w.stat(id, "a.txt")
	if err := os.WriteFile(file, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	current := w.stat(id, "a.txt")
	if stale := refusedWith(t, w.remove(id, "a.txt", old.Revision, false), rpc.ErrorStaleRevision); stale.CurrentRevision != current.Revision {
		t.Fatalf("stale remove names revision %q, want %q", stale.CurrentRevision, current.Revision)
	}
	refusedWith(t, w.remove(id, "a.txt", current.Revision, nil), rpc.ErrorInvalidParams)
	refusedWith(t, w.remove(id, "", w.stat(id, "").Revision, true), rpc.ErrorInvalidParams)
	refusedWith(t, w.remove(reader, "a.txt", current.Revision, false), rpc.ErrorPermissionDenied)
	requireWorkspaceContent(t, r.cwd, map[string]string{"a.txt": "other"})

	mustRemoveFile(t, w, id, "a.txt", current.Revision)
	requireWorkspaceAbsent(t, r.cwd, "a.txt")
}

func checkRemovalRequest(t *testing.T, params jsontext.Value, threadID, root, rel string) {
	t.Helper()
	var asked workspacePermission
	if err := json.Unmarshal(params, &asked); err != nil {
		t.Fatal(err)
	}
	reason := strings.Fields(asked.Reason)
	if asked.ThreadID != threadID || asked.Root != root || !slices.Equal(asked.Rights, []string{"write"}) || !slices.Contains(reason, root) || !slices.Contains(reason, rel) {
		t.Fatalf("removal decision %+v does not name thread %s, root %s, and path %s", asked, threadID, root, rel)
	}
}

func checkRemoveDecision(t *testing.T, r *rig, w *workspaceWindow, id, threadID string) {
	t.Helper()
	directory := w.stat(id, "d")
	if err := w.remove(id, "d", directory.Revision, false); err == nil {
		t.Fatal("a non-recursive remove deleted a directory that holds a file")
	}
	requireWorkspaceContent(t, r.cwd, map[string]string{"d/x.txt": "kept"})
	if len(w.asked) != 0 {
		t.Fatalf("%d decisions requested before any recursive remove", len(w.asked))
	}

	w.decisions <- "decline"
	refusedWith(t, w.remove(id, "d", directory.Revision, true), rpc.ErrorPermissionDenied)
	requireWorkspaceContent(t, r.cwd, map[string]string{"d/x.txt": "kept"})
	checkRemovalRequest(t, <-w.asked, threadID, r.cwd, "d")

	w.decisions <- workspaceAllowOnce
	if err := w.remove(id, "d", directory.Revision, true); err != nil {
		t.Fatalf("recursive remove after allowOnce: %v", err)
	}
	<-w.asked
	requireWorkspaceAbsent(t, r.cwd, "d")

	writeTree(t, r.cwd, map[string]string{"d/x.txt": "again"})
	w.decisions <- "decline"
	refusedWith(t, w.remove(id, "d", w.stat(id, "d").Revision, true), rpc.ErrorPermissionDenied)
	<-w.asked
	requireWorkspaceContent(t, r.cwd, map[string]string{"d/x.txt": "again"})
}

func (w *workspaceWindow) watchRoot(id string) workspaceWatching {
	w.t.Helper()
	var watching workspaceWatching
	w.must("dalgona/workspace/watch", map[string]any{"workspaceId": id, "path": "", "recursive": false}, &watching)
	return watching
}

func onlyWatchReports(t *testing.T, w *workspaceWindow, watchID string) {
	t.Helper()
	quiet := time.NewTimer(waitLimit)
	defer quiet.Stop()
	for delivered := false; ; {
		select {
		case note := <-w.changes:
			if note.WatchID != watchID {
				t.Fatalf("change arrived for watch %s, want only watch %s", note.WatchID, watchID)
			}
			if !delivered {
				delivered = true
				quiet.Reset(4 * workspaceWatchPoll)
			}
		case <-quiet.C:
			if !delivered {
				t.Fatal("the kept watch reported no change")
			}
			return
		}
	}
}

func TestWorkspaceUnwatchStopsNotificationsAndFreesTheSlot(t *testing.T) {
	r := newRig(t, "")
	writeTree(t, r.cwd, map[string]string{"a.txt": "aaaa"})
	w := openWorkspaceWindow(t, r)
	id := w.open(startWorkspaceThread(t, r, r.cwd), "read").WorkspaceID

	refusedWith(t, w.call("dalgona/workspace/unwatch", map[string]any{}, nil), rpc.ErrorInvalidParams)
	kept, dropped := w.watchRoot(id), w.watchRoot(id)
	var removed struct {
		Removed bool `json:"removed"`
	}
	w.must("dalgona/workspace/unwatch", map[string]any{"watchId": dropped.WatchID}, &removed)
	if !removed.Removed {
		t.Fatal("unwatch did not answer removed:true")
	}
	if err := os.WriteFile(filepath.Join(r.cwd, "a.txt"), []byte("bbbb"), 0o600); err != nil {
		t.Fatal(err)
	}
	onlyWatchReports(t, w, kept.WatchID)

	for range workspaceWatchLimit - 1 {
		w.watchRoot(id)
	}
	watchParams := map[string]any{"workspaceId": id, "path": "", "recursive": false}
	refusedWith(t, w.call("dalgona/workspace/watch", watchParams, nil), rpc.ErrorLimitExceeded)
	w.must("dalgona/workspace/unwatch", map[string]any{"watchId": kept.WatchID}, nil)
	w.must("dalgona/workspace/watch", watchParams, nil)
}
