package config_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestFileOnlyEditStyleDoesNotBlockSettingsReloadOrWrite(t *testing.T) {
	home := t.TempDir()
	writeConfigFile(t, home, "config.toml", "edit_style = \"replace\"\n")
	load := func() config.Config {
		t.Helper()
		cfg, err := config.LoadWithHome(config.ProductDalgona, home, home, config.Flags{})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	first, second := load(), load()
	if _, err := second.CommitSettings("", nil, config.SettingEdit{Key: "theme", Value: "night"}); err != nil {
		t.Fatal(err)
	}
	fresh, err := first.ReloadSettings()
	if err != nil {
		t.Errorf("reload: %v", err)
	} else if fresh.Theme != "night" || fresh.EditStyle.Default != "replace" {
		t.Errorf("reload: theme = %q, style = %q", fresh.Theme, fresh.EditStyle.Default)
	}
	if _, err = first.CommitSettings("", nil, config.SettingEdit{Key: "icons", Value: "unicode"}); err != nil {
		t.Fatalf("write: %v", err)
	}
	checkWrittenSettings(t, &first)
	persisted := load()
	checkWrittenSettings(t, &persisted)
	if _, err = first.With(config.SettingEdit{Key: "edit_style", Value: "replace"}); err == nil {
		t.Error("interactive edit accepted a file-only style")
	}
}

func checkWrittenSettings(t *testing.T, cfg *config.Config) {
	t.Helper()
	if cfg.Theme != "night" || cfg.EditStyle.Default != "replace" || cfg.Icons != "unicode" {
		t.Errorf("write: theme = %q, style = %q, icons = %q", cfg.Theme, cfg.EditStyle.Default, cfg.Icons)
	}
}
