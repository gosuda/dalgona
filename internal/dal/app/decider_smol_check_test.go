package app

import (
	"encoding/json/jsontext"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
)

func TestDeciderSmolCheckContinuesPastUnavailableTierModel(t *testing.T) {
	const flash = "glm-5.3-flash"
	catalog := &judgeCatalog{answers: []string{flash}, configure: func(cfg *config.Config) {
		cfg.Providers["google"] = cfg.Providers["local"]
		cfg.Providers["zai"] = cfg.Providers["local"]
	}}
	j := catalog.judges(t, "llm:smol", "")
	client, err := j.roles.current().PrimaryDecisionClient(t.Context(), decide.Spec{Adapter: decide.AdapterLLM, Model: "smol"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Ask(t.Context(), jsontext.Value(`{}`), map[string]decide.Question{"reversible": {Type: decide.TypeNoul}})
	if err != nil || result.Model != "zai/"+flash {
		t.Fatalf("Smol check missed available tier model: %+v, %v", result, err)
	}
	catalog.requireRequests(t, false, "gemini-3.5-flash-lite", flash)
}
