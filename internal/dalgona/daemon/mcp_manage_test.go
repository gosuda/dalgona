package daemon

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
)

func TestMCPToggleDisableRemovesLayeredConfigOverride(t *testing.T) {
	var lowerHits, upperHits atomic.Int32
	lowerServer := newFakeMCPHTTPServer(t, &lowerHits)
	upperServer := newFakeMCPHTTPServer(t, &upperHits)

	configTOML := fmt.Sprintf("[mcp_servers.layered]\nurl = %q\n", lowerServer.URL)
	rig := newDaemonSurfaceRig(t, configTOML, nil)
	peer := rig.connect()

	registerHTTPMCPServer(t, peer, "layered", upperServer.URL)

	var toggled struct {
		Enabled       bool   `json:"enabled"`
		RuntimeStatus string `json:"runtimeStatus"`
	}
	if err := peer.Call(t.Context(), methodMCPToggle, map[string]any{"name": "layered", "enabled": false}, &toggled); err != nil {
		t.Fatalf("mcp/toggle disable: %v", err)
	}
	if toggled.Enabled || toggled.RuntimeStatus != "disabled" {
		t.Fatalf("disabled toggle = %+v", toggled)
	}

	assertLayeredMCPDisabledConfig(t, rig)
	assertLayeredMCPDisabledRPC(t, peer)
	assertLayeredMCPRestored(t, rig, peer, upperServer.URL)
}

func assertLayeredMCPDisabledConfig(t *testing.T, rig *daemonSurfaceRig) {
	t.Helper()
	user, err := config.LoadUserMCPServers(rig.home)
	if err != nil {
		t.Fatalf("LoadUserMCPServers: %v", err)
	}
	if _, exists := user.Servers["layered"]; exists {
		t.Fatalf("lower-layer config.toml server survived disable: %+v", user.Servers["layered"])
	}
	loadedCfg, err := config.LoadWithHome(config.ProductDalgona, rig.home, rig.cwd, config.Flags{})
	if err != nil {
		t.Fatalf("LoadWithHome: %v", err)
	}
	if _, exists := loadedCfg.MCPServers["layered"]; exists {
		t.Fatalf("LoadWithHome kept disabled server: %+v", loadedCfg.MCPServers["layered"])
	}
}

func assertLayeredMCPDisabledRPC(t *testing.T, peer *rpc.Conn) {
	t.Helper()
	var inv rpc.MCPConfigInventory
	if err := peer.Call(t.Context(), rpc.MethodMCPConfigRead, map[string]any{}, &inv); err != nil {
		t.Fatalf("mcp/config/read: %v", err)
	}
	if slices.ContainsFunc(inv.Servers, func(s rpc.MCPServer) bool { return s.Name == "layered" }) {
		t.Fatalf("mcp/config/read still returned disabled layered server: %+v", inv.Servers)
	}
	health := mustMCPHealth(t, peer, "layered", false)
	if len(health.Servers) != 1 || health.Servers[0].Enabled || health.Servers[0].RuntimeStatus != "disabled" {
		t.Fatalf("disabled health = %+v, want disabled row", health)
	}
}

func assertLayeredMCPRestored(t *testing.T, rig *daemonSurfaceRig, peer *rpc.Conn, wantURL string) {
	t.Helper()
	var toggled struct {
		Enabled bool `json:"enabled"`
	}
	if err := peer.Call(t.Context(), methodMCPToggle, map[string]any{"name": "layered", "enabled": true}, &toggled); err != nil {
		t.Fatalf("mcp/toggle enable: %v", err)
	}
	if !toggled.Enabled {
		t.Fatalf("reenabled toggle = %+v", toggled)
	}
	user, err := config.LoadUserMCPServers(rig.home)
	if err != nil {
		t.Fatalf("LoadUserMCPServers after enable: %v", err)
	}
	if got := user.Servers["layered"].URL; got != wantURL {
		t.Fatalf("restored URL = %q, want %q", got, wantURL)
	}
	health := mustMCPHealth(t, peer, "layered", true)
	if len(health.Servers) != 1 || !health.Servers[0].Enabled || !health.Servers[0].Healthy {
		t.Fatalf("restored health = %+v, want enabled & healthy", health)
	}
}

func TestMCPReconnectInMemoryPreservesSettingsFileAndReconnectsConfigServers(t *testing.T) {
	var settingsHits, configHits atomic.Int32
	settingsSrv := newFakeMCPHTTPServer(t, &settingsHits)
	configSrv := newFakeMCPHTTPServer(t, &configHits)

	cfgTOML := fmt.Sprintf("[mcp_servers.fromcfg]\nurl = %q\n", configSrv.URL)
	rig := newDaemonSurfaceRig(t, cfgTOML, nil)
	peer := rig.connect()
	registerHTTPMCPServer(t, peer, "localhttp", settingsSrv.URL)

	settingsPath := filepath.Join(rig.home, "settings.toml")
	beforeBytes, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read settings.toml: %v", err)
	}
	beforeInfo, err := os.Stat(settingsPath)
	if err != nil {
		t.Fatalf("stat settings.toml: %v", err)
	}

	assertServerReconnected(t, peer, "localhttp", &settingsHits)
	assertSettingsFileUntouched(t, settingsPath, beforeBytes, beforeInfo)

	assertServerReconnected(t, peer, "fromcfg", &configHits)
	assertSettingsFileUntouched(t, settingsPath, beforeBytes, beforeInfo)
}

func assertServerReconnected(t *testing.T, peer *rpc.Conn, name string, hits *atomic.Int32) {
	t.Helper()
	beforeHits := hits.Load()
	var rec struct {
		Reconnected     []string `json:"reconnected"`
		RestartRequired []string `json:"restartRequired"`
	}
	if err := peer.Call(t.Context(), methodMCPReconnect, map[string]any{"name": name}, &rec); err != nil {
		t.Fatalf("mcp/reconnect %s: %v", name, err)
	}
	if !slices.Equal(rec.Reconnected, []string{name}) || len(rec.RestartRequired) != 0 {
		t.Fatalf("%s reconnect = %+v, want reconnected=[%s] restartRequired=[]", name, rec, name)
	}
	if hits.Load() <= beforeHits {
		t.Fatalf("%s initHits = %d, want > %d", name, hits.Load(), beforeHits)
	}
}

func assertSettingsFileUntouched(t *testing.T, path string, wantBytes []byte, wantInfo os.FileInfo) {
	t.Helper()
	afterBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings.toml after reconnect: %v", err)
	}
	if !bytes.Equal(afterBytes, wantBytes) {
		t.Fatalf("settings.toml bytes changed during reconnect")
	}
	afterInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat settings.toml after reconnect: %v", err)
	}
	if !os.SameFile(wantInfo, afterInfo) || !afterInfo.ModTime().Equal(wantInfo.ModTime()) {
		t.Fatalf("settings.toml was rewritten during reconnect (sameFile=%v beforeMod=%v afterMod=%v)", os.SameFile(wantInfo, afterInfo), wantInfo.ModTime(), afterInfo.ModTime())
	}
}

func TestMCPToggleMapsSettingsChangedToStaleRevision(t *testing.T) {
	var hits atomic.Int32
	srv := newFakeMCPHTTPServer(t, &hits)
	rig := newDaemonSurfaceRig(t, "", nil)
	peer := rig.connect()
	registerHTTPMCPServer(t, peer, "alpha", srv.URL)

	call := mcpConfigCall{service: rig.native.mcpConfig, host: rig.host}
	_, user, err := call.snapshot(rig.cwd)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	outside := "[mcp_servers.alpha]\nurl = '" + srv.URL + "'\n[mcp_servers.other]\nurl = '" + srv.URL + "'\n"
	if err = os.WriteFile(filepath.Join(rig.home, "settings.toml"), []byte(outside), 0o600); err != nil {
		t.Fatal(err)
	}
	disabled, err := config.ReadDisabledMCPServers(rig.home)
	if err != nil {
		t.Fatal(err)
	}
	_, err = call.persistDisabledServer(t.Context(), mcpToggleTarget{cwd: rig.cwd, name: "alpha", user: user, disabled: disabled})
	data, ok := rpc.ErrorDataOf(err)
	if !ok || data.Kind != rpc.ErrorStaleRevision || data.CurrentRevision == "" {
		t.Fatalf("stale disable err = %v (data=%+v ok=%v), want stale_revision with currentRevision", err, data, ok)
	}
	assertStaleEnableMapsToStaleRevision(t, rig, srv.URL)
}

func assertStaleEnableMapsToStaleRevision(t *testing.T, rig *daemonSurfaceRig, url string) {
	t.Helper()
	peer := rig.connect()
	var toggled struct {
		Enabled bool `json:"enabled"`
	}
	if err := peer.Call(t.Context(), methodMCPToggle, map[string]any{"name": "alpha", "enabled": false}, &toggled); err != nil {
		t.Fatalf("disable alpha before stale enable: %v", err)
	}
	call := mcpConfigCall{service: rig.native.mcpConfig, host: rig.host}
	_, user, err := call.snapshot(rig.cwd)
	if err != nil {
		t.Fatalf("snapshot before enable: %v", err)
	}
	disabled, err := config.ReadDisabledMCPServers(rig.home)
	if err != nil {
		t.Fatalf("ReadDisabledMCPServers: %v", err)
	}
	spec := disabled["alpha"]
	outside := "[mcp_servers.other]\nurl = '" + url + "'\n[mcp_servers.extra]\nurl = '" + url + "'\n"
	if err = os.WriteFile(filepath.Join(rig.home, "settings.toml"), []byte(outside), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = call.applyEnableServer(t.Context(), mcpToggleTarget{cwd: rig.cwd, name: "alpha", user: user, disabled: disabled}, spec)
	data, ok := rpc.ErrorDataOf(err)
	if !ok || data.Kind != rpc.ErrorStaleRevision || data.CurrentRevision == "" {
		t.Fatalf("stale enable err = %v (data=%+v ok=%v), want stale_revision with currentRevision", err, data, ok)
	}
}

func TestMCPToggleEnableRollsBackSettingsWhenDisabledStoreCleanupFails(t *testing.T) {
	var hits atomic.Int32
	srv := newFakeMCPHTTPServer(t, &hits)
	rig := newDaemonSurfaceRig(t, "", nil)
	peer := rig.connect()
	registerHTTPMCPServer(t, peer, "alpha", srv.URL)
	if err := peer.Call(t.Context(), methodMCPToggle, map[string]any{"name": "alpha", "enabled": false}, nil); err != nil {
		t.Fatalf("disable alpha: %v", err)
	}
	rig.native.mcpConfig.writeDisabled = func(string, map[string]config.MCPServerSpec) error {
		return os.ErrPermission
	}
	err := peer.Call(t.Context(), methodMCPToggle, map[string]any{"name": "alpha", "enabled": true}, nil)
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorUnavailable {
		t.Fatalf("enable with disabled-store failure err = %v, want unavailable", err)
	}
	user, err := config.LoadUserMCPServers(rig.home)
	if err != nil {
		t.Fatalf("LoadUserMCPServers: %v", err)
	}
	if user.InSettings["alpha"] {
		t.Fatalf("settings.toml was not rolled back after disabled-store failure: %+v", user.InSettings)
	}
	disabled, err := config.ReadDisabledMCPServers(rig.home)
	if err != nil {
		t.Fatalf("ReadDisabledMCPServers: %v", err)
	}
	if _, ok := disabled["alpha"]; !ok {
		t.Fatalf("mcp-disabled.json lost alpha after failed cleanup: %+v", disabled)
	}
}

func TestMCPTogglePropagatesReloadErrorAndReflectsRuntimeStatus(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	if err := config.WriteSettings(home, config.SettingEdit{
		Key:   "mcp_servers.alpha",
		Value: map[string]any{"url": "https://alpha.example.test/mcp"},
	}); err != nil {
		t.Fatal(err)
	}
	unloaded := newUnloadedBatteryHost(t, home, cwd)
	call := mcpConfigCall{service: newMCPConfigService(unloaded.batteries), host: unloaded.host}
	user, err := config.LoadUserMCPServers(home)
	if err != nil {
		t.Fatal(err)
	}
	_, err = call.persistDisabledServer(t.Context(), mcpToggleTarget{cwd: cwd, name: "alpha", user: user, disabled: map[string]config.MCPServerSpec{}})
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorUnavailable {
		t.Fatalf("disable with failed ReloadUserMCP err = %v, want unavailable", err)
	}
	userAfter, err := config.LoadUserMCPServers(home)
	if err != nil {
		t.Fatal(err)
	}
	disabledAfter, err := config.ReadDisabledMCPServers(home)
	if err != nil {
		t.Fatal(err)
	}
	_, err = call.applyEnableServer(t.Context(), mcpToggleTarget{cwd: cwd, name: "alpha", user: userAfter, disabled: disabledAfter}, disabledAfter["alpha"])
	if data, ok := rpc.ErrorDataOf(err); !ok || data.Kind != rpc.ErrorUnavailable {
		t.Fatalf("enable with failed ReloadUserMCP err = %v, want unavailable", err)
	}

	assertDisableReflectsLiveMCPStatus(t)
}

func assertDisableReflectsLiveMCPStatus(t *testing.T) {
	t.Helper()
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	if err := config.WriteSettings(home, config.SettingEdit{
		Key:   "mcp_servers.shadow",
		Value: map[string]any{"url": "https://shadow.example.test/mcp"},
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithHome(config.ProductDalgona, home, cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	batteries := &battery.Daemon{}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{
		Product: config.ProductDalgona,
		Config:  &cfg,
		Logger:  slog.New(slog.DiscardHandler),
		Batteries: func(ctx context.Context, base app.Base) (app.Batteries, error) {
			loaded, loadErr := batteries.Load(ctx, base)
			if loadErr != nil {
				return app.Batteries{}, loadErr
			}
			loaded.MCPStatus = func(context.Context, string) []agent.MCPServerStatus {
				return []agent.MCPServerStatus{{Name: "shadow", Source: "project", Status: "connected"}}
			}
			return loaded, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeHost() })
	call := mcpConfigCall{service: newMCPConfigService(batteries), host: host}
	raw, err := call.disableServer(t.Context(), cwd, "shadow")
	if err != nil {
		t.Fatalf("disableServer: %v", err)
	}
	if !bytes.Contains(raw, []byte(`"runtimeStatus":"connected"`)) {
		t.Fatalf("disableServer result = %s, want actual runtimeStatus \"connected\"", raw)
	}
}
