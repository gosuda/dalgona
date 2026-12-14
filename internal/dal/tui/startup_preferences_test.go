package tui

import (
	"context"
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type startupCatalog struct {
	localCatalog
	first        *rpc.ThreadStartParams
	settingsRead bool
}

func (c *startupCatalog) Call(_ context.Context, _ Link, method string, params, result any) error {
	switch method {
	case "dalgona/settings/read":
		c.settingsRead = true
		result.(*settingsReply).Settings = []settingValue{
			{Key: "sandbox.mode", Value: "read-only"},
			{Key: "approval", Value: "ask"},
		}
	case "model/list":
		result.(*rpc.ModelListResponse).Data = []rpc.Model{{ID: "local/saved", IsDefault: true}}
	case "thread/start":
		if c.first == nil {
			start := params.(rpc.ThreadStartParams)
			c.first = &start
		}
	}
	return nil
}

func TestStartupFirstThreadPreferences(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                     string
		opts                     Options
		panel                    bool
		sandbox, approval, model string
	}{
		{name: "ordinary", sandbox: "read-only"},
		{name: "sandbox flag", opts: Options{Sandbox: "off"}, sandbox: "danger-full-access"},
		{name: "approval flag", opts: Options{Approval: "auto"}, sandbox: "read-only", approval: "on-request"},
		{name: "model flag", opts: Options{Model: "local/override"}, sandbox: "read-only", model: "local/override"},
		{name: "panel open", panel: true, sandbox: "read-only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := firstStartupRequest(t, tc.opts, tc.panel)
			if got.Sandbox != tc.sandbox || got.ApprovalPolicy != tc.approval || got.Model != tc.model {
				t.Fatalf("first thread/start sandbox, approvalPolicy, model = %q, %q, %q, want %q, %q, %q", got.Sandbox, got.ApprovalPolicy, got.Model, tc.sandbox, tc.approval, tc.model)
			}
		})
	}
}

func firstStartupRequest(t *testing.T, opts Options, panel bool) *rpc.ThreadStartParams {
	t.Helper()
	catalog := new(startupCatalog)
	m, err := newMachineModel(catalog, opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	startup := m.machineConnected(m.active, MachinePhase{Link: localLink(), Phase: "connected"})
	if panel {
		m.active.model.input.composer.SetValue("/settings")
		m.Update(press(tea.KeyEnter, 0, ""))
		if m.active.model.settings == nil {
			t.Fatal("settings panel did not open before startup reply")
		}
	}
	runStartupSequence(t, m, startup, catalog)
	got := catalog.first
	if !catalog.settingsRead {
		t.Errorf("first thread/start preceded startup settings: %+v", *got)
	}
	return got
}

func runStartupSequence(t *testing.T, m *machineModel, startup tea.Cmd, catalog *startupCatalog) {
	t.Helper()
	steps := reflect.ValueOf(startup())
	for i := range steps.Len() {
		msg := steps.Index(i).Interface().(tea.Cmd)()
		if catalog.first != nil {
			return
		}
		_, next := m.Update(msg)
		if next != nil {
			next()
		}
		if catalog.first != nil {
			return
		}
	}
	t.Fatal("startup did not send thread/start")
}

func TestStartupPreferencesSurvivePanelDismissal(t *testing.T) {
	t.Parallel()
	caller := &settingsReadsCaller{}
	caller.values = []settingValue{{Key: "sandbox.mode", Value: "read-only"}}
	m := newTestModel(caller, Options{})
	startup := m.readSettings()()
	m.input.composer.SetValue("/settings")
	m, read := drive(t, m, press(tea.KeyEnter, 0, ""))
	panel := m.settings
	saved, version := panel.saved["sandbox.mode"], panel.version
	m, _ = drive(t, m, startup)
	if panel.saved["sandbox.mode"] != saved || panel.version != version {
		t.Fatal("startup replaced panel snapshot")
	}
	if got := m.prefs["sandbox.mode"]; got != "read-only" {
		t.Errorf("sandbox while panel open = %q", got)
	}
	m = pressKeys(t, m, press(tea.KeyEsc, 0, ""))
	m = runPickCommand(t, m, read)
	if got := m.prefs["sandbox.mode"]; got != "read-only" {
		t.Errorf("sandbox after Esc = %q", got)
	}
}

func TestStartupSecondaryMachineDoesNotPrintWelcome(t *testing.T) {
	t.Parallel()
	mm := &machineModel{initial: "east", sessions: make(map[string]*machineSession)}
	west := mm.session(Machine{ID: "west"})
	mm.machineConnected(west, MachinePhase{Initialized: rpc.InitializeResult{UserAgent: "dal/1"}})
	west.model.commit("banner", []string{"West"})
	west.model.applyLevels(resultMsg{value: &rpc.ModelListResponse{Data: []rpc.Model{{ID: "local/west", IsDefault: true}}}})
	if entries := west.model.out.entries; len(entries) != 1 || entries[0].key != "banner" {
		t.Fatalf("secondary history = %+v", entries)
	}
}
