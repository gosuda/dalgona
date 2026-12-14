package tui

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	xansi "github.com/charmbracelet/x/ansi"
)

const markdownFrameBytes = 2 << 10

var markdownRenderers sync.Map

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

func (k mdKey) rendererPool() *sync.Pool {
	pool, ok := markdownRenderers.Load(k)
	if !ok {
		pool, _ = markdownRenderers.LoadOrStore(k, new(sync.Pool))
	}
	return pool.(*sync.Pool)
}

func (k mdKey) render(text string) string {
	pool := k.rendererPool()
	renderer, _ := pool.Get().(*glamour.TermRenderer)
	if renderer == nil {
		var err error
		if renderer, err = k.renderer(); err != nil {
			return markdownUnavailable(err, text)
		}
	}
	defer pool.Put(renderer)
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

const maxMarkdownNesting = 32

var (
	markdownMarker = regexp.MustCompile(`^(?:>|(?:[-+*]|[0-9]{1,9}[.)])(?:[ \t]|$))`)
	fenceBullet    = regexp.MustCompile(`[-+*]|[0-9]{1,9}[.)]`)
)

type markdownContext struct {
	listIndent    int
	fence, prefix string
}

func (c *markdownContext) insideFence(line string) bool {
	if c.fence == "" {
		return false
	}
	body, ok := strings.CutPrefix(line, c.prefix)
	if !ok {
		if strings.Trim(line, " \t") == "" && !strings.Contains(c.prefix, ">") {
			return true
		}
		c.fence = ""
		return false
	}
	if len(body)-len(strings.TrimLeft(body, " ")) <= 3 && closesFence(body, c.fence) {
		c.fence = ""
	}
	return true
}

func (c *markdownContext) openFence(prefix, body string) {
	mark, ok := fenceOpener(body)
	if !ok || mark[0] == '`' && strings.Contains(body[len(mark):], "`") {
		return
	}
	c.fence = mark
	c.prefix = fenceBullet.ReplaceAllStringFunc(prefix, func(bullet string) string {
		return strings.Repeat(" ", len(bullet))
	})
	if !strings.HasSuffix(prefix, ">") && len(c.prefix) < c.listIndent {
		c.prefix += strings.Repeat(" ", c.listIndent-len(c.prefix))
	}
}

func markdownIndent(line string) (string, int) {
	body := strings.TrimLeft(line, " \t")
	gap := line[:len(line)-len(body)]
	return body, len(gap) + 3*strings.Count(gap, "\t")
}

func (c *markdownContext) listPadding(marker, rest string, indent int) {
	if marker == "" || marker == ">" {
		if indent < c.listIndent {
			c.listIndent = 0
		}
		return
	}
	_, gap := markdownIndent(rest)
	if gap == 0 || gap > 4 {
		gap = 1
	}
	c.listIndent = indent + len(marker) + gap
}

func (c *markdownContext) excessive(line string) bool {
	depth, padding := 0, c.listIndent
	for rest := line; ; padding = 1 {
		body, indent := markdownIndent(rest)
		if indent >= padding+4 {
			return false
		}
		marker := strings.TrimRight(markdownMarker.FindString(body), " \t")
		if depth == 0 {
			c.listPadding(marker, body[len(marker):], indent)
		}
		if marker == "" {
			c.openFence(line[:len(line)-len(rest)], body)
			return false
		}
		depth += 1 + indent/2
		if depth > maxMarkdownNesting {
			return true
		}
		rest = body[len(marker):]
	}
}

func renderWith(renderer *glamour.TermRenderer, text string) string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	var context markdownContext
	var parts []string
	start, cursor, pos := 0, 0, 0
	excessive := false
	for raw := range strings.Lines(text) {
		line := strings.TrimSuffix(raw, "\n")
		end := pos
		pos += len(raw)
		if context.insideFence(line) {
			continue
		}
		if strings.Trim(line, " \t") != "" {
			excessive = context.excessive(line) || excessive
			continue
		}
		if excessive {
			parts = appendMarkdown(parts, renderer, text[cursor:start])
			parts = append(parts, sanitizeText(text[start:end-1]))
			cursor = pos
		}
		start, excessive = pos, false
	}
	switch {
	case excessive:
		parts = appendMarkdown(parts, renderer, text[cursor:start])
		parts = append(parts, sanitizeText(text[start:]))
	case parts == nil:
		return renderGlamour(renderer, text)
	default:
		parts = appendMarkdown(parts, renderer, text[cursor:])
	}
	return strings.Join(parts, "\n\n")
}

func appendMarkdown(parts []string, renderer *glamour.TermRenderer, source string) []string {
	if strings.Trim(source, " \t\n") != "" {
		parts = append(parts, renderGlamour(renderer, strings.Trim(source, "\n")))
	}
	return parts
}

func renderGlamour(renderer *glamour.TermRenderer, text string) string {
	rendered, err := renderer.Render(text)
	if err != nil {
		return markdownUnavailable(err, text)
	}
	rows := markdownRows(rendered)
	if len(rows) == 1 && strings.HasPrefix(text, "\t") {
		if body, ok := strings.CutPrefix(rows[0], "    "); ok && body == text[1:] {
			return text
		}
	}
	return strings.Join(rows, "\n")
}

func markdownRows(rendered string) []string {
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
	return rows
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
	m.out.held = append(m.out.held, heldCommit{key: key, waiting: true, root: m.linkRoot()})
	style := m.markdownKey()
	m.out.launch = append(m.out.launch, m.conn.link.scope(func() tea.Msg {
		return renderedMsg{key: key, lines: append(textLines(style.render(b.text)), "")}
	}))
}
