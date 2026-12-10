package orchestrate

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strconv"
	"strings"
)

func OutputMatches(schema jsontext.Value, output string) bool {
	value := jsontext.Value(strings.TrimSpace(output))
	return value.IsValid() && matchesSchema(schema, value)
}

func matchesSchema(schema, value jsontext.Value) bool {
	fields, err := decodeSchemaMembers(schema)
	if err != nil {
		return false
	}
	if raw, ok := fields["type"]; ok && !hasType(raw, value) {
		return false
	}
	if raw, ok := fields["enum"]; ok && !inEnum(raw, value) {
		return false
	}
	if value.Kind() == jsontext.KindBeginObject {
		return objectMatches(fields, value)
	}
	if value.Kind() == jsontext.KindBeginArray {
		return itemsMatch(fields, value)
	}
	return true
}

var typeKinds = map[string][]jsontext.Kind{
	"object":  {jsontext.KindBeginObject},
	"array":   {jsontext.KindBeginArray},
	"string":  {jsontext.KindString},
	"number":  {jsontext.KindNumber},
	"integer": {jsontext.KindNumber},
	"boolean": {jsontext.KindTrue, jsontext.KindFalse},
	"null":    {jsontext.KindNull},
}

func hasType(raw, value jsontext.Value) bool {
	name, err := decodeJSONString(raw)
	if err != nil {
		return false
	}
	if !slices.Contains(typeKinds[name], value.Kind()) {
		return false
	}
	return name != "integer" || integral(value)
}

func integral(value jsontext.Value) bool {
	number := strings.TrimPrefix(string(value), "-")
	exponent := 0
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		e, err := strconv.Atoi(number[i+1:])
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return false
		}
		exponent, number = e, number[:i]
	}
	whole, fraction, _ := strings.Cut(number, ".")
	digits := strings.TrimRight(whole+fraction, "0")
	return strings.Trim(digits, "0") == "" || exponent >= len(digits)-len(whole)
}

func inEnum(raw, value jsontext.Value) bool {
	allowed, ok := arrayElements(raw)
	if !ok {
		return false
	}
	want, ok := canonical(value)
	if !ok {
		return false
	}
	for _, candidate := range allowed {
		if got, valid := canonical(candidate); valid && bytes.Equal(got, want) {
			return true
		}
	}
	return false
}

func canonical(value jsontext.Value) (jsontext.Value, bool) {
	out := jsontext.Value(bytes.Clone(value))
	return out, out.Canonicalize() == nil
}

func arrayElements(raw jsontext.Value) ([]jsontext.Value, bool) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.ReadToken()
	if err != nil || token.Kind() != jsontext.KindBeginArray {
		return nil, false
	}
	var elements []jsontext.Value
	for decoder.PeekKind() != jsontext.KindEndArray {
		element, err := decoder.ReadValue()
		if err != nil {
			return nil, false
		}
		elements = append(elements, bytes.Clone(element))
	}
	return elements, true
}

func anyMember(map[string]jsontext.Value, string) error {
	return nil
}

func objectMatches(fields map[string]jsontext.Value, value jsontext.Value) bool {
	members, err := decodeMemberFields(value, anyMember)
	if err != nil {
		return false
	}
	var required []string
	if raw, ok := fields["required"]; ok && decodeStringArrayBytes(raw, &required) != nil {
		return false
	}
	for _, name := range required {
		if _, present := members[name]; !present {
			return false
		}
	}
	return membersMatch(fields, members)
}

func membersMatch(fields, members map[string]jsontext.Value) bool {
	var properties map[string]jsontext.Value
	if raw, ok := fields["properties"]; ok {
		var err error
		if properties, err = decodeMemberFields(raw, anyMember); err != nil {
			return false
		}
	}
	_, closed := fields["additionalProperties"]
	for name, member := range members {
		schema, known := properties[name]
		if !known && closed {
			return false
		}
		if known && !matchesSchema(schema, member) {
			return false
		}
	}
	return true
}

func itemsMatch(fields map[string]jsontext.Value, value jsontext.Value) bool {
	schema, ok := fields["items"]
	if !ok {
		return true
	}
	elements, ok := arrayElements(value)
	if !ok {
		return false
	}
	for _, element := range elements {
		if !matchesSchema(schema, element) {
			return false
		}
	}
	return true
}
