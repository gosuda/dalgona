package runner

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type DenialDiagnosis struct {
	Kind       string `json:"kind"`
	BlockedDir string `json:"blocked_dir,omitempty"`
	RawPath    string `json:"raw_path,omitempty"`
	Hint       string `json:"hint"`
}

var (
	unixPathPattern    = regexp.MustCompile(`(?m)(?:^|[\s:'"(])((?:/[^\s:'"(),;]+)+)`)
	windowsPathPattern = regexp.MustCompile(`(?m)(?:^|[\s:'"(])([A-Za-z]:\\[^\s:'"(),;]+)`)
)

var denialTextMarkers = [...]string{
	"permission denied",
	"operation not permitted",
	"eacces",
	"eperm",
	"read-only file system",
	"access is denied",
	"0x80070005",
	"sec_e_no_credentials",
	"0x8009030e",
	"unauthorizedaccessexception",
}

func ClassifyDenial(exitCode int, outputTail []byte, policy Sandbox) *DenialDiagnosis {
	if exitCode == 0 || len(outputTail) == 0 || policy.Mode == SandboxOff || policy.Mode == "" {
		return nil
	}
	if diag := classifyMXCDenial(outputTail, policy); diag != nil {
		return diag
	}
	text := string(outputTail)
	kind, matched := matchDenialMarker(text)
	if !matched {
		return nil
	}
	rawPath, blockedDir := extractBlockedDir(text, policy.WritableRoots)
	return &DenialDiagnosis{
		Kind:       kind,
		BlockedDir: blockedDir,
		RawPath:    rawPath,
		Hint:       formatDenialHint(policy, blockedDir, kind),
	}
}

func classifyMXCDenial(outputTail []byte, policy Sandbox) *DenialDiagnosis {
	for line := range strings.SplitSeq(string(outputTail), "\n") {
		if diag := parseMXCDenialLine(line, policy); diag != nil {
			return diag
		}
	}
	return nil
}

func parseMXCDenialLine(line string, policy Sandbox) *DenialDiagnosis {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return nil
	}
	if !strings.Contains(trimmed, `"denials"`) && !strings.Contains(trimmed, `\u`) {
		return nil
	}
	for _, path := range decodeMXCDenialPaths(jsontext.Value(trimmed)) {
		dir := candidateBlockedDir(path)
		if pathWithinWritableRoots(dir, policy.WritableRoots) {
			continue
		}
		return &DenialDiagnosis{
			Kind:       "mxc-denial",
			BlockedDir: dir,
			RawPath:    path,
			Hint:       formatDenialHint(policy, dir, "mxc-denial"),
		}
	}
	return nil
}

func decodeMXCDenialPaths(raw jsontext.Value) []string {
	if !raw.IsValid() {
		return nil
	}
	fields, err := objectFields(raw)
	if err != nil {
		return nil
	}
	dec := jsontext.NewDecoder(bytes.NewReader(fields["denials"]))
	start, err := dec.ReadToken()
	if err != nil || start.Kind() != jsontext.KindBeginArray {
		return nil
	}
	var paths []string
	for dec.PeekKind() != jsontext.KindEndArray {
		path, err := readMXCDenialPath(dec)
		if err != nil {
			return nil
		}
		if path != "" {
			paths = append(paths, path)
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return nil
	}
	return paths
}

func readMXCDenialPath(dec *jsontext.Decoder) (string, error) {
	entry, err := dec.ReadValue()
	if err != nil {
		return "", err
	}
	fields, err := paramsFields(entry)
	if err != nil {
		return "", err
	}
	for _, key := range [...]string{"operation", "status"} {
		if value, ok := fields[key]; ok && value.Kind() != jsontext.KindNull && value.Kind() != jsontext.KindString {
			return "", errInvalidParams
		}
	}
	return optionalString(fields, "path")
}

func matchDenialMarker(text string) (string, bool) {
	lower := strings.ToLower(text)
	for _, marker := range denialTextMarkers {
		if strings.Contains(lower, marker) {
			return denialKind(marker), true
		}
	}
	return "", false
}

func denialKind(marker string) string {
	switch marker {
	case "0x80070005", "access is denied", "unauthorizedaccessexception":
		return "win32-access-denied"
	case "sec_e_no_credentials", "0x8009030e":
		return "win32-no-credentials"
	default:
		return "filesystem-or-sandbox-denied"
	}
}

func extractBlockedDir(text string, writableRoots []string) (string, string) {
	for line := range strings.SplitSeq(text, "\n") {
		if _, ok := matchDenialMarker(line); !ok {
			continue
		}
		if raw, dir, ok := findOutsidePathInLine(line, writableRoots); ok {
			return raw, dir
		}
	}
	return "", ""
}

func findOutsidePathInLine(line string, writableRoots []string) (string, string, bool) {
	for _, pattern := range []*regexp.Regexp{windowsPathPattern, unixPathPattern} {
		for _, match := range pattern.FindAllStringSubmatch(line, -1) {
			raw := strings.TrimRight(match[1], ".:,;\"')")
			if raw == "" {
				continue
			}
			dir := candidateBlockedDir(raw)
			if !pathWithinWritableRoots(dir, writableRoots) {
				return raw, dir, true
			}
		}
	}
	return "", "", false
}

func candidateBlockedDir(raw string) string {
	if isWindowsDrivePath(raw) {
		return windowsPathDir(raw)
	}
	cleaned := filepath.Clean(raw)
	if info, err := os.Stat(cleaned); err == nil && info.IsDir() {
		return cleaned
	}
	return filepath.Dir(cleaned)
}

func isWindowsDrivePath(path string) bool {
	return len(path) >= 3 && path[1] == ':' && path[2] == '\\'
}

func windowsPathDir(path string) string {
	trimmed := strings.TrimRight(path, `\`)
	idx := strings.LastIndexByte(trimmed, '\\')
	if idx <= 2 {
		if len(trimmed) >= 3 {
			return trimmed[:3]
		}
		return trimmed
	}
	return trimmed[:idx]
}

func formatDenialHint(policy Sandbox, blockedDir, kind string) string {
	switch policy.Mode {
	case SandboxReadOnly:
		if blockedDir != "" {
			return fmt.Sprintf("[sandbox] blocked access to %s in read-only mode (use workspace-write to allow edits)", blockedDir)
		}
		return "[sandbox] blocked operation in read-only mode (use workspace-write to allow edits)"
	case SandboxWorkspaceWrite:
		if blockedDir != "" {
			return fmt.Sprintf("[sandbox] blocked access to %s outside writable roots (add root or switch sandbox mode)", blockedDir)
		}
		if policy.Network == NetworkDeny {
			return fmt.Sprintf("[sandbox] blocked by sandbox policy (%s, mode=workspace-write, network=deny)", kind)
		}
		return fmt.Sprintf("[sandbox] blocked by sandbox policy (%s, mode=workspace-write)", kind)
	case SandboxOff:
		return ""
	}
	return fmt.Sprintf("[sandbox] blocked by sandbox policy (%s)", kind)
}
