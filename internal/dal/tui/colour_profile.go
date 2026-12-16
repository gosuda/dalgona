package tui

import (
	"image/color"
	"math"
	"strconv"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

var referenceGround = map[themeName]uint32{
	themeNight: 0x111113, themeSoftNight: 0x212225,
	themeDay: 0xFFFCF0, themeSoftDay: 0xE6E4D9,
}

type terminalPalette struct {
	roles   [roleCount]uint32
	fills   [4]uint32
	ink     uint32
	marks   [roleCount]string
	prompts [4]string
}

var darkPalette = terminalPalette{
	roles:   [roleCount]uint32{250, 246, 242, 215, 210, 149, 220},
	fills:   [4]uint32{141, 80, 75, 212},
	ink:     233,
	marks:   [roleCount]string{roleFailedText: "91", roleAddedText: "92", roleWarningText: "93"},
	prompts: [4]string{"96", "96", "94", "95"},
}

var lightPalette = terminalPalette{
	roles:   [roleCount]uint32{233, 238, 242, 94, 88, 22, 58},
	fills:   [4]uint32{54, 23, 24, 89},
	ink:     230,
	marks:   [roleCount]string{roleFailedText: "31", roleAddedText: "32", roleWarningText: "33"},
	prompts: [4]string{"36", "36", "34", "35"},
}

func (t theme) terminalPalette() *terminalPalette {
	if t.name == themeDay || t.name == themeSoftDay {
		return &lightPalette
	}
	return &darkPalette
}

func (t theme) roleToken(r role) uint32 {
	if t.profile == colorprofile.ANSI256 {
		return t.terminalPalette().roles[r]
	}
	return palettes[t.name][r]
}

func (t theme) pointTokens(hue int) (fill, ink uint32) {
	if t.profile == colorprofile.ANSI256 {
		p := t.terminalPalette()
		return p.fills[hue], p.ink
	}
	pair := hues[t.name][hue]
	return pair[0], pair[1]
}

func (t theme) colourCodes(prefix string, value uint32) []string {
	if t.profile == colorprofile.ANSI256 {
		return []string{prefix, "5", strconv.Itoa(int(value))}
	}
	return []string{prefix, "2", strconv.Itoa(int(value >> 16)), strconv.Itoa(int(value >> 8 & 255)), strconv.Itoa(int(value & 255))}
}

func colourRGB(c color.Color) uint32 {
	r, g, b, _ := c.RGBA()
	return (r>>8)<<16 | (g>>8)<<8 | b>>8
}

func relativeLuminance(rgb uint32) float64 {
	linear := func(channel uint32) float64 {
		v := float64(channel&255) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(rgb>>16) + 0.7152*linear(rgb>>8) + 0.0722*linear(rgb)
}

func (t theme) tokenLuminance(token uint32) float64 {
	if t.profile == colorprofile.ANSI256 {
		token = colourRGB(ansi.IndexedColor(token & 255))
	}
	return relativeLuminance(token)
}

func contrast(a, b float64) float64 {
	return (max(a, b) + 0.05) / (min(a, b) + 0.05)
}

func (t *theme) checkContrast(background uint32) {
	ground := relativeLuminance(background)
	for r := range roleCount {
		minimum := 4.5
		if r == roleFaint {
			minimum = 3
		}
		t.fallback[r] = contrast(ground, t.tokenLuminance(t.roleToken(r))) < minimum
	}
	for hue := range 4 {
		fill, ink := t.pointTokens(hue)
		light := t.tokenLuminance(fill)
		ratio := contrast(ground, light)
		t.plainPrompt[hue] = ratio < 4.5
		t.reversePoint[hue] = ratio < 3 || contrast(light, t.tokenLuminance(ink)) < 4.5
	}
}

func (t theme) markdownColour(r role) string {
	if t.profile == colorprofile.ANSI256 {
		return strconv.Itoa(int(t.roleToken(r)))
	}
	return paletteHex(t, r)
}

func (t theme) legibleMarkdown(text string) string {
	for _, r := range [...]role{roleText, roleDim, roleFaint, roleAccentText} {
		if !t.fallback[r] {
			continue
		}
		prefix := "\x1b[" + strings.Join(t.colourCodes("38", t.roleToken(r)), ";")
		text = strings.ReplaceAll(text, prefix+"m", "\x1b[1;39m")
		text = strings.ReplaceAll(text, prefix+";", "\x1b[1;39;")
	}
	return text
}
