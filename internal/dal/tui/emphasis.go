package tui

import (
	"charm.land/glamour/v2/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type starEmphasis struct {
	parser.InlineParser
}

func (s starEmphasis) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	line, _ := block.PeekLine()
	node := s.InlineParser.Parse(parent, block, pc)
	if d, ok := node.(*parser.Delimiter); ok && d.Char == '*' {
		d.CanClose = !util.IsSpaceRune(before)
		d.CanOpen = d.OriginalLength < len(line) && !util.IsSpaceRune(util.ToRune(line, d.OriginalLength))
	}
	return node
}

func (k mdKey) renderer() goldmark.Markdown {
	style := ansi.NewRenderer(ansi.Options{Styles: markdownStyle(k.theme), WordWrap: k.width})
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID(), parser.WithInlineParsers(util.Prioritized(starEmphasis{parser.NewEmphasisParser()}, 499))),
	)
	md.SetRenderer(renderer.NewRenderer(renderer.WithNodeRenderers(util.Prioritized(style, 1000))))
	return md
}
