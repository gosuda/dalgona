package auth_test

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func TestParseWorkersAIKeyRejectsNonCanonicalAccountWithoutReturningEitherPart(t *testing.T) {
	account := strings.Repeat("af09", 8)
	const token = "one:two:three"
	id, value, err := auth.ParseWorkersAIKey(account + ":" + token)
	if err != nil || id != account || value != token {
		t.Fatal("32 hexadecimal digits and a colon-bearing token did not round trip")
	}
	for i, invalid := range []string{account[:31], account + "0", strings.ToUpper(account), account[:31] + "g"} {
		id, value, err := auth.ParseWorkersAIKey(invalid + ":" + token)
		if err == nil || id != "" || value != "" || strings.Contains(err.Error(), token) {
			t.Errorf("invalid account case %d did not reject both parts privately", i)
		}
	}
}

func TestUnmaskStrictRejectsMissingWorkersPartsAfterMalformedPrefix(t *testing.T) {
	store := loadStore(t, t.TempDir())
	const prefix = "{{secret:auth:bad:part}} "
	if auth.ContainsSecretPlaceholder(prefix) {
		t.Fatal("non-credential part recognized as a placeholder")
	}
	for _, suffix := range []string{"account", "token", "1:account", "1:token"} {
		placeholder := "{{secret:auth:cloudflare-workers-ai:" + suffix + "}}"
		input := prefix + placeholder
		if !auth.ContainsSecretPlaceholder(input) {
			t.Errorf("missed %s after malformed prefix", placeholder)
		}
		got, err := store.UnmaskStrict(input)
		if err == nil || got != "" || !strings.Contains(err.Error(), placeholder) {
			t.Errorf("missing %s did not stop restoration with its own diagnostic: %q, %v", placeholder, got, err)
		}
	}
}
