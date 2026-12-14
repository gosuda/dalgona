package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestSettingsPeerEnablesMemoryWithSmallerReadBound(t *testing.T) {
	h := newHarness(t, func(h *harness) { h.cfg.Config.Memory.Enabled = false })
	peer := h.newHost()
	mustWriteDisk(t, filepath.Join(h.home, "settings.toml"), "model='openai/gpt-test'\n[memory]\nmax_bytes=8\nenabled=false\n")
	if err := peer.WriteSettings(config.SettingEdit{Key: "memory.enabled", Value: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.host.SettingsSnapshot(); err != nil {
		t.Fatal(err)
	}
	mustWriteDisk(t, filepath.Join(h.cwd, ".dalgona", "MEMORY.md"), "0123456789ABCDEFGH")
	thread := h.start()
	h.submit(thread, "hello")
	h.waitIdle(thread)
	system, _ := h.model.request(0)["instructions"].(string)
	_, memory, _ := strings.Cut(system, prompt.MemoryHeading)
	if memory != "01234567" {
		t.Fatalf("memory after peer enable = %q, want first eight bytes", memory)
	}
}
