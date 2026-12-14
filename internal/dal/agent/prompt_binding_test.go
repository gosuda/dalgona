package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestPromptBindingFreezesSystemAcrossRounds(t *testing.T) {
	var memory atomic.Value
	memory.Store("first decision")
	h := newHarness(t, func(h *harness) {
		h.cfg.MemorySource = func(context.Context, string) (string, error) {
			return memory.Load().(string), nil
		}
	})
	gate := make(chan struct{})
	h.model.push(response{gate: gate, body: sseCalls(call{id: "read-one", name: "read", args: `{"path":"missing-file"}`})}, text("done"), text("next"), text("cleared"))
	thread := h.start()
	h.submit(thread, "first turn")
	select {
	case <-h.model.arrived:
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	memory.Store("second decision")
	h.host.RefreshPrompts(h.cwd)
	close(gate)
	h.waitIdle(thread)
	first, ok := h.model.request(0)["instructions"].(string)
	if !ok || !strings.HasSuffix(first, prompt.MemoryHeading+"first decision") {
		t.Fatalf("first request lacks accepted memory: %q", first)
	}
	if next := h.model.request(1)["instructions"]; next != first {
		t.Fatalf("active turn changed its System: %v", next)
	}
	h.submit(thread, "next turn")
	h.waitIdle(thread)
	base := strings.TrimSuffix(first, prompt.MemoryHeading+"first decision")
	if got := h.model.request(2)["instructions"]; got != base+prompt.MemoryHeading+"second decision" {
		t.Fatalf("next turn did not preserve base and replace suffix: %v", got)
	}
	memory.Store("")
	h.host.RefreshPrompts(h.cwd)
	h.submit(thread, "clear turn")
	h.waitIdle(thread)
	if got := h.model.request(3)["instructions"]; got != base+prompt.MemoryHeading {
		t.Fatalf("explicit clear changed base: %v", got)
	}
}

func TestLiveMemorySettingControlsNewThreadReads(t *testing.T) {
	var reads atomic.Int32
	h := newHarness(t, func(h *harness) {
		h.cfg.MemorySource = func(context.Context, string) (string, error) {
			reads.Add(1)
			return "shared decision", nil
		}
	})
	h.model.push(text("first"), text("second"))
	for i, enabled := range []bool{false, true} {
		if err := h.host.WriteSettings(config.SettingEdit{Key: "memory.enabled", Value: enabled}); err != nil {
			t.Fatal(err)
		}
		thread := h.start()
		h.submit(thread, "hello")
		h.waitIdle(thread)
		system, _ := h.model.request(i)["instructions"].(string)
		if strings.Contains(system, "shared decision") != enabled || int(reads.Load()) != i {
			t.Fatalf("memory.enabled=%t: reads=%d, instructions=%q", enabled, reads.Load(), system)
		}
	}
}

func TestDalNeverReadsProjectMemory(t *testing.T) {
	var reads atomic.Int32
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
		h.cfg.MemorySource = func(context.Context, string) (string, error) {
			reads.Add(1)
			return "must not enter request", nil
		}
	})
	thread := h.start()
	h.host.RefreshPrompts(h.cwd)
	h.submit(thread, "hello")
	h.waitIdle(thread)
	if reads.Load() != 0 {
		t.Fatal("dal consulted the memory source")
	}
	if system, _ := h.model.request(0)["instructions"].(string); strings.Contains(system, "## Project memory") {
		t.Fatal("dal request includes project memory")
	}
}

func loadMemoryConfigForTest(t *testing.T, home, cwd, tomlBody string) config.MemoryConfig {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tomlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithHome(config.ProductDalgona, home, cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Memory
}

func TestMemoryConfigDisabledSkipsReads(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Memory = loadMemoryConfigForTest(t, h.home, h.cwd, "[memory]\nenabled = false\n")
		h.cfg.MemorySource = func(context.Context, string) (string, error) {
			reads.Add(1)
			return "must not load", nil
		}
	})
	thread := h.start()
	h.host.RefreshPrompts(h.cwd)
	h.submit(thread, "hello")
	h.waitIdle(thread)
	if reads.Load() != 0 {
		t.Fatalf("memory source read %d times when disabled, want 0", reads.Load())
	}
	if system, _ := h.model.request(0)["instructions"].(string); strings.Contains(system, "## Project memory") {
		t.Fatalf("disabled memory entered instructions: %q", system)
	}
}

func TestPromptBindingMemoryCapAbsent(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		h := newHarness(t, func(h *harness) { h.cfg.Config.Memory.Enabled = enabled })
		h.runRounds()
		system, _ := h.model.request(0)["instructions"].(string)
		if strings.Contains(system, prompt.MemoryHeading) != enabled || strings.Contains(system, "Patch .dalgona/MEMORY.md only to keep standing facts the user explicitly asked you to keep.") != enabled {
			t.Fatalf("incorrect memory routing for enabled=%t", enabled)
		}
	}
}

func TestPromptBindingMemoryCapToolSet(t *testing.T) {
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDalgona
	})
	h.runRounds()
	got := requestToolNames(h.model.request(0))
	slices.Sort(got)
	want := []string{"ask", "exec", "patch", "read", "recall_block", "search", "task", "thread_read", "thread_search", "websearch"}
	if !slices.Equal(got, want) {
		t.Fatalf("tools=%v, want %v", got, want)
	}
}

func TestMemoryConfigDisabledSkipsDiskMemory(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Memory = loadMemoryConfigForTest(t, h.home, h.cwd, "[memory]\nenabled = false\n")
	})
	mustWriteDisk(t, filepath.Join(h.cwd, ".dalgona", "MEMORY.md"), "disabled disk memory")
	thread := h.start()
	h.submit(thread, "hello")
	h.waitIdle(thread)
	if system, _ := h.model.request(0)["instructions"].(string); strings.Contains(system, "disabled disk memory") {
		t.Fatalf("disabled disk memory entered instructions: %q", system)
	}
}

func TestMemoryConfigMaxBytesCapsDiskRead(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Memory = loadMemoryConfigForTest(t, h.home, h.cwd, "[memory]\nmax_bytes = 12\n")
	})
	mustWriteDisk(t, filepath.Join(h.cwd, ".dalgona", "MEMORY.md"), "0123456789ABCDEFGH")
	thread := h.start()
	h.submit(thread, "hello")
	h.waitIdle(thread)
	system, _ := h.model.request(0)["instructions"].(string)
	if !strings.HasSuffix(system, prompt.MemoryHeading+"0123456789AB") {
		t.Fatalf("instructions did not cap project memory to max_bytes: %q", system)
	}
}

func TestDalIgnoresEnabledMemoryConfig(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Product = config.ProductDal
		h.cfg.Config.Product = config.ProductDal
		h.cfg.Config.Memory = loadMemoryConfigForTest(t, h.home, h.cwd, "[memory]\nenabled = true\nmax_bytes = 1024\n")
	})
	mustWriteDisk(t, filepath.Join(h.cwd, ".dalgona", "MEMORY.md"), "dalgona only memory")
	thread := h.start()
	h.submit(thread, "hello")
	h.waitIdle(thread)
	if system, _ := h.model.request(0)["instructions"].(string); strings.Contains(system, "dalgona only memory") {
		t.Fatalf("dal request includes project memory: %q", system)
	}
}

func assertNoMemoryBoundsWarning(t *testing.T, updates <-chan Update) {
	t.Helper()
	for {
		select {
		case update, ok := <-updates:
			if !ok {
				return
			}
			if update.Kind == UpdateWarning && strings.Contains(update.Warning, "exceeds injection bounds") {
				t.Fatalf("unexpected memory bounds warning: %q", update.Warning)
			}
		default:
			return
		}
	}
}

func TestMemoryConfigDefaultMaxBytesLoadsLargeDiskMemory(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Memory = loadMemoryConfigForTest(t, h.home, h.cwd, "")
	})
	mustWriteDisk(t, filepath.Join(h.cwd, ".dalgona", "MEMORY.md"), strings.Repeat("m", 70000))
	thread := h.start()
	updates := thread.Subscribe()
	defer thread.Unsubscribe(updates)
	h.submit(thread, "hello")
	h.waitIdle(thread)
	assertNoMemoryBoundsWarning(t, updates)
	system, _ := h.model.request(0)["instructions"].(string)
	wantTail := prompt.MemoryHeading + strings.Repeat("m", maxMemoryInjectionTokens*4-len(prompt.MemoryHeading))
	if !strings.HasSuffix(system, wantTail) {
		t.Fatalf("instructions did not inject clamped default memory (len=%d)", len(system))
	}
}

func TestProgrammaticZeroMemoryConfigDisablesReads(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	h := newHarness(t, func(h *harness) {
		h.cfg.Config.Memory = config.MemoryConfig{Enabled: false}
		h.cfg.MemorySource = func(context.Context, string) (string, error) {
			reads.Add(1)
			return "must not load", nil
		}
	})
	mustWriteDisk(t, filepath.Join(h.cwd, ".dalgona", "MEMORY.md"), "disk memory")
	thread := h.start()
	h.host.RefreshPrompts(h.cwd)
	h.submit(thread, "hello")
	h.waitIdle(thread)
	if reads.Load() != 0 {
		t.Fatalf("memory source read %d times for zero-value disabled config, want 0", reads.Load())
	}
	if system, _ := h.model.request(0)["instructions"].(string); strings.Contains(system, "## Project memory") {
		t.Fatalf("disabled memory entered instructions: %q", system)
	}
}
