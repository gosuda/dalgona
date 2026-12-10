package tui

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
)

//go:embed brand/dal.png
var dalPNG []byte

//go:embed brand/dalgona.png
var dalgonaPNG []byte

//go:embed brand/dalgona-hairline-crack.png
var dalgonaHairlineCrackPNG []byte

//go:embed brand/dalgona-stamped-clean.png
var dalgonaStampedCleanPNG []byte

type candyState uint8

const (
	candyIntact candyState = iota
	candyHairlineCrack
	candyStampedClean
)

const (
	candyFailLimit      = 3
	candyHighContextPct = 85
)

func (s candyState) String() string {
	switch s {
	case candyIntact:
		return "intact"
	case candyHairlineCrack:
		return "hairline-crack"
	case candyStampedClean:
		return "stamped-clean"
	}
	return "intact"
}

func detectImageProto(getenv func(string) string) string {
	term := getenv("TERM")
	if term == "" || term == "dumb" || getenv("TMUX") != "" || getenv("STY") != "" {
		return ""
	}
	if kittyTerminal(getenv, term) {
		return "kitty"
	}
	if getenv("TERM_PROGRAM") == "iTerm.app" || getenv("ITERM_SESSION_ID") != "" {
		return "iterm"
	}
	return ""
}

func kittyTerminal(getenv func(string) string, term string) bool {
	return getenv("KITTY_WINDOW_ID") != "" || strings.Contains(term, "kitty") ||
		strings.Contains(term, "ghostty") || getenv("WEZTERM_PANE") != ""
}

func brandPNG(product string, t theme) []byte {
	return brandCandyPNG(product, candyIntact, t)
}

func brandCandyPNG(product string, state candyState, t theme) []byte {
	switch product {
	case "dal":
		if tinted, err := tintPNG(dalPNG, paletteHex(t, roleAccentText)); err == nil {
			return tinted
		}
		return dalPNG
	case "dalgona":
		return dalgonaStatePNG(state)
	}
	return nil
}

func dalgonaStatePNG(state candyState) []byte {
	switch state {
	case candyIntact:
		return dalgonaPNG
	case candyHairlineCrack:
		return dalgonaHairlineCrackPNG
	case candyStampedClean:
		return dalgonaStampedCleanPNG
	}
	return dalgonaPNG
}

func tintPNG(src []byte, hex string) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	var v uint32
	if _, err := fmt.Sscanf(hex, "#%06x", &v); err != nil {
		return nil, err
	}
	tint := color.NRGBA{R: uint8(v >> 16 & 0xff), G: uint8(v >> 8 & 0xff), B: uint8(v & 0xff)}
	bounds := img.Bounds()
	out := image.NewNRGBA(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			tint.A = uint8(a >> 8 & 0xff)
			out.SetNRGBA(x, y, tint)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
