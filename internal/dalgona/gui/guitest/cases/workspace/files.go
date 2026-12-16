//go:build gui

package workspace

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	workspaceID = "frame-workspace"
	watchID     = "guide-watch"
	dirRevision = "dir-1"
	modified    = "2026-09-20T11:01:00Z"
	original    = "Review draft"
	edited      = "Review the final draft"
	newer       = "Updated by reviewer"
)

func denyFirst(f *guitest.Fixture) error {
	var denied atomic.Bool
	f.Handlers[rpc.MethodWorkspaceOpen] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var req rpc.WorkspaceOpenParams
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.ThreadID != guitest.ThreadID || req.Root != "cwd" {
			return nil, fmt.Errorf("unexpected workspace target %q at %q", req.ThreadID, req.Root)
		}
		if !denied.Swap(true) {
			return nil, rpc.NativeKind(rpc.ErrorPermissionDenied)
		}
		return rpc.WorkspaceGrant{WorkspaceID: workspaceID, ThreadID: req.ThreadID, RunnerID: "local", Root: "/workspace/dalgona", PathStyle: "posix", Rights: req.Rights}, nil
	}
	return nil
}

type fileSet struct {
	guide, locked, docs rpc.WorkspaceFileMetadata
	changed             atomic.Bool
}

func fileTree(f *guitest.Fixture) error {
	guide := rpc.WorkspaceFileMetadata{Name: "guide.txt", Kind: "file", Revision: "rev-1", Size: strconv.Itoa(len(original)), ModifiedAt: "2026-09-20T11:00:00Z", Readable: true, Writable: true}
	locked := guide
	locked.Name, locked.Writable = "archive.txt", false
	docs := rpc.WorkspaceFileMetadata{Name: "docs", Kind: "directory", Revision: "docs-1", Readable: true, Writable: true}
	files := &fileSet{guide: guide, locked: locked, docs: docs}
	f.Handlers[rpc.MethodWorkspaceWatch] = files.watch
	f.Handlers[rpc.MethodWorkspaceList] = files.list
	f.Handlers[rpc.MethodWorkspaceStat] = files.stat
	f.Handlers[rpc.MethodWorkspaceRead] = files.read
	f.Handlers[rpc.MethodWorkspaceWrite] = files.write
	return nil
}

func (files *fileSet) watch(_ context.Context, raw jsontext.Value) (any, error) {
	var req rpc.WorkspaceWatchParams
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.Path == files.docs.Name {
		return rpc.WorkspaceWatchResult{WatchID: "docs-watch", DirectoryRevision: files.docs.Revision}, nil
	}
	if req.WorkspaceID != workspaceID || req.Path != "" {
		return nil, fmt.Errorf("unexpected watch: %+v", req)
	}
	return rpc.WorkspaceWatchResult{WatchID: watchID, DirectoryRevision: dirRevision}, nil
}

func (files *fileSet) list(_ context.Context, raw jsontext.Value) (any, error) {
	var req rpc.WorkspaceListParams
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.WorkspaceID != workspaceID {
		return nil, fmt.Errorf("unknown workspace %q", req.WorkspaceID)
	}
	switch req.Path {
	case "":
		return rpc.WorkspaceListResult{DirectoryRevision: dirRevision, Entries: []rpc.WorkspaceFileMetadata{files.docs, files.guide, files.locked}}, nil
	case files.docs.Name:
		return rpc.WorkspaceListResult{DirectoryRevision: files.docs.Revision}, nil
	}
	return nil, rpc.NativeKind(rpc.ErrorNotFound)
}

func (files *fileSet) stat(_ context.Context, raw jsontext.Value) (any, error) {
	var req rpc.WorkspacePathParams
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	switch req.Path {
	case files.docs.Name:
		return files.docs, nil
	case files.guide.Name:
		files.changed.Store(true)
		meta := files.guide
		meta.ModifiedAt = modified
		meta.Revision, meta.Size = "rev-2", strconv.Itoa(len(newer))
		return meta, nil
	}
	return nil, rpc.NativeKind(rpc.ErrorNotFound)
}

func (files *fileSet) read(_ context.Context, raw jsontext.Value) (any, error) {
	var req rpc.WorkspaceReadParams
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.WorkspaceID != workspaceID || req.Offset != "0" || req.Path != files.guide.Name && req.Path != files.locked.Name {
		return nil, fmt.Errorf("unexpected read: %+v", req)
	}
	text, revision := original, files.guide.Revision
	if req.Path == files.guide.Name && files.changed.Load() {
		text, revision = newer, "rev-2"
	}
	total := strconv.Itoa(len(text))
	return rpc.WorkspaceReadResult{Offset: "0", Next: total, Total: total, Revision: revision, DataBase64: base64.StdEncoding.EncodeToString([]byte(text))}, nil
}

func (files *fileSet) write(_ context.Context, raw jsontext.Value) (any, error) {
	var req rpc.WorkspaceWriteBeginParams
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.Stage != "begin" || req.WorkspaceID != workspaceID || req.Path != files.guide.Name || req.ExpectedRevision != files.guide.Revision || req.Total != strconv.Itoa(len(edited)) {
		return nil, fmt.Errorf("unexpected save: %+v", req)
	}
	files.changed.Store(true)
	return nil, rpc.NativeKind(rpc.ErrorStaleRevision)
}

func accessPrompt(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait("Open this thread's workspace"))
	return button(t, r, "Open workspace", enabled)
}

func blockedFiles(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Wait("does not offer workspace files"))
	return button(t, r, "Open workspace", disabled)
}

func openingFiles(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Click("Open workspace"))
	require(t, r.Wait("Waiting for your workspace decision on local"))
	return button(t, r, "Open workspace", disabled)
}

func deniedFiles(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Click("Open workspace"))
	require(t, r.Wait("Denied: the workspace was not authorized"))
	return button(t, r, "Open workspace", enabled)
}

func retryFiles(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	deniedFiles(t, r)
	require(t, r.Click("Open workspace"))
	require(t, r.Wait("Folder internal", "Refresh"))
	return button(t, r, "Folder internal", enabled)
}

func browse(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Click("Open workspace"))
	require(t, r.Wait("Folder docs", "File guide.txt", "File archive.txt", "Local: /workspace/dalgona"))
	button(t, r, "Parent folder", disabled)
	return button(t, r, "Folder docs", enabled)
}

func failedFolder(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	require(t, r.Click("Open workspace"))
	require(t, r.Wait("The folder did not list:", "Local: /workspace/dalgona"))
	if r.HasLabel("This folder is empty.") || r.HasLabel("Folder docs") {
		t.Fatal("failed folder request exposed an inventory")
	}
	button(t, r, "Refresh", enabled)
	return r.Access.Find(t, "Filter names", platform.RoleTextField)
}

func refreshFolder(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	failedFolder(t, r)
	require(t, r.Click("Refresh"))
	require(t, r.Wait("Folder docs", "File guide.txt", "File archive.txt"))
	if r.HasLabel("The folder did not list:") {
		t.Fatal("the successful refresh retained the listing error")
	}
	return button(t, r, "Folder docs", enabled)
}

func emptyFolder(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	browse(t, r)
	require(t, r.Click("Folder docs"))
	require(t, r.Wait("This folder is empty.", "Rename this folder", "Local: /workspace/dalgona/docs"))
	return button(t, r, "Parent folder", enabled)
}

func setField(t *testing.T, r *guitest.Rig, field platform.SemanticNode, text string) platform.SemanticNode {
	t.Helper()
	require(t, r.Access.Tree.Request(platform.AccessibilityIntent{
		Node: field.ID, Revision: r.Access.Tree.Snapshot().Revision(), Action: platform.ActionSetValue, Value: text,
	}))
	require(t, r.Advance(0))
	n := r.Access.Find(t, field.Name, platform.RoleTextField)
	if n.Value != text {
		t.Fatalf("%s = %q, want %q", n.Name, n.Value, text)
	}
	return n
}

func noMatch(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	browse(t, r)
	n := setField(t, r, r.Access.Find(t, "Filter names", platform.RoleTextField), "missing")
	if r.HasLabel("Folder docs") || r.HasLabel("File guide.txt") || r.HasLabel("File archive.txt") || r.HasLabel("This folder is empty.") {
		t.Fatal("name filter left a row visible or misreported an empty directory")
	}
	return n
}

func selectFile(t *testing.T, r *guitest.Rig, name string) platform.SemanticNode {
	t.Helper()
	browse(t, r)
	require(t, r.Click("File "+name))
	require(t, r.Wait("File text", "revision rev-1"))
	n := r.Access.Find(t, "File text", platform.RoleTextField)
	if n.Value != original || !button(t, r, "File "+name, enabled).Selected {
		t.Fatalf("wrong file selection or contents for %s: %+v", name, n)
	}
	button(t, r, "Save", disabled)
	return n
}

func editable(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	n := selectFile(t, r, "guide.txt")
	if n.Disabled {
		t.Fatal("writable file has a disabled editor")
	}
	return n
}

func viewOnly(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	n := selectFile(t, r, "archive.txt")
	if !n.Disabled || !r.HasLabel("Read-only:") {
		t.Fatal("non-writable file lacks the read-only editor and warning")
	}
	return button(t, r, "Rename this file", enabled)
}

func dirty(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	n := setField(t, r, editable(t, r), edited)
	button(t, r, "Save", enabled)
	button(t, r, "Remove this file", disabled)
	return n
}

func leaveGuard(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	dirty(t, r)
	r.Shell.OpenDrawer("terminal")
	require(t, r.Wait("guide.txt has unsaved changes", "Keep editing"))
	button(t, r, "Discard changes", enabled)
	button(t, r, "Save changes", enabled)
	return button(t, r, "Keep editing", enabled)
}

func keepEditing(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	leaveGuard(t, r)
	require(t, r.Click("Keep editing"))
	n := r.Access.Find(t, "File text", platform.RoleTextField)
	if n.Value != edited || r.HasLabel("Discard changes") {
		t.Fatal("cancelling navigation failed to preserve the edited document")
	}
	button(t, r, "Save", enabled)
	return n
}

func stale(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	dirty(t, r)
	const warning = "This file changed on its endpoint"
	change := rpc.WorkspaceChangedNotification{WatchID: watchID, DirectoryRevision: dirRevision, Paths: []string{"guide.txt"}}
	require(t, r.Until("watch conflict without replacing unsaved text", func() bool {
		if r.HasLabel(warning) && r.HasLabel(modified+" · revision rev-1") {
			return true
		}
		require(t, r.Fixture.Notify(rpc.MethodWorkspaceChanged, change))
		return false
	}))
	require(t, r.Fixture.Notify(rpc.MethodWorkspaceChanged, change))
	require(t, r.Wait(warning, modified+" · revision rev-1"))
	warnings := 0
	for _, node := range r.Nodes {
		if strings.HasPrefix(node.Desc.Label, warning) {
			warnings++
		}
	}
	if warnings != 1 || r.Access.Find(t, "File text", platform.RoleTextField).Value != edited {
		t.Fatalf("replaying a watch revision replaced the draft or produced %d warnings", warnings)
	}
	button(t, r, "Save", enabled)
	return button(t, r, "File guide.txt", enabled)
}

func conflict(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	dirty(t, r)
	r.Access.Request(t, button(t, r, "Save", enabled), platform.ActionActivate)
	require(t, r.Wait("Keep my version", "Use their version", newer))
	if r.Access.Find(t, "File text", platform.RoleTextField).Value != edited {
		t.Fatal("stale save replaced the unsaved version")
	}
	button(t, r, "Keep my version", enabled)
	return button(t, r, "Use their version", enabled)
}

func resolve(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	conflict(t, r)
	require(t, r.Click("Use their version"))
	n := r.Access.Find(t, "File text", platform.RoleTextField)
	if n.Value != newer || r.HasLabel("Keep my version") {
		t.Fatal("explicit resolution did not adopt the endpoint version")
	}
	button(t, r, "Save", disabled)
	return n
}
