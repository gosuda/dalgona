package rpcserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/config"
)

type settingRead struct {
	Key          string `json:"key"`
	Value        any    `json:"value"`
	DefaultValue any    `json:"defaultValue"`
	Options      []any  `json:"options"`
}

type settingsReadResult struct {
	Version  string        `json:"version"`
	Settings []settingRead `json:"settings"`
}

type batchWriteResult struct {
	FilePath string `json:"filePath"`
	Status   string `json:"status"`
	Version  string `json:"version"`
}

func setDefaultSettings(t *testing.T, r *rig) {
	t.Helper()
	r.cfg.Config.Sandbox.Mode = config.SandboxWorkspaceWrite
	r.cfg.Config.ToolMode = config.ToolModeEvalFirst
	r.cfg.Config.EditStyle = config.EditStyleSpec{Default: "anchor"}
	r.cfg.Config.ShellEnv = config.ShellEnvSnapshot
	r.cfg.Config.UsageReservePct = config.DefaultUsageReservePct
	r.cfg.Config.Verbosity = config.VerbosityMedium
	r.cfg.Config.Theme = config.ThemeAuto
	r.cfg.Config.Icons = config.IconsAuto
	r.cfg.Config.StatusHide = []string{}
	r.cfg.Config.EditReview.Enabled = false
	r.cfg.Config.Memory.Enabled = true
	r.cfg.Config.LSP.Enabled = false
	r.cfg.Config.Notifications = true
	reopen(t, r)
}

func readSettings(t *testing.T, c *wireClient) map[string]any {
	t.Helper()
	var result settingsReadResult
	c.ok("dalgona/settings/read", map[string]any{}, &result)
	values := map[string]any{}
	for _, item := range result.Settings {
		values[item.Key] = item.Value
	}
	return values
}

func expectVerbosityAndTheme(t *testing.T, c *wireClient, verbosity, theme string) {
	t.Helper()
	values := readSettings(t, c)
	if values["verbosity"] != verbosity || values["theme"] != theme {
		t.Fatalf("settings = verbosity %v theme %v, want %s and %s", values["verbosity"], values["theme"], verbosity, theme)
	}
}

func batchEdit(keyPath string, value any) map[string]any {
	return map[string]any{"keyPath": keyPath, "value": value, "mergeStrategy": "replace"}
}

func fileVersion(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestSettingWriteReachesTheWorker(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	requests := recordRequestsListing(t, r, `{"data":[{"id":"gpt-6.1-sol"}]}`)
	r.cfg.Config.Model = "openai/gpt-6.1-sol"
	reopen(t, r)
	c := r.connect()
	c.ok("config/value/write", batchEdit("model_reasoning_effort", "high"), nil)
	threadID := startThread(t, r, c, nil)
	overrideTurn(t, c, prompt(threadID, "hello"))
	seen := requests.seen()
	if len(seen) == 0 {
		t.Fatal("no model request reached the fake provider")
	}
	if got := seen[len(seen)-1].effort; got != "high" {
		t.Fatalf("model request effort = %q, want high", got)
	}
}

func TestBatchWriteIsAllOrNothing(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	setDefaultSettings(t, r)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	c.fails("config/batchWrite", map[string]any{"edits": []any{
		batchEdit("verbosity", "low"),
		batchEdit("theme", "dusk"),
	}}, rpc.CodeInvalidParams, "unsupported theme dusk")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a failed batch wrote %s: %v", path, err)
	}
	expectVerbosityAndTheme(t, c, "medium", "auto")
	other := r.connect()
	var initial settingsReadResult
	other.ok("dalgona/settings/read", map[string]any{}, &initial)
	empty := sha256.Sum256(nil)
	if initial.Version != hex.EncodeToString(empty[:]) {
		t.Fatalf("version before first write = %q, want SHA-256 of empty file", initial.Version)
	}
	var written batchWriteResult
	c.ok("config/batchWrite", map[string]any{"expectedVersion": initial.Version, "edits": []any{
		batchEdit("verbosity", "low"),
		batchEdit("theme", "night"),
	}}, &written)
	if written.Status != "ok" || written.FilePath != path || written.Version != fileVersion(t, path) {
		t.Fatalf("batch result = %+v, file sha %s", written, fileVersion(t, path))
	}
	var saved settingsReadResult
	c.ok("dalgona/settings/read", map[string]any{}, &saved)
	if saved.Version != written.Version {
		t.Fatalf("read version = %q, want write version %q", saved.Version, written.Version)
	}
	expectVerbosityAndTheme(t, c, "low", "night")
	other.fails("config/batchWrite", map[string]any{
		"edits":           []any{batchEdit("verbosity", "high")},
		"expectedVersion": initial.Version,
	}, rpc.CodeInvalidRequest, "settings.toml changed; expected version "+initial.Version)
	expectVerbosityAndTheme(t, other, "low", "night")
	c.fails("config/batchWrite", map[string]any{
		"edits":    []any{batchEdit("verbosity", "high")},
		"filePath": filepath.Join(r.home, "other.toml"),
	}, rpc.CodeInvalidParams, "filePath must be "+path)
	c.fails("config/batchWrite", map[string]any{"edits": []any{
		batchEdit("verbosity", "high"),
		map[string]any{"keyPath": "theme", "value": "night", "mergeStrategy": "merge"},
	}}, rpc.CodeInvalidParams, "unsupported mergeStrategy merge")
	c.fails("config/batchWrite", map[string]any{"edits": []any{
		map[string]any{"keyPath": "verbosity", "value": "high"},
	}}, rpc.CodeInvalidParams, "unsupported mergeStrategy ")
	if version := fileVersion(t, path); version != written.Version {
		t.Fatalf("a refused batch changed %s: version %s, want %s", path, version, written.Version)
	}
	expectVerbosityAndTheme(t, c, "low", "night")
}

func TestBatchWriteRefusesEmptyEdits(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	c.fails("config/batchWrite", map[string]any{"edits": []any{}}, rpc.CodeInvalidParams, "edits must not be empty")
	c.fails("config/batchWrite", map[string]any{}, rpc.CodeInvalidParams, "edits must not be empty")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an empty batch wrote %s: %v", path, err)
	}
}

func TestModelWriteRejectsMalformedID(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	for _, id := range []string{"/login", "openai", "openai/", "/gpt"} {
		c.fails("config/value/write", batchEdit("model", id), rpc.CodeInvalidParams, "model id must be <provider>/<model>")
	}
	c.fails("config/batchWrite", map[string]any{"edits": []any{batchEdit("model", "/login")}}, rpc.CodeInvalidParams, "model id must be <provider>/<model>")
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a rejected model write created %s: %v", path, err)
	}
	c.ok("config/value/write", batchEdit("model", "openai/gpt-6.1-sol"), nil)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("a valid model write missed %s: %v", path, err)
	}
}

func TestSettingsReadReloadsAnotherHostsVersion(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	loaded, err := config.LoadWithHome(config.ProductDalgona, r.home, r.cwd, config.Flags{Approval: "ask"})
	if err != nil {
		t.Fatal(err)
	}
	r.cfg.Config = loaded
	r.openHost()
	first := r.host
	reader := r.connect()
	var initial settingsReadResult
	reader.ok("dalgona/settings/read", map[string]any{}, &initial)
	r.openHost()
	if err := r.host.WriteSettings(config.SettingEdit{Key: "theme", Value: "night"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.home, "settings.toml")
	version := fileVersion(t, path)
	reader.fails("config/batchWrite", map[string]any{
		"expectedVersion": initial.Version, "edits": []any{batchEdit("verbosity", "low")},
	}, rpc.CodeInvalidRequest, "settings.toml changed; expected version "+initial.Version)
	if fileVersion(t, path) != version {
		t.Fatal("stale write changed settings")
	}
	var fresh settingsReadResult
	reader.ok("dalgona/settings/read", map[string]any{}, &fresh)
	values := make(map[string]any)
	for _, item := range fresh.Settings {
		values[item.Key] = item.Value
	}
	requireSettingValues(t, values, map[string]any{"theme": "night", "approval": "ask"})
	if fresh.Version != version || first.Config().Theme != config.ThemeNight {
		t.Fatalf("read version %q, want %q, live theme %q", fresh.Version, version, first.Config().Theme)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	expectVerbosityAndTheme(t, reader, "medium", "auto")
}

func TestSettingsUnversionedWriteKeepsAnotherHostsChange(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	setDefaultSettings(t, r)
	reader := r.connect()
	r.openHost()
	if err := r.host.WriteSettings(config.SettingEdit{Key: "theme", Value: "night"}); err != nil {
		t.Fatal(err)
	}
	reader.ok("config/value/write", batchEdit("verbosity", "low"), nil)
	expectVerbosityAndTheme(t, reader, "low", "night")
	expectVerbosityAndTheme(t, r.connect(), "low", "night")
}

func TestTerminalSettingsPersistInOrderAcrossHosts(t *testing.T) {
	for _, product := range []config.Product{config.ProductDal, config.ProductDalgona} {
		t.Run(string(product), func(t *testing.T) {
			r := newRig(t, config.ApprovalAuto)
			r.cfg.Config.Product = product
			setDefaultSettings(t, r)
			writer := r.connect()
			var initial settingsReadResult
			writer.ok("dalgona/settings/read", map[string]any{}, &initial)
			r.openHost()
			peer := r.connect()
			var saved batchWriteResult

			writer.ok("config/batchWrite", map[string]any{"expectedVersion": initial.Version, "edits": []any{
				batchEdit("icons", "nerd"),
				batchEdit("reduce_motion", false),
				batchEdit("icons", "ascii"),
				batchEdit("reduce_motion", true),
			}}, &saved)

			peer.fails("config/batchWrite", map[string]any{
				"expectedVersion": initial.Version,
				"edits":           []any{batchEdit("reduce_motion", false)},
			}, rpc.CodeInvalidRequest, "settings.toml changed; expected version "+initial.Version)
			requireSettingValues(t, readSettings(t, peer), map[string]any{"icons": "ascii", "reduce_motion": true})

			peer.ok("config/batchWrite", map[string]any{
				"expectedVersion": saved.Version,
				"edits":           []any{batchEdit("notifications", false)},
			}, nil)
			requireSettingValues(t, readSettings(t, writer), map[string]any{
				"icons": "ascii", "reduce_motion": true, "notifications": false,
			})

			writer.ok("config/value/write", batchEdit("reduce_motion", false), nil)
			requireSettingValues(t, readSettings(t, peer), map[string]any{"icons": "ascii", "reduce_motion": false})
		})
	}
}

func TestSettingsReadListsInteractiveSettings(t *testing.T) {
	r := newRig(t, config.ApprovalAsk)
	r.cfg.Config.Product = config.ProductDalgona
	setDefaultSettings(t, r)
	c := r.connect()
	reply := c.call("dalgona/settings/read", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("dalgona/settings/read failed: %+v", reply.Error)
	}
	validateSchema(t, "dalgona-schema", "dalgona.settings.read.result.json", reply.Result)
	var result settingsReadResult
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatal(err)
	}
	want := []settingRead{
		{Key: "approval", Value: "ask", DefaultValue: "auto", Options: []any{"auto", "yolo", "ask"}},
		{Key: "sandbox.mode", Value: "workspace-write", DefaultValue: "workspace-write", Options: []any{"read-only", "workspace-write", "off"}},
		{Key: "sandbox.writable_roots", Value: []any{}, DefaultValue: []any{}, Options: []any{}},
		{Key: "sandbox.network", Value: "allow", DefaultValue: "allow", Options: []any{"allow", "deny"}},
		{Key: "sandbox.on_unavailable", Value: "adaptive", DefaultValue: "adaptive", Options: []any{"adaptive", "ask", "prompt-each", "allow", "fail"}},
		{Key: "tool_mode", Value: "eval-first", DefaultValue: "eval-first", Options: []any{"normal", "eval-first", "eval-only"}},
		{Key: "edit_style", Value: "anchor", DefaultValue: "anchor", Options: []any{"anchor", "magic", "hashline"}},
		{Key: "shell_env", Value: "snapshot", DefaultValue: "snapshot", Options: []any{"snapshot", "inherit"}},
		{Key: "usage_reserve_pct", Value: float64(10), DefaultValue: float64(10), Options: []any{float64(0), float64(5), float64(10), float64(15), float64(20), float64(25), float64(30), float64(50)}},
		{Key: "verbosity", Value: "medium", DefaultValue: "medium", Options: []any{"low", "medium", "high"}},
		{Key: "theme", Value: "auto", DefaultValue: "auto", Options: []any{"auto", "auto-soft", "night", "soft-night", "day", "soft-day"}},
		{Key: "icons", Value: "auto", DefaultValue: "auto", Options: []any{"auto", "unicode", "nerd", "ascii"}},
		{Key: "statusHide", Value: []any{}, DefaultValue: []any{}, Options: []any{"effort", "approval", "sandbox", "folder", "queue", "cost", "context", "mark"}},
		{Key: "editReview", Value: false, DefaultValue: false, Options: []any{true, false}},
		{Key: "memory.enabled", Value: true, DefaultValue: true, Options: []any{true, false}},
		{Key: "lsp.enabled", Value: false, DefaultValue: false, Options: []any{true, false}},
		{Key: "notifications", Value: true, DefaultValue: true, Options: []any{true, false}},
		{Key: "reduce_motion", Value: false, DefaultValue: false, Options: []any{true, false}},
	}
	if len(result.Settings) != len(want) {
		t.Fatalf("settings = %d entries, want %d", len(result.Settings), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(result.Settings[i], want[i]) {
			t.Fatalf("setting %d = %+v, want %+v", i, result.Settings[i], want[i])
		}
	}

	c.ok("config/batchWrite", map[string]any{"edits": []any{
		batchEdit("sandbox.mode", "read-only"),
		batchEdit("sandbox.writable_roots", []string{"/tmp"}),
		batchEdit("sandbox.network", "deny"),
		batchEdit("sandbox.on_unavailable", "fail"),
	}}, nil)
	requireSettingValues(t, readSettings(t, c), map[string]any{
		"sandbox.mode":           "read-only",
		"sandbox.writable_roots": []any{"/tmp"},
		"sandbox.network":        "deny",
		"sandbox.on_unavailable": "fail",
	})
}

func TestDalSettingWritesRejectEditReviewBeforePersistence(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Product = config.ProductDal
	setDefaultSettings(t, r)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	c.ok("config/value/write", batchEdit("theme", "night"), nil)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{true, false} {
		c.fails("config/value/write", batchEdit("editReview", enabled), rpc.CodeInvalidParams, "edit_review is a dalgona setting")
		c.fails("config/batchWrite", map[string]any{"edits": []any{
			batchEdit("editReview", enabled),
		}}, rpc.CodeInvalidParams, "edit_review is a dalgona setting")
		c.fails("config/batchWrite", map[string]any{"edits": []any{
			batchEdit("theme", "day"),
			batchEdit("editReview", enabled),
		}}, rpc.CodeInvalidParams, "edit_review is a dalgona setting")
		after, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("rejected edit changed settings.toml: %q", after)
		}
		expectVerbosityAndTheme(t, c, "medium", "night")
		if r.host.Config().EditReview.Enabled {
			t.Fatal("rejected edit enabled live edit review")
		}
		cfg, loadErr := config.Load(config.ProductDal, r.cwd, config.Flags{})
		if loadErr != nil {
			t.Fatalf("reload dal settings: %v", loadErr)
		}
		if cfg.Theme != config.ThemeNight || cfg.EditReview.Enabled {
			t.Fatalf("reloaded dal settings = %+v", cfg)
		}
	}
}

func TestDalgonaSettingWritesAcceptEditReviewToggle(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Product = config.ProductDalgona
	t.Setenv("DALGONA_HOME", r.home)
	setDefaultSettings(t, r)
	c := r.connect()
	for _, enabled := range []bool{true, false} {
		c.ok("config/value/write", batchEdit("editReview", enabled), nil)
		if got := readSettings(t, c)["editReview"]; got != enabled {
			t.Fatalf("live editReview = %v, want %t", got, enabled)
		}
		cfg, err := config.Load(config.ProductDalgona, r.cwd, config.Flags{})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.EditReview.Enabled != enabled {
			t.Fatalf("persisted edit review = %t, want %t", cfg.EditReview.Enabled, enabled)
		}
		c.ok("config/batchWrite", map[string]any{"edits": []any{
			batchEdit("editReview", !enabled),
		}}, nil)
		if got := readSettings(t, c)["editReview"]; got != !enabled {
			t.Fatalf("batch editReview = %v, want %t", got, !enabled)
		}
	}
}

func requireSettingValues(t *testing.T, got, want map[string]any) {
	t.Helper()
	for key, wantValue := range want {
		if !reflect.DeepEqual(got[key], wantValue) {
			t.Fatalf("setting %s = %#v, want %#v", key, got[key], wantValue)
		}
	}
}

func TestSettingsWriteAcceptsAllInteractiveKeysAndAliases(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	t.Setenv("DALGONA_HOME", r.home)
	tableBody := "[edit_style]\ndefault = \"anchor\"\n\"openai/*\" = \"replace\"\n"
	if err := os.WriteFile(filepath.Join(r.home, "settings.toml"), []byte(tableBody), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadWithHome(config.ProductDalgona, r.home, r.cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	r.cfg.Config = loaded
	reopen(t, r)
	c := r.connect()
	c.ok("config/batchWrite", map[string]any{"edits": []any{
		batchEdit("approval", "yolo"),
		batchEdit("sandbox.mode", "off"),
		batchEdit("sandbox.writable_roots", []string{r.cwd}),
		batchEdit("sandbox.network", "deny"),
		batchEdit("sandbox.on_unavailable", "fail"),
		batchEdit("tool_mode", "eval-only"),
		batchEdit("edit_style", "magic"),
		batchEdit("shell_env", "inherit"),
		batchEdit("usage_reserve_pct", 37),
		batchEdit("verbosity", "low"),
		batchEdit("theme", "night"),
		batchEdit("icons", "nerd"),
		batchEdit("status_hide", []string{"cost"}),
		batchEdit("edit_review.enabled", true),
		batchEdit("memory.enabled", false),
		batchEdit("lsp.enabled", true),
		batchEdit("notifications", false),
		batchEdit("reduce_motion", true),
	}}, nil)
	requireSettingValues(t, readSettings(t, c), map[string]any{
		"approval": "yolo", "sandbox.mode": "off", "tool_mode": "eval-only", "edit_style": "magic",
		"shell_env": "inherit", "usage_reserve_pct": float64(37), "verbosity": "low", "theme": "night",
		"icons": "nerd", "statusHide": []any{"cost"}, "editReview": true, "memory.enabled": false,
		"lsp.enabled": true, "notifications": false, "reduce_motion": true,
		"sandbox.writable_roots": []any{r.cwd}, "sandbox.network": "deny", "sandbox.on_unavailable": "fail",
	})
	verifyPersistedExpandedSettings(t, r.cwd)
	for _, edit := range []map[string]any{
		batchEdit("approval_policy", "untrusted"),
		batchEdit("sandbox_mode", "workspace-write"),
		batchEdit("statusHide", []string{"folder"}),
		batchEdit("editReview", false),
	} {
		c.ok("config/value/write", edit, nil)
	}
	requireSettingValues(t, readSettings(t, c), map[string]any{
		"approval": "ask", "sandbox.mode": "workspace-write",
		"statusHide": []any{"folder"}, "editReview": false,
	})
}

func verifyPersistedExpandedSettings(t *testing.T, cwd string) {
	t.Helper()
	loaded, err := config.Load(config.ProductDalgona, cwd, config.Flags{})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.EditStyle.Default != "magic" || loaded.EditStyle.EditStyle("openai/gpt-6") != "replace" {
		t.Fatalf("edit_style table rows lost: %+v", loaded.EditStyle)
	}
	if loaded.UsageReservePct != 37 || loaded.Memory.Enabled || !loaded.LSP.Enabled {
		t.Fatalf("reloaded settings mismatch: %+v", loaded)
	}
}

func TestSettingsWriteValidatesUsageReservePctAndStatusHide(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Product = config.ProductDalgona
	setDefaultSettings(t, r)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	for _, bad := range []struct {
		keyPath string
		value   any
		want    string
	}{
		{"usage_reserve_pct", -1, "usage_reserve_pct must be between 0 and 100"},
		{"usage_reserve_pct", 101, "usage_reserve_pct must be between 0 and 100"},
		{"usage_reserve_pct", 10.5, "usage_reserve_pct must be an integer"},
		{"usage_reserve_pct", "10", "usage_reserve_pct must be an integer"},
		{"usage_reserve_pct", true, "usage_reserve_pct must be an integer"},
		{"statusHide", []string{"model"}, "status_hide: model cannot be hidden"},
		{"status_hide", []string{"model"}, "status_hide: model cannot be hidden"},
	} {
		c.fails("config/value/write", batchEdit(bad.keyPath, bad.value), rpc.CodeInvalidParams, bad.want)
		c.fails("config/batchWrite", map[string]any{"edits": []any{batchEdit(bad.keyPath, bad.value)}}, rpc.CodeInvalidParams, bad.want)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("rejected writes created %s: %v", path, err)
	}
	for _, pct := range []int{0, 37, 100} {
		c.ok("config/value/write", batchEdit("usage_reserve_pct", pct), nil)
		if got := readSettings(t, c)["usage_reserve_pct"]; got != float64(pct) {
			t.Fatalf("usage_reserve_pct = %v, want %d", got, pct)
		}
	}
	reply := c.call("dalgona/settings/read", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("dalgona/settings/read failed: %+v", reply.Error)
	}
	validateSchema(t, "dalgona-schema", "dalgona.settings.read.result.json", reply.Result)
	invalid := `{"version":"` + fileVersion(t, path) + `","settings":[{"key":"usage_reserve_pct","value":10.5,"defaultValue":10,"options":[0,10]}]}`
	if err := validateDalgona(t, "dalgona.settings.read.result.json", []byte(invalid)); err == nil {
		t.Fatal("schema accepted non-integer float for usage_reserve_pct")
	}
}

func TestDalSettingWritesRejectMemoryAndLSPBeforePersistence(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Product = config.ProductDal
	setDefaultSettings(t, r)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	c.ok("config/value/write", batchEdit("notifications", false), nil)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	settings := readSettings(t, c)
	for _, root := range []string{"memory", "lsp"} {
		key := root + ".enabled"
		if _, offered := settings[key]; offered {
			t.Fatalf("dal offers %s", key)
		}
		for _, enabled := range []bool{true, false} {
			edit := batchEdit(key, enabled)
			message := root + " is a dalgona setting"
			c.fails("config/value/write", edit, rpc.CodeInvalidParams, message)
			c.fails("config/batchWrite", map[string]any{"edits": []any{
				batchEdit("notifications", true), edit,
			}}, rpc.CodeInvalidParams, message)
			after, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if !bytes.Equal(before, after) {
				t.Fatalf("rejected %s=%t changed settings.toml: %q", key, enabled, after)
			}
		}
	}
	if got := readSettings(t, c)["notifications"]; got != false {
		t.Fatalf("dal notifications = %v, want false", got)
	}
}
