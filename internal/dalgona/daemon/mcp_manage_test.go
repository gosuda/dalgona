package daemon

import (
	"fmt"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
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
