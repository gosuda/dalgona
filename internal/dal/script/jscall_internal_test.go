package script

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"testing"
	"time"
)

type stubEffects struct{}

func (stubEffects) Started(start RunStart) (RunStart, *Outcome, error) { return start, nil, nil }
func (stubEffects) Lookup(string, int) (Recorded, bool)                { return Recorded{}, false }
func (stubEffects) Record(Slot, jsontext.Value) error                  { return nil }
func (stubEffects) Completed(string, Outcome) error                    { return nil }
func (stubEffects) CallTool(context.Context, Slot, string, jsontext.Value) (jsontext.Value, error) {
	return jsontext.Value(`"ok"`), nil
}

func (stubEffects) Spawn(context.Context, Slot, string, SpawnOpts) (string, error) {
	return "child", nil
}
func (stubEffects) Wait(context.Context, []string) ([]string, error) { return nil, nil }
func (stubEffects) Judge(context.Context, Slot, JudgeRequest) (jsontext.Value, error) {
	return jsontext.Value(`{}`), nil
}
func (stubEffects) Log(string, string) {}

func TestJSCellEvalBudgetStopsRunawayLoop(t *testing.T) {
	old := jsEvalBudget
	jsEvalBudget = 50 * time.Millisecond
	defer func() { jsEvalBudget = old }()
	r := newRun(stubEffects{}, "run-1", runConfig{})
	out := r.executeJS(t.Context(), jsontext.Value(`while(true){}`), nil, 1)
	if out.Status != StatusLimitExceeded || out.Error.Code != codeLimit {
		t.Fatalf("outcome = %+v; a runaway loop must stop as limit_exceeded", out)
	}
}

type interruptingFailure struct {
	error
	interrupt context.CancelCauseFunc
}

func (e interruptingFailure) Unwrap() error {
	e.interrupt(context.Canceled)
	return e.error
}

func TestRuntimeFailureRetainsOneCause(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	run := newRun(stubEffects{}, "one-cause", runConfig{})
	failure := interruptingFailure{error: errors.New("effect failed"), interrupt: cancel}
	out := run.Finish(ctx, nil, failure)
	if out.Status != StatusFailed || out.Error.Code != codeError || out.Error.Stage != stageRun || out.Error.Message != failure.Error() {
		t.Fatalf("inconsistent failure: status=%s error=%+v", out.Status, out.Error)
	}
}
