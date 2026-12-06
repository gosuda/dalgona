//go:build gui

package manage

import (
	"maps"
	"slices"
	"testing"
	"time"

	"gioui.org/layout"
	"gioui.org/widget"
)

func watchPoint(t *testing.T) {
	t.Helper()
	held := map[time.Time]map[*widget.Clickable]string{}
	pointShown = func(gtx layout.Context, a action) {
		frame := held[gtx.Now]
		if frame == nil {
			frame = map[*widget.Clickable]string{}
			held[gtx.Now] = frame
		}
		if _, again := frame[a.click]; !again && len(frame) > 0 {
			t.Errorf("one frame shows the pointed action %q beside %q", a.label, slices.Sorted(maps.Values(frame)))
		}
		frame[a.click] = a.label
	}
	t.Cleanup(func() { pointShown = nil })
}
