package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestSettingsDismissKeepsNewerSandbox(t *testing.T) {
	t.Parallel()
	caller := &settingsReadsCaller{}
	caller.values = []settingValue{{Key: "sandbox.mode", Value: "off"}}
	m := newTestModel(caller, Options{})
	startup := m.readSettings()()
	caller.values = []settingValue{{Key: "sandbox.mode", Value: "read-only"}}
	m, read := submitSlash(t, m, "/settings")
	m = runPickCommand(t, m, read)
	m, _ = drive(t, m, startup)
	m = pressKeys(t, m, press(tea.KeyEscape, 0, ""))
	if got := m.prefs["sandbox.mode"]; got != "read-only" {
		t.Fatalf("sandbox after dismissal = %q, want read-only", got)
	}
}

func TestSettingsDismissBeforeReadKeepsStartupDisplay(t *testing.T) {
	t.Parallel()
	caller := &settingsReadsCaller{}
	caller.values = []settingValue{{Key: "theme", Value: "night"}, {Key: "verbosity", Value: "high"}, {Key: "icons", Value: "off"}, {Key: "statusHide", Value: []any{"folder"}}}
	m := newTestModel(caller, Options{})
	startup := m.readSettings()()
	m, _ = submitSlash(t, m, "/settings")
	m, _ = drive(t, m, startup)
	m = pressKeys(t, m, press(tea.KeyEscape, 0, ""))
	got := m.savedSettings()
	for key, want := range map[string]string{"theme": "night", "verbosity": "high", "icons": "off", "statusHide": "folder"} {
		if got[key] != want {
			t.Errorf("%s after dismissal = %q, want %q", key, got[key], want)
		}
	}
}
