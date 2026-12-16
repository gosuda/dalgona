//go:build gui

package decisions

import (
	"image"
	"testing"

	"gioui.org/unit"
)

func TestInspectionViewportDensityAndTextScale(t *testing.T) {
	for _, tc := range []struct {
		name   string
		metric unit.Metric
		want   image.Point
	}{
		{"density 1 text 1", unit.Metric{PxPerDp: 1, PxPerSp: 1}, image.Pt(1280, 900)},
		{"density 2 text 1", unit.Metric{PxPerDp: 2, PxPerSp: 2}, image.Pt(2560, 1800)},
		{"density 1 text 2", unit.Metric{PxPerDp: 1, PxPerSp: 2}, image.Pt(1280, 1800)},
		{"density 2 text 2", unit.Metric{PxPerDp: 2, PxPerSp: 4}, image.Pt(2560, 3600)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := inspectionViewport(tc.metric); got != tc.want {
				t.Fatalf("inspectionViewport(%+v) = %v, want %v", tc.metric, got, tc.want)
			}
		})
	}
}
