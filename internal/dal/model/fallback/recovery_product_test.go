package fallback

import (
	"testing"
	"time"
)

func TestRecoveryKeepsProductAcrossCooldownAndRetry(t *testing.T) {
	for _, product := range []string{"dal", "dalgona"} {
		failures := []CandidateFailure{{Candidate: Candidate{Provider: "openai"}}, {Candidate: Candidate{Provider: "anthropic"}}}
		want := product + " login openai or /preset"
		if got := buildExhaustedError(failures, time.Time{}, product).RecoveryCommand; got != want {
			t.Errorf("retry: got %q, want %q", got, want)
		}
		failures[1].RetryAfter = time.Minute
		want = product + " login anthropic --add or /preset"
		if got := buildExhaustedError(failures, time.Time{}, product).RecoveryCommand; got != want {
			t.Errorf("cooldown: got %q, want %q", got, want)
		}
	}
}
