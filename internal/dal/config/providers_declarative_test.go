package config_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestDeclarativeProvidersArrayAllWiresAndModelOverrides(t *testing.T) {
	body := `
[[providers]]
id = "acme"
wire = "openai-responses"
base_url = "https://llm.acme.internal/v1"
api_key_env = "ACME_API_KEY"

[providers.models.acme-coder]
context_window = 262144
max_output = 32768
efforts = ["low", "medium", "high"]
images = true
tool_choice = false
input_usd_per_mtok = 1.5
output_usd_per_mtok = 6.0

[[providers]]
id = "claude-proxy"
wire = "anthropic-messages"
base_url = "https://proxy.acme.internal/anthropic/v1"
api_key_env = "PROXY_ANTHROPIC_KEY"

[[providers]]
id = "local-vllm"
wire = "chat-completions"
base_url = "http://127.0.0.1:8000/v1"
`
	cfg, err := loadConfig(t, config.ProductDalgona, body, "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	wantAcme := config.ProviderSpec{Wire: config.WireOpenAIResponses, BaseURL: "https://llm.acme.internal/v1", APIKeyEnv: "ACME_API_KEY"} //nolint:gosec // G101: environment variable name in test config
	if cfg.Providers["acme"] != wantAcme {
		t.Fatalf("acme provider = %+v, want %+v", cfg.Providers["acme"], wantAcme)
	}
	if cfg.Providers["claude-proxy"].Wire != config.WireAnthropicMessages || cfg.Providers["local-vllm"].Wire != config.WireChatCompletions {
		t.Fatalf("wires = %+v", cfg.Providers)
	}
	checkAcmeCoderSpec(t, cfg.Models["acme/acme-coder"])
}

func checkAcmeCoderSpec(t *testing.T, modelSpec config.ModelSpec) {
	t.Helper()
	if modelSpec.ContextWindow != 262144 || modelSpec.MaxOutput != 32768 || !slices.Equal(modelSpec.Efforts, []string{"low", "medium", "high"}) {
		t.Fatalf("modelSpec = %+v", modelSpec)
	}
	checkAcmeCoderFlagsAndPrice(t, modelSpec)
}

func checkAcmeCoderFlagsAndPrice(t *testing.T, modelSpec config.ModelSpec) {
	t.Helper()
	if modelSpec.Images == nil || !*modelSpec.Images || modelSpec.ToolChoice == nil || *modelSpec.ToolChoice {
		t.Fatalf("modelSpec bools = images:%v tool_choice:%v", modelSpec.Images, modelSpec.ToolChoice)
	}
	if modelSpec.Price == nil || modelSpec.Price.InputMicros != 1_500_000 || modelSpec.Price.OutputMicros != 6_000_000 {
		t.Fatalf("modelSpec price = %+v", modelSpec.Price)
	}
}

func TestDeclarativeProvidersSettingsOverridesConfigLayer(t *testing.T) {
	base := `
[[providers]]
id = "acme"
wire = "chat-completions"
base_url = "https://old.acme.internal/v1"
api_key_env = "OLD_KEY"
`
	override := `
[[providers]]
id = "acme"
wire = "openai-responses"
base_url = "https://new.acme.internal/v1"
api_key_env = "NEW_KEY"
`
	cfg, err := loadConfig(t, config.ProductDalgona, base, override, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.Providers["acme"]
	if got.Wire != config.WireOpenAIResponses || got.BaseURL != "https://new.acme.internal/v1" || got.APIKeyEnv != "NEW_KEY" {
		t.Fatalf("overridden provider = %+v", got)
	}
}

func TestQuotedProviderTableDoesNotReplaceWireOrigin(t *testing.T) {
	base := "[providers.acme]\nbase_url = \"https://old.test\"\nwire = \"grpc\"\n"
	override := "[providers.\"Acme.wire\"]\nbase_url = \"https://new.test\"\n"
	for _, body := range []string{override, strings.ToLower(override)} {
		_, err := loadConfig(t, config.ProductDalgona, base, body, config.Flags{})
		requireConfigError(t, err, "config.toml:3: providers.acme.wire must be one of chat-completions, openai-responses, anthropic-messages")
	}
}

func TestMixedCaseProviderErrorsUseOverridingFieldLines(t *testing.T) {
	base := "[providers.acme]\nbase_url = \"https://old.test\"\n"
	override := "\n[providers.Acme]\nbase_url = \"not-a-url\"\nwire = \"grpc\"\napi_key_env = \"123-BAD\"\n"
	_, err := loadConfig(t, config.ProductDalgona, base, override, config.Flags{})
	for _, want := range []string{"settings.toml:3: providers.acme.base_url", "settings.toml:4: providers.acme.wire", "settings.toml:5: providers.acme.api_key_env"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want substring %q", err, want)
		}
	}
}

func TestDeclarativeProvidersValidationErrorsIncludeFileAndLine(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want string
	}{
		{
			name: "unknown key inside declarative provider",
			toml: "[[providers]]\nid = \"acme\"\nbase_url = \"https://a.test/v1\"\nbogus = 1\n",
			want: `config.toml:4: unknown key "providers.bogus"`,
		},
		{
			name: "missing id",
			toml: "\n[[providers]]\nbase_url = \"https://a.test/v1\"\n",
			want: "config.toml:2: [[providers]] entry requires a non-empty id",
		},
		{
			name: "duplicate id in same file",
			toml: "[[providers]]\nid = \"acme\"\nbase_url = \"https://a.test/v1\"\n\n[[providers]]\nid = \"acme\"\nbase_url = \"https://b.test/v1\"\n",
			want: `config.toml:5: duplicate provider id "acme"`,
		},
		{
			name: "invalid wire",
			toml: "[[providers]]\nid = \"acme\"\nwire = \"grpc\"\nbase_url = \"https://a.test/v1\"\n",
			want: "config.toml:3: providers.acme.wire must be one of chat-completions, openai-responses, anthropic-messages",
		},
		{
			name: "missing base_url",
			toml: "[[providers]]\nid = \"acme\"\nwire = \"openai-responses\"\n",
			want: "config.toml:1: providers.acme requires base_url",
		},
		{
			name: "invalid api_key_env",
			toml: "[[providers]]\nid = \"acme\"\nbase_url = \"https://a.test/v1\"\napi_key_env = \"123-BAD\"\n",
			want: "config.toml:4: providers.acme.api_key_env must be a valid environment variable name",
		},
		{
			name: "invalid nested model effort",
			toml: "[[providers]]\nid = \"acme\"\nbase_url = \"https://a.test/v1\"\n[providers.models.m1]\nefforts = [\"turbo\"]\n",
			want: `config.toml:5: [models."acme/m1"] efforts entries must be one of low, medium, high, xhigh, max`,
		},
		{
			name: "nested model price requires pair",
			toml: "[[providers]]\nid = \"acme\"\nbase_url = \"https://a.test/v1\"\n[providers.models.m1]\ninput_usd_per_mtok = 1.0\n",
			want: `config.toml:4: [models."acme/m1"] input_usd_per_mtok and output_usd_per_mtok must be set together`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadConfig(t, config.ProductDalgona, tc.toml, "", config.Flags{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestWriteSettingsPreservesDeclarativeProviders(t *testing.T) {
	home := t.TempDir()
	initial := "[[providers]]\nid = \"acme\"\nwire = \"openai-responses\"\nbase_url = \"https://acme.test/v1\"\n"
	if err := os.WriteFile(filepath.Join(home, "settings.toml"), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSettings(home, config.SettingEdit{Key: "model", Value: "acme/m1"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DALGONA_HOME", home)
	cfg, err := config.Load(config.ProductDalgona, home, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "acme/m1" || cfg.Providers["acme"].Wire != config.WireOpenAIResponses {
		t.Fatalf("cfg = model:%q provider:%+v", cfg.Model, cfg.Providers["acme"])
	}
}

func TestDeclarativeProvidersIDsAreCaseInsensitive(t *testing.T) {
	const envName = "ACME_API_KEY"
	body := "[[providers]]\nid = \"Acme\"\nwire = \"openai-responses\"\nbase_url = \"https://llm.acme.test/v1\"\napi_key_env = \"" + envName + "\"\n\n[providers.models.Coder]\ncontext_window = 1000\n"
	cfg, err := loadConfig(t, config.ProductDalgona, body, "", config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	want := config.ProviderSpec{Wire: config.WireOpenAIResponses, BaseURL: "https://llm.acme.test/v1", APIKeyEnv: envName}
	if cfg.Providers["acme"] != want {
		t.Fatalf("acme provider = %+v, want %+v", cfg.Providers["acme"], want)
	}
	if _, ok := cfg.Providers["Acme"]; ok {
		t.Fatalf("Providers[\"Acme\"] present, providers = %+v", cfg.Providers)
	}
	if got := cfg.Models["acme/Coder"].ContextWindow; got != 1000 {
		t.Fatalf("acme/Coder context_window = %d, want 1000 (models = %+v)", got, cfg.Models)
	}
}

func TestDeclarativeProvidersDuplicateIDsDifferingInCaseRejected(t *testing.T) {
	cases := []string{
		"[[providers]]\nid = \"Acme\"\nbase_url = \"https://a.test/v1\"\n\n[[providers]]\nid = \"acme\"\nbase_url = \"https://b.test/v1\"\n",
		"[[providers]]\nid = \"acme\"\nbase_url = \"https://a.test/v1\"\n\n[[providers]]\nid = \"Acme\"\nbase_url = \"https://b.test/v1\"\n",
	}
	for _, tc := range cases {
		_, err := loadConfig(t, config.ProductDalgona, tc, "", config.Flags{})
		requireConfigError(t, err, "config.toml:5: duplicate provider id \"acme\"")
	}
}
