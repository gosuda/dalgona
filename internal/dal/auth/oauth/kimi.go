package oauth

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const (
	kimiDefaultOAuthHost = "https://auth.kimi.ai"
	kimiClientPlatform   = "kimi_cli"
	kimiClientVersion    = "1.0"
	kimiDeviceIDFile     = "kimi-device-id"
)

var (
	kimiDeviceIDMu    sync.Mutex
	kimiDeviceIDCache = map[string]string{}
)

func kimiProvider() Provider {
	host := kimiOAuthHost()
	return Provider{ //nolint:gosec // G101: public OAuth client ID and device endpoints for Kimi Code
		ID:           "kimi",
		ClientID:     kimiPublicID,
		DeviceURL:    host + "/api/oauth/device_authorization",
		TokenURL:     host + "/api/oauth/token",
		ExtraHeaders: KimiHeaders(),
	}
}

func kimiOAuthHost() string {
	host := cmp.Or(
		strings.TrimSpace(os.Getenv("KIMI_OAUTH_HOST")),
		strings.TrimSpace(os.Getenv("KIMI_CODE_OAUTH_HOST")),
		kimiDefaultOAuthHost,
	)
	return strings.TrimRight(host, "/")
}

func KimiHeaders() map[string]string {
	hostname, _ := os.Hostname()
	return map[string]string{
		"User-Agent":         "KimiCLI/" + kimiClientVersion,
		"X-Msh-Platform":     kimiClientPlatform,
		"X-Msh-Version":      kimiClientVersion,
		"X-Msh-Device-Name":  sanitizeASCIIHeader(hostname, "unknown"),
		"X-Msh-Device-Model": sanitizeASCIIHeader(kimiDeviceModel(), "unknown"),
		"X-Msh-Os-Version":   sanitizeASCIIHeader(runtime.GOOS+"/"+runtime.GOARCH, "unknown"),
		"X-Msh-Device-Id":    sanitizeASCIIHeader(kimiDeviceID(), "unknown"),
	}
}

func providerHeaders(provider Provider) map[string]string {
	if provider.ID != "kimi" {
		return provider.ExtraHeaders
	}
	headers := KimiHeaders()
	maps.Copy(headers, provider.ExtraHeaders)
	return headers
}

func kimiDeviceModel() string {
	label := runtime.GOOS
	switch runtime.GOOS {
	case "darwin":
		label = "macOS"
	case "windows":
		label = "Windows"
	case "linux":
		label = "Linux"
	}
	return strings.TrimSpace(label + " " + runtime.GOARCH)
}

func kimiDeviceID() string {
	dir := kimiHomeDir()
	kimiDeviceIDMu.Lock()
	defer kimiDeviceIDMu.Unlock()
	if existing := kimiDeviceIDCache[dir]; existing != "" {
		return existing
	}
	id := loadOrCreateKimiDeviceID(dir)
	if len(kimiDeviceIDCache) >= 64 {
		clear(kimiDeviceIDCache)
	}
	kimiDeviceIDCache[dir] = id
	return id
}

func kimiHomeDir() string {
	if dir := strings.TrimSpace(os.Getenv("DALGONA_HOME")); dir != "" {
		return dir
	}
	if dir := strings.TrimSpace(os.Getenv("DAL_HOME")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".dalgona")
}

func loadOrCreateKimiDeviceID(dir string) string {
	if dir != "" {
		path := filepath.Join(dir, kimiDeviceIDFile)
		if raw, err := os.ReadFile(path); err == nil {
			if existing := strings.TrimSpace(string(raw)); existing != "" {
				return existing
			}
		}
		id := mintKimiDeviceID()
		if os.MkdirAll(dir, 0o700) == nil {
			_ = os.WriteFile(path, []byte(id+"\n"), 0o600)
		}
		return id
	}
	return mintKimiDeviceID()
}

func mintKimiDeviceID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

func sanitizeASCIIHeader(value, fallback string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	if trimmed := strings.TrimSpace(b.String()); trimmed != "" {
		return trimmed
	}
	return fallback
}
