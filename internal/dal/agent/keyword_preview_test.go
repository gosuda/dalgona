package agent

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/keywords"
)

func TestKeywordPreviewIgnoresSecretPlaceholderWithoutShiftingOffsets(t *testing.T) {
	t.Parallel()
	h := Host{keywords: []keywords.Keyword{{Word: "secret", Enabled: true}}}
	const prefix = "봄 {{secret:abc123}} "
	const prompt = prefix + "secret"
	got := h.KeywordMatches("", prompt, InputPrompt)
	if len(got) != 1 || got[0].Start != len(prefix) || got[0].End != len(prompt) {
		t.Fatalf("preview spans = %+v, want only the final secret at byte %d", got, len(prefix))
	}
}
