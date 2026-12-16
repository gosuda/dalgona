package tui

import (
	"math"
	"strings"
)

type chromeGlyphs struct {
	ascii                                          bool
	solid, hollow, prompt                          string
	rule, topRail, sideRail, blankRail, bottomRail string
	focusRail, focusMark                           string
	separator, overflow, ellipsis                  string
	up, down, left, right, upDown, leftRight       string
}

type iconSet struct {
	chromeGlyphs
	nerd     bool
	effort   [4]string
	approval map[string]string
	sandbox  map[string]string
	folder   string
	queue    string
}

var unicodeIcons = &iconSet{
	chromeGlyphs: chromeGlyphs{
		solid: "▪", hollow: "▫", prompt: "›",
		rule: dockHairlineChar, topRail: panelTopRail, sideRail: panelSideRail, blankRail: panelBlankRail, bottomRail: panelBottomRail,
		focusRail: panelFocusRail, focusMark: panelFocusMark,
		separator: panelHintSeparator, overflow: "↓", ellipsis: "…",
		up: "↑", down: "↓", left: "←", right: "→", upDown: "↑/↓", leftRight: "←/→",
	},
	effort:   [4]string{"⣀", "⣤", "⣶", "⣿"},
	approval: map[string]string{"ask": "?", "auto": "✓", "yolo": "!"},
	sandbox:  map[string]string{"read-only": "⊠", "workspace-write": "⊡", "off": "⊘"},
	folder:   "▸",
	queue:    "+",
}

var nerdIcons = &iconSet{
	chromeGlyphs: unicodeIcons.chromeGlyphs,
	nerd:         true,
	effort:       [4]string{"\U000f0873", "\U000f0875", "\U000f029a", "\U000f0874"},
	approval:     map[string]string{"ask": "\U000f0e47", "auto": "\U000f167a", "yolo": "\U000f0238"},
	sandbox:      map[string]string{"read-only": "\U000f0341", "workspace-write": "\U000f03d7", "off": "\U000f002a"},
	folder:       "\U000f0256",
	queue:        "\U000f051f",
}

var asciiIcons = &iconSet{
	chromeGlyphs: chromeGlyphs{
		ascii: true,
		solid: "*", hollow: "o", prompt: ">",
		rule: "-", topRail: "+- ", sideRail: "| ", blankRail: "|", bottomRail: "+- ",
		focusRail: "> ", focusMark: "* ",
		separator: " : ", overflow: "v", ellipsis: "...",
		up: "Up", down: "Down", left: "Left", right: "Right", upDown: "Up/Down", leftRight: "Left/Right",
	},
	effort:   [4]string{"1", "2", "3", "4"},
	approval: map[string]string{"ask": "?", "auto": "A", "yolo": "!"},
	sandbox:  map[string]string{"read-only": "R", "workspace-write": "W", "off": "X"},
	folder:   "/",
	queue:    "+",
}

var statusMarks = map[string]string{
	"Ready": ":", "Waiting": "?", "Done": "+", "Failed": "x",
	"Declined": "-", "Stopped": "/", "Timed out": "~", "Offline": "!",
}

func (icons *iconSet) statusMark(word string) string {
	if word == "Working" {
		return icons.solid
	}
	return statusMarks[word]
}

func (icons *iconSet) context(fraction float64) string {
	if !icons.nerd {
		return ""
	}
	return string(moonGlyphs[int(math.Round(fraction*moonSteps))])
}

var asciiHints = strings.NewReplacer(
	unicodeIcons.separator, asciiIcons.separator,
	unicodeIcons.ellipsis, asciiIcons.ellipsis,
	unicodeIcons.upDown, asciiIcons.upDown,
	unicodeIcons.leftRight, asciiIcons.leftRight,
	unicodeIcons.up, asciiIcons.up,
	unicodeIcons.down, asciiIcons.down,
	unicodeIcons.left, asciiIcons.left,
	unicodeIcons.right, asciiIcons.right,
)

func (icons *iconSet) hint(text string) string {
	if !icons.ascii {
		return text
	}
	return asciiHints.Replace(text)
}
