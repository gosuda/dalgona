package tui

import (
	"strings"
	"testing"
)

func TestApprovalCardPreservesPathTailAndReviewKey(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 100, 150} {
		m := shortApprovalModel(t, width, 30, commandApprovalRequest)
		cwd := "/" + strings.Repeat("workspace/", 10) + "project-tail"
		m.approvals[0].cwd = cwd
		m.approvals[0].reason = strings.Repeat("detail ", 18) + "reason-tail"
		p := m.approvalPanel()
		view := stripANSI(strings.Join(framePanel(&m.screen, p, 9), "\n"))
		assertContains(t, view, "project-tail", "Ctrl+O full view", "a accept for thread", "n decline · Esc cancel · Tab steer")
		if strings.Contains(stripANSI(p.title), "Waiting") {
			t.Error("approval title repeats Waiting")
		}
		assertContains(t, strings.Join(m.approvalLines(m.approvals[0], true), "\n"), cwd, "reason-tail")
	}
}
