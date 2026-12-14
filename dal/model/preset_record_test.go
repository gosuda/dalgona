package model

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestPresetsMatchDatedSelectionRecord(t *testing.T) {
	record, err := os.ReadFile("../../docs/dal/decisions/model-presets.md")
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool)
	for line := range strings.Lines(string(record)) {
		cells := strings.Split(strings.TrimSpace(line), "|")
		if len(cells) != 6 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`") {
			continue
		}
		provider := strings.Trim(cells[1], " `")
		preset, ok := Presets[provider]
		if !ok || seen[provider] {
			t.Fatalf("unexpected or duplicate provider %q", provider)
		}
		seen[provider] = true
		checkPresetCitation(t, provider, preset.Default, cells[2])
		checkPresetCitation(t, provider, preset.Smol, cells[3])
		checkPresetCitation(t, provider, preset.Slow, cells[4])
	}
	for provider := range Presets {
		if !seen[provider] {
			t.Errorf("missing selection record for %s", provider)
		}
	}
}

func checkPresetCitation(t *testing.T, provider, id, cell string) {
	t.Helper()
	fields := strings.Fields(cell)
	if len(fields) < 3 || strings.Trim(fields[0], "`") != id {
		t.Errorf("%s/%s needs a matching model, source and date, got %q", provider, id, cell)
		return
	}
	if _, err := time.Parse(time.DateOnly, fields[len(fields)-1]); err != nil {
		t.Errorf("%s/%s source date: %v", provider, id, err)
	}
}
