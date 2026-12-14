package tui

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestDraftEditsReportUnwritableCacheWithoutLosingInput(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "blocked-cache")
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	m := humaneModel(t, new(humaneCaller), t.TempDir())
	m = typeKeys(t, m, "retained")
	assertContains(t, stripANSI(m.View().Content), "retained")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 512, Height: 30})
	assertContains(t, stripANSI(m.View().Content), cache)
}

func TestDraftEraseReportsCacheLostAfterSave(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "lost-cache")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	m := humaneModel(t, new(humaneCaller), t.TempDir())
	m = typeKeys(t, m, "x")
	if err := os.Rename(cache, cache+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ = drive(t, m, press(tea.KeyBackspace, 0, ""))
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 512, Height: 30})
	assertContains(t, stripANSI(m.View().Content), cache)
}
