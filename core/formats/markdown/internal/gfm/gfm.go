// Package gfm holds the parsers for the parts of GitHub Flavored Markdown the
// reader reads beside CommonMark: bare links, tables, strikethrough and task
// lists. They are goldmark's own, from its extension package (see NOTICE), and
// build the same nodes from the same text; its HTML renderers are left out.
//
// goldmark's package compiles two address patterns when a program loads, each
// with a character repeated up to 256 times, and Go's compiler calls itself
// for every repeat. In the browser build those calls nest on the browser's own
// stack, which is small in a Web Worker, and not every browser has room for
// them. linkParser finds the end of an address with a scan instead.
//
// TestSameTreeAsGoldmark holds the two packages to the same nodes, with the
// goldmark that go.mod names. When an update of goldmark fails it, bring over
// what changed in goldmark's extension directory.
package gfm

import (
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/util"
)

// Parsers adds the four parsers to a goldmark.Markdown, in the order
// goldmark's extension.GFM gives them.
var Parsers goldmark.Extender = parsers{}

type parsers struct{}

func (parsers) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithInlineParsers(
			util.Prioritized(linkParser{}, 999),
			util.Prioritized(strikethroughParser{}, 500),
			util.Prioritized(taskParser{}, 0),
		),
		parser.WithParagraphTransformers(util.Prioritized(tableTransformer{}, 200)),
		parser.WithASTTransformers(util.Prioritized(escapedPipes{}, 0)),
	)
}
