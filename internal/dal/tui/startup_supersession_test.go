package tui

import (
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestDelayedStartupOpenCannotSupersedeExplicitResume(t *testing.T) {
	m, err := newMachineModel(localCatalog{}, Options{ThreadID: "A"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	startup := m.machineConnected(m.active, MachinePhase{Link: localLink(), Phase: "connected"})
	steps := reflect.ValueOf(startup())
	open := steps.Index(steps.Len() - 1).Interface().(tea.Cmd)
	m.active.model.resumeThread("B")
	if _, cmd := m.Update(open()); cmd != nil {
		t.Fatal("delayed startup issued another thread request after explicit resume B")
	}
}
