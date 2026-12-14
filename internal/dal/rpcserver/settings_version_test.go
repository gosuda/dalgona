package rpcserver

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestEmptyExpectedVersionCannotOverwritePeerSettings(t *testing.T) {
	r := newRig(t, config.ApprovalAuto)
	writer := r.connect()
	var initial settingsReadResult
	writer.ok("dalgona/settings/read", map[string]any{}, &initial)
	r.openHost()
	peer := r.connect()
	var saved batchWriteResult
	peer.ok("config/value/write", batchEdit("theme", "night"), &saved)
	for _, version := range []any{"", nil, initial.Version} {
		result := writer.call("config/batchWrite", map[string]any{
			"expectedVersion": version,
			"edits":           []any{batchEdit("theme", "day")},
		})
		if result.Error == nil || result.Error.Code != rpc.CodeInvalidRequest {
			t.Errorf("expectedVersion %#v: got error %v, want -32600", version, result.Error)
		}
		if theme := readSettings(t, peer)["theme"]; theme != "night" {
			t.Fatalf("expectedVersion %#v overwrote peer theme with %v", version, theme)
		}
	}
	writer.ok("config/batchWrite", map[string]any{"expectedVersion": saved.Version, "edits": []any{batchEdit("theme", "day")}}, nil)
	if theme := readSettings(t, peer)["theme"]; theme != "day" {
		t.Fatalf("matching version left theme %v", theme)
	}
}
