package tui

import (
	"reflect"
	"testing"
	"testing/synctest"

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

func TestReviewCommandCannotSubmitThroughHiddenPrompt(t *testing.T) {
	t.Parallel()
	for _, key := range []tea.KeyPressMsg{press(tea.KeyEnter, 0, ""), press(tea.KeyEnter, tea.ModAlt, "")} {
		t.Run(key.String(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				caller := new(fakeCaller)
				m, _ := drive(t, runningModel(caller), tea.WindowSizeMsg{Width: 80, Height: 24})
				m = typeKeys(t, m, "read")
				answer := make(chan requestAnswer, 1)
				m, _ = drive(t, m, questionRequest(answer, askVerdicts))
				m = askKeys(t, armModel(m), "review")
				if !m.View().AltScreen {
					t.Fatal("Review did not open over the pending question")
				}

				m = typeKeys(t, m, "/ex")
				m, _ = drive(t, m, press(tea.KeyHome, 0, ""))
				m, _ = drive(t, m, press(tea.KeyDelete, 0, ""))
				askScreen(t, m, "› ex")
				m, cmd := drive(t, m, key)
				commandMsgs(cmd)
				if len(caller.calls) != 0 || len(m.input.history.entries) != 0 || len(m.queue) != 0 {
					t.Fatalf("edited Review command escaped: RPCs=%v, history=%v, queue=%q", caller.calls, m.input.history.entries, queuedTexts(m.queue))
				}

				m = askKeys(t, m, "esc")
				askScreen(t, m, "Remove the old format?", "Tab answer", "› read")
				m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
				runCommand(t, m, cmd, "restored prompt could not steer the pending turn")
				assertSteerSent(t, caller, "read", "turn-1")
				assertQuestionUnsent(t, answer)
			})
		})
	}
}
