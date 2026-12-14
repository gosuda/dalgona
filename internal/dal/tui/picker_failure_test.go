package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestDeciderSaveAcrossPanelVisits(t *testing.T) {
	t.Parallel()
	for _, order := range []string{"save close open load", "close save open load", "close open save load", "close open load save"} {
		for _, outcome := range []string{"success", "failure"} {
			t.Run(order+"/"+outcome, func(t *testing.T) {
				t.Parallel()
				exerciseDeciderVisit(t, order, outcome)
			})
		}
	}
}

func exerciseDeciderVisit(t *testing.T, order, outcome string) {
	t.Helper()
	caller := newDeciderCaller()
	if outcome == "failure" {
		caller.setErr = errors.New("write denied")
	}
	m, _ := openDeciderPanel(t, caller)
	m, save := pickDecider(t, m, 3)
	var load tea.Cmd
	for event := range strings.FieldsSeq(order) {
		switch event {
		case "close":
			m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
		case "open":
			next, open := submitSlash(t, m, "/preset")
			m, load = drive(t, next, open())
		case "load":
			m, _ = drive(t, m, load())
		case "save":
			m, _ = drive(t, m, save())
			checkSaveNotice(t, m, outcome)
		}
	}
	want := "Automatic · TypeSafe"
	if caller.list.Selected == smolSpec {
		want = "Smol model"
	}
	assertContains(t, dockText(m), want)
}

func checkSaveNotice(t *testing.T, m model, outcome string) {
	t.Helper()
	view := stripANSI(m.View().Content)
	if outcome == "success" {
		if strings.Contains(view, "Could not save") {
			t.Fatalf("successful save reported failure: %s", view)
		}
		return
	}
	if strings.Count(view, "write denied") != 1 || !strings.Contains(view, "/preset") {
		t.Errorf("want one visible save failure with /preset recovery: %s", view)
	}
}

func TestMentionRoleFailureKeepsCatalogAndRejectsStaleErrors(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &humaneCaller{})
	m.thread.id = "thread-1"
	m, _ = typeCommand(t, m, "@m:")
	msg := resultMsg{op: "mentionRoles", text: m.thread.id, seq: m.input.popup.roleSeq, err: errors.New("rpc error -12: lookup failed")}
	stale := msg
	stale.text = "old-thread"
	m, _ = drive(t, m, stale)
	stale = msg
	stale.seq++
	m, _ = drive(t, m, stale)
	if strings.Contains(m.notice, "lookup failed") {
		t.Fatal("stale lookup replaced notice")
	}
	other := mentionModel(t, &humaneCaller{})
	other.thread.id = m.thread.id
	other, _ = typeCommand(t, other, "@m:")
	other, _ = drive(t, other, press(tea.KeyBackspace, 0, ""))
	other, _ = drive(t, other, msg)
	if strings.Contains(other.notice, "lookup failed") {
		t.Fatal("role error shown after leaving model completion")
	}
	m, _ = drive(t, m, msg)
	assertContains(t, stripANSI(m.View().Content), "lookup failed", "@m:", "openai/gpt-5")
	assertContains(t, m.notice, "Reopen @m:")
}
