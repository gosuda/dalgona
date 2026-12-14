package config_test

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func TestDeclarativeModelRejectsAutomaticEffort(t *testing.T) {
	const source = `[[providers]]
id = "acme"
base_url = "https://a.test/v1"
[providers.models.m1]
efforts = ["auto"]
`
	_, err := loadConfig(t, config.ProductDalgona, source, "", config.Flags{})
	if err == nil || !strings.Contains(err.Error(), `[models."acme/m1"] efforts entries must be one of low, medium, high, xhigh, max`) {
		t.Fatalf("automatic effort capability: %v, want model efforts validation error", err)
	}
}
