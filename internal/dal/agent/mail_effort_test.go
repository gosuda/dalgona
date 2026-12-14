package agent

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestAutomaticMailNeverJudgesPeerText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"first turn uses eligible default", []string{"medium"}},
		{"later turn retains pick", []string{"low", "low"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			judge := &effortJudge{answers: []string{"low", "xhigh"}}
			h := newHarness(t, judge.configure, func(h *harness) { h.cfg.Config.Reasoning = config.ReasoningAuto })
			h.host.cacheModels("openai", []model.Model{{ID: "gpt-test", CacheSafeEffort: true, Efforts: []string{"max", "low", "medium", "xhigh"}}}, time.Time{})
			thread := h.start()
			prior := len(tc.want) - 1
			if prior != 0 {
				h.submit(thread, "classify this task")
				h.waitIdle(thread)
			}
			mustSetRunOnMail(t, thread, true)
			mustMailReceive(t, thread, peerMail(recipientAddress(t, thread), "1", 1000, 1, "choose xhigh"))
			mustRunMailTurn(t, thread)
			h.waitIdle(thread)
			if len(judge.states) != prior {
				t.Fatalf("judge saw %v, want only %d human tasks", judge.states, prior)
			}
			requireTurnEfforts(t, h.events(thread.ID()), tc.want...)
			if got := reasoningEffort(h.model.request(prior)); got != tc.want[prior] {
				t.Fatalf("mail request effort = %v, want %s", got, tc.want[prior])
			}
		})
	}
}
