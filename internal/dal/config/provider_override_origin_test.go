package config_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestProviderErrorNamesLayerAndFieldLine(t *testing.T) {
	for _, field := range []struct{ key, valid, invalid string }{
		{"wire", "chat-completions", "grpc"},
		{"base_url", "https://old.test", "bad-url"},
		{"api_key_env", "OLD_KEY", "123-BAD"},
	} {
		base := fmt.Sprintf("[providers.acme]\n%s = %q\n", field.key, field.valid)
		bad := fmt.Sprintf("%s = %q", field.key, field.invalid)
		for _, form := range []struct{ body, line string }{
			{"\n\n[providers.acme]\n" + bad + "\n", "4"},
			{"[providers]\nacme = { " + bad + " }\n", "2"},
			{"providers = { acme = {\n\n" + bad + "\n} }\n", "3"},
		} {
			checkProviderOrigin(t, form.body, "", "config.toml:"+form.line+": providers.acme."+field.key)
			checkProviderOrigin(t, base, form.body, "settings.toml:"+form.line+": providers.acme."+field.key)
		}
	}
}

func checkProviderOrigin(t *testing.T, base, settings, want string) {
	t.Helper()
	_, err := loadConfig(t, config.ProductDalgona, base, settings, config.Flags{})
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want %q", err, want)
	}
}
