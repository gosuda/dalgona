package runner

import (
	"encoding/json/v2"
	"errors"
	"fmt"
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
	data, err := json.Marshal(policy)
	if err != nil {
		return nil, fmt.Errorf("runner: encode wxc policy: %w", err)
	}
	return data, nil
}

func parseWXCProbe(raw []byte) (wxcProbeResult, error) {
	var result wxcProbeResult
	if err := json.Unmarshal(raw, &result); err != nil {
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
