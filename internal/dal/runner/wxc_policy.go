package runner

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode"
)

const wxcPolicyVersion = 2

type wxcPolicy struct {
	Version        int      `json:"version"`
	ReadonlyPaths  []string `json:"readonlyPaths"`
	ReadwritePaths []string `json:"readwritePaths"`
	Network        string   `json:"network"`
	CaptureDenials bool     `json:"captureDenials,omitzero"`
}

type wxcProbeResult struct {
	Supported bool   `json:"supported"`
	Backend   string `json:"backend"`
	Version   string `json:"version,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func buildWXCPolicy(sandbox Sandbox, readonlyPaths []string, captureDenials bool) (wxcPolicy, error) {
	network, err := normalizeNetworkMode(sandbox.Network)
	if err != nil {
		return wxcPolicy{}, err
	}
	ro := nonNilStrings(readonlyPaths)
	switch sandbox.Mode {
	case SandboxOff:
		return wxcPolicy{}, errors.New("runner: wxc policy requires a confined sandbox mode")
	case SandboxReadOnly:
		return wxcPolicy{
			Version:        wxcPolicyVersion,
			ReadonlyPaths:  ro,
			ReadwritePaths: []string{},
			Network:        string(network),
			CaptureDenials: captureDenials,
		}, nil
	case SandboxWorkspaceWrite:
		if err := validateWXCPaths(sandbox.WritableRoots); err != nil {
			return wxcPolicy{}, err
		}
		return wxcPolicy{
			Version:        wxcPolicyVersion,
			ReadonlyPaths:  ro,
			ReadwritePaths: nonNilStrings(sandbox.WritableRoots),
			Network:        string(network),
			CaptureDenials: captureDenials,
		}, nil
	}
	return wxcPolicy{}, fmt.Errorf("runner: unsupported Windows sandbox mode %q", sandbox.Mode)
}

func validateWXCPaths(paths []string) error {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			return errors.New("runner: empty wxc writable path")
		}
		if strings.IndexFunc(p, unicode.IsControl) >= 0 {
			return fmt.Errorf("runner: wxc writable path %q contains a control character", p)
		}
	}
	return nil
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}

func encodeWXCPolicy(policy wxcPolicy) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeWXCPolicy(jsontext.NewEncoder(&buf), policy); err != nil {
		return nil, fmt.Errorf("runner: encode wxc policy: %w", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func writeWXCPolicy(enc *jsontext.Encoder, policy wxcPolicy) error {
	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}
	if err := writeInt(enc, "version", int64(policy.Version)); err != nil {
		return err
	}
	if err := writeStringArray(enc, "readonlyPaths", policy.ReadonlyPaths); err != nil {
		return err
	}
	if err := writeStringArray(enc, "readwritePaths", policy.ReadwritePaths); err != nil {
		return err
	}
	if err := writeString(enc, "network", policy.Network); err != nil {
		return err
	}
	if policy.CaptureDenials {
		if err := writeBool(enc, "captureDenials", true); err != nil {
			return err
		}
	}
	return enc.WriteToken(jsontext.EndObject)
}

func decodeWXCProbe(raw []byte) (wxcProbeResult, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := dec.ReadToken()
	if err != nil {
		return wxcProbeResult{}, err
	}
	kind := start.Kind()
	if kind != jsontext.KindNull && kind != jsontext.KindBeginObject {
		return wxcProbeResult{}, errors.New("expected probe object")
	}
	var result wxcProbeResult
	if kind == jsontext.KindBeginObject {
		for dec.PeekKind() != jsontext.KindEndObject {
			if err := readWXCProbeField(dec, &result); err != nil {
				return wxcProbeResult{}, err
			}
		}
		if _, err := dec.ReadToken(); err != nil {
			return wxcProbeResult{}, err
		}
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return wxcProbeResult{}, errors.New("unexpected data after probe")
	}
	return result, nil
}

func readWXCProbeField(dec *jsontext.Decoder, result *wxcProbeResult) error {
	key, err := dec.ReadToken()
	if err != nil {
		return err
	}
	name := key.String()
	value, err := dec.ReadValue()
	if err != nil {
		return err
	}
	if value.Kind() == jsontext.KindNull {
		return nil
	}
	switch name {
	case "supported":
		result.Supported, err = valueBool(value)
	case "backend":
		result.Backend, err = valueString(value)
	case "version":
		result.Version, err = valueString(value)
	case "reason":
		result.Reason, err = valueString(value)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func parseWXCProbe(raw []byte) (wxcProbeResult, error) {
	result, err := decodeWXCProbe(raw)
	if err != nil {
		return wxcProbeResult{}, fmt.Errorf("runner: decode wxc-exec --probe: %w", err)
	}
	backend := strings.TrimSpace(result.Backend)
	lower := strings.ToLower(backend)
	if strings.Contains(lower, "appcontainer") || strings.Contains(lower, "acl") || strings.Contains(lower, "token") {
		return wxcProbeResult{}, fmt.Errorf("runner: wxc-exec fallback backend %q rejected; native ProcessContainer required", backend)
	}
	if !result.Supported {
		reason := strings.TrimSpace(result.Reason)
		if reason == "" {
			reason = "ProcessContainer unsupported"
		}
		return wxcProbeResult{}, fmt.Errorf("runner: wxc-exec probe unsupported: %s", reason)
	}
	if !strings.EqualFold(backend, "ProcessContainer") {
		return wxcProbeResult{}, fmt.Errorf("runner: wxc-exec backend %q rejected; native ProcessContainer required", backend)
	}
	result.Backend = backend
	return result, nil
}
