package rpcserver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSettingsRejectEffortAfterPeerChangesModel(t *testing.T) {
	r, _ := newAnthropicRig(t, mixedEffortModels)
	reader := r.connect()
	reader.ok("config/value/write", batchEdit("model", "anthropic/claude-plain"), nil)
	r.openHost()
	r.connect().ok("config/value/write", batchEdit("model", "anthropic/claude-test"), nil)
	path := filepath.Join(r.home, "settings.toml")
	before := fileVersion(t, path)
	reader.fails("config/value/write", batchEdit("reasoning", "xhigh"), rpc.CodeInvalidParams, "unsupported reasoning effort: xhigh")
	reader.fails("config/batchWrite", map[string]any{"edits": []any{batchEdit("reasoning", "xhigh")}}, rpc.CodeInvalidParams, "unsupported reasoning effort: xhigh")
	if before != fileVersion(t, path) {
		t.Fatal("rejected effort changed settings")
	}
}

func TestSettingsAcceptCurrentVersionFromPeer(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	reader := r.connect()
	r.openHost()
	var result batchWriteResult
	r.connect().ok("config/value/write", batchEdit("theme", "night"), &result)
	reader.ok("config/batchWrite", map[string]any{"expectedVersion": result.Version, "edits": []any{batchEdit("verbosity", "low")}}, nil)
	expectVerbosityAndTheme(t, reader, "low", "night")
}

func TestSettingsConcurrentBlindWritesMerge(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	first := r.host
	r.openHost()
	start := make(chan struct{})
	done := make(chan error, 1)
	go func() { <-start; done <- first.WriteSettings(config.SettingEdit{Key: "theme", Value: "night"}) }()
	close(start)
	err := r.host.WriteSettings(config.SettingEdit{Key: "verbosity", Value: "low"})
	if peerErr := <-done; err != nil || peerErr != nil {
		t.Fatalf("blind writes: %v, %v", err, peerErr)
	}
	expectVerbosityAndTheme(t, r.connect(), "low", "night")
}

func TestSettingsKeepStartupProviderSetAndEndpoint(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	path := filepath.Join(r.home, "settings.toml")
	const old = "https://old.example/v1"
	if err := os.WriteFile(path, []byte("[providers.acme]\nbase_url='"+old+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithHome(config.ProductDalgona, r.home, r.cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	r.cfg.Config = cfg
	r.openHost()
	reader := r.host
	r.openHost()
	if err = os.WriteFile(path, []byte("[providers.acme]\nbase_url='https://new.example/v1'\n[providers.extra]\nbase_url='https://extra.example/v1'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = r.host.WriteSettings(config.SettingEdit{Key: "theme", Value: "night"}); err != nil {
		t.Fatal(err)
	}
	live, _, err := reader.SettingsSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if live.Theme != config.ThemeNight {
		t.Fatalf("theme = %s", live.Theme)
	}
	if _, ok := live.Providers["extra"]; ok {
		t.Error("adopted provider absent from startup registry")
	}
	if url := live.Providers["acme"].BaseURL; url != old {
		t.Errorf("adapter endpoint changed to %s", url)
	}
}
