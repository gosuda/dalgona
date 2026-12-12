package orchestrate_test

import (
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	corescript "github.com/gosuda/dalgona/internal/dal/script"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

func TestOrchestrateRecoveryPreservesRecordedRecipeFailure(t *testing.T) {
	t.Parallel()
	h := newHostHarness(t)
	thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
	if err != nil {
		t.Fatal(err)
	}
	srcBlob, err := thread.PutBlob([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	turnID := "turn-recipe-fail"
	runID := "run-recipe-fail"
	if err = thread.Append(t.Context(),
		event.TurnStarted{TurnID: turnID},
		event.UserMessage{TurnID: turnID, ItemID: "msg-1", Kind: string(agent.InputPrompt), Text: "run boost", Verbatim: true},
		event.ScriptStarted{RunID: runID, SourceBlob: srcBlob, Entry: "boost", Args: jsontext.Value("null")},
		event.ScriptCompleted{RunID: runID, OK: false, Status: string(corescript.StatusFailed), Error: "orchestrate node failed"},
	); err != nil {
		t.Fatal(err)
	}
	ext := orchestrate.NewExtension(h.scripts)(thread)
	rec, ok := ext.(agent.ExternalTurnResumer)
	if !ok {
		t.Fatal("orchestrate extension does not implement ExternalTurnResumer")
	}
	matched, err := rec.MatchExternalTurn(t.Context(), turnID)
	if err != nil || !matched {
		t.Fatalf("MatchExternalTurn = (%v, %v), want (true, nil)", matched, err)
	}
	resumeErr := rec.ResumeExternalTurn(t.Context())
	if resumeErr == nil || !strings.Contains(resumeErr.Error(), "orchestrate node failed") {
		t.Fatalf("ResumeExternalTurn = %v, want recorded failure error", resumeErr)
	}
}
