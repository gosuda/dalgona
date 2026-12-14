package app

import (
	"os"
	"strings"
	"testing"
)

func TestCLIKeyEntryKeepsOpenRouterGuidanceOffPipes(t *testing.T) {
	terminal, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	var out strings.Builder
	env := CLIEnv{Stdin: terminal, Stdout: &out}
	request := loginRequest{provider: "openrouter", apiKey: "-", hasAPIKey: true}
	if _, err := env.readAPIKey(request); err == nil || out.String() != apiKeyPrompt(request.provider) {
		t.Errorf("explicit terminal prompt = %q, error = %v", out.String(), err)
	}
	out.Reset()
	env.Stdin = strings.NewReader("fixture\n")
	if key, err := env.readAPIKey(request); err != nil || key != "fixture" || out.Len() != 0 {
		t.Errorf("explicit pipe prompt = %q, error = %v", out.String(), err)
	}
	out.Reset()
	env.Stdin = strings.NewReader("fixture\n")
	if _, err := env.readAPIKey(loginRequest{provider: "openrouter"}); err != nil || out.String() != apiKeyPrompt(request.provider) {
		t.Errorf("remote prompt = %q, error = %v", out.String(), err)
	}
}
