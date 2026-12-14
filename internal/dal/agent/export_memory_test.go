package agent

import (
	"bytes"
	"encoding/json/v2"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/prompt"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestExportContextMemoryMatchesRecordedInstructions(t *testing.T) {
	const recorded = "Use the cedar workspace"
	const changed = "Use the maple workspace"
	h := newHarness(t, func(h *harness) { h.cfg.Config.Memory.Enabled = true })
	path := filepath.Join(h.cwd, ".dalgona", "MEMORY.md")
	mustWriteDisk(t, path, recorded)
	h.model.push(text("done"))
	thread := h.start()
	h.submit(thread, "hello")
	h.waitIdle(thread)
	system, _ := h.model.request(0)["instructions"].(string)
	withoutMemory, ok := strings.CutSuffix(system, prompt.MemoryHeading+recorded)
	if !ok || withoutMemory == "" {
		t.Fatalf("expected recorded project memory at the end of model instructions: %q", system)
	}

	journal := h.journalBytes(thread.ID())
	mustWriteDisk(t, path, changed)
	h.host.RefreshPrompts(h.cwd)
	t.Run("enabled", func(t *testing.T) {
		content := exportMatchingInstructions(t, h, thread, journal, system)
		if bytes.Contains(content, []byte(changed)) || !bytes.Contains(content, []byte(recorded)) {
			t.Error("export included unrecorded memory or omitted recorded memory")
		}
	})
	t.Run("disabled", func(t *testing.T) {
		if err := h.host.WriteSettings(config.SettingEdit{Key: "memory.enabled", Value: false}); err != nil {
			t.Fatal(err)
		}
		content := exportMatchingInstructions(t, h, thread, journal, withoutMemory)
		if bytes.Contains(content, []byte(changed)) || bytes.Contains(content, []byte(recorded)) {
			t.Error("export included project memory after memory was disabled")
		}
	})
}

func exportMatchingInstructions(t *testing.T, h *harness, thread *Thread, journal, system string) []byte {
	t.Helper()
	status, err := thread.Status()
	if err != nil {
		t.Fatal(err)
	}
	content, head, err := thread.ExportContext(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if head != status.Head || h.journalBytes(thread.ID()) != journal {
		t.Fatalf("export at head %d did not preserve journal at head %d", head, status.Head)
	}
	var exported struct {
		System string `json:"system"`
	}
	if err = json.Unmarshal(content, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.System != system {
		t.Errorf("exported system = %q, want %q", exported.System, system)
	}
	return content
}
