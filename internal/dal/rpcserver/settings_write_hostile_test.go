package rpcserver

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func settingsBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func requireRefusedAndUnchanged(t *testing.T, c *wireClient, path string, edits ...any) {
	t.Helper()
	before := settingsBytes(t, path)
	m := c.call("config/batchWrite", map[string]any{"edits": edits})
	if m.Error == nil {
		t.Fatalf("batch %v accepted, want refusal; result %s", edits, m.Result)
	}
	if m.Error.Code != rpc.CodeInvalidParams {
		t.Fatalf("batch %v: code %d %q, want %d", edits, m.Error.Code, m.Error.Message, rpc.CodeInvalidParams)
	}
	if after := settingsBytes(t, path); !bytes.Equal(before, after) {
		t.Fatalf("refused batch %v changed settings.toml: %q -> %q", edits, before, after)
	}
}

func TestSettingsBatchRefusesHostileEditsLeavingFileIdentical(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	setDefaultSettings(t, r)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	c.ok("config/value/write", batchEdit("theme", "night"), nil)
	huge := strings.Repeat("x", 1<<20)
	cases := map[string][]any{
		"unknown key":             {batchEdit("no_such_key", "x")},
		"unknown dotted key":      {batchEdit("sandbox.nope", "x")},
		"empty key":               {batchEdit("", "x")},
		"key with newline":        {batchEdit("theme\nmodel", "night")},
		"toml injection in key":   {batchEdit("theme = \"night\"\n[x]", "night")},
		"theme wrong type":        {batchEdit("theme", 5)},
		"theme null":              {batchEdit("theme", nil)},
		"theme list":              {batchEdit("theme", []any{"night"})},
		"theme oversized":         {batchEdit("theme", huge)},
		"theme newline injection": {batchEdit("theme", "night\"\nmodel = \"x")},
		"reserve negative":        {batchEdit("usage_reserve_pct", -1)},
		"reserve above 100":       {batchEdit("usage_reserve_pct", 101)},
		"reserve huge":            {batchEdit("usage_reserve_pct", int64(1)<<62)},
		"reserve float":           {batchEdit("usage_reserve_pct", 1.5)},
		"reserve string":          {batchEdit("usage_reserve_pct", "5")},
		"flag as string":          {batchEdit("notifications", "true")},
		"flag as number":          {batchEdit("memory.enabled", 1)},
		"unknown icon profile":    {batchEdit("icons", "ASCII")},
		"motion as string":        {batchEdit("icons", "ascii"), batchEdit("reduce_motion", "true")},
		"motion alias":            {batchEdit("reduceMotion", true)},
		"status_hide not list":    {batchEdit("status_hide", "cost")},
		"status_hide mixed list":  {batchEdit("status_hide", []any{"cost", 3})},
		"status_hide model":       {batchEdit("status_hide", []any{"model"})},
		"status_hide unknown":     {batchEdit("status_hide", []any{"nope"})},
		"status_hide huge":        {batchEdit("status_hide", []any{huge})},
		"writable_roots not list": {batchEdit("sandbox.writable_roots", "/tmp")},
		"legacy sandbox":          {batchEdit("sandbox", "read-only")},
		"legacy writable roots":   {batchEdit("sandbox_writable_roots", []any{"/tmp"})},
		"decider through generic": {batchEdit("approval_decider.decider", "x")},
		"model without provider":  {batchEdit("model", "gpt")},
		"model wrong type":        {batchEdit("model", 7)},
		"reasoning bogus":         {batchEdit("reasoning", "ludicrous")},
		"approval bogus":          {batchEdit("approval", "bogus-policy")},
		"approval empty":          {batchEdit("approval", "")},
		"valid then invalid":      {batchEdit("verbosity", "low"), batchEdit("theme", "dusk")},
		"invalid then valid":      {batchEdit("theme", "dusk"), batchEdit("verbosity", "low")},
		"valid then unknown":      {batchEdit("verbosity", "low"), batchEdit("zzz", 1)},
		"valid then wrong type":   {batchEdit("verbosity", "low"), batchEdit("notifications", "no")},
		"valid then bad strategy": {batchEdit("verbosity", "low"), map[string]any{"keyPath": "icons", "value": "nerd", "mergeStrategy": "append"}},
		"valid then bad reserve":  {batchEdit("verbosity", "low"), batchEdit("usage_reserve_pct", 200)},
		"valid then legacy":       {batchEdit("verbosity", "low"), batchEdit("sandbox", "x")},
		"edit is not an object":   {"theme"},
		"keyPath is not a string": {map[string]any{"keyPath": 3, "value": "x", "mergeStrategy": "replace"}},
		"missing keyPath":         {map[string]any{"value": "x", "mergeStrategy": "replace"}},
		"duplicate valid+invalid": {batchEdit("theme", "day"), batchEdit("theme", "dusk")},
	}
	for name, edits := range cases {
		t.Run(name, func(t *testing.T) {
			requireRefusedAndUnchanged(t, c, path, edits...)
		})
	}
	expectVerbosityAndTheme(t, c, "medium", "night")
}

func TestSettingsBatchRefusesMalformedEnvelope(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	setDefaultSettings(t, r)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	c.ok("config/value/write", batchEdit("theme", "night"), nil)
	before := settingsBytes(t, path)
	for name, params := range map[string]any{
		"edits is object":      map[string]any{"edits": map[string]any{"keyPath": "theme"}},
		"edits is string":      map[string]any{"edits": "theme"},
		"edits is null":        map[string]any{"edits": nil},
		"params is array":      []any{batchEdit("theme", "day")},
		"params is string":     "theme",
		"expectedVersion int":  map[string]any{"expectedVersion": 4, "edits": []any{batchEdit("theme", "day")}},
		"filePath int":         map[string]any{"filePath": 4, "edits": []any{batchEdit("theme", "day")}},
		"filePath other":       map[string]any{"filePath": "/etc/passwd", "edits": []any{batchEdit("theme", "day")}},
		"version not a digest": map[string]any{"expectedVersion": "zz", "edits": []any{batchEdit("theme", "day")}},
	} {
		if m := c.call("config/batchWrite", params); m.Error == nil {
			t.Fatalf("%s accepted: %s", name, m.Result)
		}
		if after := settingsBytes(t, path); !bytes.Equal(before, after) {
			t.Fatalf("%s changed settings.toml: %q", name, after)
		}
	}
	expectVerbosityAndTheme(t, c, "medium", "night")
}

func TestSettingsDalRefusesDalgonaOnlyKeysLeavingFileIdentical(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	r.cfg.Config.Product = config.ProductDal
	setDefaultSettings(t, r)
	c := r.connect()
	path := filepath.Join(r.home, "settings.toml")
	c.ok("config/value/write", batchEdit("theme", "night"), nil)
	for _, key := range []string{"editReview", "edit_review.enabled", "memory.enabled", "lsp.enabled"} {
		requireRefusedAndUnchanged(t, c, path, batchEdit("theme", "day"), batchEdit(key, true))
		requireRefusedAndUnchanged(t, c, path, batchEdit(key, false))
	}
	expectVerbosityAndTheme(t, c, "medium", "night")
}

func soleSettingsWinner(t *testing.T, wins []bool, version string) int {
	t.Helper()
	won := -1
	for i, w := range wins {
		if !w {
			continue
		}
		if won >= 0 {
			t.Fatalf("writers %d and %d both won against version %s: a lost update", won, i, version)
		}
		won = i
	}
	if won < 0 {
		t.Fatal("no writer won")
	}
	return won
}

func TestSettingsConcurrentVersionedWritersNeverLoseAnUpdate(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	setDefaultSettings(t, r)
	path := filepath.Join(r.home, "settings.toml")
	var initial settingsReadResult
	r.connect().ok("dalgona/settings/read", map[string]any{}, &initial)
	const writers = 8
	themes := []string{"day", "night", "auto", "auto-soft", "day", "night", "auto", "auto-soft"}
	clients := make([]*wireClient, writers)
	for i := range clients {
		clients[i] = r.connect()
	}
	wins := make([]bool, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			m := clients[i].call("config/batchWrite", map[string]any{
				"expectedVersion": initial.Version,
				"edits":           []any{batchEdit("theme", themes[i])},
			})
			wins[i] = m.Error == nil
			if m.Error != nil && m.Error.Code != rpc.CodeInvalidRequest {
				t.Errorf("writer %d: code %d %q, want %d", i, m.Error.Code, m.Error.Message, rpc.CodeInvalidRequest)
			}
		})
	}
	wg.Wait()
	won := soleSettingsWinner(t, wins, initial.Version)
	if !strings.Contains(string(settingsBytes(t, path)), "theme = '"+themes[won]+"'") {
		t.Fatalf("settings.toml %q does not hold the winner's theme %q", settingsBytes(t, path), themes[won])
	}
}
