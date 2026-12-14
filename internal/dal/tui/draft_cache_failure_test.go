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

func TestEditorImportKeepsDraftSaveFailureVisible(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "blocked-cache")
	if err := os.WriteFile(cache, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("HOME", cache)
	path := filepath.Join(t.TempDir(), "edited")
	if err := os.WriteFile(path, []byte("edited prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := humaneModel(t, new(humaneCaller), t.TempDir())
	m = typeKeys(t, m, "edited prompt")
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 512, Height: 30})
	m, _ = drive(t, m, externalEditorMsg{path: path})
	view := stripANSI(m.View().Content)
	assertContains(t, view, "edited prompt")
	assertContains(t, view, cache)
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
	for _, key := range []tea.KeyPressMsg{press(tea.KeyBackspace, 0, ""), press('c', tea.ModCtrl, "")} {
		cleared, _ := drive(t, m, key)
		cleared, _ = drive(t, cleared, tea.WindowSizeMsg{Width: 512, Height: 30})
		if key.Code == 'c' {
			assertContains(t, stripANSI(cleared.View().Content), "Ctrl+C again to exit")
			cleared, _ = drive(t, cleared, hintExpiredMsg{id: cleared.hint.id})
		}
		assertContains(t, stripANSI(cleared.View().Content), cache)
	}
}
