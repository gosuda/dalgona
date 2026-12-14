//go:build gui

package panel

import (
	"reflect"
	"slices"
	"testing"

	"gioui.org/io/semantic"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSettingsReserveOffersOnlyReplyOptions(t *testing.T) {
	row := settingRow{Key: "usage_reserve_pct", Value: 37, Options: []any{37, 0, 13}}
	h := settingsPanelWithPayload(t, map[string]any{"version": latestRevision, "settings": []settingRow{row}})
	var labels []string
	for _, n := range h.nodes {
		if n.Desc.Class == semantic.RadioButton {
			labels = append(labels, n.Desc.Label)
		}
	}
	if !slices.Equal(labels, []string{"37", "0", "13"}) {
		t.Fatalf("reserve choices = %q, want only reply options in order", labels)
	}
	h.choose("13")
	h.click("Save")
	got := params[batchWrite](t, h.call("config/batchWrite"))
	if got.ExpectedVersion != latestRevision || !slices.Equal(got.Edits, []settingEdit{replaceEdit(row.Key, float64(13))}) {
		t.Fatalf("reserve write = %+v", got)
	}
}

func TestSettingsSaveEveryInteractiveKey(t *testing.T) {
	rows := []rpc.Setting{
		{Key: "theme", Value: "auto", Options: []any{"auto", "night"}},
		{Key: "usage_reserve_pct", Value: 10, Options: []any{10, 25}},
		{Key: "sandbox.writable_roots", Value: []string{}},
		{Key: "statusHide", Value: []string{}, Options: []any{"queue"}},
		{Key: "editReview", Value: false, Options: []any{false, true}},
		{Key: "future.mode", Value: "first", Options: []any{"first", "second"}},
	}
	raw, err := rpc.Marshal(rpc.SettingsReadResponse{Version: latestRevision, Settings: rows})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		t.Run(row.Key, func(t *testing.T) {
			h := settingsPanelWithPayload(t, raw)
			value := changeInteractiveSetting(h, row)
			h.click("Save")
			got := params[batchWrite](t, h.call("config/batchWrite"))
			want := batchWrite{ExpectedVersion: latestRevision, Edits: []settingEdit{{KeyPath: row.Key, Value: value, MergeStrategy: "replace"}}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("write = %+v, want %+v", got, want)
			}
		})
	}
}

func changeInteractiveSetting(h *harness, row rpc.Setting) any {
	h.t.Helper()
	switch row.Key {
	case "sandbox.writable_roots":
		h.typeInto(&h.panels.settings.roots, "/tmp/extra")
		return []any{"/tmp/extra"}
	case "statusHide":
		h.clickNode(semantic.CheckBox, "Queue")
		return []any{"queue"}
	case "editReview":
		h.clickNode(semantic.CheckBox, "Review edits")
		return true
	case "usage_reserve_pct":
		h.choose("25")
		return float64(25)
	default:
		value := row.Options[1].(string)
		h.choose(wordFor(value))
		return value
	}
}
