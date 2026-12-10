package scripthost_test

import (
	json "encoding/json/v2"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/scripthost"
)

func TestBuiltinRecipesCatalogAndSources(t *testing.T) {
	t.Parallel()
	catalog := scripthost.BuiltinRecipes()
	if len(catalog) != 3 {
		t.Fatalf("catalog len = %d, want 3", len(catalog))
	}
	for _, name := range []string{"boost", "teamwork", "swarm"} {
		src, err := scripthost.RecipeSource(name)
		if err != nil || len(src) == 0 {
			t.Fatalf("RecipeSource(%q) = (%d bytes, %v)", name, len(src), err)
		}
	}
	if _, err := scripthost.RecipeSource("nonexistent"); err == nil {
		t.Fatal("unknown recipe accepted")
	}
}

func TestStandaloneDalEmbeddedRecipesRunEndToEnd(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		data map[string]any
		want string
	}{
		{"boost", map[string]any{"goal": "ship feature", "slices": []string{"api", "tests"}}, `"recipe":"boost"`},
		{"teamwork", map[string]any{"goal": "refactor", "roles": []string{"coder", "reviewer"}}, `"recipe":"teamwork"`},
		{"swarm", map[string]any{"goal": "audit", "tasks": []string{"part-1", "part-2"}}, `"recipe":"swarm"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, func(h *harness) {
				h.cfg.Config.Product = config.ProductDal
			})
			thread, err := h.host.Start(t.Context(), agent.ThreadSpec{Cwd: h.cwd})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := scripthost.RunRecipe(t.Context(), thread, h.scripts, tc.name, tc.data)
			if err != nil {
				t.Fatalf("RunRecipe(%s): %v", tc.name, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("decode result %s: %v", raw, err)
			}
			if !strings.Contains(string(raw), tc.want) {
				t.Fatalf("result = %s, want %s", raw, tc.want)
			}
		})
	}
}
