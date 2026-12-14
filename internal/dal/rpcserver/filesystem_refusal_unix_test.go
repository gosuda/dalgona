//go:build unix

package rpcserver

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func refuseDirectoryWrite(t *testing.T, dir string, action func() message) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, info.Mode().Perm()&^0o222); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chmod(dir, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}()
	m := action()
	if m.Error == nil || !strings.Contains(m.Error.Message, syscall.EACCES.Error()) || !strings.Contains(m.Error.Message, dir) {
		t.Fatalf("want permission denial naming %s, got error %v result %s", dir, m.Error, m.Result)
	}
}

func TestRefusedSettingsSaveKeepsDiskAndNextProviderEffort(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	requests := recordRequestsListing(t, r, `{"data":[{"id":"gpt-6.1-sol"}]}`)
	r.cfg.Config.Model = "openai/gpt-6.1-sol"
	reopen(t, r)
	c := r.connect()
	id := startThread(t, r, c, nil)
	c.ok("config/value/write", batchEdit("reasoning", "high"), nil)
	path := filepath.Join(r.home, "settings.toml")
	before := settingsBytes(t, path)
	if len(before) == 0 {
		t.Fatal("missing saved settings")
	}
	change := batchEdit("reasoning", "low")
	refuseDirectoryWrite(t, r.home, func() message { return c.call("config/value/write", change) })
	if after := settingsBytes(t, path); !bytes.Equal(before, after) {
		t.Fatalf("refused save changed settings: %q -> %q", before, after)
	}
	for _, effort := range []string{"high", "low"} {
		if effort == "low" {
			c.ok("config/value/write", change, nil)
		}
		overrideTurn(t, c, prompt(id, "check "+effort))
		seen := requests.seen()
		if len(seen) == 0 || seen[len(seen)-1].effort != effort {
			t.Fatalf("want provider effort %s, got %+v", effort, seen)
		}
	}
}

func TestRefusedThreadStartLeavesOnlyUsableOriginalJournal(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	id := startThread(t, r, c, nil)
	dir := filepath.Join(r.home, "sessions")
	path := filepath.Join(dir, id, "journal.jsonl")
	before, err := os.ReadFile(path)
	if err != nil || len(before) == 0 {
		t.Fatalf("original journal: %d bytes, %v", len(before), err)
	}
	refuseDirectoryWrite(t, dir, func() message { return c.call("thread/start", map[string]string{"cwd": r.cwd}) })
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != id {
		t.Fatalf("want only session %s, got %v, %v", id, entries, err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("original journal changed after refused start: %v", err)
	}
	overrideTurn(t, c, prompt(id, "continue"))
	other := startThread(t, r, c, nil)
	if other == id {
		t.Fatal("retry reused original thread")
	}
	overrideTurn(t, c, prompt(other, "start fresh"))
}
