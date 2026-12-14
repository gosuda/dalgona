package keywords_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/keywords"
)

func TestMatchHidesOnlyClosedSecretWithoutSwallowingFollowingProse(t *testing.T) {
	table := []keywords.Keyword{{Word: "token", Enabled: true}, {Word: "next", Enabled: true}}
	for _, braces := range []int{1, 2, 3} {
		prefix := "é {{secret:auth:cloudflare-workers-ai:1:token" + strings.Repeat("}", braces) + " "
		prompt := prefix + "next"
		got := keywords.Match(prompt, table, nil)
		if braces == 1 {
			if !reflect.DeepEqual(got, table) {
				t.Fatalf("incomplete placeholder swallowed literal prose: %v", got)
			}
			continue
		}
		spans := keywords.Spans(prompt, table)
		if !reflect.DeepEqual(got, table[1:]) || len(spans) != 1 || spans[0].Start != len(prefix) || spans[0].End != len(prompt) {
			t.Errorf("%d closing braces: expected only following prose at byte %d, got %v and %v", braces, len(prefix), got, spans)
		}
	}
}
