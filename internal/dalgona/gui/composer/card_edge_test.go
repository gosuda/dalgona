//go:build gui

package composer

import (
	"image/color"
	"math"
	"testing"

	"gioui.org/layout"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestComposerRestEdgeMeetsContrast(t *testing.T) {
	h := newHarness(t, Host{})
	gtx := layout.Context{Source: h.router.Source()}
	for _, name := range []theme.Name{theme.Night, theme.SoftNight, theme.Day, theme.SoftDay} {
		p := name.Palette()
		edge, _ := h.dock.cardBorder(gtx, h.env, p)
		for _, ground := range []color.NRGBA{p.Surface, p.Canvas} {
			a, b := cardLuminance(edge), cardLuminance(ground)
			if ratio := (max(a, b) + 0.05) / (min(a, b) + 0.05); ratio < 3 {
				t.Errorf("theme %d composer edge contrast %.2f below 3:1", name, ratio)
			}
		}
	}
}

func cardLuminance(c color.NRGBA) float64 {
	linear := func(channel uint8) float64 {
		v := float64(channel) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}
