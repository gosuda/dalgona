//go:build gui

package panel

import (
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestServerFieldsExposeOverridesWithoutBreakingJoiners(t *testing.T) {
	tail := "א\u200dב" + strings.Repeat("x", 10000)
	source := "start\u202e" + tail
	for _, field := range []string{"model", "modelID", "description", "settingLabel", "settingValue"} {
		t.Run(field, func(t *testing.T) {
			h := hostileFieldPanel(t, field, source)
			assertServerField(t, h, "start<U+202E>"+tail)
		})
	}
}

func assertServerField(t *testing.T, h *harness, want string) {
	t.Helper()
	found := false
	for _, n := range h.nodes {
		for _, text := range []string{n.Desc.Label, n.Desc.Description} {
			if strings.ContainsRune(text, '\u202e') {
				t.Fatalf("raw override in %.36q", text)
			}
			found = found || strings.Contains(text, want)
		}
	}
	if !found {
		t.Fatal("missing escaped field with intact joiner and long suffix")
	}
}

func hostileFieldPanel(t *testing.T, field, source string) *harness {
	t.Helper()
	model := rpc.Model{ID: "provider/model"}
	switch field {
	case "model":
		model.DisplayName = source
	case "modelID":
		model.ID = source
	case "description":
		model.Description = source
	default:
		key, value := "custom", "default"
		if field == "settingLabel" {
			key = source
		} else {
			value = source
		}
		return settingsPanelWithPayload(t, map[string]any{"version": originalRevision, "settings": []settingRow{{Key: key, Value: value, Options: []any{value, "other"}}}})
	}
	return modelPanelWith(t, []rpc.Model{model}, rpc.ConfigValues{Model: model.ID})
}
