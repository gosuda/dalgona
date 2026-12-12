package runner

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
)

func writeCapabilities(enc *jsontext.Encoder, caps Capabilities) error {
	if err := enc.WriteToken(jsontext.String("capabilities")); err != nil {
		return err
	}
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	if err := writeString(enc, "backend", caps.Backend); err != nil {
		return err
	}
	if err := writeBool(enc, "available", caps.Available); err != nil {
		return err
	}
	if err := writeOptionalString(enc, "unavailable_cause", caps.UnavailableCause); err != nil {
		return err
	}
	if len(caps.Modes) > 0 {
		if err := writeStringArray(enc, "modes", caps.Modes); err != nil {
			return err
		}
	}
	if err := writeCapabilityDetails(enc, caps); err != nil {
		return err
	}
	return enc.WriteToken(jsontext.EndObject)
}

func writeCapabilityDetails(enc *jsontext.Encoder, caps Capabilities) error {
	if err := writeString(enc, "network_enforcement", caps.NetworkEnforcement); err != nil {
		return err
	}
	if err := writeOptionalString(enc, "network_detail", caps.NetworkDetail); err != nil {
		return err
	}
	if err := writeOptionalString(enc, "socket_isolation", caps.SocketIsolation); err != nil {
		return err
	}
	if caps.OuterSandbox {
		if err := writeBool(enc, "outer_sandbox", true); err != nil {
			return err
		}
	}
	if err := writeOptionalString(enc, "outer_sandbox_reason", caps.OuterSandboxReason); err != nil {
		return err
	}
	return writeOptionalString(enc, "detail", caps.Detail)
}

func writeOptionalString(enc *jsontext.Encoder, key, value string) error {
	if value == "" {
		return nil
	}
	return writeString(enc, key, value)
}

func decodeCapabilities(raw jsontext.Value) (Capabilities, error) {
	fields, err := objectFields(raw)
	if err != nil {
		return Capabilities{}, err
	}
	var caps Capabilities
	for name, value := range fields {
		if value.Kind() == jsontext.KindNull {
			continue
		}
		switch name {
		case "available":
			caps.Available, err = valueBool(value)
		case "outer_sandbox":
			caps.OuterSandbox, err = valueBool(value)
		case "modes":
			caps.Modes, err = decodeCapabilityModes(value)
		default:
			err = readCapabilityString(&caps, name, value)
		}
		if err != nil {
			return Capabilities{}, fmt.Errorf("%s: %w", name, err)
		}
	}
	return caps, nil
}

func readCapabilityString(caps *Capabilities, name string, raw jsontext.Value) error {
	var err error
	switch name {
	case "backend":
		caps.Backend, err = valueString(raw)
	case "unavailable_cause":
		caps.UnavailableCause, err = valueString(raw)
	case "network_enforcement":
		caps.NetworkEnforcement, err = valueString(raw)
	case "network_detail":
		caps.NetworkDetail, err = valueString(raw)
	case "socket_isolation":
		caps.SocketIsolation, err = valueString(raw)
	case "outer_sandbox_reason":
		caps.OuterSandboxReason, err = valueString(raw)
	case "detail":
		caps.Detail, err = valueString(raw)
	}
	return err
}

func decodeCapabilityModes(raw jsontext.Value) ([]SandboxMode, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := dec.ReadToken()
	if err != nil || start.Kind() != jsontext.KindBeginArray {
		return nil, errInvalidParams
	}
	modes := []SandboxMode{}
	for dec.PeekKind() != jsontext.KindEndArray {
		mode, err := dec.ReadToken()
		if err != nil {
			return nil, errInvalidParams
		}
		if mode.Kind() == jsontext.KindNull {
			modes = append(modes, "")
			continue
		}
		if mode.Kind() != jsontext.KindString {
			return nil, errInvalidParams
		}
		modes = append(modes, SandboxMode(mode.String()))
	}
	if _, err := dec.ReadToken(); err != nil {
		return nil, errInvalidParams
	}
	return modes, nil
}
