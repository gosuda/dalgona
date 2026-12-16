package tui

import (
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func startPanelSlash(t *testing.T, m model, panel string) model {
	t.Helper()
	slash := press('/', 0, "/")
	switch panel {
	case "machines":
		machines := machineModel{active: &machineSession{model: m}, panel: &machinePanel{}}
		machines.active.model.machines = machines.panel
		machines.machineKey(slash)
		return machines.active.model
	case "queue":
		m.openQueue()
	case "picker":
		m.openList(&listPanel{kind: "model"})
	case "settings":
		m.openSettings()
	case "login":
		m.login = &loginPanel{phase: loginMethods}
	case "info":
		m.openInfo(&infoPanel{kind: infoUsage})
	case "help":
		m.openHelp()
	case "review":
		m.commit("review", []string{"entry"})
		m.openReview()
	}
	m, _ = drive(t, m, slash)
	return m
}

func TestPanelCommandNeverSubmitsDraftOrDropsChips(t *testing.T) {
	t.Parallel()
	for _, panel := range []string{"machines", "queue", "picker", "settings", "login", "info", "help", "review"} {
		for _, draft := range []string{"empty", "text", "image", "both"} {
			t.Run(panel+"/"+draft, func(t *testing.T) {
				t.Parallel()
				checkPanelCommand(t, panel, draft)
			})
		}
	}
}

func checkPanelCommand(t *testing.T, panel, draft string) {
	t.Helper()
	text := ""
	if draft == "text" || draft == "both" {
		text = "unfinished"
	}
	for _, action := range []string{"exit", "abandon", "help"} {
		t.Run(action, func(t *testing.T) {
			m := imageModel(t, new(fakeCaller), "text", "image")
			m = typeKeys(t, m, text)
			if draft == "image" || draft == "both" {
				m.applyImage(imageMsg{mime: "image/png", data: "AQID", width: 1, height: 1, at: len(text)})
				if len(m.input.composer.images()) != 1 {
					t.Fatal("missing image fixture")
				}
			}
			before := m.input.composer.state()
			m = startPanelSlash(t, m, panel)
			checkPanelResult(t, m, before, action)
		})
	}
}

func checkPanelResult(t *testing.T, m model, before editorState, action string) {
	t.Helper()
	if action == "exit" {
		m = typeKeys(t, m, "exit")
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
		if !m.quitting || m.thread.turnSent {
			t.Fatalf("/exit: quitting=%t, sent prompt=%t", m.quitting, m.thread.turnSent)
		}
		return
	}
	m = typeKeys(t, m, "help")
	if m.input.composer.Value() != "/help" {
		t.Fatalf("panel command appended to draft: %q", m.input.composer.Value())
	}
	if action == "help" {
		m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
		if m.help == nil {
			t.Fatal("/help did not open help")
		}
	}
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	if !reflect.DeepEqual(m.input.composer.state(), before) {
		t.Fatalf("draft changed: text=%q, images=%d", m.input.composer.Expanded(), len(m.input.composer.images()))
	}
}
