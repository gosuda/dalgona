package llmstub

import (
	"slices"
	"testing"
)

func TestLiveSessionDriftNamesMissingAndUnrowedTurns(t *testing.T) {
	t.Parallel()
	script := mustParse(t, `{`+modelsJSON+`,"turns":[`+
		`{"id":"t-ok","when":{"user":"ok prompt"},"steps":[{"finish":"stop"}]},`+
		`{"id":"t-orphan","when":{"user":"orphan prompt"},"steps":[{"finish":"stop"}]},`+
		`{"id":"t-exact","when":{"user_exact":"exact prompt"},"steps":[{"finish":"stop"}]}]}`)
	missing, orphans := SessionDrift(script, "|T01|row|`ok prompt` (t-ok), then t-gone|")
	if !slices.Equal(missing, []string{"t-gone"}) || !slices.Equal(orphans, []string{"t-orphan", "t-exact"}) {
		t.Fatalf("missing = %v, orphans = %v, want [t-gone] and [t-orphan t-exact]", missing, orphans)
	}
	missing, orphans = SessionDrift(script, "|T01|row|`ok prompt` (t-ok), then `orphan prompt`, then `exact prompt`|")
	if len(missing) != 0 || len(orphans) != 0 {
		t.Fatalf("a consistent table gave missing = %v, orphans = %v", missing, orphans)
	}
}
