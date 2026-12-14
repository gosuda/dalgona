package tui

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSettingsBatchUsesOnlyTheVersionFromTheOpeningRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, snapshot, version, wantApproval string }{
		{"versioned", `{"settings":[{"key":"approval","value":"ask"}],"version":"first"}`, "first", "auto"},
		{"unversioned", `{"settings":[{"key":"approval","value":"ask"}]}`, "", "yolo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clientEnd, hostEnd := net.Pipe()
			client := rpc.NewConn(t.Context(), clientEnd, nil)
			host := rpc.NewConn(t.Context(), hostEnd, func(_ context.Context, method string, params jsontext.Value) (jsontext.Value, error) {
				switch method {
				case "dalgona/settings/read":
					return jsontext.Value(tc.snapshot), nil
				case "config/batchWrite":
					return jsontext.Value(`{"status":"ok","version":"second"}`), checkSettingsVersion(params, tc.version)
				default:
					return nil, fmt.Errorf("unexpected request %q", method)
				}
			})
			t.Cleanup(func() { closeConns(t, client, host) })
			m := openSettingsPanel(t, newTestModel(client, Options{}), "auto")
			m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
			m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
			if tc.version == "" {
				m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
				m = runPickCommand(t, m, cmd)
				m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
			}
			m = runPickCommand(t, m, cmd)
			if m.settings != nil || m.prefs["approval"] != tc.wantApproval {
				t.Fatalf("opening read or versioned write failed: approval %q, live %q", m.prefs["approval"], m.liveText())
			}
		})
	}
}

func checkSettingsVersion(params jsontext.Value, want string) error {
	var got string
	var found bool
	err := rpc.ReadMembers(jsontext.NewDecoder(bytes.NewReader(params)), func(name string, d *jsontext.Decoder) error {
		if name != "expectedVersion" {
			return d.SkipValue()
		}
		found = true
		var err error
		got, err = rpc.ReadString(d)
		return err
	})
	if err != nil {
		return err
	}
	if found != (want != "") || got != want {
		return fmt.Errorf("expectedVersion in %s does not match snapshot version %q", params, want)
	}
	return nil
}

type versionedSettingsCaller struct {
	fakeCaller
	version  string
	values   []settingValue
	readErr  error
	writeErr error
}

func (f *versionedSettingsCaller) Call(ctx context.Context, method string, params, result any) error {
	switch method {
	case "dalgona/settings/read":
		out := result.(*panelSettingsReply)
		out.Settings, out.Version = f.values, f.version
		return f.readErr
	case "config/batchWrite":
		f.calls = append(f.calls, callRecord{method: method, params: params})
		if params.(settingsBatch).ExpectedVersion != f.version {
			return fmt.Errorf("write: %w", &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: "stale revision"})
		}
		if f.writeErr != nil {
			return f.writeErr
		}
		f.version += "+"
		result.(*rpc.ConfigWriteResponse).Version = f.version
		return nil
	default:
		return f.fakeCaller.Call(ctx, method, params, result)
	}
}

func TestSettingsLateReadCannotReplaceReopenedPanel(t *testing.T) {
	t.Parallel()
	caller := &versionedSettingsCaller{version: "new", values: []settingValue{{Key: "approval", Value: "ask"}}}
	m := newTestModel(caller, Options{})
	m.input.composer.SetValue("/settings")
	m, late := drive(t, m, press(tea.KeyEnter, 0, ""))
	if late == nil || m.settings == nil {
		t.Fatal("opening settings did not start a read")
	}
	m = pressKeys(t, m, press(tea.KeyEscape, 0, ""))
	m = openSettingsPanel(t, m, "auto")
	caller.version = "old"
	caller.values = []settingValue{{Key: "approval", Value: "yolo"}}
	m = runPickCommand(t, m, late)
	caller.version = "new"
	m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings != nil || m.prefs["approval"] != "auto" || caller.version != "new+" {
		t.Fatalf("late read replaced reopened panel: approval %q, version %q, live %q", m.prefs["approval"], caller.version, m.liveText())
	}
}

func TestSettingsConflictReloadsOnlyUntouchedFieldsAndRequiresReview(t *testing.T) {
	t.Parallel()
	caller := &versionedSettingsCaller{version: "first", values: []settingValue{{Key: sandboxRootsKey, Value: []string{"/work"}}}}
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
	m = focusSettingRow(t, m, sandboxRootsKey)
	m, _ = drive(t, m, tea.PasteMsg{Content: "/mine"})
	caller.version = "second"
	caller.values = []settingValue{
		{Key: sandboxRootsKey, Value: []string{"/theirs"}},
		{Key: "theme", Value: "night"},
	}
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings == nil || m.screen.themeSetting != "night" || saveCalls(&caller.fakeCaller) != 1 {
		t.Fatalf("conflict must refresh untouched fields and wait for confirmation, theme %q, calls %#v", m.screen.themeSetting, caller.calls)
	}
	if got := stripANSI(m.liveText()); got != "Settings changed elsewhere. Review your edits and save again." {
		t.Fatalf("unexpected conflict guidance: %q", got)
	}
	assertContains(t, dockText(m), "/work/mine")
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	want := []settingEdit{{KeyPath: sandboxRootsKey, Value: []string{"/work/mine"}, MergeStrategy: "replace"}}
	if m.settings != nil || saveCalls(&caller.fakeCaller) != 2 || caller.version != "second+" {
		t.Fatalf("reviewed save failed at refreshed version: %#v", caller.calls)
	}
	if got := caller.calls[len(caller.calls)-1].params.(settingsBatch); !reflect.DeepEqual(got.Edits, want) {
		t.Fatalf("reviewed save = %#v, want only the local edit %#v", got, want)
	}
}

func TestSettingsSaveKeepsChangesMadeAfterEnter(t *testing.T) {
	t.Parallel()
	caller := &versionedSettingsCaller{version: "first"}
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
	m = focusSettingRow(t, m, "theme")
	m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = pressKeys(t, m, press(tea.KeyLeft, 0, ""), press(tea.KeyDown, 0, ""), press(tea.KeyRight, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings == nil || m.screen.themeSetting != "auto" || m.screen.iconsSetting != "unicode" {
		t.Fatalf("earlier save discarded newer preview: theme %q icons %q", m.screen.themeSetting, m.screen.iconsSetting)
	}
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	want := []settingEdit{
		{KeyPath: "theme", Value: "auto-soft", MergeStrategy: "replace"},
		{KeyPath: "theme", Value: "auto", MergeStrategy: "replace"},
		{KeyPath: "icons", Value: "unicode", MergeStrategy: "replace"},
	}
	if got := batchEdits(&caller.fakeCaller); !reflect.DeepEqual(got, want) || m.settings != nil || caller.version != "first++" {
		t.Fatalf("edits across saves = %#v, version %q, want %#v at first++", got, caller.version, want)
	}
}

func TestSettingsLateSaveRebasesReopenedPanelWithoutClosingIt(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "ask")
	m = focusSettingRow(t, m, sandboxRootsKey)
	m, _ = drive(t, m, tea.PasteMsg{Content: "/work"})
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = pressKeys(t, m, press(tea.KeyEscape, 0, ""))
	m = openSettingsPanel(t, m, "auto")
	m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings == nil || m.prefs["approval"] != "auto" {
		t.Fatalf("late save closed a different panel or reset unrelated preferences: %#v", m.prefs)
	}
	assertContains(t, dockText(m), "/work", "yolo")
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	runPickCommand(t, m, cmd)
	want := []settingEdit{
		{KeyPath: sandboxRootsKey, Value: []string{"/work"}, MergeStrategy: "replace"},
		{KeyPath: "approval", Value: "yolo", MergeStrategy: "replace"},
	}
	if got := batchEdits(caller); !reflect.DeepEqual(got, want) {
		t.Fatalf("reopened panel submitted stale values: %#v, want %#v", got, want)
	}
}

func TestSettingsValidationErrorKeepsDraftForCorrection(t *testing.T) {
	t.Parallel()
	caller := &versionedSettingsCaller{version: "first", writeErr: &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: "invalid root"}}
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
	m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
	m = focusSettingRow(t, m, sandboxRootsKey)
	m, _ = drive(t, m, tea.PasteMsg{Content: "bad"})
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings == nil || m.prefs["approval"] != "auto" || strings.Contains(m.liveText(), "try again") {
		t.Fatalf("rejected edits were applied or suggested for unchanged retry: %#v, %q", m.prefs, m.liveText())
	}
	assertContains(t, stripANSI(m.liveText()), "invalid root", "check your edits")
	assertContains(t, dockText(m), "bad")
	caller.writeErr = nil
	m = pressKeys(t, m, press('u', tea.ModCtrl, ""))
	m, _ = drive(t, m, tea.PasteMsg{Content: "/valid"})
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings != nil || m.prefs["approval"] != "yolo" || m.prefs[sandboxRootsKey] != "/valid" {
		t.Fatalf("corrected batch lost changes: %#v", m.prefs)
	}
}

func TestSettingsReadFailureNeverWritesAnUnversionedBatch(t *testing.T) {
	t.Parallel()
	caller := &versionedSettingsCaller{readErr: errors.New("offline")}
	m := openSettingsPanel(t, newTestModel(caller, Options{}), "auto")
	m = pressKeys(t, m, press(tea.KeyRight, 0, ""))
	assertContains(t, stripANSI(m.liveText()), "offline")
	caller.readErr = nil
	caller.version = "reconnected"
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings == nil || saveCalls(&caller.fakeCaller) != 0 {
		t.Fatalf("retrying a failed read wrote settings without review: %#v", caller.calls)
	}
	m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, cmd)
	if m.settings != nil || caller.version != "reconnected+" || m.prefs["approval"] != "yolo" {
		t.Fatalf("read retry lost the draft or saved against the wrong revision: %#v", caller.calls)
	}
}
