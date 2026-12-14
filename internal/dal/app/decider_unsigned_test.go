package app

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSmolCheckNeverSubstitutesSignedInFallback(t *testing.T) {
	const head = "google/gemini-3.5-flash-lite"
	for _, source := range []string{"role", "preset"} {
		t.Run(source, func(t *testing.T) {
			catalog := &judgeCatalog{answers: []string{"glm-5.3-flash", "probe"}, configure: func(cfg *config.Config) {
				cfg.Providers["zai"] = cfg.Providers["local"]
				if source == "role" {
					cfg.Roles.Smol = head
					return
				}
				cfg.Preset = "Review"
				cfg.Presets = map[string]config.PresetSpec{"Review": {Roles: map[string]config.PresetRoleSpec{
					"smol": {Model: head, Fallbacks: []string{"zai/probe"}},
				}}}
			}}
			j := catalog.judges(t, "llm:smol", "")
			conn := decisionRPC(t, j.roles.current())
			var got rpc.DeciderCheckResponse
			if err := conn.Call(t.Context(), rpc.MethodDeciderCheck, rpc.DeciderCheckParams{Spec: "llm:smol"}, &got); err != nil {
				t.Fatal(err)
			}
			if got.OK || got.Error == nil || got.Error.Kind != "signin" || !strings.Contains(got.Error.Message, "/login") {
				t.Errorf("unsigned Google head: ok=%v model=%s error=%+v", got.OK, got.Model, got.Error)
			}
			catalog.requireRequests(t, false)
		})
	}
}
