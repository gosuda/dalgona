package decide_test

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

func TestParse(t *testing.T) {
	t.Parallel()
	tests := []struct {
		input string
		want  decide.Spec
	}{
		{input: "decisions:openrouter/typesafe/jev-1.14", want: decide.Spec{Adapter: decide.AdapterDecisions, Model: "openrouter/typesafe/jev-1.14"}},
		{input: "decisions:typesafe/jev-latest", want: decide.Spec{Adapter: decide.AdapterDecisions, Model: "typesafe/jev-latest"}},
		{input: "llm:smol", want: decide.Spec{Adapter: decide.AdapterLLM, Model: "smol"}},
		{input: "llm:local/team/model", want: decide.Spec{Adapter: decide.AdapterLLM, Model: "local/team/model"}},
		{input: "llm:anthropic/claude-haiku-5-5", want: decide.Spec{Adapter: decide.AdapterLLM, Model: "anthropic/claude-haiku-5-5"}},
	}
	for _, test := range tests {
		got, err := decide.Parse(test.input)
		if err != nil {
			t.Fatalf("Parse(%q): %v", test.input, err)
		}
		if got != test.want {
			t.Errorf("Parse(%q) = %+v, want %+v", test.input, got, test.want)
		}
	}
}

func TestParseRejectsInvalidSpecs(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"", "smol", "decisions:", "llm:", "llm:local/", "llm:/model", "http:model", ":model", "decisions:unlisted/model", "decisions:openrouter", "decisions:typesafe/", "decisions:/x", "decisions:openai/model two"} {
		if _, err := decide.Parse(input); err == nil {
			t.Errorf("Parse(%q) succeeded", input)
		}
	}
}
