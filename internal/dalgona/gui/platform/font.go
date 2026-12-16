//go:build gui

package platform

import (
	_ "embed"
	"fmt"
	"sync"

	giofont "gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	TitleFace giofont.Typeface = `"Bricolage Grotesque", Pretendard`
	ProseFace giofont.Typeface = `"Hanken Grotesk", Pretendard`
	CodeFace  giofont.Typeface = `monospace, "Source Code Pro", Pretendard`
	IconFace  giofont.Typeface = `"Symbols Nerd Font Mono"`

	FigureCodeFace giofont.Typeface = `"Source Code Pro", Pretendard`
)

var (
	//go:embed fontfaces/BricolageGrotesque-600.ttf
	bricolage600 []byte
	//go:embed fontfaces/BricolageGrotesque-650.ttf
	bricolage650 []byte
	//go:embed fontfaces/BricolageGrotesque-700.ttf
	bricolage700 []byte
	//go:embed fontfaces/HankenGrotesk-600.ttf
	hanken600 []byte
	//go:embed fontfaces/HankenGrotesk-700.ttf
	hanken700 []byte
	//go:embed fontfaces/HankenGrotesk-Italic-600.ttf
	hankenItalic600 []byte
	//go:embed fontfaces/HankenGrotesk-Italic-700.ttf
	hankenItalic700 []byte
	//go:embed fontfaces/Pretendard-600.otf
	pretendard600 []byte
	//go:embed fontfaces/Pretendard-700.otf
	pretendard700 []byte
	//go:embed fontfaces/SourceCodePro-400.ttf
	sourceCode400 []byte
	//go:embed fontfaces/SourceCodePro-700.ttf
	sourceCode700 []byte
	//go:embed fontfaces/SymbolsNerdSubset.ttf
	symbolsNerd []byte
)

type bundledFace struct {
	family giofont.Typeface
	weight theme.Weight
	style  giofont.Style
	data   []byte
}

var fontCatalog = [...]bundledFace{
	{"Bricolage Grotesque", theme.WeightTitle, giofont.Regular, bricolage600},
	{"Bricolage Grotesque", theme.WeightControl, giofont.Regular, bricolage650},
	{"Bricolage Grotesque", theme.WeightStrong, giofont.Regular, bricolage700},
	{"Hanken Grotesk", theme.WeightText, giofont.Regular, hanken400},
	{"Hanken Grotesk", theme.WeightTitle, giofont.Regular, hanken600},
	{"Hanken Grotesk", theme.WeightStrong, giofont.Regular, hanken700},
	{"Hanken Grotesk", theme.WeightTitle, giofont.Italic, hankenItalic600},
	{"Hanken Grotesk", theme.WeightStrong, giofont.Italic, hankenItalic700},
	{"Pretendard", theme.WeightText, giofont.Regular, pretendard400},
	{"Pretendard", theme.WeightTitle, giofont.Regular, pretendard600},
	{"Pretendard", theme.WeightStrong, giofont.Regular, pretendard700},
	{"Source Code Pro", theme.WeightText, giofont.Regular, sourceCode400},
	{"Source Code Pro", theme.WeightStrong, giofont.Regular, sourceCode700},
	{"Symbols Nerd Font Mono", theme.WeightText, giofont.Regular, symbolsNerd},
}

var FontCollection = sync.OnceValues(parseFontCatalog)

func parseFontCatalog() ([]giofont.FontFace, error) {
	faces := make([]giofont.FontFace, 0, len(fontCatalog))
	for _, bundled := range fontCatalog {
		face, err := opentype.Parse(bundled.data)
		if err != nil {
			return nil, fmt.Errorf("parse bundled font %s %d %s: %w", bundled.family, bundled.weight, bundled.style, err)
		}
		faces = append(faces, giofont.FontFace{
			Font: giofont.Font{Typeface: bundled.family, Weight: FontWeight(bundled.weight), Style: bundled.style},
			Face: face,
		})
	}
	return faces, nil
}

func FigureFaces() (sans, mono, hangul map[int][]byte) {
	return familyFaces("Hanken Grotesk"), familyFaces("Source Code Pro"), familyFaces("Pretendard")
}

func familyFaces(family giofont.Typeface) map[int][]byte {
	faces := map[int][]byte{}
	for _, bundled := range fontCatalog {
		if bundled.family == family && bundled.style == giofont.Regular {
			faces[int(bundled.weight)] = bundled.data
		}
	}
	return faces
}

func FontWeight(w theme.Weight) giofont.Weight {
	return giofont.Weight(w - theme.WeightText)
}

func NewShaper() (*text.Shaper, error) {
	faces, err := FontCollection()
	if err != nil {
		return nil, err
	}
	return text.NewShaper(text.WithCollection(faces)), nil
}
