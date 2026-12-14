package agent

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

func TestConflictingMasksDeclineBeforeDecide(t *testing.T) {
	for _, tc := range []struct {
		name  string
		whole string
		call  gateCall
	}{
		{"command", `echo token-abcdefgh && pwd`, gateCall{class: tool.ClassExec, command: "echo token-abcdefgh && pwd"}},
		{"remote", `"note":"token-abcdefgh"`, gateCall{class: tool.ClassRemote, args: jsontext.Value(`{"note":"token-abcdefgh"}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := auth.NewWithPatterns(t.TempDir(), []string{tc.whole, `token-[a-z]{8}`})
			if err != nil {
				t.Fatal(err)
			}
			counter := &countingDecider{}
			h := newHarness(t, func(h *harness) {
				h.cfg.Auth = store
				h.cfg.Decider = counter
			})
			w := worker{t: h.start()}
			tc.call.call.Name = tc.name
			v := w.gateAutomated(t.Context(), tc.call)
			if err := store.MaskError(); err != nil {
				t.Fatal(err)
			}
			if calls := counter.calls.Load(); calls != 0 || v.allow || v.decision != "decline" {
				t.Errorf("conflicting masks: calls=%d decision=%q allow=%t", calls, v.decision, v.allow)
			}
		})
	}
}
