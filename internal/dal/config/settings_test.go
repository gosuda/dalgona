package config_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func requireLoadFailure(t *testing.T, settingsBody, want string) {
	t.Helper()
	_, err := loadConfig(t, config.ProductDalgona, "", settingsBody, config.Flags{})
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}

func TestInteractiveSettingsDefaultsAndValidation(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, "", "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Verbosity, config.VerbosityMedium)
	requireConfigValue(t, cfg.Theme, config.ThemeAuto)
	requireConfigValue(t, cfg.Icons, config.IconsAuto)
	if len(cfg.StatusHide) != 0 {
		t.Fatalf("status_hide = %v, want empty", cfg.StatusHide)
	}
	requireConfigValue(t, cfg.Notifications, true)
	requireConfigValue(t, cfg.Setting("reduce_motion"), false)

	cfg, err = loadConfig(t, config.ProductDalgona, "", "theme = \"auto-soft\"\nicons = \"nerd\"\n", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Theme, config.ThemeAutoSoft)
	requireConfigValue(t, cfg.Icons, config.IconsNerd)

	requireLoadFailure(t, "icons = \"emoji\"\n", "icons must be one of auto, unicode, nerd, ascii")
	requireLoadFailure(t, "reduce_motion = \"true\"\n", "settings.toml")
	requireLoadFailure(t, "verbosity = \"loud\"\n", "verbosity must be one of low, medium, high")
	requireLoadFailure(t, "status_hide = [\"model\"]\n", "status_hide: model cannot be hidden")
	requireLoadFailure(t, "status_hide = [\"nope\"]\n", "status_hide: unsupported item nope")

	if got := cfg.Setting("sandbox.writable_roots"); !slices.Equal(got.([]string), []string{}) || got.([]string) == nil {
		t.Fatalf("Setting(sandbox.writable_roots) = %#v, want non-nil empty slice", got)
	}
}

func TestStatusHideAcceptsCost(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, "", "status_hide = [\"cost\", \"folder\"]\n", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.StatusHide, []string{"cost", "folder"}) {
		t.Fatalf("status_hide = %v, want [cost folder]", cfg.StatusHide)
	}
	edited, err := (config.Config{Product: config.ProductDalgona}).With(config.SettingEdit{Key: "status_hide", Value: []string{"cost"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(edited.StatusHide, []string{"cost"}) {
		t.Fatalf("edited status_hide = %v, want [cost]", edited.StatusHide)
	}
	requireLoadFailure(t, "status_hide = [\"price\"]\n", "status_hide: unsupported item price")
}

func TestConfigWithAppliesAndRejectsSettings(t *testing.T) {
	cfg, err := (config.Config{Product: config.ProductDalgona}).With(
		config.SettingEdit{Key: "verbosity", Value: "low"},
		config.SettingEdit{Key: "status_hide", Value: []string{"folder", "queue"}},
		config.SettingEdit{Key: "edit_review.enabled", Value: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Verbosity, config.VerbosityLow)
	if !slices.Equal(cfg.StatusHide, []string{"folder", "queue"}) {
		t.Fatalf("status_hide = %v", cfg.StatusHide)
	}
	requireConfigValue(t, cfg.EditReview.Enabled, true)
	if got := cfg.Setting("verbosity"); got != "low" {
		t.Fatalf("Setting(verbosity) = %v, want low", got)
	}

	for _, test := range []struct {
		edit config.SettingEdit
		want string
	}{
		{edit: config.SettingEdit{Key: "approval", Value: "edits"}, want: "approval must be one of auto, yolo, ask"},
		{edit: config.SettingEdit{Key: "notifications", Value: "yes"}, want: "notifications must be a boolean"},
		{edit: config.SettingEdit{Key: "reduce_motion", Value: "true"}, want: "reduce_motion must be a boolean"},
		{edit: config.SettingEdit{Key: "status_hide", Value: "folder"}, want: "status_hide must be a list of strings"},
		{edit: config.SettingEdit{Key: "status_hide", Value: []string{"model"}}, want: "status_hide: model cannot be hidden"},
		{edit: config.SettingEdit{Key: "remotes.work", Value: "x"}, want: "unsupported setting remotes.work"},
	} {
		_, err := config.Config{}.With(test.edit)
		if err == nil || err.Error() != test.want {
			t.Fatalf("With(%s) error = %v, want %q", test.edit.Key, err, test.want)
		}
	}
}

func TestConfigWithRejectsDalgonaRootsForDal(t *testing.T) {
	for _, root := range []string{"runner", "remote", "runners", "remotes", "mcp_servers", "mcp_trusted_workspaces", "discovery", "herdr", "web", "edit_review", "daltoki", "failure_reports"} {
		t.Run(root, func(t *testing.T) {
			for _, edit := range []config.SettingEdit{
				{Key: root, Value: true},
				{Key: root, Value: false},
				{Key: root + ".enabled", Value: true},
				{Key: root + ".enabled", Value: false},
			} {
				cfg := config.Config{Product: config.ProductDal, Theme: config.ThemeAuto}
				_, err := cfg.With(
					config.SettingEdit{Key: "theme", Value: "night"},
					edit,
				)
				if err == nil || err.Error() != root+" is a dalgona setting" {
					t.Fatalf("With(%s, %v) error = %v", edit.Key, edit.Value, err)
				}
				if cfg.Theme != config.ThemeAuto {
					t.Fatalf("rejected batch changed the original config: %+v", cfg)
				}
			}
		})
	}
}

func TestWriteSettingsIsAllOrNothing(t *testing.T) {
	home := t.TempDir()
	original := "model = \"openai/gpt-6\"\n"
	writeConfigFile(t, home, "settings.toml", original)
	err := config.WriteSettings(home,
		config.SettingEdit{Key: "model", Value: "openai/gpt-7"},
		config.SettingEdit{Key: "verbosity", Value: "loud"},
	)
	if err == nil {
		t.Fatal("WriteSettings accepted an invalid verbosity")
	}
	raw, readErr := os.ReadFile(filepath.Join(home, "settings.toml"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !bytes.Equal(raw, []byte(original)) {
		t.Fatalf("settings.toml changed: %q", raw)
	}
}

func TestInteractiveSettingsRegistryMatchesDefaultsAndOrder(t *testing.T) {
	wantKeys := []string{
		"approval", "sandbox.mode", "sandbox.writable_roots", "sandbox.network", "sandbox.on_unavailable",
		"tool_mode", "edit_style", "shell_env", "usage_reserve_pct",
		"verbosity", "theme", "icons", "status_hide",
		"edit_review.enabled", "memory.enabled", "lsp.enabled", "notifications",
		"reduce_motion",
	}
	gotKeys := make([]string, 0, len(config.InteractiveSettings))
	for _, spec := range config.InteractiveSettings {
		gotKeys = append(gotKeys, spec.Key)
		if spec.Options == nil {
			t.Fatalf("InteractiveSettings[%q].Options is nil, want non-nil slice", spec.Key)
		}
	}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("InteractiveSettings keys = %v, want %v", gotKeys, wantKeys)
	}
	requireInteractiveProductAvailability(t)
	cfg, err := loadConfig(t, config.ProductDalgona, "", "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range config.InteractiveSettings {
		requireSettingMatchesDefault(t, cfg, spec)
	}
}

func requireInteractiveProductAvailability(t *testing.T) {
	t.Helper()
	var dalgonaOnly []string
	var dalCount int
	for _, spec := range config.InteractiveSettings {
		if spec.DalgonaOnly {
			dalgonaOnly = append(dalgonaOnly, spec.Key)
		}
		if spec.Available(config.ProductDal) {
			dalCount++
		}
		if !spec.Available(config.ProductDalgona) {
			t.Fatalf("setting %s unavailable for dalgona", spec.Key)
		}
	}
	if !slices.Equal(dalgonaOnly, []string{"edit_review.enabled", "memory.enabled", "lsp.enabled"}) || dalCount != 15 {
		t.Fatalf("dalgonaOnly = %v, dalCount = %d, want [edit_review.enabled memory.enabled lsp.enabled] and 15", dalgonaOnly, dalCount)
	}
}

func requireSettingMatchesDefault(t *testing.T, cfg config.Config, spec config.SettingSpec) {
	t.Helper()
	got := cfg.Setting(spec.Key)
	if wantSlice, ok := spec.Default.([]string); ok {
		gotSlice, isSlice := got.([]string)
		if !isSlice || !slices.Equal(gotSlice, wantSlice) {
			t.Fatalf("Setting(%s) = %#v, want %#v", spec.Key, got, wantSlice)
		}
		return
	}
	if got != spec.Default {
		t.Fatalf("Setting(%s) = %#v, want %#v", spec.Key, got, spec.Default)
	}
}

func TestConfigWithAppliesExpandedInteractiveSettings(t *testing.T) {
	base := config.Config{
		Product: config.ProductDalgona,
		EditStyle: config.EditStyleSpec{
			Default: "anchor",
			Rows:    []config.EditStyleRow{{Glob: "openai/*", Style: "replace"}},
		},
	}
	cfg, err := base.With(
		config.SettingEdit{Key: "approval", Value: "yolo"},
		config.SettingEdit{Key: "sandbox.mode", Value: "off"},
		config.SettingEdit{Key: "tool_mode", Value: "eval-only"},
		config.SettingEdit{Key: "edit_style", Value: "magic"},
		config.SettingEdit{Key: "shell_env", Value: "inherit"},
		config.SettingEdit{Key: "usage_reserve_pct", Value: 37},
		config.SettingEdit{Key: "verbosity", Value: "high"},
		config.SettingEdit{Key: "theme", Value: "soft-night"},
		config.SettingEdit{Key: "icons", Value: "nerd"},
		config.SettingEdit{Key: "status_hide", Value: []string{"cost"}},
		config.SettingEdit{Key: "edit_review.enabled", Value: true},
		config.SettingEdit{Key: "memory.enabled", Value: false},
		config.SettingEdit{Key: "lsp.enabled", Value: true},
		config.SettingEdit{Key: "notifications", Value: false},
		config.SettingEdit{Key: "reduce_motion", Value: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Sandbox.Mode, config.SandboxOff)
	requireConfigValue(t, cfg.ToolMode, config.ToolModeEvalOnly)
	requireConfigValue(t, cfg.EditStyle.Default, "magic")
	requireConfigValue(t, cfg.EditStyle.EditStyle("openai/gpt-6"), "replace")
	requireConfigValue(t, cfg.ShellEnv, config.ShellEnvInherit)
	requireConfigValue(t, cfg.UsageReservePct, 37)
	requireConfigValue(t, cfg.Memory.Enabled, false)
	requireConfigValue(t, cfg.LSP.Enabled, true)
	requireConfigValue(t, cfg.Setting("tool_mode"), "eval-only")
	requireConfigValue(t, cfg.Setting("edit_style"), "magic")
	requireConfigValue(t, cfg.Setting("shell_env"), "inherit")
	requireConfigValue(t, cfg.Setting("usage_reserve_pct"), 37)
	requireConfigValue(t, cfg.Setting("memory.enabled"), false)
	requireConfigValue(t, cfg.Setting("lsp.enabled"), true)
	requireConfigValue(t, cfg.Setting("reduce_motion"), true)
	for _, tc := range []struct {
		edit config.SettingEdit
		want string
	}{
		{edit: config.SettingEdit{Key: "tool_mode", Value: "fast"}, want: "tool_mode must be one of normal, eval-first, eval-only"},
		{edit: config.SettingEdit{Key: "edit_style", Value: "replace"}, want: "edit_style must be one of anchor, magic, hashline"},
		{edit: config.SettingEdit{Key: "shell_env", Value: "clean"}, want: "shell_env must be one of snapshot, inherit"},
		{edit: config.SettingEdit{Key: "usage_reserve_pct", Value: -1}, want: "usage_reserve_pct must be between 0 and 100"},
		{edit: config.SettingEdit{Key: "usage_reserve_pct", Value: 101}, want: "usage_reserve_pct must be between 0 and 100"},
		{edit: config.SettingEdit{Key: "memory.enabled", Value: "yes"}, want: "memory.enabled must be a boolean"},
		{edit: config.SettingEdit{Key: "lsp.enabled", Value: 1}, want: "lsp.enabled must be a boolean"},
	} {
		_, err := (config.Config{Product: config.ProductDalgona}).With(tc.edit)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("With(%s=%v) error = %v, want %q", tc.edit.Key, tc.edit.Value, err, tc.want)
		}
	}
}

func TestDalRejectsMemoryInteractiveEditWhileLoadingMemoryFile(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		cfg := config.Config{Product: config.ProductDal, Theme: config.ThemeAuto}
		_, err := cfg.With(
			config.SettingEdit{Key: "theme", Value: "night"},
			config.SettingEdit{Key: "memory.enabled", Value: enabled},
		)
		if err == nil || err.Error() != "memory is a dalgona setting" {
			t.Fatalf("With(memory.enabled=%v) error = %v, want %q", enabled, err, "memory is a dalgona setting")
		}
		if cfg.Theme != config.ThemeAuto {
			t.Fatalf("rejected edit changed theme: %v", cfg.Theme)
		}
	}
	loaded, err := loadConfig(t, config.ProductDal, "[memory]\nenabled = false\n", "", config.Flags{})
	if err != nil {
		t.Fatalf("dal rejected [memory] during file load: %v", err)
	}
	requireConfigValue(t, loaded.Memory.Enabled, false)
}

func TestDalOmitsAndRejectsLSPSetting(t *testing.T) {
	if spec, ok := config.LookupInteractiveSetting("lsp.enabled"); ok && spec.Available(config.ProductDal) {
		t.Error("dal offers lsp.enabled")
	}
	cfg := config.Config{Product: config.ProductDal}
	if _, err := cfg.With(config.SettingEdit{Key: "lsp.enabled", Value: true}); err == nil || err.Error() != "lsp is a dalgona setting" {
		t.Errorf("dal lsp.enabled write error = %v, want lsp is a dalgona setting", err)
	}
}

func TestWriteSettingsPreservesEditStyleTableRows(t *testing.T) {
	for _, tc := range []struct {
		name      string
		initial   string
		wantFirst string
		wantOrder []config.EditStyleRow
	}{
		{
			name:      "table",
			initial:   "[edit_style]\ndefault = \"anchor\"\n\"openai/*\" = \"replace\"\n\"openai/gpt-?\" = \"hashline\"\n",
			wantFirst: "replace",
			wantOrder: []config.EditStyleRow{{Glob: "openai/*", Style: "replace"}, {Glob: "openai/gpt-?", Style: "hashline"}},
		},
		{
			name:      "inline table",
			initial:   "edit_style = { default = \"anchor\", \"openai/gpt-?\" = \"hashline\", \"openai/*\" = \"replace\" }\n",
			wantFirst: "hashline",
			wantOrder: []config.EditStyleRow{{Glob: "openai/gpt-?", Style: "hashline"}, {Glob: "openai/*", Style: "replace"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			writeConfigFile(t, home, "settings.toml", tc.initial)
			if err := config.WriteSettings(home, config.SettingEdit{Key: "edit_style", Value: "magic"}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DALGONA_HOME", home)
			cfg, err := config.Load(config.ProductDalgona, t.TempDir(), config.Flags{})
			if err != nil {
				t.Fatal(err)
			}
			requireConfigValue(t, cfg.EditStyle.Default, "magic")
			requireConfigValue(t, cfg.EditStyle.EditStyle("anthropic/claude"), "magic")
			requireConfigValue(t, cfg.EditStyle.EditStyle("openai/gpt-6"), tc.wantFirst)
			if !slices.Equal(cfg.EditStyle.Rows, tc.wantOrder) {
				t.Fatalf("edit_style rows = %+v, want %+v", cfg.EditStyle.Rows, tc.wantOrder)
			}
		})
	}
}

func TestConfigWithAndSettingGlobalRoles(t *testing.T) {
	base := config.Config{Product: config.ProductDalgona}
	cfg, err := base.With(
		config.SettingEdit{Key: "roles.slow", Value: "openai/gpt-6"},
		config.SettingEdit{Key: "roles.smol", Value: "openai/gpt-6-mini"},
		config.SettingEdit{Key: "roles.advisor", Value: "anthropic/claude-opus-4-6"},
	)
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Roles.Slow, "openai/gpt-6")
	requireConfigValue(t, cfg.Roles.Smol, "openai/gpt-6-mini")
	requireConfigValue(t, cfg.Roles.Advisor, "anthropic/claude-opus-4-6")
	requireConfigValue(t, cfg.Setting("roles.slow"), "openai/gpt-6")
	requireConfigValue(t, cfg.Setting("roles.smol"), "openai/gpt-6-mini")
	requireConfigValue(t, cfg.Setting("roles.advisor"), "anthropic/claude-opus-4-6")

	cleared, err := cfg.With(
		config.SettingEdit{Key: "roles.slow", Value: ""},
		config.SettingEdit{Key: "roles.smol", Value: ""},
		config.SettingEdit{Key: "roles.advisor", Value: ""},
	)
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cleared.Setting("roles.slow"), "")
	requireConfigValue(t, cleared.Setting("roles.smol"), "")
	requireConfigValue(t, cleared.Setting("roles.advisor"), "")

	for _, key := range []string{"roles.slow", "roles.smol", "roles.advisor"} {
		if _, err := base.With(config.SettingEdit{Key: key, Value: 42}); err == nil || err.Error() != key+" must be a string" {
			t.Fatalf("With(%s=42) error = %v, want %q", key, err, key+" must be a string")
		}
	}
}

func TestConfigWithAndWriteSettingsGlobalRoleEfforts(t *testing.T) {
	home := t.TempDir()
	err := config.WriteSettings(home,
		config.SettingEdit{Key: "roles.slow", Value: "openai/gpt-6"},
		config.SettingEdit{Key: "roles.slow_effort", Value: "high"},
		config.SettingEdit{Key: "roles.smol_effort", Value: "low"},
		config.SettingEdit{Key: "roles.advisor_effort", Value: "medium"},
	)
	if err != nil {
		t.Fatalf("WriteSettings role efforts: %v", err)
	}
	t.Setenv("DALGONA_HOME", home)
	loaded, err := config.Load(config.ProductDalgona, t.TempDir(), config.Flags{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	requireConfigValue(t, loaded.Roles.SlowEffort, "high")
	requireConfigValue(t, loaded.Roles.SmolEffort, "low")
	requireConfigValue(t, loaded.Roles.AdvisorEffort, "medium")
	requireConfigValue(t, loaded.Setting("roles.slow_effort"), "high")
	requireConfigValue(t, loaded.Setting("roles.smol_effort"), "low")
	requireConfigValue(t, loaded.Setting("roles.advisor_effort"), "medium")

	if badErr := config.WriteSettings(home, config.SettingEdit{Key: "roles.slow_effort", Value: "turbo"}); badErr == nil {
		t.Fatal("WriteSettings accepted invalid roles.slow_effort value")
	}
	if clearErr := config.WriteSettings(home,
		config.SettingEdit{Key: "roles.slow_effort", Value: ""},
		config.SettingEdit{Key: "roles.smol_effort", Value: ""},
		config.SettingEdit{Key: "roles.advisor_effort", Value: ""},
	); clearErr != nil {
		t.Fatalf("WriteSettings clear role efforts: %v", clearErr)
	}
	cleared, err := config.Load(config.ProductDalgona, t.TempDir(), config.Flags{})
	if err != nil {
		t.Fatalf("Load after clear: %v", err)
	}
	requireConfigValue(t, cleared.Roles.SlowEffort, "")
	requireConfigValue(t, cleared.Roles.SmolEffort, "")
	requireConfigValue(t, cleared.Roles.AdvisorEffort, "")
}
