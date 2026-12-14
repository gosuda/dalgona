package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestWorkspaceMutationsRefuseTheRoot(t *testing.T) {
	local, root := workspaceLocal(t)
	writeWorkspaceFile(t, root, "a.txt", "alpha\n")
	revision := workspaceRevision(t, local, root, "a.txt")
	for _, rootPath := range []string{"", "."} {
		for name, req := range map[string]WorkspaceRequest{
			"mkdir":              {Op: WorkspaceMkdir, Path: rootPath},
			"mkdir recursive":    {Op: WorkspaceMkdir, Path: rootPath, Recursive: true},
			"rename source":      {Op: WorkspaceRename, Path: rootPath, To: "moved", Expected: revision},
			"rename destination": {Op: WorkspaceRename, Path: "a.txt", To: rootPath, Expected: revision, Replace: true},
			"remove":             {Op: WorkspaceRemove, Path: rootPath, Expected: revision},
			"remove recursive":   {Op: WorkspaceRemove, Path: rootPath, Expected: revision, Recursive: true},
		} {
			req.Root = root
			if _, err := local.Workspace(context.Background(), req); !errors.Is(err, ErrWorkspaceRoot) {
				t.Errorf("%s on root path %q = %v, want ErrWorkspaceRoot", name, rootPath, err)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(root, "a.txt")); err != nil || string(data) != "alpha\n" {
		t.Fatalf("a refused root mutation left a.txt as %q (%v)", data, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "moved")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused root rename created its destination: %v", err)
	}
}

func TestRemoveWithoutRecursiveKeepsANonemptyDirectory(t *testing.T) {
	local, root := workspaceLocal(t)
	fillWorkspaceDir(t, filepath.Join(root, "full"), 1)
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	remove := func(rel string) error {
		_, err := local.Workspace(context.Background(), WorkspaceRequest{Op: WorkspaceRemove, Root: root, Path: rel, Expected: workspaceRevision(t, local, root, rel)})
		return err
	}
	if err := remove("full"); !errors.Is(err, ErrWorkspaceNotEmpty) {
		t.Fatalf("remove of a directory with one entry = %v, want ErrWorkspaceNotEmpty", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "full", "f00000")); err != nil {
		t.Fatalf("a refused remove lost the entry: %v", err)
	}
	if err := remove("empty"); err != nil {
		t.Fatalf("remove of an empty directory: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "empty")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the empty directory remains: %v", err)
	}
}

func TestListSortsByNameAndSkipsInvalidUTF8(t *testing.T) {
	local, _ := workspaceLocal(t)
	root := t.TempDir()
	for _, name := range []string{"b", "a", "C", "ab", "é", "_"} {
		writeWorkspaceFile(t, root, name, "")
	}
	want := []string{"C", "_", "a", "ab", "b", "é"}
	planted := os.WriteFile(filepath.Join(root, "bad\xffname"), nil, 0o644)
	if runtime.GOOS == "windows" && planted == nil {
		want = slices.Insert(want, 5, "bad\uFFFDname")
	}
	if planted != nil {
		t.Logf("this file system refuses a name that is not UTF-8: %v", planted)
	}
	listed, err := local.Workspace(context.Background(), WorkspaceRequest{Op: WorkspaceList, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(listed.Entries))
	for _, entry := range listed.Entries {
		got = append(got, entry.Name)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listing %q, want %q", got, want)
	}
	if planted != nil {
		t.Skip("sorted order holds; the UTF-8 rule has no fixture on this file system")
	}
}
