package tui

import (
	"errors"
	"fmt"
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
