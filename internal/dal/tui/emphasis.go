package tui

import (
	"unicode"
	"unicode/utf8"

	"charm.land/glamour/v2/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

func cjkNeighbor(r rune) bool {
	return unicode.In(r, unicode.Hangul, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Bopomofo) || r >= 0x3000 && r <= 0x303f || r >= 0xff01 && r <= 0xffef
}

type starEmphasis struct{ parser.InlineParser }

func (s starEmphasis) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	line, _ := block.PeekLine()
	node := s.InlineParser.Parse(parent, block, pc)
	d, ok := node.(*parser.Delimiter)
	if !ok || d.Char != '*' {
		return node
	}
	after, _ := utf8.DecodeRune(line[d.OriginalLength:])
	if cjkNeighbor(before) || cjkNeighbor(after) {
		d.CanClose = !util.IsSpaceRune(before)
		d.CanOpen = d.OriginalLength < len(line) && !util.IsSpaceRune(after)
	}
	return node
}

type doubleTilde struct{ parser.InlineParser }

func (s doubleTilde) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if len(line) < 2 || line[1] != '~' {
		return nil
	}
	return s.InlineParser.Parse(parent, block, pc)
}

func markdownEngine() goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(extension.Linkify, extension.Table, extension.TaskList, extension.DefinitionList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID(), parser.WithInlineParsers(
			util.Prioritized(starEmphasis{parser.NewEmphasisParser()}, 499),
			util.Prioritized(doubleTilde{extension.NewStrikethroughParser()}, 500),
		)),
	)
}

func (k mdKey) renderer() goldmark.Markdown {
	md := markdownEngine()
	style := ansi.NewRenderer(ansi.Options{Styles: markdownStyle(k.theme), WordWrap: k.width})
	md.SetRenderer(renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(style, 1000))))
	return md
}
