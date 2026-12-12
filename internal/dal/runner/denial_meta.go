package runner

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
)

type DenialMeta struct {
	Diagnosis  DenialDiagnosis
	siblings   map[string]jsontext.Value
	extensions map[string]jsontext.Value
}

type denialField struct {
	name     string
	value    *string
	optional bool
}

func (m *DenialMeta) fields() [4]denialField {
	return [4]denialField{
		{name: "kind", value: &m.Diagnosis.Kind},
		{name: "blocked_dir", value: &m.Diagnosis.BlockedDir, optional: true},
		{name: "raw_path", value: &m.Diagnosis.RawPath, optional: true},
		{name: "hint", value: &m.Diagnosis.Hint},
	}
}

func (f denialField) decode(fields map[string]jsontext.Value) (string, error) {
	if _, ok := fields[f.name]; f.optional && !ok {
		return "", nil
	}
	return fieldString(fields, f.name)
}

func DecodeDenialMeta(raw jsontext.Value) (*DenialMeta, error) {
	if raw.Kind() != jsontext.KindBeginObject {
		return nil, nil
	}
	if !bytes.Contains(raw, []byte(`"sandbox_denial"`)) && !bytes.Contains(raw, []byte(`\u`)) {
		return nil, nil
	}
	if !raw.IsValid() {
		return nil, errors.New("runner: invalid sandbox denial metadata")
	}
	fields, err := objectFields(raw)
	if err != nil {
		return nil, err
	}
	denial, ok := fields["sandbox_denial"]
	if !ok || denial.Kind() == jsontext.KindNull {
		return nil, nil
	}
	delete(fields, "sandbox_denial")
	meta := &DenialMeta{siblings: fields}
	if err := meta.decodeDiagnosis(denial); err != nil {
		return nil, fmt.Errorf("runner: decode sandbox_denial: %w", err)
	}
	return meta, nil
}

func (m *DenialMeta) decodeDiagnosis(raw jsontext.Value) error {
	fields, err := objectFields(raw)
	if err != nil {
		return err
	}
	for _, field := range m.fields() {
		*field.value, err = field.decode(fields)
		if err != nil {
			return fmt.Errorf("%s: %w", field.name, err)
		}
		delete(fields, field.name)
	}
	m.extensions = fields
	return nil
}

func (m DenialMeta) Encode() (jsontext.Value, error) {
	raw, err := encodeObject(func(enc *jsontext.Encoder) error {
		if err := enc.WriteToken(jsontext.String("sandbox_denial")); err != nil {
			return err
		}
		if err := enc.WriteToken(jsontext.BeginObject); err != nil {
			return err
		}
		if err := m.writeDiagnosis(enc); err != nil {
			return err
		}
		if err := enc.WriteToken(jsontext.EndObject); err != nil {
			return err
		}
		return writeDenialExtras(enc, m.siblings)
	})
	return bytes.TrimSuffix(raw, []byte("\n")), err
}

func (m *DenialMeta) writeDiagnosis(enc *jsontext.Encoder) error {
	for _, field := range m.fields() {
		if field.optional && *field.value == "" {
			continue
		}
		if err := writeString(enc, field.name, *field.value); err != nil {
			return err
		}
	}
	return writeDenialExtras(enc, m.extensions)
}

func writeDenialExtras(enc *jsontext.Encoder, fields map[string]jsontext.Value) error {
	for name, value := range fields {
		if err := writeRaw(enc, name, value); err != nil {
			return err
		}
	}
	return nil
}
