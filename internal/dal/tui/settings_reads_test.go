package tui

import (
	"context"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type settingsReadsCaller struct {
	versionedSettingsCaller
}

func (f *settingsReadsCaller) Call(ctx context.Context, method string, params, result any) error {
	if startup, ok := result.(*settingsReply); ok {
		startup.Settings = f.values
		return nil
	}
	return f.versionedSettingsCaller.Call(ctx, method, params, result)
}

func TestSettingsReconnectRetriesInterruptedReadWithDraft(t *testing.T) {
	t.Parallel()
	caller := &settingsReadsCaller{}
	caller.version, caller.values = "fresh", []settingValue{{Key: "approval", Value: "ask"}}
	m := newTestModel(caller, Options{})
	m.conn.link.Generation = 1
	m.input.composer.SetValue("/settings")
	m, interrupted := drive(t, m, press(tea.KeyEnter, 0, ""))
	if interrupted == nil || m.settings == nil {
		t.Fatal("missing opening read")
	}
	m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
	m.conn.client, m.conn.link.Generation = nil, 0
	m.expireMachineLink()
	m.conn.client, m.conn.link.Generation = caller, 2
	read := m.readSettings()
	m = runPickCommand(t, m, read)
	m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, save)
	if caller.version != "fresh+" || m.prefs["approval"] != "yolo" || m.settings != nil {
		t.Fatalf("reconnected draft not saved: version %q, approval %q", caller.version, m.prefs["approval"])
	}
}

func TestSettingsLateStartupCannotErasePanelEdit(t *testing.T) {
	t.Parallel()
	caller := &settingsReadsCaller{}
	caller.version, caller.values = "old", []settingValue{{Key: "approval", Value: "auto"}}
	m := newTestModel(caller, Options{})
	late := m.readSettings()()
	caller.version, caller.values = "new", []settingValue{{Key: "approval", Value: "ask"}}
	m.input.composer.SetValue("/settings")
	m, read := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, read)
	m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
	m, _ = drive(t, m, late)
	if got := m.prefs["approval"]; got != "ask" {
		t.Fatalf("late startup replaced the saved approval before save: got %q, want ask", got)
	}
	m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, save)
	if caller.version != "new+" || m.prefs["approval"] != "auto" || m.settings != nil {
		t.Fatalf("late startup erased edit: version %q, approval %q", caller.version, m.prefs["approval"])
	}
}
