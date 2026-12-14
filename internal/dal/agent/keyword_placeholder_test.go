package agent

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestGeneratedSecretPlaceholderCannotActivateKeyword(t *testing.T) {
	t.Parallel()
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`token-[a-z]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Config.Keywords = map[string]config.KeywordSpec{
			"secret": {Text: "Inspect credentials", Enabled: true},
		}
	})
	thread := h.start()
	for _, tc := range []struct {
		prompt string
		want   int
	}{
		{"inspect token-abcdefgh", 0},
		{"`secret token-abcdefgh`", 0},
		{"inspect token-abcdefgh and secret", 1},
	} {
		in, err := thread.prepareInput(t.Context(), Input{Text: tc.prompt})
		if err != nil {
			t.Fatal(err)
		}
		if len(in.notices) != tc.want {
			t.Errorf("%q produced notices %v, want %d", tc.prompt, in.notices, tc.want)
		}
	}
}
