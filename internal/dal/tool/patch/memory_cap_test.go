package patch

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestMemoryCapResult(t *testing.T) {
	env, cwd := editTestEnv(t)
	const path = ".dalgona/MEMORY.md"
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 48 {
		limit := 8 + rng.IntN(128)
		before := "old" + strings.Repeat("b", rng.IntN(160))
		after := strings.Repeat("x", limit+i%3-1)
		writeFixture(t, cwd, path, before)
		env.Memory = tool.MemoryCap{Path: filepath.Join(cwd, path), MaxBytes: limit}
		args := fmt.Sprintf(`{"changes":[{"path":%q,"old":%q,"new":%q}]}`, path, before, after)
		plan, err := New("replace").Plan(t.Context(), tool.Call{Args: []byte(args)}, env)
		if err == nil {
			plan.Discard()
		}
		if (err == nil) != (len(after) <= limit) {
			t.Fatalf("result=%d limit=%d error=%v", len(after), limit, err)
		}
		if err != nil {
			requireMemoryLimit(t, err, len(after), limit)
		}
		if readFixture(t, cwd, path) != before {
			t.Fatal("planning changed memory")
		}
	}
}

func requireMemoryLimit(t *testing.T, err error, size, limit int) {
	t.Helper()
	failure, ok := errors.AsType[*reasonError](err)
	want := fmt.Sprintf("would hold %d bytes, over the memory limit of %d", size, limit)
	if !ok || failure.reason != tool.ReasonResourceLimit || !strings.Contains(err.Error(), want) {
		t.Fatalf("want resource limit %q, got %v", want, err)
	}
}

func TestMemoryCapRewrite(t *testing.T) {
	env, cwd := editTestEnv(t)
	const path = ".dalgona/MEMORY.md"
	writeFixture(t, cwd, path, "old")
	env.Memory = tool.MemoryCap{Path: filepath.Join(cwd, path), MaxBytes: 3}
	plan, err := PlanReplace(t.Context(), env, "rewrite", []ReplacedFile{{Path: path, Before: []byte("old"), After: []byte("long")}})
	if err == nil {
		plan.Discard()
	}
	requireMemoryLimit(t, err, 4, 3)
}

func TestMemoryCapRename(t *testing.T) {
	env, cwd := editTestEnv(t)
	env.Memory = tool.MemoryCap{Path: filepath.Join(cwd, ".dalgona", "MEMORY.md"), MaxBytes: 32}
	if err := os.Mkdir(filepath.Dir(env.Memory.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, cwd, "notes.md", strings.Repeat("x", 64))
	args := `{"changes":[{"path":"notes.md","rename":".dalgona/MEMORY.md"}]}`
	plan, err := New("replace").Plan(t.Context(), tool.Call{Args: []byte(args)}, env)
	if err == nil {
		plan.Discard()
	}
	requireMemoryLimit(t, err, 64, 32)
}
