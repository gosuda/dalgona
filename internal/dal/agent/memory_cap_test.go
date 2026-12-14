package agent

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryCapLiveReload(t *testing.T) {
	h := newHarness(t)
	const path = ".dalgona/MEMORY.md"
	file := filepath.Join(h.cwd, path)
	mustWriteDisk(t, file, "a")
	after := strings.Repeat("x", 101)
	edit := call{id: "edit", name: "patch", args: patchArgs(path, [2]string{"a", after})}
	for i, limit := range []int{100, 200} {
		mustWriteDisk(t, filepath.Join(h.home, "settings.toml"), fmt.Sprintf("model = \"openai/gpt-test\"\napproval = \"auto\"\nedit_style = \"replace\"\n[memory]\nmax_bytes = %d\n", limit))
		cfg, _, err := h.host.SettingsSnapshot()
		if err != nil || cfg.Memory.MaxBytes != limit {
			t.Fatalf("reload %d: %+v, %v", limit, cfg.Memory, err)
		}
		result, ok := completedOutputs(h.runRounds(calls(edit)))[edit.id]
		if !ok || result.OK != (limit >= len(after)) {
			t.Fatalf("limit %d: %+v", limit, result)
		}
		if limit == 100 && !strings.Contains(result.Output, "101 bytes, over the memory limit of 100") {
			t.Fatalf("unexpected refusal: %s", result.Output)
		}
		want := []string{"a", after}[i]
		if got := mustReadDisk(t, file); got != want {
			t.Fatalf("limit %d: file=%q", limit, got)
		}
	}
}

func TestMemoryCapDisabled(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.cfg.Config.Memory.Enabled = false })
	const path = ".dalgona/MEMORY.md"
	file := filepath.Join(h.cwd, path)
	body := strings.Repeat("x", (1<<20)-1)
	mustWriteDisk(t, file, "a"+body)
	edit := call{id: "edit", name: "patch", args: patchArgs(path, [2]string{"a", "b"})}
	result := completedOutputs(h.runRounds(calls(edit)))[edit.id]
	if !result.OK {
		t.Fatalf("disabled memory edit failed: %.300s", result.Output)
	}
	if got := mustReadDisk(t, file); got != "b"+body {
		t.Fatalf("disabled edit: size=%d", len(got))
	}
}
