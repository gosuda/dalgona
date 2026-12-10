package ratchet

import (
	"fmt"
	"testing"
)

func mk(train, test string) pair {
	return pair{Train: delta{Verdict: train}, Test: delta{Verdict: test}}
}

func TestDecideRound(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		guard  pair
		target pair
		want   string
		reason string
	}{
		{"train guard regressed", mk("flat", "down"), mk("up", "up"), "revert", "guardrail regressed vs baseline: latency_s"},
		{"test guard regressed", mk("down", "flat"), mk("up", "up"), "revert", "guardrail regressed vs baseline: latency_s"},
		{"target train regressed", mk("flat", "flat"), mk("down", "up"), "revert", "score regressed vs baseline"},
		{"target test regressed", mk("flat", "flat"), mk("flat", "down"), "revert", "score regressed vs baseline"},
		{"improved on both", mk("flat", "flat"), mk("up", "up"), "keep", "score improved on train and test vs baseline"},
		{"overfit", mk("flat", "flat"), mk("up", "flat"), "revert", "overfit suspect: train improved but test is flat vs baseline"},
		{"test alone rerun", mk("flat", "flat"), mk("flat", "up"), "rerun", "test improved but train did not; add reps to v1 and baseline, then gate v1 again"},
		{"no change", mk("flat", "flat"), mk("flat", "flat"), "revert", "no change outside noise vs baseline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			guards := []guard{{Metric: "latency_s", pair: tc.guard}}
			got, reason := decideRound(roundInput{Target: "score", Pair: tc.target, Guards: guards, Ref: "baseline", Variant: "v1", Reruns: 0})
			if got != tc.want || reason != tc.reason {
				t.Fatalf("decideRound = %q %q, want %q %q", got, reason, tc.want, tc.reason)
			}
		})
	}
}

func TestRerunLimitAllowsKeepAtCap(t *testing.T) {
	t.Parallel()
	guards := []guard{{Metric: "latency_s", pair: mk("flat", "flat")}}
	got, reason := decideRound(roundInput{Target: "score", Pair: mk("up", "up"), Guards: guards, Ref: "baseline", Variant: "v1", Reruns: 2})
	if want := "score improved on train and test vs baseline"; got != "keep" || reason != want {
		t.Fatalf("decideRound = %q %q, want %q %q", got, reason, "keep", want)
	}
}

func TestDecideRoundNamesRegressedGuardsInHoldOrder(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		guards []guard
		target pair
		want   string
		reason string
	}{
		{"both guards down in hold order", []guard{{Metric: "b", pair: mk("down", "flat")}, {Metric: "a", pair: mk("flat", "down")}}, mk("up", "up"), "revert", "guardrail regressed vs baseline: b, a"},
		{"guardrail beats a regressed target", []guard{{Metric: "a", pair: mk("down", "flat")}}, mk("down", "up"), "revert", "guardrail regressed vs baseline: a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, reason := decideRound(roundInput{Target: "score", Pair: tc.target, Guards: tc.guards, Ref: "baseline", Variant: "v1"})
			if got != tc.want || reason != tc.reason {
				t.Fatalf("decideRound = %q %q, want %q %q", got, reason, tc.want, tc.reason)
			}
		})
	}
}

func TestPlateauAfterReverts(t *testing.T) {
	t.Parallel()
	s := &state{Stop: stopRule{Plateau: 3, Rounds: 10}}
	decisions := []string{"baseline", "revert", "revert", "keep", "revert", "rerun", "revert", "revert"}
	wantFlat := []int{0, 1, 2, 0, 1, 1, 2, 3}
	for i, decision := range decisions {
		variant := fmt.Sprintf("v%d", i)
		if i == 0 {
			variant = "baseline"
		}
		s.commitRound(round{Round: i, Variant: variant, Decision: decision})
		if s.FlatRounds != wantFlat[i] {
			t.Fatalf("after %d decisions FlatRounds = %d, want %d", i+1, s.FlatRounds, wantFlat[i])
		}
		done, reason := s.done()
		if i < 7 && done {
			t.Fatalf("done after %d decisions with reason %q", i+1, reason)
		}
		if i == 7 && (!done || reason != "plateau after 3 reverts") {
			t.Fatalf("done = %v %q, want true plateau after 3 reverts", done, reason)
		}
	}
}

func TestRoundCeilingReplacesRerun(t *testing.T) {
	t.Parallel()
	steps := []round{
		{Variant: "baseline", Decision: "baseline"},
		{Variant: "v1", Decision: "revert"},
		{Variant: "v2", Decision: "rerun"},
		{Variant: "v2", Decision: "keep"},
	}
	t.Run("stops at ceiling after rerun settles", func(t *testing.T) {
		testRoundCeilingStopsAfterRerun(t, steps)
	})
	t.Run("replacing rerun does not double-count against ceiling", func(t *testing.T) {
		testRoundCeilingDoesNotDoubleCount(t, steps)
	})
}

func testRoundCeilingStopsAfterRerun(t *testing.T, steps []round) {
	t.Parallel()
	s := &state{Stop: stopRule{Plateau: 3, Rounds: 2}}
	wantDone := []bool{false, false, false, true}
	for i, step := range steps {
		step.Round = i
		s.commitRound(step)
		done, reason := s.done()
		if done != wantDone[i] {
			t.Fatalf("step %d done = %v (%q), want %v", i, done, reason, wantDone[i])
		}
		if done && reason != "round ceiling 2 reached" {
			t.Fatalf("reason = %q, want round ceiling 2 reached", reason)
		}
	}
}

func testRoundCeilingDoesNotDoubleCount(t *testing.T, steps []round) {
	t.Parallel()
	s := &state{Stop: stopRule{Plateau: 3, Rounds: 3}}
	for i, step := range steps {
		step.Round = i
		s.commitRound(step)
	}
	if done, reason := s.done(); done {
		t.Fatalf("done = true (%q), want false with 2 gated rounds under ceiling 3", reason)
	}
	if got := s.gatedRounds(); got != 2 {
		t.Fatalf("gatedRounds = %d, want 2", got)
	}
}
