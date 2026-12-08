package patch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"github.com/gosuda/dalgona/internal/dal/tool/snapshot"
)

type stageTempObserverContext struct {
	context.Context
	dir    string
	staged map[string]os.FileInfo
	err    error
}

func (c *stageTempObserverContext) Err() error {
	if c.err != nil {
		return nil
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		c.err = err
		return nil
	}
	for _, entry := range entries {
		if err := c.recordEntry(entry.Name()); err != nil {
			c.err = err
			return nil
		}
	}
	return nil
}

func (c *stageTempObserverContext) recordEntry(name string) error {
	if strings.Contains(name, ".dalgona-publish-") {
		return fmt.Errorf("unexpected second temp file: %s", name)
	}
	target, _, ok := strings.Cut(name, ".dalgona-tmp-")
	if !ok {
		return nil
	}
	if _, seen := c.staged[target]; seen {
		return nil
	}
	info, err := os.Lstat(filepath.Join(c.dir, name))
	if err != nil {
		return err
	}
	c.staged[target] = info
	return nil
}

func prepareSingleTempPlan(t *testing.T, style Style, names []string, editText string) (string, tool.Plan) {
	t.Helper()
	env, cwd := editTestEnv(t)
	input := editText
	for _, name := range names {
		writeFixture(t, cwd, name, name+"-before\n")
		ref := seedReference(env, name, name+"-before\n", true)
		input = strings.ReplaceAll(input, "{"+name+"}", ref)
	}
	args := []byte(input)
	if style != Replace {
		args = []byte(`{"input":` + snapshot.JSONString(input) + `}`)
	}
	plan, err := New(string(style)).Plan(t.Context(), tool.Call{ID: "call", Args: args}, boundEvidence(env, input))
	if err != nil {
		t.Fatalf("Plan(%s): %v", style, err)
	}
	return cwd, plan
}

func verifySingleTempApplied(t *testing.T, style Style, cwd string, names []string, staged map[string]os.FileInfo) {
	t.Helper()
	if len(staged) != len(names) {
		t.Fatalf("staged temp files = %d, want %d", len(staged), len(names))
	}
	for _, name := range names {
		finalInfo, err := os.Lstat(filepath.Join(cwd, name))
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(staged[name], finalInfo) {
			t.Fatalf("%s (%s) was replaced from a second temp file instead of renaming the staged temp file", name, style)
		}
		if actual := readFixture(t, cwd, name); actual != name+"-after\n" {
			t.Fatalf("%s = %q, want %q", name, actual, name+"-after\n")
		}
	}
	requireNoResidue(t, cwd)
}

func assertSingleTempRename(t *testing.T, style Style, names []string, editText string) {
	t.Helper()
	cwd, plan := prepareSingleTempPlan(t, style, names, editText)
	ctx := &stageTempObserverContext{Context: t.Context(), dir: cwd, staged: map[string]os.FileInfo{}}
	if _, err := plan.Apply(ctx); err != nil {
		t.Fatalf("Apply(%s): %v", style, err)
	}
	if ctx.err != nil {
		t.Fatalf("stage observer error (%s): %v", style, ctx.err)
	}
	verifySingleTempApplied(t, style, cwd, names, ctx.staged)
}

func TestModifiedFileUsesSingleTempWrite(t *testing.T) {
	t.Run("replace single file", func(t *testing.T) {
		assertSingleTempRename(t, Replace, []string{"f.txt"}, `{"changes":[{"path":"f.txt","old":"f.txt-before","new":"f.txt-after"}]}`)
	})
	t.Run("replace multi file", func(t *testing.T) {
		assertSingleTempRename(t, Replace, []string{"a.txt", "b.txt"}, `{"changes":[{"path":"a.txt","old":"a.txt-before","new":"a.txt-after"},{"path":"b.txt","old":"b.txt-before","new":"b.txt-after"}]}`)
	})
	for _, style := range profileStyles {
		t.Run(string(style)+"/single file", func(t *testing.T) {
			assertSingleTempRename(t, style, []string{"f.txt"}, "[f.txt@{f.txt}]\nPUT 1:\n+f.txt-after\n")
		})
		t.Run(string(style)+"/multi file", func(t *testing.T) {
			assertSingleTempRename(t, style, []string{"a.txt", "b.txt"}, "[a.txt@{a.txt}]\nPUT 1:\n+a.txt-after\n[b.txt@{b.txt}]\nPUT 1:\n+b.txt-after\n")
		})
	}
}

func TestSingleTempWritePreservesMode(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("owner-only mode check requires non-root Unix")
	}
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "secret.txt", "before\n")
	target := filepath.Join(cwd, "secret.txt")
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runPatch(t, env, Replace, `{"changes":[{"path":"secret.txt","old":"before","new":"after"}]}`); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", info.Mode().Perm())
	}
}

func TestSingleTempWriteRollsBackOnFailure(t *testing.T) {
	env, cwd := editTestEnv(t)
	writeFixture(t, cwd, "a.txt", "a-before\n")
	writeFixture(t, cwd, "b.txt", "b-before\n")
	refA := seedReference(env, "a.txt", "a-before\n", true)
	refB := seedReference(env, "b.txt", "b-before\n", true)
	plan := planProfile(t, env, HashlineLight, "[a.txt@"+refA+"]\nPUT 1:\n+a-after\n[b.txt@"+refB+"]\nPUT 1:\n+b-after\n")
	if err := os.Remove(filepath.Join(cwd, "b.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(cwd, "b.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Apply(t.Context()); err == nil {
		t.Fatal("apply over directory succeeded")
	}
	if got := readFixture(t, cwd, "a.txt"); got != "a-before\n" {
		t.Fatalf("a.txt = %q after rollback, want a-before\\n", got)
	}
	requireNoResidue(t, cwd)
}
