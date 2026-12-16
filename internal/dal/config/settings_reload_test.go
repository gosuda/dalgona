package config_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestTerminalSettingsKeepFileFallbacksOnReload(t *testing.T) {
	for _, product := range []config.Product{config.ProductDal, config.ProductDalgona} {
		t.Run(string(product), func(t *testing.T) {
			cfg, err := loadConfig(t, product, "icons = \"ascii\"\nreduce_motion = true", "icons = \"unicode\"\nreduce_motion = false", config.Flags{})
			if err != nil {
				t.Fatal(err)
			}
			requireConfigValue(t, cfg.Icons, config.IconsUnicode)
			requireConfigValue(t, cfg.Setting("reduce_motion"), false)

			writeConfigFile(t, cfg.Home, "settings.toml", "notifications = false")
			fresh, err := cfg.ReloadSettings()
			if err != nil {
				t.Fatal(err)
			}
			requireConfigValue(t, fresh.Icons, "ascii")
			requireConfigValue(t, fresh.Setting("reduce_motion"), true)

			if _, err = fresh.CommitSettings("", nil, config.SettingEdit{Key: "theme", Value: "night"}); err != nil {
				t.Fatal(err)
			}
			writeConfigFile(t, cfg.Home, "config.toml", "icons = \"nerd\"\nreduce_motion = false")
			restarted, err := config.LoadWithHome(product, cfg.Home, cfg.Cwd, config.Flags{})
			if err != nil {
				t.Fatal(err)
			}
			requireConfigValue(t, restarted.Icons, config.IconsNerd)
			requireConfigValue(t, restarted.Setting("reduce_motion"), false)
		})
	}
}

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
