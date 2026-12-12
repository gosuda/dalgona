//go:build linux || darwin

package runner

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCompilePolicy_resolvesSymlinkedRoot(t *testing.T) {
	dir := t.TempDir()
	cwd := filepath.Join(dir, "work")
	realDir := filepath.Join(dir, "real")
	for _, p := range []string{cwd, realDir} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatal(err)
	}
	compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: cwd, ExtraRoots: []string{link}})
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(compiled.WritableRoots, want) {
		t.Fatalf("WritableRoots = %q, want entry %q", compiled.WritableRoots, want)
	}
}

func TestCompilePolicy_cleansDotDotAndPhysicalParent(t *testing.T) {
	dir := t.TempDir()
	cwd := filepath.Join(dir, "work")
	sub := filepath.Join(dir, "sub")
	for _, p := range []string{cwd, sub} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dotdot := filepath.Join(dir, "other", "..", "sub")
	compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: cwd, ExtraRoots: []string{dotdot}})
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(sub)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(compiled.WritableRoots, want) {
		t.Fatalf("WritableRoots = %q, want entry %q", compiled.WritableRoots, want)
	}
	requirePhysicalParentRoot(t, dir, cwd)
}

func requirePhysicalParentRoot(t *testing.T, dir, cwd string) {
	t.Helper()
	deep := filepath.Join(dir, "deep")
	physical := filepath.Join(deep, "sub")
	if err := os.MkdirAll(physical, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(deep, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(deep, "x"), filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(physical)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := CompilePolicy(PolicyInput{
		Mode:       SandboxWorkspaceWrite,
		Profile:    ProfileStrict,
		Cwd:        cwd,
		ExtraRoots: []string{dir + "/other/../sub"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(compiled.WritableRoots) != 1 || compiled.WritableRoots[0] != want {
		t.Fatalf("physical parent root = %q, want [%q]", compiled.WritableRoots, want)
	}
}

func TestCompilePolicy_skipsMissingOptionalRootAndFailsMissingCwd(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "does-not-exist")
	compiled, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: dir, ExtraRoots: []string{missing}})
	if err != nil {
		t.Fatal(err)
	}
	if len(compiled.SkippedRoots) != 1 || compiled.SkippedRoots[0].Path != missing {
		t.Fatalf("SkippedRoots = %+v, want 1 entry for %q", compiled.SkippedRoots, missing)
	}
	if _, err := CompilePolicy(PolicyInput{Mode: SandboxWorkspaceWrite, Cwd: missing}); err == nil {
		t.Fatal("CompilePolicy accepted a missing mandatory cwd")
	}
}
