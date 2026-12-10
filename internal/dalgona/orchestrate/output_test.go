package orchestrate

import (
	"encoding/json/jsontext"
	"testing"
)

func TestOutputMatches(t *testing.T) {
	const verdict = `{"type":"object","properties":{"verdict":{"type":"string","enum":["ok","bad"]},"lines":{"type":"array","items":{"type":"integer"}}},"required":["verdict"],"additionalProperties":false}`
	const open = `{"type":"object","properties":{"n":{"type":"number"}}}`
	const mixed = `{"enum":[1,"a",null,{"k":[1,2]}]}`
	cases := []struct {
		name   string
		schema string
		output string
		want   bool
	}{
		{"empty schema accepts any json", `{}`, `[1,{"a":null}]`, true},
		{"empty schema rejects prose", `{}`, `The fix is done.`, false},
		{"empty output", `{}`, ``, false},
		{"surrounding whitespace", `{"type":"null"}`, " null\n", true},
		{"trailing value", `{}`, `{} {}`, false},
		{"fenced json", `{}`, "```json\n{}\n```", false},
		{"duplicate member", open, `{"n":1,"n":2}`, false},
		{"object", `{"type":"object"}`, `{}`, true},
		{"object given array", `{"type":"object"}`, `[]`, false},
		{"array", `{"type":"array"}`, `[]`, true},
		{"array given object", `{"type":"array"}`, `{}`, false},
		{"string", `{"type":"string"}`, `"x"`, true},
		{"string given number", `{"type":"string"}`, `1`, false},
		{"number", `{"type":"number"}`, `1.5`, true},
		{"number given string", `{"type":"number"}`, `"1.5"`, false},
		{"integer", `{"type":"integer"}`, `-7`, true},
		{"integer with zero fraction", `{"type":"integer"}`, `2.0`, true},
		{"integer given fraction", `{"type":"integer"}`, `2.5`, false},
		{"integer given a fraction below float precision", `{"type":"integer"}`, `1.0000000000000001`, false},
		{"integer above float precision", `{"type":"integer"}`, `9007199254740993`, true},
		{"integer past the float range", `{"type":"integer"}`, `1e400`, true},
		{"fraction past the float range", `{"type":"integer"}`, `1e-400`, false},
		{"integer from a negative exponent", `{"type":"integer"}`, `100e-2`, true},
		{"fraction from a negative exponent", `{"type":"integer"}`, `100e-3`, false},
		{"integer from a fraction and exponent", `{"type":"integer"}`, `-1.5E+1`, true},
		{"negative zero fraction", `{"type":"integer"}`, `-0.000`, true},
		{"integer exponent past int range", `{"type":"integer"}`, `2e99999999999999999999`, true},
		{"fraction exponent past int range", `{"type":"integer"}`, `2e-99999999999999999999`, false},
		{"integer given string", `{"type":"integer"}`, `"2"`, false},
		{"boolean true", `{"type":"boolean"}`, `true`, true},
		{"boolean false", `{"type":"boolean"}`, `false`, true},
		{"boolean given null", `{"type":"boolean"}`, `null`, false},
		{"null", `{"type":"null"}`, `null`, true},
		{"null given false", `{"type":"null"}`, `false`, false},
		{"enum number", mixed, `1`, true},
		{"enum number in another form", mixed, `1.0`, true},
		{"enum string", mixed, `"a"`, true},
		{"enum null", mixed, `null`, true},
		{"enum object", mixed, `{ "k" : [1, 2] }`, true},
		{"enum object with other order", mixed, `{"k":[2,1]}`, false},
		{"enum miss", mixed, `2`, false},
		{"enum string given number text", mixed, `"1"`, false},
		{"valid object", verdict, `{"verdict":"ok","lines":[1,2]}`, true},
		{"optional member omitted", verdict, `{"verdict":"bad"}`, true},
		{"missing required member", verdict, `{"lines":[1]}`, false},
		{"member outside enum", verdict, `{"verdict":"maybe"}`, false},
		{"member of wrong type", verdict, `{"verdict":1}`, false},
		{"additional member", verdict, `{"verdict":"ok","extra":1}`, false},
		{"bad array item", verdict, `{"verdict":"ok","lines":[1,"two"]}`, false},
		{"empty array", verdict, `{"verdict":"ok","lines":[]}`, true},
		{"wrong root type", verdict, `["ok"]`, false},
		{"open object keeps unknown members", open, `{"n":1,"other":"x"}`, true},
		{"open object checks known members", open, `{"n":"1"}`, false},
		{"items do not constrain a number", `{"items":{"type":"string"}}`, `5`, true},
		{"properties do not constrain an array", `{"properties":{"a":{"type":"string"}},"required":["a"]}`, `[]`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkSchemaNode(jsontext.Value(tc.schema), 0); err != nil {
				t.Fatalf("schema %s is outside the keyword subset: %v", tc.schema, err)
			}
			if got := OutputMatches(jsontext.Value(tc.schema), tc.output); got != tc.want {
				t.Fatalf("OutputMatches(%s, %q) = %v, want %v", tc.schema, tc.output, got, tc.want)
			}
		})
	}
}
