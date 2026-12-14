package patch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	info, err := statIdentity(filepath.Join(c.dir, name))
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

type swapTargetOnStageContext struct {
	context.Context
	dir    string
	target string
	fired  bool
	err    error
}

func (c *swapTargetOnStageContext) Err() error {
	if c.fired {
		return nil
	}
	temps, err := filepath.Glob(filepath.Join(c.dir, c.target+".dalgona-tmp-*"))
	if err != nil || len(temps) == 0 {
		return nil
	}
	c.fired = true
	path := filepath.Join(c.dir, c.target)
	if removeErr := os.Remove(path); removeErr != nil {
		c.err = removeErr
		return nil
	}
	c.err = os.Mkdir(path, 0o755)
	return nil
}

func applyWithTargetSwap(t *testing.T, cwd string, plan tool.Plan) error {
	t.Helper()
	ctx := &swapTargetOnStageContext{Context: t.Context(), dir: cwd, target: "b.txt"}
	_, err := plan.Apply(ctx)
	if !ctx.fired || ctx.err != nil {
		t.Fatalf("target swap during staging failed: fired=%v err=%v", ctx.fired, ctx.err)
	}
	if err == nil || !strings.Contains(err.Error(), "commit failed at b.txt") {
		t.Fatalf("apply error = %v, want commit failure at b.txt", err)
	}
	if got := readFixture(t, cwd, "a.txt"); got != "a.txt-before\n" {
		t.Fatalf("a.txt = %q after pinned rollback, want a.txt-before\\n", got)
	}
	return err
}

func TestSingleTempWriteRollsBackOnFailure(t *testing.T) {
	t.Run("replace", func(t *testing.T) {
		cwd, plan := prepareSingleTempPlan(
			t,
			Replace,
			[]string{"a.txt", "b.txt"},
			`{"changes":[{"path":"a.txt","old":"a.txt-before","new":"a.txt-after"},{"path":"b.txt","old":"b.txt-before","new":"b.txt-after"}]}`,
		)
		err := applyWithTargetSwap(t, cwd, plan)
		requireNoOutcome(t, err)
		requireNoResidue(t, cwd)
	})
	t.Run("hashline-light", func(t *testing.T) {
		cwd, plan := prepareSingleTempPlan(
			t,
			HashlineLight,
			[]string{"a.txt", "b.txt"},
			"[a.txt@{a.txt}]\nPUT 1:\n+a.txt-after\n[b.txt@{b.txt}]\nPUT 1:\n+b.txt-after\n",
		)
		err := applyWithTargetSwap(t, cwd, plan)
		requireWrappedOutcome(t, err, HashlineLight, withPaths(commitUnknown, "a.txt", "before", "b.txt", "unknown"))
		requireBackupHolds(t, err.Error(), "a.txt", "a.txt-before\n")
		for _, marker := range []string{".dalgona-tmp-", ".dalgona-restore-"} {
			if left := scratchFiles(t, cwd, marker); len(left) != 0 {
				t.Fatalf("pinned rollback left %s residue: %v", marker, left)
			}
		}
	})
}

func statIdentity(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Stat()
}
