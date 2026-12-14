package config_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestReloadReplacesDeletedModelStylesLikeFreshLoad(t *testing.T) {
	documents := []string{
		`[edit_style]
default = "anchor"
"vendor/*" = "hashline"`,
		"",
		`edit_style = "strict"`,
		`status_hide = ["queue", "cost"]
[sandbox]
writable_roots = ["/work"]
[memory]
enabled = false
max_bytes = 16384
[roles]
smol = "vendor/small"
[edit_style]
default = "balanced"
"vendor/model" = "simple"
"vendor/*" = "apply_patch"`,
	}
	for _, before := range documents {
		for _, after := range documents {
			checkReloadReplacement(t, before, after)
		}
	}
}

func checkReloadReplacement(t *testing.T, before, after string) {
	t.Helper()
	first, err := loadConfig(t, config.ProductDalgona, `edit_style = "replace"`, before, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	writeConfigFile(t, first.Home, "settings.toml", after)
	got, err := first.ReloadSettings()
	if err != nil {
		t.Fatal(err)
	}
	want, err := config.LoadWithHome(first.Product, first.Home, first.Cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	const model = "vendor/model"
	if actual, expected := got.EditStyle.EditStyle(model), want.EditStyle.EditStyle(model); actual != expected {
		t.Fatalf("%s style after %q -> %q = %q, fresh load = %q", model, before, after, actual, expected)
	}
	requireDeepEqual(t, got.EditStyle, want.EditStyle)
	requireDeepEqual(t, got.Memory, want.Memory)
	requireDeepEqual(t, got.Roles, want.Roles)
	for _, spec := range config.InteractiveSettings {
		requireDeepEqual(t, got.Setting(spec.Key), want.Setting(spec.Key))
	}
}
