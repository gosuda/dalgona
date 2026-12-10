package tui

import (
	"fmt"
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	xansi "github.com/charmbracelet/x/ansi"
)

const markdownFrameBytes = 2 << 10

type mdKey struct {
	width int
	theme theme
}

func paletteHex(t theme, r role) string {
	return fmt.Sprintf("#%06X", palettes[t.name][r])
}

func markdownStyle(t theme) ansi.StyleConfig {
	if !t.known || !t.color {
		return styles.NoTTYStyleConfig
	}
	cfg := styles.DarkStyleConfig
	text := paletteHex(t, roleText)
	dim := paletteHex(t, roleDim)
	faint := paletteHex(t, roleFaint)
	accent := paletteHex(t, roleAccentText)
	bold := true
	for _, heading := range []*ansi.StyleBlock{&cfg.H1, &cfg.H2, &cfg.H3, &cfg.H4, &cfg.H5, &cfg.H6} {
		heading.Color = &text
		heading.BackgroundColor = nil
	}
	cfg.H1.Prefix = ""
	cfg.H1.Suffix = ""
	cfg.Document.Color = &text
	cfg.Heading.Color = &text
	cfg.Heading.Bold = &bold
	cfg.Link.Color = &accent
	cfg.LinkText.Color = &accent
	cfg.Image.Color = &accent
	cfg.ImageText.Color = &dim
	cfg.HorizontalRule.Color = &faint
	cfg.BlockQuote.Color = &dim
	cfg.HTMLBlock.Color = &dim
	cfg.HTMLSpan.Color = &dim
	cfg.Code = ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Color: &text, Bold: &bold}}
	cfg.CodeBlock = ansi.StyleCodeBlock{StyleBlock: ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Color: &text}, Margin: cfg.CodeBlock.Margin}}
	return cfg
}

func (m *model) markdownKey() mdKey {
	return mdKey{width: terminalWidth(m.screen.width), theme: m.screen.theme}
}

func (k mdKey) renderer() (*glamour.TermRenderer, error) {
	return glamour.NewTermRenderer(glamour.WithStyles(markdownStyle(k.theme)), glamour.WithWordWrap(k.width))
}

func (k mdKey) render(text string) string {
	renderer, err := k.renderer()
	if err != nil {
		return markdownUnavailable(err, text)
	}
	return renderWith(renderer, text)
}

func (m *model) renderMarkdown(text string) string {
	key := m.markdownKey()
	renderer, ok := m.out.markdown[key]
	if !ok {
		var err error
		if renderer, err = key.renderer(); err != nil {
			return markdownUnavailable(err, text)
		}
		m.out.markdown[key] = renderer
	}
	return renderWith(renderer, text)
}

func renderWith(renderer *glamour.TermRenderer, text string) string {
	rendered, err := renderer.Render(text)
	if err != nil {
		return markdownUnavailable(err, text)
	}
	rows := strings.Split(rendered, "\n")
	for i, row := range rows {
		rows[i] = trimPadding(row)
	}
	for len(rows) > 0 && strings.TrimSpace(xansi.Strip(rows[0])) == "" {
		rows = rows[1:]
	}
	for len(rows) > 0 && strings.TrimSpace(xansi.Strip(rows[len(rows)-1])) == "" {
		rows = rows[:len(rows)-1]
	}
	return strings.Join(rows, "\n")
}

func markdownUnavailable(err error, text string) string {
	return "markdown unavailable: " + err.Error() + "\n" + text
}

var rowPadding = regexp.MustCompile(`(?:[ \t]|\x1b\[[0-9;]*m)+$`)

func trimPadding(row string) string {
	pad := rowPadding.FindStringIndex(row)
	if pad == nil {
		return row
	}
	kept := row[:pad[0]]
	if strings.Contains(kept, "\x1b") {
		return kept + reset
	}
	return kept
}

func (m *model) renderBlock(b block) []string {
	if !b.code {
		return append(textLines(m.renderMarkdown(b.text)), "")
	}
	switch b.fence {
	case fenceBlock:
		return m.renderFencedBlock(b.text, true)
	case fenceOpen:
		if strings.ContainsRune(b.text, '\n') {
			return m.renderFencedBlock(b.text, false)
		}
		return m.openFenceRows(b.text)
	case fenceClose:
		return append(m.codeRows(b.text, m.subtleText), "")
	case fenceNone:
		if b.text == "" {
			return []string{""}
		}
		return m.codeRows(b.text, nil)
	}
	return nil
}

func (m *model) renderFencedBlock(text string, closed bool) []string {
	lines := strings.Split(text, "\n")
	out := m.openFenceRows(lines[0])
	bodyEnd := len(lines)
	if closed && len(lines) > 1 {
		bodyEnd--
	}
	for _, line := range lines[1:bodyEnd] {
		if line == "" {
			out = append(out, "")
		} else {
			out = append(out, m.codeRows(line, nil)...)
		}
	}
	if closed && len(lines) > 1 {
		out = append(out, m.codeRows(lines[len(lines)-1], m.subtleText)...)
	}
	return append(out, "")
}

func (m *model) commitMarkdown(key string, b block) {
	if !m.keepEntry(key, append(strings.Split(b.text, "\n"), "")) {
		return
	}
	m.out.held = append(m.out.held, heldCommit{key: key, waiting: true})
	style := m.markdownKey()
	m.out.launch = append(m.out.launch, m.conn.link.scope(func() tea.Msg {
		return renderedMsg{key: key, lines: append(textLines(style.render(b.text)), "")}
	}))
}
