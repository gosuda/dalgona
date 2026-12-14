package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSavedLSPSettingControlsNextQuery(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	rig := newDaemonSurfaceRig(t, fmt.Sprintf(`[lsp]
enabled = true
[lsp.servers.fakego]
command = %q
languages = ["go"]
[lsp.servers.fakego.env]
DALGONA_TEST_FAKE_LSP = "1"
`, exe), nil)
	if err := os.WriteFile(filepath.Join(rig.cwd, "main.go"), []byte("package main\nfunc Helper() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	peer := rig.connect()
	query := rpc.LSPQueryParams{Cwd: rig.cwd, Op: "hover", Path: "main.go", Line: 2, Col: 6}
	if got := mustQueryLSP(t, peer, query); got.Hover != "func Helper() int" {
		t.Fatalf("initial hover: %+v", got)
	}
	for _, enabled := range []bool{false, true} {
		if err := rig.host.WriteSettings(config.SettingEdit{Key: "lsp.enabled", Value: enabled}); err != nil {
			t.Fatal(err)
		}
		if got := mustQueryLSP(t, peer, query); got.Available != enabled {
			t.Fatalf("hover after saving lsp.enabled=%t: %+v", enabled, got)
		}
	}
}
