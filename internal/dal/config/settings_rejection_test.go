package config_test

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestLoadRejectsUnorderedCompactionThreshold(t *testing.T) {
	for _, value := range []string{"nan", "+inf", "-inf"} {
		_, err := loadConfig(t, config.ProductDal, "compaction_threshold = 0.5", "compaction_threshold = "+value, config.Flags{})
		if err == nil || !strings.Contains(err.Error(), "settings.toml:1") || !strings.Contains(err.Error(), "compaction_threshold") {
			t.Fatalf("threshold %s did not identify the invalid override: %v", value, err)
		}
	}
}

func TestLoadRejectsGlobalDefaultEffortInsidePreset(t *testing.T) {
	for _, table := range []string{"presets.work", "presets.work.roles.smol"} {
		body := "[" + table + "]\neffort = \"default\""
		_, err := loadConfig(t, config.ProductDalgona, "[roles]\nsmol_effort = \"default\"", body, config.Flags{})
		if err == nil || !strings.Contains(err.Error(), table) || !strings.Contains(err.Error(), "effort") {
			t.Fatalf("global default leaked into %s: %v", table, err)
		}
	}
}

func TestLoadRejectsPresetNameBeyond32Characters(t *testing.T) {
	for _, size := range []int{31, 32, 33} {
		name := strings.Repeat("a", size)
		body := "[presets." + name + "]\nsmol = \"local/fast\""
		cfg, err := loadConfig(t, config.ProductDalgona, body, "", config.Flags{})
		if size == 33 {
			if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "name") {
				t.Fatalf("oversize preset did not identify its name: %v", err)
			}
			continue
		}
		if err != nil || cfg.Presets[name].Smol != "local/fast" {
			t.Fatalf("lost valid %d-character preset: %v", size, err)
		}
	}
}

func TestResolvePresetRoleDoesNotKeepShadowedConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, `preset = "work"
[presets.work]
default = "local/old"
effort = "high"
fallbacks = ["local/retired"]`, `[presets.work]
default = "local/new"
effort = "auto"
fallbacks = []`, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	role, ok := cfg.ResolvePresetRole("default")
	if !ok || role.Model != "local/new" || role.Effort != "auto" || len(role.Fallbacks) != 0 {
		t.Fatalf("shadowed config values survived settings override: %+v, found %v", role, ok)
	}
}

func TestSmolTierSkipsCaseDuplicatesWithoutReorderingCustomFallbacks(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, `preset = "work"
[ presets.work.roles.smol ]
model = "local/one"
fallbacks = ["LOCAL/ONE", "zai/two", "local/three", "ZAI/TWO"]`, "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.SmolTier([]string{"LOCAL", "zai"})
	if !slices.Equal(got, []string{"local/one", "zai/two", "local/three"}) {
		t.Fatalf("custom first-occurrence order lost: %q", got)
	}
}

func TestWithRejectsUnknownDecisionVendorBeforePublication(t *testing.T) {
	cfg := config.Config{Product: config.ProductDal}
	const key = "approval_decider.decider"
	selected, err := cfg.With(config.SettingEdit{Key: key, Value: "llm:smol"})
	if err != nil || selected.Setting(key) != "llm:smol" {
		t.Fatalf("valid role unavailable: %v", err)
	}
	_, err = selected.With(config.SettingEdit{Key: key, Value: "decisions:unknown/model"})
	if err == nil || !strings.Contains(err.Error(), "vendor") || selected.Setting(key) != "llm:smol" {
		t.Fatalf("unknown vendor did not preserve prior selection: %v, %v", selected.Setting(key), err)
	}
}

func TestCommitSettingsRejectsStaleVersionAfterExternalEdit(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, "", `model = "local/old"`, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	before := cfg.AppliedSettingsVersion()
	writeConfigFile(t, cfg.Home, "settings.toml", `model = "local/new"`)
	_, err = cfg.CommitSettings(before, nil, config.SettingEdit{Key: "model", Value: "local/stale"})
	if !errors.Is(err, config.ErrSettingsChanged) || cfg.Model != "local/old" {
		t.Fatalf("stale commit was not rejected: %q, %v", cfg.Model, err)
	}
	fresh, err := cfg.ReloadSettings()
	if err != nil || fresh.Model != "local/new" || fresh.AppliedSettingsVersion() == before {
		t.Fatalf("newer settings lost after conflict: %q, %v", fresh.Model, err)
	}
}

func TestCommitSettingsModelVetoLeavesRunningAndPersistedValuesUntouched(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, "", `model = "local/old"`, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	before := cfg.AppliedSettingsVersion()
	veto := errors.New("catalog rejected local/new")
	check := func(id string) error {
		if id != "local/new" {
			t.Fatalf("validated wrong candidate %q", id)
		}
		return veto
	}
	_, err = cfg.CommitSettings(before, check, config.SettingEdit{Key: "model", Value: "local/new"})
	if !errors.Is(err, veto) {
		t.Fatalf("model veto lost: %v", err)
	}
	fresh, err := config.LoadWithHome(cfg.Product, cfg.Home, cfg.Cwd, config.Flags{})
	if err != nil || cfg.Model != "local/old" || fresh.Model != "local/old" || cfg.AppliedSettingsVersion() != before || fresh.AppliedSettingsVersion() != before {
		t.Fatalf("veto published running %q or persisted %q: %v", cfg.Model, fresh.Model, err)
	}
}

func TestReloadSettingsDoesNotTreatUnreadableDirectoryAsMissing(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, "", `model = "local/old"`, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	path := cfg.SettingsPath()
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = cfg.ReloadSettings()
	if pathErr, ok := errors.AsType[*os.PathError](err); !ok || pathErr.Path != path {
		t.Fatalf("lost settings read failure for %s: %v", path, err)
	}
}
