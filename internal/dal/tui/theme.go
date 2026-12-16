package tui

import (
	"hash/fnv"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

type role int

const (
	roleText role = iota
	roleDim
	roleFaint
	roleAccentText
	roleFailedText
	roleAddedText
	roleWarningText
	roleCount
)

type themeName string

const (
	themeNight     themeName = "night"
	themeSoftNight themeName = "soft-night"
	themeDay       themeName = "day"
	themeSoftDay   themeName = "soft-day"
)

var palettes = map[themeName][roleCount]uint32{
	themeNight: {
		roleText: 0xCECDC3, roleDim: 0x9F9D96, roleFaint: 0x6F6E69, roleAccentText: 0xDA702C,
		roleFailedText: 0xE8705F, roleAddedText: 0x879A39, roleWarningText: 0xD0A215,
	},
	themeSoftNight: {
		roleText: 0xCECDC3, roleDim: 0x9F9D96, roleFaint: 0x6F6E69, roleAccentText: 0xEC8B49,
		roleFailedText: 0xF89A8A, roleAddedText: 0xA0AF54, roleWarningText: 0xD0A215,
	},
	themeDay: {
		roleText: 0x100F0F, roleDim: 0x403E3C, roleFaint: 0x6F6E69, roleAccentText: 0x71320D,
		roleFailedText: 0x6C201C, roleAddedText: 0x3D4C07, roleWarningText: 0x664D01,
	},
	themeSoftDay: {
		roleText: 0x100F0F, roleDim: 0x403E3C, roleFaint: 0x6F6E69, roleAccentText: 0x71320D,
		roleFailedText: 0x6C201C, roleAddedText: 0x3D4C07, roleWarningText: 0x664D01,
	},
}

var nightHues = [4][2]uint32{
	{0xB4A1ED, 0x100F0F}, {0x3AA99F, 0x100F0F}, {0x66A0C8, 0x100F0F}, {0xE47DA8, 0x100F0F},
}

var dayHues = [4][2]uint32{
	{0x563790, 0xFFFCF0}, {0x1C6C66, 0xFFFCF0}, {0x1A4F8C, 0xFFFCF0}, {0x87285E, 0xFFFCF0},
}

var hues = map[themeName][4][2]uint32{
	themeNight:     nightHues,
	themeSoftNight: nightHues,
	themeDay:       dayHues,
	themeSoftDay:   dayHues,
}

type theme struct {
	name         themeName
	known        bool
	profile      colorprofile.Profile
	fallback     [roleCount]bool
	plainPrompt  [4]bool
	reversePoint [4]bool
}

func isExplicitTheme(setting string) bool {
	switch themeName(setting) {
	case themeNight, themeSoftNight, themeDay, themeSoftDay:
		return true
	}
	return false
}

func resolveTheme(setting string, dark bool) themeName {
	switch setting {
	case "night", "soft-night", "day", "soft-day":
		return themeName(setting)
	case "auto-soft":
		if dark {
			return themeSoftNight
		}
		return themeSoftDay
	}
	if dark {
		return themeNight
	}
	return themeDay
}

func threadHue(threadID string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(threadID))
	return int(h.Sum32() % 4)
}

func sgr(codes []string) string {
	return "\x1b[" + strings.Join(codes, ";") + "m"
}

const reset = "\x1b[0m"

func (t theme) hasTextColour() bool {
	return t.profile == colorprofile.TrueColor || t.profile == colorprofile.ANSI256
}

func (t theme) codes(r role) []string {
	if t.profile == colorprofile.ANSI && r == roleFaint {
		return []string{"90"}
	}
	if !t.hasTextColour() || t.fallback[r] {
		return nil
	}
	return t.colourCodes("38", t.roleToken(r))
}

func (t theme) paint(r role, s string) string {
	if s == "" {
		return ""
	}
	codes := t.codes(r)
	if len(codes) == 0 {
		if t.fallback[r] || r == roleAccentText || !t.known && r == roleFailedText {
			return "\x1b[1m" + s + reset
		}
		return s
	}
	return sgr(codes) + s + reset
}

func (t theme) paintBold(r role, s string) string {
	return sgr(append([]string{"1"}, t.codes(r)...)) + s + reset
}

func (t theme) paintHairline(s string) string {
	return t.paint(roleFaint, s)
}

func (t theme) paintSubtle(s string) string {
	return t.paint(roleDim, s)
}

func (t theme) paintSymbol(r role, s string) string {
	if t.profile == colorprofile.ANSI {
		return "\x1b[" + t.terminalPalette().marks[r] + "m" + s + reset
	}
	return t.paint(r, s)
}

func (t theme) paintChange(r role, text string) string {
	if t.profile != colorprofile.ANSI {
		return t.paint(r, text)
	}
	_, n := utf8.DecodeRuneInString(text)
	return t.paintSymbol(r, text[:n]) + text[n:]
}

func (t theme) paintAddedCount(added string) string {
	if t.profile == colorprofile.ANSI {
		return t.paintSymbol(roleAddedText, "+") + t.paintBold(roleText, strings.TrimPrefix(added, "+"))
	}
	return t.paintBold(roleAddedText, added)
}

func (t theme) liveTag(hue int, s string) string {
	if !t.hasTextColour() || t.reversePoint[hue] {
		return "\x1b[1;7m" + s + reset
	}
	fill, ink := t.pointTokens(hue)
	codes := append([]string{"1"}, t.colourCodes("38", ink)...)
	codes = append(codes, t.colourCodes("48", fill)...)
	return sgr(codes) + s + reset
}

func (t theme) promptMark(hue int) string {
	return t.hueText(hue, "›")
}

func (t theme) hueText(hue int, s string) string {
	codes := []string{"1"}
	switch {
	case t.profile == colorprofile.ANSI:
		codes = append(codes, t.terminalPalette().prompts[hue])
	case t.hasTextColour() && !t.plainPrompt[hue]:
		fill, _ := t.pointTokens(hue)
		codes = append(codes, t.colourCodes("38", fill)...)
	}
	return sgr(codes) + s + reset
}

func (s *screenState) setTheme() {
	if !isExplicitTheme(s.themeSetting) && !s.hasDark {
		s.theme = theme{}
		return
	}
	s.theme = theme{name: resolveTheme(s.themeSetting, s.dark), known: true, profile: s.profile}
	if s.theme.hasTextColour() {
		ground := s.background
		if !s.hasDark {
			ground = referenceGround[s.theme.name]
		}
		s.theme.checkContrast(ground)
	}
}

func (s *screenState) dockTheme() theme {
	if s.theme.known {
		return s.theme
	}
	return theme{name: resolveTheme(s.themeSetting, true)}
}

func (t theme) mark(s string) string {
	attrs := []string{"1"}
	if t.known {
		attrs = append(attrs, "4")
	}
	return sgr(append(attrs, t.codes(roleAccentText)...)) + s + reset
}

func (s *screenState) emit(text string) string {
	if s.profile == colorprofile.TrueColor {
		return text
	}
	var out strings.Builder
	writer := colorprofile.Writer{Forward: &out, Profile: s.profile}
	if _, err := writer.WriteString(text); err != nil {
		return ansi.Strip(text)
	}
	return out.String()
}

func asciiRenderer() tea.Msg {
	return tea.ColorProfileMsg{Profile: colorprofile.ASCII}
}

func (s *screenState) settleColour() {
	s.color = s.env.Getenv("NO_COLOR") == "" && s.reported != colorprofile.ASCII
	switch {
	case !s.color:
		s.profile = colorprofile.ASCII
	case s.reported != colorprofile.Unknown:
		s.profile = s.reported
	}
	s.setTheme()
}

func (m *model) applyEnv(msg tea.EnvMsg) {
	m.screen.env = msg
	m.applyMotion(msg)
	m.screen.settleColour()
}

func (m *model) applyColorProfile(msg tea.ColorProfileMsg) tea.Cmd {
	m.screen.reported = msg.Profile
	m.screen.settleColour()
	if !m.screen.color && msg.Profile != colorprofile.ASCII {
		return asciiRenderer
	}
	return nil
}

func (m *model) updateColour(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case tea.EnvMsg:
		cmd := m.applyEnvMsg(msg)
		if !m.screen.color {
			cmd = tea.Batch(cmd, asciiRenderer)
		}
		return cmd, true
	case tea.ImageSupportMsg:
		m.screen.imageSupport = msg
	case tea.CapabilityMsg:
		m.applyCapability(msg)
	case tea.ColorProfileMsg:
		return m.applyColorProfile(msg), true
	case tea.BackgroundColorMsg:
		m.applyBackground(msg)
	default:
		return nil, false
	}
	return nil, true
}

func (m *model) applyBackground(msg tea.BackgroundColorMsg) {
	if msg.Color == nil {
		return
	}
	m.screen.background = colourRGB(msg.Color)
	m.screen.dark = msg.IsDark()
	m.screen.hasDark = true
	m.screen.setTheme()
}
