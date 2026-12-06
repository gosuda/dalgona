package remote

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
)

type workspaceRetryCase struct {
	name         string
	op           runner.WorkspaceOp
	cuts         int32
	wantRead     string
	wantAttempts int32
	wantAttaches int32
}

func TestBoxWorkspaceRetriesAReadOnceAndNeverRetriesAMutation(t *testing.T) {
	tests := []workspaceRetryCase{
		{name: "stat dies once", op: runner.WorkspaceStat, cuts: 1, wantRead: "entry=f entries=[] data=", wantAttempts: 2, wantAttaches: 2},
		{name: "list dies once", op: runner.WorkspaceList, cuts: 1, wantRead: "entry= entries=[f] data=", wantAttempts: 2, wantAttaches: 2},
		{name: "read dies once", op: runner.WorkspaceRead, cuts: 1, wantRead: "entry= entries=[] data=x", wantAttempts: 2, wantAttaches: 2},
		{name: "stat dies twice", op: runner.WorkspaceStat, cuts: 2, wantAttempts: 2, wantAttaches: 2},
		{name: "list dies twice", op: runner.WorkspaceList, cuts: 2, wantAttempts: 2, wantAttaches: 2},
		{name: "read dies twice", op: runner.WorkspaceRead, cuts: 2, wantAttempts: 2, wantAttaches: 2},
		{name: "stage", op: runner.WorkspaceStage, cuts: 1, wantAttempts: 1, wantAttaches: 1},
		{name: "publish", op: runner.WorkspacePublish, cuts: 1, wantAttempts: 1, wantAttaches: 1},
		{name: "discard", op: runner.WorkspaceDiscard, cuts: 1, wantAttempts: 1, wantAttaches: 1},
		{name: "mkdir", op: runner.WorkspaceMkdir, cuts: 1, wantAttempts: 1, wantAttaches: 1},
		{name: "rename", op: runner.WorkspaceRename, cuts: 1, wantAttempts: 1, wantAttaches: 1},
		{name: "remove", op: runner.WorkspaceRemove, cuts: 1, wantAttempts: 1, wantAttaches: 1},
	}
	for _, test := range tests {
		t.Run(test.name, test.run)
	}
}

func (test workspaceRetryCase) request(root string) runner.WorkspaceRequest {
	req := runner.WorkspaceRequest{Op: test.op, Root: root, Path: "f", To: "g", Staging: ".dalgona-upload-1", Data: []byte("y")}
	if test.op == runner.WorkspaceList {
		req.Path = ""
	}
	return req
}

func cutRunner(t *testing.T) (runner.Workspace, *cuttingService, string) {
	t.Helper()
	ctx := t.Context()
	store := openJournal(t)
	b, box := newFakeBinder(t, store)
	svc := &cuttingService{Service: box.svc}
	b.services = registryOf(func(context.Context, config.RunnerSpec) (sandboxsvc.Service, error) { return svc, nil })
	root := filepath.Join(t.TempDir(), cutMarker)
	must(t, os.Mkdir(root, 0o700))
	must(t, os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o600))
	startThread(t, store, "thread-a", t.TempDir())
	r := openRunner(ctx, t, b, "thread-a")
	t.Cleanup(func() { _ = r.Close() })
	_, err := r.Stat(ctx, t.TempDir())
	must(t, err)
	workspace, ok := r.(runner.Workspace)
	if !ok {
		t.Fatalf("box runner %T does not implement runner.Workspace", r)
	}
	return workspace, svc, root
}

func (test workspaceRetryCase) run(t *testing.T) {
	workspace, svc, root := cutRunner(t)
	svc.cuts.Store(test.cuts)
	got, err := workspace.Workspace(t.Context(), test.request(root))
	if (err == nil) != (test.wantRead != "") {
		t.Fatalf("%s error = %v, want result %q", test.op, err, test.wantRead)
	}
	if attempts := svc.attempts.Load(); attempts != test.wantAttempts {
		t.Fatalf("%s was sent %d times, want %d", test.op, attempts, test.wantAttempts)
	}
	if attaches := svc.attaches.Load(); attaches != test.wantAttaches {
		t.Fatalf("%s attached %d times, want %d", test.op, attaches, test.wantAttaches)
	}
	names := make([]string, 0, len(got.Entries))
	for _, entry := range got.Entries {
		names = append(names, entry.Name)
	}
	if read := fmt.Sprintf("entry=%s entries=%s data=%s", got.Entry.Name, names, got.Data); err == nil && read != test.wantRead {
		t.Fatalf("%s returned %q, want %q", test.op, read, test.wantRead)
	}
	requireOnlyFile(t, root)
}

func requireOnlyFile(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	must(t, err)
	data, err := os.ReadFile(filepath.Join(root, "f"))
	must(t, err)
	if len(entries) != 1 || string(data) != "x" {
		t.Fatalf("workspace holds %d entries and f = %q, want the untouched file alone", len(entries), data)
	}
}
