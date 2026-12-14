package app

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

func TestDecisionKeyPromptGivesVendorKeySourceOrFormat(t *testing.T) {
	for id, hint := range map[string]string{
		"typesafe":   "console.typesafe.ai/keys",
		"openrouter": "sk-or-v1-",
		"subq":       "console.subq.ai",
		"liquid":     "console.liquid.ai/dashboard/api-keys",
		"baseten":    "app.baseten.co/settings/api_keys",
		"perplexity": "pplx-",
		"google":     "aistudio.google.com/apikey",
		"inception":  "platform.inceptionlabs.ai/dashboard/api-keys",
		"openai":     "platform.openai.com/api-keys",
	} {
		if prompt := apiKeyPrompt(id); !strings.Contains(prompt, hint) {
			t.Errorf("%s prompt lacks %s: %q", id, hint, prompt)
		}
	}
}

func TestDecisionKeyPromptIdentifiesVendorAndCredential(t *testing.T) {
	for v := range decide.Vendors() {
		prompt := apiKeyPrompt(v.ID)
		if v.KeyHint == "" || !strings.Contains(prompt, v.Label) || !strings.Contains(prompt, v.KeyHint) {
			t.Errorf("%s missing vendor name or hint: %q", v.ID, prompt)
		}
		if !v.DecisionsOnly && !strings.Contains(prompt, "chat and the decision model") {
			t.Errorf("%s does not explain shared sign-in: %q", v.ID, prompt)
		}
	}
}

func TestLoginShowsDecisionKeyPromptBeforeReadingInput(t *testing.T) {
	for v := range decide.Vendors() {
		if v.ID == "openrouter" {
			continue
		}
		var out strings.Builder
		env := CLIEnv{Stdin: strings.NewReader(""), Stdout: &out}
		if err := Login(t.Context(), nil, v.ID, env); err == nil {
			t.Fatal("accepted empty input")
		}
		if out.String() != apiKeyPrompt(v.ID) {
			t.Errorf("%s missing vendor name or hint: %q", v.ID, out.String())
		}
	}
}
