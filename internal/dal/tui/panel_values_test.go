package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestNarrowPanelValues(t *testing.T) {
	t.Parallel()
	for _, size := range []tea.WindowSizeMsg{{Width: 36, Height: 11}, {Width: 40, Height: 12}, {Width: 44, Height: 13}} {
		t.Run(fmt.Sprintf("%dx%d", size.Width, size.Height), func(t *testing.T) {
			t.Parallel()
			m := reviewModel(t, size.Width, 3)
			m, _ = drive(t, m, size)
			m.openList(&listPanel{
				kind: "model", title: "Choose a model",
				items: []listItem{{id: "model", label: "long-provider/reasoning-model", active: true}},
				efforts: map[string]effortPick{
					"model": {levels: []string{"medium", "high"}, base: "medium", current: "medium"},
				},
			})
			m, _ = drive(t, m, press(tea.KeyRight, 0, ""))
			assertContains(t, dockText(m), "< high >", "Enter select", "Esc close")
		})
		t.Run(fmt.Sprintf("settings-%dx%d", size.Width, size.Height), func(t *testing.T) {
			t.Parallel()
			m := reviewModel(t, size.Width, 3)
			m, _ = drive(t, m, size)
			m.openSettings()
			m.settings.saved["sandbox.mode"] = "read-only"
			m.settings.preview["sandbox.mode"] = "workspace-write"
			m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
			assertContains(t, dockText(m), "Sandbox", "Enter save", "Esc close")
			m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
			assertContains(t, stripANSI(m.View().Content), "Sandbox", "workspace-write")
		})
	}
}

func TestPanelValuesSurviveWidthCap(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 100, 150} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			t.Parallel()
			m := newTestModel(nil, Options{})
			m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 30})
			detail := "default " + strings.Repeat("provider/model · ", 6) + "advisor last-model"
			m.list = &listPanel{kind: presetKind, items: []listItem{{label: "Basic", detail: detail}, {label: "Other", detail: "other-model"}}}
			view := dockText(m)
			assertContains(t, view, "advisor", "last-model", "Esc close")
			m.list.kind = deciderKind
			m.list.items[0] = listItem{label: "Provider", detail: "decisions:" + strings.Repeat("remote/", 14) + "final-choice"}
			view = strings.ReplaceAll(dockText(m), "\n"+panelSideRail+"  ", "")
			assertContains(t, view, m.list.items[0].detail)
			if width == 60 && strings.Contains(stripANSI(m.listPanelView().body[0]), "decisions:") {
				t.Error("narrow candidate wastes cells on decisions:")
			}
		})
	}
}

func TestPresetPageDoesNotSkipRowsBehindPreview(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 60, Height: 30})
	m.list = longList(30)
	m.list.kind = presetKind
	for i := range m.list.items {
		m.list.items[i].detail = strings.Repeat("provider/model ", 9)
	}
	visible := strings.Count(dockText(m), "item ")
	m, _ = drive(t, m, press(tea.KeyPgDown, 0, ""))
	if m.list.cursor != visible {
		t.Fatalf("page moved to %d after showing %d rows", m.list.cursor, visible)
	}
}

func TestApprovalCardPreservesPathTailAndReviewKey(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 100, 150} {
		m := shortApprovalModel(t, width, 30, commandApprovalRequest)
		start := m.approvals[0].armedAt
		m.conn.clock = func() time.Time { return start }
		cwd := "/" + strings.Repeat("workspace/", 10) + "project-tail"
		m.approvals[0].cwd = cwd
		m.approvals[0].reason = strings.Repeat("detail ", 18) + "reason-tail"
		p := m.approvalPanel()
		view := stripANSI(strings.Join(framePanel(&m.screen, p, 9), "\n"))
		assertContains(t, view, "cwd ...", "project-tail", "Ctrl+O full view", "Please wait")
		if strings.Contains(view, "accept") || strings.Contains(view, "n decline") {
			t.Fatalf("%d columns: approval advertised a disarmed choice: %q", width, view)
		}
		m = armModel(m)
		armed := stripANSI(strings.Join(framePanel(&m.screen, m.approvalPanel(), 9), "\n"))
		assertContains(t, armed, "y accept · a accept for thread", "n decline · Esc cancel · Tab steer", "Ctrl+O full view")
		if strings.Contains(stripANSI(p.title), "Waiting") {
			t.Error("approval title repeats Waiting")
		}
		assertContains(t, strings.Join(m.approvalLines(m.approvals[0], true), "\n"), cwd, "reason-tail")
	}
}

func TestKeyPromptAndSandboxNameRemainReadable(t *testing.T) {
	t.Parallel()
	const id = "cloudflare-workers-ai"
	for _, width := range []int{60, 100, 150} {
		m := openKeyEntry(t, keyProvider(id, ""))
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 30})
		assertContains(t, dockText(m), "Type the key. It is saved only when this provider", "accepts it.")
		m.openSettings()
		m.settings.preview["sandbox.on_unavailable"] = "adaptive"
		assertContains(t, strings.Join(strings.Fields(stripANSI(strings.Join(m.settingsView().body, "\n"))), " "), "Sandbox unavailable adaptive")
	}
}
