package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

var ErrSettingsChanged = errors.New("settings.toml changed")

func WriteSettings(home string, edits ...SettingEdit) error {
	_, err := WriteSettingsIf(home, "", edits...)
	return err
}

func WriteSettingsIf(home, expectedVersion string, edits ...SettingEdit) (string, error) {
	unlock, err := auth.LockHome(home)
	if err != nil {
		return "", fmt.Errorf("lock settings write: %w", err)
	}
	defer func() { _ = unlock() }()
	path := filepath.Join(home, "settings.toml")
	raw, err := readSettingsFile(path)
	if err != nil {
		return "", err
	}
	if expectedVersion != "" && digestSettings(raw) != expectedVersion {
		return "", fmt.Errorf("%w; expected version %s", ErrSettingsChanged, expectedVersion)
	}
	return writeSettingsEdits(home, raw, edits)
}

func applySettingEdits(doc map[string]any, edits []SettingEdit) error {
	for _, edit := range edits {
		if err := applySettingEdit(doc, edit); err != nil {
			return err
		}
	}
	return nil
}

func applySettingEdit(doc map[string]any, edit SettingEdit) error {
	if updateEditStyleDefault(doc, edit) {
		return nil
	}
	parts, err := splitSettingKey(edit.Key)
	if err != nil {
		return err
	}
	setNested(doc, parts, edit.Value)
	return nil
}

func updateEditStyleDefault(doc map[string]any, edit SettingEdit) bool {
	if edit.Key != "edit_style" {
		return false
	}
	style, ok := edit.Value.(string)
	if !ok {
		return false
	}
	styles, ok := doc["edit_style"].(map[string]any)
	if !ok {
		return false
	}
	styles["default"] = style
	return true
}

func persistSettingsDocument(home, path string, doc map[string]any, original *fileDoc) (string, error) {
	output, err := encodeSettingsDocument(doc, original)
	if err != nil {
		return "", err
	}
	if err := persistSettings(home, path, output); err != nil {
		return "", err
	}
	return digestSettings(output), nil
}

func digestSettings(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TrustedWorkspaces(home string) ([]string, error) {
	stored := readLayer(filepath.Join(home, "settings.toml"))
	if stored.err != nil {
		return nil, stored.err
	}
	if stored.doc == nil {
		return nil, nil
	}
	return slices.Clone(stored.doc.MCPTrustedWorkspaces), nil
}

func CanonicalWorkspace(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return filepath.Clean(cwd)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(resolved)
}

func TrustWorkspace(home, cwd string) error {
	clean := CanonicalWorkspace(cwd)
	trusted, err := TrustedWorkspaces(home)
	if err != nil {
		return err
	}
	if slices.Contains(trusted, clean) {
		return nil
	}
	return WriteSettings(home, SettingEdit{Key: "mcp_trusted_workspaces", Value: append(trusted, clean)})
}

func splitSettingKey(key string) ([]string, error) {
	parts := strings.Split(key, ".")
	if slices.Contains(parts, "") {
		return nil, errors.New("settings key must contain nonempty dot-separated parts")
	}
	return parts, nil
}

func readSettingsFile(path string) ([]byte, error) {
	raw, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("read settings.toml: %w", readErr)
	}
	return raw, nil
}

func encodeSettingsDocument(doc map[string]any, original *fileDoc) ([]byte, error) {
	preserveEditStyleOrder(doc, original)
	var output bytes.Buffer
	if encodeErr := toml.NewEncoder(&output).EnableMarshalerInterface().Encode(doc); encodeErr != nil {
		return nil, fmt.Errorf("encode settings.toml: %w", encodeErr)
	}
	return output.Bytes(), nil
}

func persistSettings(home, path string, output []byte) error {
	if validateErr := validateSettings(home, path, output); validateErr != nil {
		return validateErr
	}
	if dirErr := auth.ProtectHomeDir(home); dirErr != nil {
		return fmt.Errorf("create config home: %w", dirErr)
	}
	if writeErr := writeSettings(path, output); writeErr != nil {
		return writeErr
	}
	return nil
}

func decodeSettingsDocument(path string, raw []byte) (*fileDoc, map[string]any, error) {
	original := layer{path: path}
	if len(raw) > 0 {
		original = decodeLayer(path, raw)
	}
	if original.err != nil {
		return nil, nil, original.err
	}
	doc := map[string]any{}
	if len(raw) > 0 {
		if err := toml.Unmarshal(raw, &doc); err != nil {
			return nil, nil, fmt.Errorf("settings.toml: %w", err)
		}
	}
	return original.doc, doc, nil
}

func preserveEditStyleOrder(doc map[string]any, original *fileDoc) {
	styles, ok := doc["edit_style"].(map[string]any)
	if !ok {
		return
	}
	var order []string
	if original != nil && original.EditStyle.Set {
		order = append(order, "default")
		for _, row := range original.EditStyle.Spec.Rows {
			order = append(order, row.Glob)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(styles)) {
		if !slices.Contains(order, key) {
			order = append(order, key)
		}
	}
	doc["edit_style"] = orderedEditStyle{values: styles, order: order}
}

type orderedEditStyle struct {
	values map[string]any
	order  []string
}

func (s orderedEditStyle) MarshalTOML() ([]byte, error) {
	var output bytes.Buffer
	for _, key := range s.order {
		value, ok := s.values[key]
		if !ok {
			continue
		}
		encoded, err := toml.Marshal(map[string]any{key: value})
		if err != nil {
			return nil, fmt.Errorf("encode edit_style.%s: %w", key, err)
		}
		output.Write(encoded)
	}
	return output.Bytes(), nil
}

func validateSettings(home, path string, raw []byte) error {
	parsed := decodeLayer(path, raw)
	if parsed.err != nil {
		return parsed.err
	}
	cfg := defaultConfigWithHome(ProductDalgona, "", "")
	cfg.Home = home
	if base := readLayer(filepath.Join(home, "config.toml")); base.err == nil && base.doc != nil {
		cfg.mergePresets(base.doc)
	}
	if err := cfg.merge(parsed); err != nil {
		return fmt.Errorf("validate settings.toml: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return fmt.Errorf("validate settings.toml: %w", err)
	}
	return nil
}

func writeSettings(path string, raw []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create settings temporary file: %w", err)
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	if _, err := file.Write(raw); err != nil {
		return errors.Join(fmt.Errorf("write settings.toml: %w", err), file.Close())
	}
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("chmod settings.toml: %w", err), file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync settings.toml: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close settings.toml: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("replace settings.toml: %w", err)
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr != nil {
		return fmt.Errorf("fsync %s: %w", dir, syncErr)
	}
	return closeErr
}

func setNested(values map[string]any, parts []string, value any) {
	for _, part := range parts[:len(parts)-1] {
		nested, ok := values[part].(map[string]any)
		if !ok {
			nested = map[string]any{}
			values[part] = nested
		}
		values = nested
	}
	values[parts[len(parts)-1]] = value
}

func (c *Config) SettingsPath() string { return filepath.Join(c.Home, "settings.toml") }
