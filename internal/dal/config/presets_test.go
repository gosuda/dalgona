package config_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestResolvePresetRolePrefersLayerThenExplicitModel(t *testing.T) {
	const preset = "[presets.work]\n"
	for _, role := range []string{"default", "slow", "smol", "advisor"} {
		top := role + ` = "local/top"` + "\n"
		nested := "roles." + role + `.model = "local/nested"` + "\n"
		for _, tc := range []struct{ name, lower, higher, want string }{
			{"top-top", top, role + ` = "local/new"`, "local/new"},
			{"top-role", top, nested, "local/nested"},
			{"role-top", nested, top, "local/top"},
			{"role-role", nested, "roles." + role + `.model = "local/new"`, "local/new"},
			{"config-both", nested + top, "", "local/nested"},
			{"settings-both", top, top + nested, "local/nested"},
		} {
			t.Run(role+"/"+tc.name, func(t *testing.T) {
				cfg, err := loadConfig(t, config.ProductDal, "preset = \"work\"\n"+preset+tc.lower, preset+tc.higher, config.Flags{})
				if err != nil {
					t.Fatal(err)
				}
				got, ok := cfg.ResolvePresetRole(role)
				if !ok || got.Model != tc.want {
					t.Fatalf("ResolvePresetRole(%s) = (%+v, %v), want model %s", role, got, ok, tc.want)
				}
			})
		}
	}
}

func TestLoad_PresetReserveMemoryLSPDefaults(t *testing.T) {
	for _, product := range []config.Product{config.ProductDal, config.ProductDalgona} {
		cfg, err := loadConfig(t, product, "", "", config.Flags{})
		if err != nil {
			t.Fatalf("%s defaults: %v", product, err)
		}
		requireConfigValue(t, cfg.Preset, "")
		requireConfigValue(t, cfg.UsageReservePct, 10)
		requireConfigValue(t, cfg.Memory.Enabled, true)
		requireConfigValue(t, cfg.Memory.MaxBytes, config.DefaultMemoryMaxBytes)
		requireConfigValue(t, cfg.LSP.Enabled, false)
		if len(cfg.LSP.Servers) != 0 {
			t.Fatalf("%s default lsp servers = %+v, want empty", product, cfg.LSP.Servers)
		}
	}
}

func TestBuiltinPresetsResolveAgainstAuthenticatedProviders(t *testing.T) {
	presets := config.BuiltinPresets("openai", "google")
	assertBuiltinPresetOrder(t, presets)
	assertOpenAIGooglePresets(t, presets)
}

func TestBuiltinPresetsUseAuthenticatedSmolModels(t *testing.T) {
	for _, preset := range config.BuiltinPresets("google", "anthropic") {
		smol := preset.Roles["smol"]
		want := []string{"google/gemini-3.5-flash-lite"}
		if preset.Smol != "anthropic/claude-haiku-5-5" || smol.Model != preset.Smol || !slices.Equal(smol.Fallbacks, want) {
			t.Errorf("%s smol = %q, role = %+v, want Anthropic smol followed by %v", preset.Name, preset.Smol, smol, want)
		}
	}
}

func assertBuiltinPresetOrder(t *testing.T, presets []config.PresetSpec) {
	t.Helper()
	if len(presets) != 3 {
		t.Fatalf("len(BuiltinPresets) = %d, want 3", len(presets))
	}
	wantNames := []string{config.PresetBalanced, config.PresetDeep, config.PresetLight}
	for i, want := range wantNames {
		if presets[i].Name != want || !presets[i].Builtin {
			t.Fatalf("preset[%d] = %+v, want builtin %s", i, presets[i], want)
		}
	}
}

func assertOpenAIGooglePresets(t *testing.T, presets []config.PresetSpec) {
	t.Helper()
	balanced := presets[0]
	requireConfigValue(t, balanced.Default, "openai/gpt-6.2-sol")
	requireConfigValue(t, balanced.Slow, "openai/gpt-6.3-astra")
	requireConfigValue(t, balanced.Smol, "openai/gpt-6-luna")
	if !slices.Equal(balanced.Roles["default"].Fallbacks, []string{"google/gemini-3.8-flash"}) {
		t.Fatalf("Balanced default fallbacks = %v", balanced.Roles["default"].Fallbacks)
	}
	deep := presets[1]
	requireConfigValue(t, deep.Default, "openai/gpt-6.3-astra")
	requireConfigValue(t, deep.Roles["default"].Effort, "high")
	requireConfigValue(t, deep.Roles["slow"].Effort, "max")
	requireConfigValue(t, deep.Advisor, "openai/gpt-6.3-astra")
	requireConfigValue(t, deep.Roles["advisor"].Effort, "medium")
	light := presets[2]
	requireConfigValue(t, light.Default, "openai/gpt-6-luna")
	requireConfigValue(t, light.Roles["default"].Effort, "low")
	requireConfigValue(t, light.Advisor, "openai/gpt-6.3-astra")
	requireConfigValue(t, light.Roles["advisor"].Effort, "medium")
	requireConfigValue(t, balanced.Advisor, "openai/gpt-6.3-astra")
	if !slices.Equal(balanced.Roles["advisor"].Fallbacks, []string{"google/gemini-4-carbon"}) {
		t.Fatalf("Balanced advisor fallbacks = %v", balanced.Roles["advisor"].Fallbacks)
	}
}

func TestLoad_CustomPresetsAndFlags(t *testing.T) {
	body := `
preset = "review"
usage_reserve_pct = 20

[presets.review]
default = "anthropic/claude-opus-5-5"
slow = "anthropic/claude-fable-5-1"
smol = "anthropic/claude-haiku-5-5"
effort = "high"
fallbacks = ["openai/gpt-6.1-sol"]

[memory]
enabled = false
max_bytes = 16384

[lsp]
enabled = true

[lsp.servers.gopls]
command = "gopls"
args = ["serve"]
languages = ["go"]
root_markers = ["go.mod"]
`
	cfg, err := loadConfig(t, config.ProductDalgona, body, "", config.Flags{
		Gate:     "go test ./...",
		Worktree: true,
	})
	if err != nil {
		t.Fatalf("Load custom presets/memory/lsp: %v", err)
	}
	assertCustomPresetConfig(t, cfg)
	flagged, err := loadConfig(t, config.ProductDal, body, "", config.Flags{Preset: "deep"})
	if err != nil {
		t.Fatalf("flag preset override: %v", err)
	}
	requireConfigValue(t, flagged.Preset, config.PresetDeep)
}

func assertCustomPresetConfig(t *testing.T, cfg config.Config) {
	t.Helper()
	requireConfigValue(t, cfg.Preset, "review")
	requireConfigValue(t, cfg.UsageReservePct, 20)
	requireConfigValue(t, cfg.Memory.Enabled, false)
	requireConfigValue(t, cfg.Memory.MaxBytes, 16384)
	requireConfigValue(t, cfg.LSP.Enabled, true)
	requireConfigValue(t, cfg.Gate, "go test ./...")
	requireConfigValue(t, cfg.Worktree, true)
	gopls, ok := cfg.LSP.Servers["gopls"]
	if !ok || gopls.Command != "gopls" || !slices.Equal(gopls.Args, []string{"serve"}) || !slices.Equal(gopls.Languages, []string{"go"}) {
		t.Fatalf("gopls server = %+v, ok=%v", gopls, ok)
	}
	preset, ok := cfg.LookupPreset("review")
	if !ok || preset.Builtin {
		t.Fatalf("LookupPreset(review) = %+v, ok=%v", preset, ok)
	}
	requireConfigValue(t, preset.Default, "anthropic/claude-opus-5-5")
	requireConfigValue(t, preset.Roles["default"].Effort, "high")
	if !slices.Equal(preset.Roles["default"].Fallbacks, []string{"openai/gpt-6.1-sol"}) {
		t.Fatalf("review fallbacks = %v", preset.Roles["default"].Fallbacks)
	}
}

func TestAutoEffortSurvivesConfigAndPresetResolution(t *testing.T) {
	cfg, err := loadConfig(t, config.ProductDalgona, `
reasoning = "auto"
preset = "work"
[roles]
smol_effort = "auto"
[presets.work]
default = "openai/gpt-6.1-sol"
effort = "auto"
[presets.work.roles.slow]
model = "openai/gpt-6-astra"
effort = "auto"
`, "", config.Flags{})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	requireConfigValue(t, cfg.Reasoning, config.ReasoningAuto)
	requireConfigValue(t, cfg.Roles.SmolEffort, "auto")
	for _, role := range []string{"default", "slow"} {
		resolved, ok := cfg.ResolvePresetRole(role)
		if !ok || resolved.Effort != "auto" {
			t.Fatalf("ResolvePresetRole(%s) = (%+v, %v), want effort \"auto\"", role, resolved, ok)
		}
	}
}

func TestLoad_PresetReserveMemoryLSPValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown preset", "preset = \"missing\"\n", "preset missing is not defined"},
		{"bad preset model", "[presets.bad]\ndefault = \"bare-model\"\n", "[presets.bad] default must use provider/model"},
		{"bad preset effort", "[presets.bad]\ndefault = \"openai/gpt-6.1-sol\"\neffort = \"turbo\"\n", "[presets.bad] effort must be one of"},
		{"bad preset role", "[presets.bad.roles.wizard]\nmodel = \"openai/gpt-6.1-sol\"\n", "[presets.bad] role must be one of default, slow, smol, advisor"},
		{"negative reserve", "usage_reserve_pct = -1\n", "usage_reserve_pct must be between 0 and 100"},
		{"over 100 reserve", "usage_reserve_pct = 101\n", "usage_reserve_pct must be between 0 and 100"},
		{"nonpositive memory", "[memory]\nmax_bytes = 0\n", "[memory] max_bytes must be positive"},
		{"empty lsp command", "[lsp.servers.gopls]\ncommand = \"\"\n", "[lsp.servers.gopls] command must not be empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadConfig(t, config.ProductDalgona, tc.body, "", config.Flags{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestWriteSettingsValidatesPresetAgainstConfigToml(t *testing.T) {
	home := t.TempDir()
	writeConfigFile(t, home, "config.toml", "[presets.team]\ndefault = \"openai/gpt-6.1-sol\"\n")
	if err := config.WriteSettings(home, config.SettingEdit{Key: "preset", Value: "team"}); err != nil {
		t.Fatalf("WriteSettings custom preset from config.toml: %v", err)
	}
	if err := config.WriteSettings(home, config.SettingEdit{Key: "preset", Value: "ghost"}); err == nil {
		t.Fatal("WriteSettings accepted nonexistent preset ghost")
	}
}

func TestConfigModelPricePrefersConfiguredOverride(t *testing.T) {
	body := `
[models."openai/gpt-6.1-sol"]
input_usd_per_mtok = 3.5
output_usd_per_mtok = 14.0
`
	cfg, err := loadConfig(t, config.ProductDal, body, "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := config.ModelPrice(cfg, "openai/gpt-6.1-sol")
	want := model.Price{InputMicros: 3_500_000, OutputMicros: 14_000_000, CacheReadMicros: 3_500_000, CacheWriteMicros: 3_500_000}
	if !ok || got != want {
		t.Fatalf("ModelPrice override = (%+v, %v), want (%+v, true)", got, ok, want)
	}
	builtin, ok := cfg.ModelPrice("anthropic/claude-opus-5-5")
	if !ok || builtin.InputMicros == 0 {
		t.Fatalf("ModelPrice builtin = (%+v, %v)", builtin, ok)
	}
	if _, ok := cfg.ModelPrice("unknown/no-price"); ok {
		t.Fatal("ModelPrice returned true for unpriced model")
	}
}

func TestPresetRoles_FourCanonicalRoles(t *testing.T) {
	if want := []string{"default", "slow", "smol", "advisor"}; !slices.Equal(config.PresetRoles(), want) {
		t.Fatalf("PresetRoles() = %v, want %v", config.PresetRoles(), want)
	}
	for _, role := range []string{"default", "slow", "smol", "advisor"} {
		if !config.ValidPresetRole(role) {
			t.Fatalf("ValidPresetRole(%q) = false", role)
		}
	}
	if config.ValidPresetRole("wizard") {
		t.Fatal("ValidPresetRole(wizard) = true")
	}
}

func TestPresetSpecResolveRole_FourRoles(t *testing.T) {
	presets := config.BuiltinPresets("openai", "google")
	balanced := presets[0]
	for _, tc := range []struct {
		role   string
		model  string
		effort string
	}{
		{"default", "openai/gpt-6.2-sol", "medium"},
		{"slow", "openai/gpt-6.3-astra", "high"},
		{"smol", "openai/gpt-6-luna", "low"},
		{"advisor", "openai/gpt-6.3-astra", "medium"},
	} {
		got, ok := balanced.ResolveRole(tc.role)
		if !ok || got.Model != tc.model || got.Effort != tc.effort {
			t.Fatalf("Balanced.ResolveRole(%q) = (%+v, %v), want (%s, %s, true)", tc.role, got, ok, tc.model, tc.effort)
		}
	}
	if _, ok := balanced.ResolveRole("wizard"); ok {
		t.Fatal("ResolveRole(wizard) succeeded")
	}

	custom := config.PresetSpec{
		Name:    "custom",
		Default: "openai/gpt-6.1-sol",
		Slow:    "openai/gpt-6-astra",
	}
	advisorFromSlow, ok := custom.ResolveRole("advisor")
	if !ok || advisorFromSlow.Model != "openai/gpt-6-astra" || advisorFromSlow.Effort != "medium" {
		t.Fatalf("custom.ResolveRole(advisor) = (%+v, %v)", advisorFromSlow, ok)
	}
}

func TestConfigResolvePresetRole_EmptyDefaultAndOverride(t *testing.T) {
	body := `
[presets.review]
default = "anthropic/claude-opus-5-5"
slow = "anthropic/claude-fable-5-1"
smol = "anthropic/claude-haiku-5-5"
advisor = "openai/gpt-6-astra"

[presets.review.roles.advisor]
effort = "high"
fallbacks = ["google/gemini-4-argon"]
`
	cfg, err := loadConfig(t, config.ProductDalgona, body, "", config.Flags{})
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	requireConfigValue(t, cfg.Preset, "")
	if _, ok := cfg.ResolvePresetRole("advisor"); ok {
		t.Fatal("ResolvePresetRole with empty Config.Preset returned true")
	}
	cfg.Preset = "review"
	reviewAdvisor, ok := cfg.ResolvePresetRole("advisor")
	if !ok || reviewAdvisor.Model != "openai/gpt-6-astra" || reviewAdvisor.Effort != "high" || !slices.Equal(reviewAdvisor.Fallbacks, []string{"google/gemini-4-argon"}) {
		t.Fatalf("cfg.ResolvePresetRole(advisor) = (%+v, %v)", reviewAdvisor, ok)
	}
}

func TestBuiltinPresets_AllBuiltinProvidersHaveNonEmptyDefaults(t *testing.T) {
	allProviders := []string{
		"anthropic", "openai", "chatgpt", "google", "xai", "muse-code", "devin", "cursor", "antigravity", "copilot",
		"zai", "openrouter", "deepseek", "opencode-go", "commandcode", "minimax", "qwen", "kimi", "moonshot",
	}
	for _, provider := range allProviders {
		assertBuiltinProviderDefaults(t, provider)
	}

	muse := config.BuiltinPresets("muse-code")[0]
	requireConfigValue(t, muse.Default, "muse-code/muse-spark-1.3")
	requireConfigValue(t, muse.Slow, "muse-code/muse-wonder-1.0")
	requireConfigValue(t, muse.Smol, "muse-code/muse-ember-1.0")
	requireConfigValue(t, muse.Advisor, "muse-code/muse-wonder-1.0")

	xai := config.BuiltinPresets("xai")[0]
	requireConfigValue(t, xai.Default, "xai/grok-4.6")
	requireConfigValue(t, xai.Slow, "xai/grok-4.7")
	requireConfigValue(t, xai.Smol, "xai/grok-4.20-0309-non-reasoning")
	requireConfigValue(t, xai.Advisor, "xai/grok-4.7")

	assertProviderPriorityOrder(t, "cursor", "zai")
	assertProviderPriorityOrder(t, "devin", "openrouter")
}

func assertBuiltinProviderDefaults(t *testing.T, provider string) {
	t.Helper()
	balanced := config.BuiltinPresets(provider)[0]
	prefix := provider + "/"
	for _, role := range config.PresetRoles() {
		spec, ok := balanced.ResolveRole(role)
		if !ok || !strings.HasPrefix(spec.Model, prefix) || len(spec.Model) <= len(prefix) {
			t.Fatalf("provider %q role %q resolved to (%+v, %v), want prefix %q", provider, role, spec, ok, prefix)
		}
	}
}

func assertProviderPriorityOrder(t *testing.T, higher, lower string) {
	t.Helper()
	balanced := config.BuiltinPresets(lower, higher)[0]
	if !strings.HasPrefix(balanced.Default, higher+"/") {
		t.Fatalf("expected %s ahead of %s, got %q", higher, lower, balanced.Default)
	}
	if len(balanced.Fallbacks) != 1 || !strings.HasPrefix(balanced.Fallbacks[0], lower+"/") {
		t.Fatalf("expected %s fallback, got %v", lower, balanced.Fallbacks)
	}
}
