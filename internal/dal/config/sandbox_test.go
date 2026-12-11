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

func TestLoad_sandboxDefaults(t *testing.T) {
	for _, product := range []config.Product{config.ProductDal, config.ProductDalgona} {
		t.Run(string(product), func(t *testing.T) {
			cfg, err := loadConfig(t, product, "", "", config.Flags{})
			if err != nil {
				t.Fatal(err)
			}
			requireConfigValue(t, cfg.Sandbox.Mode, config.SandboxWorkspaceWrite)
			requireConfigValue(t, cfg.Sandbox.Network, config.SandboxNetworkAllow)
			requireConfigValue(t, cfg.Sandbox.OnUnavailable, config.SandboxUnavailableAdaptive)
			if len(cfg.Sandbox.WritableRoots) != 0 {
				t.Fatalf("writable_roots = %v, want empty", cfg.Sandbox.WritableRoots)
			}
		})
	}
}

func TestLoad_sandboxTableAndLayerMerge(t *testing.T) {
	configBody := `
[sandbox]
mode = "read-only"
writable_roots = ["/work", "~/cache"]
network = "deny"
on_unavailable = "fail"
`
	settingsBody := `
[sandbox]
mode = "workspace-write"
`
	cfg, err := loadConfig(t, config.ProductDalgona, configBody, settingsBody, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Sandbox.Mode, config.SandboxWorkspaceWrite)
	requireConfigValue(t, cfg.Sandbox.Network, config.SandboxNetworkDeny)
	requireConfigValue(t, cfg.Sandbox.OnUnavailable, config.SandboxUnavailableFail)
	if !slices.Equal(cfg.Sandbox.WritableRoots, []string{"/work", "~/cache"}) {
		t.Fatalf("writable_roots = %v, want [/work ~/cache]", cfg.Sandbox.WritableRoots)
	}

	cleared, err := loadConfig(t, config.ProductDal, configBody, "[sandbox]\nwritable_roots = []\n", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cleared.Sandbox.Mode, config.SandboxReadOnly)
	if len(cleared.Sandbox.WritableRoots) != 0 {
		t.Fatalf("cleared writable_roots = %v, want empty", cleared.Sandbox.WritableRoots)
	}
}

func TestLoad_sandboxAllValidEnums(t *testing.T) {
	for _, mode := range []config.SandboxMode{config.SandboxReadOnly, config.SandboxWorkspaceWrite, config.SandboxOff} {
		cfg, err := loadConfig(t, config.ProductDalgona, "[sandbox]\nmode = \""+string(mode)+"\"\n", "", config.Flags{})
		if err != nil {
			t.Fatalf("mode %q failed: %v", mode, err)
		}
		requireConfigValue(t, cfg.Sandbox.Mode, mode)
	}

	for _, network := range []config.SandboxNetwork{config.SandboxNetworkAllow, config.SandboxNetworkDeny} {
		cfg, err := loadConfig(t, config.ProductDalgona, "[sandbox]\nnetwork = \""+string(network)+"\"\n", "", config.Flags{})
		if err != nil {
			t.Fatalf("network %q failed: %v", network, err)
		}
		requireConfigValue(t, cfg.Sandbox.Network, network)
	}

	for _, policy := range []config.SandboxUnavailablePolicy{
		config.SandboxUnavailableAdaptive,
		config.SandboxUnavailableAsk,
		config.SandboxUnavailablePromptEach,
		config.SandboxUnavailableAllow,
		config.SandboxUnavailableFail,
	} {
		cfg, err := loadConfig(t, config.ProductDalgona, "[sandbox]\non_unavailable = \""+string(policy)+"\"\n", "", config.Flags{})
		if err != nil {
			t.Fatalf("on_unavailable %q failed: %v", policy, err)
		}
		requireConfigValue(t, cfg.Sandbox.OnUnavailable, policy)
	}
}

func TestLoad_sandboxInlineTableAndDottedKeys(t *testing.T) {
	inlineCfg, err := loadConfig(t, config.ProductDalgona, "sandbox = { mode = \"read-only\", network = \"deny\" }\n", "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, inlineCfg.Sandbox.Mode, config.SandboxReadOnly)
	requireConfigValue(t, inlineCfg.Sandbox.Network, config.SandboxNetworkDeny)

	dottedCfg, err := loadConfig(t, config.ProductDalgona, "sandbox.mode = \"off\"\nsandbox.on_unavailable = \"prompt-each\"\n", "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, dottedCfg.Sandbox.Mode, config.SandboxOff)
	requireConfigValue(t, dottedCfg.Sandbox.OnUnavailable, config.SandboxUnavailablePromptEach)
}

func TestLoad_sandboxFlagOverridesMode(t *testing.T) {
	configBody := "[sandbox]\nmode = \"off\"\nnetwork = \"deny\"\non_unavailable = \"fail\"\nwritable_roots = [\"/work\"]\n"
	cfg, err := loadConfig(t, config.ProductDalgona, configBody, "[sandbox]\nmode = \"workspace-write\"\n", config.Flags{Sandbox: "read-only"})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Sandbox.Mode, config.SandboxReadOnly)
	requireConfigValue(t, cfg.Sandbox.Network, config.SandboxNetworkDeny)
	requireConfigValue(t, cfg.Sandbox.OnUnavailable, config.SandboxUnavailableFail)
	if !slices.Equal(cfg.Sandbox.WritableRoots, []string{"/work"}) {
		t.Fatalf("writable_roots = %v, want [/work]", cfg.Sandbox.WritableRoots)
	}

	_, err = loadConfig(t, config.ProductDalgona, "", "", config.Flags{Sandbox: "bogus"})
	requireConfigError(t, err, "flags: sandbox.mode must be one of read-only, workspace-write, off")
}

func TestLoad_sandboxInvalidEnumsFailClosed(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		settings string
		want     string
	}{
		{
			name:   "config invalid mode",
			config: "[sandbox]\nmode = \"strict\"\n",
			want:   "config.toml:2: sandbox.mode must be one of read-only, workspace-write, off",
		},
		{
			name:     "settings invalid mode",
			settings: "\n[sandbox]\nmode = \"strict\"\n",
			want:     "settings.toml:3: sandbox.mode must be one of read-only, workspace-write, off",
		},
		{
			name:   "config invalid network",
			config: "[sandbox]\nnetwork = \"offline\"\n",
			want:   "config.toml:2: sandbox.network must be one of allow, deny",
		},
		{
			name:     "settings invalid network",
			settings: "[sandbox]\nnetwork = \"offline\"\n",
			want:     "settings.toml:2: sandbox.network must be one of allow, deny",
		},
		{
			name:   "config invalid on_unavailable",
			config: "[sandbox]\non_unavailable = \"ignore\"\n",
			want:   "config.toml:2: sandbox.on_unavailable must be one of adaptive, ask, prompt-each, allow, fail",
		},
		{
			name:     "settings inline invalid mode",
			settings: "\nsandbox = { mode = \"bad\" }\n",
			want:     "settings.toml:2: sandbox.mode must be one of read-only, workspace-write, off",
		},
		{
			name:   "unknown key inside sandbox table",
			config: "[sandbox]\nbogus = true\n",
			want:   "config.toml:2: unknown key \"sandbox.bogus\"",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := loadConfig(t, config.ProductDalgona, test.config, test.settings, config.Flags{})
			requireConfigError(t, err, test.want)
		})
	}
}

func TestLoad_sandboxLegacyKeysFailWithMigrationError(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		settings string
		want     string
	}{
		{
			name:   "config top-level sandbox",
			config: "sandbox = \"off\"\n",
			want:   "config.toml:1: top-level key \"sandbox\" was removed; move it to [sandbox] mode",
		},
		{
			name:     "settings top-level sandbox",
			settings: "\nsandbox = \"workspace-write\"\n",
			want:     "settings.toml:2: top-level key \"sandbox\" was removed; move it to [sandbox] mode",
		},
		{
			name:   "config top-level sandbox_writable_roots",
			config: "model = \"openai/gpt\"\nsandbox_writable_roots = [\"/work\"]\n",
			want:   "config.toml:2: top-level key \"sandbox_writable_roots\" was removed; move it to [sandbox] writable_roots",
		},
		{
			name:     "settings top-level sandbox_writable_roots",
			settings: "sandbox_writable_roots = []\n",
			want:     "settings.toml:1: top-level key \"sandbox_writable_roots\" was removed; move it to [sandbox] writable_roots",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := loadConfig(t, config.ProductDalgona, test.config, test.settings, config.Flags{})
			requireConfigError(t, err, test.want)
		})
	}

	multiline := "model = \"\"\"openai/gpt\nsandbox = \"off\"\nsandbox_writable_roots = [\"/tmp\"]\n\"\"\"\n"
	cfg, err := loadConfig(t, config.ProductDalgona, multiline, "", config.Flags{})
	if err != nil {
		t.Fatalf("multiline string containing legacy text failed: %v", err)
	}
	if !strings.Contains(cfg.Model, "sandbox = \"off\"") {
		t.Fatalf("model = %q", cfg.Model)
	}
}

func TestSandboxSettingsWithAndWrite(t *testing.T) {
	base := config.Config{
		Product: config.ProductDalgona,
		Sandbox: config.SandboxConfig{
			Mode:          config.SandboxWorkspaceWrite,
			Network:       config.SandboxNetworkAllow,
			OnUnavailable: config.SandboxUnavailableAdaptive,
		},
	}
	edited, err := base.With(
		config.SettingEdit{Key: "sandbox.mode", Value: "read-only"},
		config.SettingEdit{Key: "sandbox.network", Value: "deny"},
		config.SettingEdit{Key: "sandbox.on_unavailable", Value: "prompt-each"},
		config.SettingEdit{Key: "sandbox.writable_roots", Value: []string{"/a", "/b"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, edited.Sandbox.Mode, config.SandboxReadOnly)
	requireConfigValue(t, edited.Sandbox.Network, config.SandboxNetworkDeny)
	requireConfigValue(t, edited.Sandbox.OnUnavailable, config.SandboxUnavailablePromptEach)
	if !slices.Equal(edited.Sandbox.WritableRoots, []string{"/a", "/b"}) {
		t.Fatalf("writable_roots = %v", edited.Sandbox.WritableRoots)
	}
	requireConfigValue(t, edited.Setting("sandbox.mode"), any("read-only"))
	requireConfigValue(t, edited.Setting("sandbox.network"), any("deny"))
	requireConfigValue(t, edited.Setting("sandbox.on_unavailable"), any("prompt-each"))
	if got, ok := edited.Setting("sandbox.writable_roots").([]string); !ok || !slices.Equal(got, []string{"/a", "/b"}) {
		t.Fatalf("Setting(sandbox.writable_roots) = %#v", edited.Setting("sandbox.writable_roots"))
	}
	if got := edited.Setting("sandbox"); got != nil {
		t.Fatalf("Setting(sandbox) = %v, want nil", got)
	}

	for _, bad := range []struct {
		edit config.SettingEdit
		want string
	}{
		{edit: config.SettingEdit{Key: "sandbox", Value: "off"}, want: "top-level key \"sandbox\" was removed; use sandbox.mode"},
		{edit: config.SettingEdit{Key: "sandbox_writable_roots", Value: []string{"/a"}}, want: "top-level key \"sandbox_writable_roots\" was removed; use sandbox.writable_roots"},
		{edit: config.SettingEdit{Key: "sandbox.mode", Value: "strict"}, want: "sandbox.mode must be one of read-only, workspace-write, off"},
		{edit: config.SettingEdit{Key: "sandbox.network", Value: "offline"}, want: "sandbox.network must be one of allow, deny"},
		{edit: config.SettingEdit{Key: "sandbox.on_unavailable", Value: "ignore"}, want: "sandbox.on_unavailable must be one of adaptive, ask, prompt-each, allow, fail"},
		{edit: config.SettingEdit{Key: "sandbox.writable_roots", Value: "/a"}, want: "sandbox.writable_roots must be a list of strings"},
	} {
		_, withErr := base.With(bad.edit)
		requireConfigError(t, withErr, bad.want)
	}

	statusEdited, err := base.With(config.SettingEdit{Key: "status_hide", Value: []string{"sandbox"}})
	if err != nil {
		t.Fatalf("status_hide sandbox rejected: %v", err)
	}
	if !slices.Equal(statusEdited.StatusHide, []string{"sandbox"}) {
		t.Fatalf("status_hide = %v", statusEdited.StatusHide)
	}
}

func TestWriteSettings_sandboxTableRoundTrip(t *testing.T) {
	home := t.TempDir()
	writeConfigFile(t, home, "settings.toml", "[sandbox]\nnetwork = \"deny\"\n")
	if err := config.WriteSettings(home,
		config.SettingEdit{Key: "sandbox.mode", Value: "read-only"},
		config.SettingEdit{Key: "sandbox.on_unavailable", Value: "ask"},
		config.SettingEdit{Key: "sandbox.writable_roots", Value: []string{"/extra"}},
	); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DALGONA_HOME", home)
	cfg, err := config.Load(config.ProductDalgona, t.TempDir(), config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	requireConfigValue(t, cfg.Sandbox.Mode, config.SandboxReadOnly)
	requireConfigValue(t, cfg.Sandbox.Network, config.SandboxNetworkDeny)
	requireConfigValue(t, cfg.Sandbox.OnUnavailable, config.SandboxUnavailableAsk)
	if !slices.Equal(cfg.Sandbox.WritableRoots, []string{"/extra"}) {
		t.Fatalf("writable_roots = %v", cfg.Sandbox.WritableRoots)
	}
}

func TestWriteSettings_sandboxRejectsInvalidAndLegacy(t *testing.T) {
	home := t.TempDir()
	before := []byte("[sandbox]\nmode = \"read-only\"\n")
	writeConfigFile(t, home, "settings.toml", string(before))
	for _, edit := range []config.SettingEdit{
		{Key: "sandbox", Value: "off"},
		{Key: "sandbox_writable_roots", Value: []string{"/tmp"}},
		{Key: "sandbox.mode", Value: "strict"},
		{Key: "sandbox.network", Value: "offline"},
		{Key: "sandbox.on_unavailable", Value: "ignore"},
	} {
		if writeErr := config.WriteSettings(home, edit); writeErr == nil {
			t.Fatalf("WriteSettings(%s) succeeded, want error", edit.Key)
		}
		after, readErr := os.ReadFile(filepath.Join(home, "settings.toml"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !bytes.Equal(after, before) {
			t.Fatalf("settings.toml modified after rejected edit %s", edit.Key)
		}
	}

	legacyHome := t.TempDir()
	legacyRaw := []byte("sandbox = \"off\"\n")
	writeConfigFile(t, legacyHome, "settings.toml", string(legacyRaw))
	err := config.WriteSettings(legacyHome, config.SettingEdit{Key: "model", Value: "openai/gpt"})
	if err == nil || !strings.Contains(err.Error(), "move it to [sandbox] mode") {
		t.Fatalf("WriteSettings on legacy settings.toml error = %v", err)
	}
	afterLegacy, err := os.ReadFile(filepath.Join(legacyHome, "settings.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterLegacy, legacyRaw) {
		t.Fatalf("legacy settings.toml modified: %q", afterLegacy)
	}
}
