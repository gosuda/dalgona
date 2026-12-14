package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestMachinesExitNeverSubmitsDraft(t *testing.T) {
	t.Parallel()
	m := imageModel(t, new(fakeCaller), "text", "image")
	m = typeKeys(t, m, "unfinished")
	machines := machineModel{active: &machineSession{model: m}, panel: &machinePanel{}}
	machines.active.model.machines = machines.panel
	machines.machineKey(press('/', 0, "/"))
	m = typeKeys(t, machines.active.model, "exit")
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if !m.quitting || m.thread.turnSent {
		t.Fatalf("/exit: quitting=%t, sent prompt=%t", m.quitting, m.thread.turnSent)
	}
}
