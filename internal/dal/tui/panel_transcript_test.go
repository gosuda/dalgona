package tui

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestPanelErrorsExplainRecoveryWithoutWireCodes(t *testing.T) {
	t.Parallel()
	for op, want := range map[string]string{
		"presetSet":       "Preset failed: unknown preset /login. Run /preset to list presets.",
		"presets":         "Preset list failed: offline. Run /preset again.",
		"undoFilesDryRun": "File restore preview failed: offline. Run /undo-files again.",
		"undoFilesApply":  "File restore failed: offline. Check your files before retrying /undo-files.",
		"handoff":         "Handoff failed: offline. Run /handoff again.",
		"interrupt":       "Interrupt failed: offline. Press Esc twice to try again.",
	} {
		for _, width := range []int{60, 120} {
			t.Run(fmt.Sprintf("%s/%d", op, width), func(t *testing.T) {
				m := newTestModel(nil, Options{})
				m.screen.width, m.screen.height = width, 30
				err := errors.New("rpc error -32603: offline")
				if op == "presetSet" {
					err = &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: "unknown preset /login"}
				}
				m, _ = drive(t, m, resultMsg{op: op, err: err})
				assertShown(t, m, want)
			})
		}
	}
}

func TestDeclinedEditKeepsTargetAndDecisionWithoutDiff(t *testing.T) {
	t.Parallel()
	for _, width := range []int{60, 120} {
		m := newTestModel(nil, Options{})
		m.screen.width = width
		item := rpc.Item{Type: rpc.KindFileChange, Status: rpc.StatusDeclined, Arguments: jsontext.Value(`{"path":"notes.md"}`), Output: "outside the requested scope"}
		for _, level := range []string{verbosityMedium, verbosityHigh, verbosityFull} {
			view := stripANSI(strings.Join(m.renderItem(item, level), "\n"))
			if !strings.Contains(view, "Declined notes.md: outside the requested scope") {
				t.Errorf("%d columns, %s: missing declined target or reason: %q", width, level, view)
			}
		}
		live := liveItem{Item: rpc.Item{Type: rpc.KindFileChange, Arguments: jsontext.Value(`{"input":"*** Begin Patch\n*** Update File: notes.md\n@@\n-old line\n+new line\n*** End Patch\n"}`)}}
		item.Arguments = jsontext.Value(`{"paths":["[masked].md"]}`)
		settled := live.settle(item)
		assertContains(t, stripANSI(settledText(&m, settled)), "Declined [masked].md: outside the requested scope")
		item.Arguments = nil
		settled = live.settle(item)
		text := stripANSI(settledText(&m, settled))
		assertContains(t, text, "Declined", "outside the requested scope")
		if len(settled.Arguments) != 0 || strings.Contains(text, "notes.md") || strings.Contains(text, "+new line") {
			t.Errorf("decline without targets restored preview: %q", text)
		}
	}
}
