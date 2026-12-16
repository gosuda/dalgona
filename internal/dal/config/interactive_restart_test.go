package config_test

import (
	"reflect"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestInteractiveSettingsSurviveRestart(t *testing.T) {
	samples := map[string]any{
		"approval": "ask", "sandbox.mode": "read-only", "sandbox.writable_roots": []string{t.TempDir()},
		"sandbox.network": "deny", "sandbox.on_unavailable": "fail", "tool_mode": "normal",
		"edit_style": "hashline", "shell_env": "inherit", "usage_reserve_pct": 0,
		"verbosity": "high", "theme": "night", "icons": "unicode", "status_hide": []string{"cost", "queue"},
		"edit_review.enabled": true, "memory.enabled": false, "lsp.enabled": true, "notifications": false, "reduce_motion": true,
	}
	for _, spec := range config.InteractiveSettings {
		t.Run(spec.Key, func(t *testing.T) {
			want, ok := samples[spec.Key]
			if !ok || reflect.DeepEqual(want, spec.Default) {
				t.Fatalf("missing non-default sample for %s", spec.Key)
			}
			home := t.TempDir()
			t.Setenv("DALGONA_HOME", home)
			if err := config.WriteSettings(home, config.SettingEdit{Key: spec.Key, Value: want}); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.Load(config.ProductDalgona, t.TempDir(), config.Flags{})
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Setting(spec.Key); !reflect.DeepEqual(got, want) {
				t.Fatalf("%s after restart = %v, want %v", spec.Key, got, want)
			}
		})
	}
}
