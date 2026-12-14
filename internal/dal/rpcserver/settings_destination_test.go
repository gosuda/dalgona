package rpcserver

import (
	"bytes"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestEmptyBatchDestinationCannotWriteLiveSettings(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	c := r.connect()
	var saved batchWriteResult
	c.ok("config/value/write", batchEdit("theme", "night"), &saved)
	before := settingsBytes(t, saved.FilePath)
	edits := []any{batchEdit("theme", "day")}
	for _, path := range []any{"", nil, saved.FilePath + " "} {
		result := c.call("config/batchWrite", map[string]any{"filePath": path, "edits": edits})
		if result.Error == nil || result.Error.Code != rpc.CodeInvalidParams || result.Error.Message != "filePath must be "+saved.FilePath {
			t.Errorf("filePath %#v: got %v, want -32602 naming the settings path", path, result.Error)
		}
		if !bytes.Equal(before, settingsBytes(t, saved.FilePath)) || r.host.Config().Theme != config.ThemeNight {
			t.Fatalf("filePath %#v changed disk or live theme", path)
		}
	}
	c.ok("config/batchWrite", map[string]any{"filePath": saved.FilePath, "expectedVersion": saved.Version, "edits": edits}, nil)
	if theme := readSettings(t, c)["theme"]; theme != "day" {
		t.Fatalf("matching destination and version left theme %v", theme)
	}
}
