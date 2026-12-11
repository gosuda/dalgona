package config

import (
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const mcpDisabledFile = "mcp-disabled.json"

type UserMCPServers struct {
	Servers         map[string]MCPServerSpec
	InSettings      map[string]bool
	SettingsVersion string
}

type disabledMCPStore struct {
	Version int                      `json:"version"`
	Servers map[string]MCPServerSpec `json:"servers"`
}

func LoadUserMCPServers(home string) (UserMCPServers, error) {
	merged := defaultConfigWithHome(ProductDalgona, home, "")
	if _, err := merged.mergeMCPFile(filepath.Join(home, "config.toml")); err != nil {
		return UserMCPServers{}, err
	}
	settings, err := merged.mergeMCPFile(filepath.Join(home, "settings.toml"))
	if err != nil {
		return UserMCPServers{}, err
	}
	inSettings := settingsMCPNames(settings.doc)
	if err := filterDisabledMCPServers(home, merged.MCPServers, inSettings); err != nil {
		return UserMCPServers{}, err
	}
	return UserMCPServers{
		Servers:         merged.MCPServers,
		InSettings:      inSettings,
		SettingsVersion: digestSettings(settings.raw),
	}, nil
}

func (c *Config) mergeMCPFile(path string) (layer, error) {
	current := readLayer(path)
	if current.err != nil || current.doc == nil {
		return current, current.err
	}
	return current, c.mergeMCPServers(current)
}

func settingsMCPNames(doc *fileDoc) map[string]bool {
	names := map[string]bool{}
	if doc == nil {
		return names
	}
	for name := range doc.MCPServers {
		names[name] = true
	}
	return names
}

func filterDisabledMCPServers(home string, servers map[string]MCPServerSpec, inSettings map[string]bool) error {
	if len(servers) == 0 {
		return nil
	}
	disabled, err := ReadDisabledMCPServers(home)
	if err != nil {
		return err
	}
	for name := range disabled {
		if !inSettings[name] {
			delete(servers, name)
		}
	}
	return nil
}

func ReadDisabledMCPServers(home string) (map[string]MCPServerSpec, error) {
	raw, err := os.ReadFile(filepath.Join(home, mcpDisabledFile))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]MCPServerSpec{}, nil
	}
	if err != nil {
		return nil, err
	}
	var stored disabledMCPStore
	if err = json.Unmarshal(raw, &stored); err != nil {
		return nil, err
	}
	if stored.Servers == nil {
		return map[string]MCPServerSpec{}, nil
	}
	return stored.Servers, nil
}

func WriteDisabledMCPServers(home string, servers map[string]MCPServerSpec) error {
	path := filepath.Join(home, mcpDisabledFile)
	if len(servers) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(disabledMCPStore{Version: 1, Servers: servers})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(home, ".mcp-disabled-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, writeErr := tmp.Write(raw)
	chmodErr := tmp.Chmod(0o600)
	closeErr := tmp.Close()
	if err = errors.Join(writeErr, chmodErr, closeErr); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
