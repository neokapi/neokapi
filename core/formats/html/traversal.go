package html

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/safeio"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// walkVisitor receives callbacks during DOM traversal. The walker handles
// sequential ID assignment and structural decisions; the visitor handles
// what to do at each translatable point.
type walkVisitor interface {
	// onData is called for non-translatable structural nodes (doctype, comment,
	// script/style elements, meta structure, lang attributes).
	onData(dataID string, n *html.Node, dataName string, props map[string]string)

	// onContentBlock is called for renderable non-translatable contextual
	// content (a <noscript> fallback subtree, a JSON data island) whose body is
	// surfaced verbatim as a Block{Translatable:false} with the given semantic
	// role. The walker decides which elements qualify; the reader emits the
	// content block while the writer leaves the re-parsed node untouched.
	onContentBlock(blockID string, n *html.Node, role, body string)

	// onTextBlock is called for bare text nodes that become blocks.
	onTextBlock(blockID string, n *html.Node)

	// onAttributeBlock is called for translatable attributes (title, alt, etc.).
	onAttributeBlock(blockID string, n *html.Node, attrKey string)

	// onMetaBlock is called for translatable meta content attributes.
	onMetaBlock(blockID string, n *html.Node)

	// onBlockElement is called for block-level elements with inline content
	// that should be emitted as a single block. The walker has already
	// processed translatable attributes on inline children.
	onBlockElement(blockID string, n *html.Node, preserveWS bool)

	// onMixedContentBlock is called for a run of inline/text content within
	// a block element that has both block and inline children. The run spans
	// from runStart up to (but not including) runEnd.
	onMixedContentBlock(blockID string, parent *html.Node, runStart, runEnd *html.Node, preserveWS bool)

	// onContainerStart / onContainerEnd bracket a structural container (a
	// table, a table row, a list, a block quote) as a Group in the Part stream,
	// so cross-format writers and core/projection can rebuild the shape from
	// the canonical grouping rather than from a flat run of blocks. The group
	// types are table, table-row, ordered-list, list and blockquote.
	// props carries container attributes the shape depends on (today an
	// ordered list's "start"), and is nil when there are none.
	onContainerStart(groupID, groupType string, props map[string]string)
	onContainerEnd(groupID string)
}

// containerGroup maps a structural container element to its canonical
// projection group type, or returns ("", false) for any other element.
func containerGroup(a atom.Atom) (string, bool) {
	switch a {
	case atom.Table:
		return "table", true
	case atom.Tr:
		return "table-row", true
	case atom.Ol:
		// An ordered list's numbering is structure, not decoration: a cross-
		// format writer has no other way to know these items are a sequence,
		// and without the bracket every <ol> exports as a bullet list.
		// core/projection already models it (RenderNode.Ordered on RoleList).
		return "ordered-list", true
	case atom.Ul:
		return "list", true
	case atom.Blockquote:
		// A blockquote's paragraphs are ordinary paragraph blocks; only the
		// bracket says they are quoted. Without it the quotation flattens into
		// the surrounding prose and becomes indistinguishable from it.
		return "blockquote", true
	default:
		return "", false
	}
}

// containerProps returns the container attributes a cross-format writer needs
// to reproduce the shape. An <ol start="N"> numbers from N, and losing that
// renumbers the list from 1, a different document when the list continues one
// interrupted by other content.
func containerProps(n *html.Node, groupType string) map[string]string {
	if groupType != "ordered-list" {
		return nil
	}
	if start := getAttr(n, "start"); start != "" {
		return map[string]string{"start": start}
	}
	return nil
}

// domWalker traverses a parsed HTML DOM, assigning sequential block/data IDs
// and calling visitor methods at each translatable point.
type domWalker struct {
	cfg          *Config
	rules        *ruleSet
	blockCounter int
	dataCounter  int
	groupCounter int
	visitor      walkVisitor
	// depth bounds the recursive DOM/inline descent so a pathologically nested
	// document degrades to a clean truncation instead of a Go stack-overflow
	// panic. It uses the shared safeio default depth (see core/safeio); valid
	// localization documents nest far below the cap, so the guard never trips
	// for real input and behavior is unchanged.
	depth *safeio.DepthGuard
}

func newDOMWalker(cfg *Config, v walkVisitor) *domWalker {
	return &domWalker{cfg: cfg, rules: cfg.rules(), visitor: v, depth: safeio.DefaultBudget().DepthGuard()}
}

func (w *domWalker) nextBlockID() string {
	w.blockCounter++
	return fmt.Sprintf("tu%d", w.blockCounter)
}

func (w *domWalker) nextDataID() string {
	w.dataCounter++
	return fmt.Sprintf("d%d", w.dataCounter)
}

func (w *domWalker) nextGroupID() string {
	w.groupCounter++
	return fmt.Sprintf("g%d", w.groupCounter)
}

// walk traverses the entire document tree.
func (w *domWalker) walk(doc *html.Node) {
	w.walkNode(doc, false)
}

func (w *domWalker) walkNode(n *html.Node, translateNo bool) {
	// Bound recursion depth: a pathologically nested tree is truncated with a
	// clean return rather than overflowing the goroutine stack (see core/safeio).
	if w.depth.Enter() != nil {
		return
	}
	defer w.depth.Leave()

	switch n.Type {
	case html.DocumentNode:
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			w.walkNode(child, translateNo)
		}

	case html.DoctypeNode:
		w.visitor.onData(w.nextDataID(), n, "doctype", nil)

	case html.CommentNode:
		// Carry the comment's verbatim markup on the Data part so the text is
		// reachable downstream (Properties["raw"], like asciidoc emitData). The
		// part stays non-translatable Data and the bytes still ride the
		// skeleton, so this is parity-safe (parity compares only Data.ID).
		w.visitor.onData(w.nextDataID(), n, "comment", map[string]string{"raw": "<!--" + n.Data + "-->"})

	case html.ElementNode:
		w.walkElement(n, translateNo)

	case html.TextNode:
		if translateNo {
			return
		}
		text := n.Data
		if !w.cfg.PreserveWhitespace {
			text = collapseWhitespace(text)
			text = strings.TrimFunc(text, isHTMLWhitespace)
		}
		if text != "" {
			w.visitor.onTextBlock(w.nextBlockID(), n)
		}
	}
}

func (w *domWalker) walkElement(n *html.Node, translateNo bool) {
	attr := nodeAttr(n)
	elemTranslateNo := translateNo
	if excluded, set := w.rules.exclusion(n.Data, attr); set {
		elemTranslateNo = excluded
	}

	// Bracket table / table-row containers in canonical groups so cross-format
	// writers and core/projection rebuild the grid from table/table-row/cells
	// instead of collapsing cells to standalone blocks. This is the read-only
	// DOM path (convert + inspect/preview); the byte-exact html→html tokenizer
	// path is separate and unaffected. The cells themselves still emit as
	// blocks below with their RoleTableCell/RoleTableHeader role.
	if grp, ok := containerGroup(n.DataAtom); ok {
		gid := w.nextGroupID()
		w.visitor.onContainerStart(gid, grp, containerProps(n, grp))
		defer w.visitor.onContainerEnd(gid)
	}

	// Non-translatable elements (script, style, noscript).
	if nonTranslatableElements[n.DataAtom] {
		// Surface renderable contextual content (<noscript> fallback, JSON
		// data islands) as a non-translatable content block; generic <script>
		// / <style> (and empty bodies) stay opaque Data.
		if w.cfg.ExtractNonTranslatableContent() {
			if role, ok := nonTranslatableContentRole(n.DataAtom, getAttr(n, "type")); ok {
				if body := rawTextContent(n); body != "" {
					w.visitor.onContentBlock(w.nextBlockID(), n, role, body)
					return
				}
			}
		}
		w.visitor.onData(w.nextDataID(), n, n.Data, nil)
		return
	}

	// META tag handling.
	if n.DataAtom == atom.Meta {
		w.handleMetaTag(n)
		return
	}

	// lang/xml:lang attributes.
	w.extractLangAttribute(n)

	// Translatable attributes.
	w.extractTranslatableAttributes(n, elemTranslateNo)

	// Block-level element handling.
	if !w.rules.inlineNode(n) {
		if elemTranslateNo {
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				w.walkNode(child, elemTranslateNo)
			}
			return
		}

		// The parsed tree says which elements hold blocks. The default GROUP
		// rules restate that for the tokenizer reader, which has no tree; a
		// recipe's GROUP rule on another element makes it a container here
		// too, even when it holds no blocks.
		if w.hasBlockLevelChildren(n) || (w.rules.group(n.Data, attr) && !defaultRules().group(n.Data, attr)) {
			w.processBlockWithMixedContent(n, elemTranslateNo)
			return
		}

		hasID := w.rules.elementID(n.Data, attr) != ""
		if w.hasAnyContent(n) || hasID {
			preserveWS := w.cfg.PreserveWhitespace || w.rules.preserveWhitespace(n.Data, attr)

			// Walk inline content to count spans and advance attribute counters.
			idCounter := 0
			w.walkInlineChildren(n, &idCounter, elemTranslateNo)

			text := collectPlainText(w.rules, n, preserveWS)
			if text != "" || idCounter > 0 || hasID {
				w.visitor.onBlockElement(w.nextBlockID(), n, preserveWS)
				return
			}
		}
	}

	// Container element without direct text: recurse into children.
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		w.walkNode(child, elemTranslateNo)
	}
}

func (w *domWalker) handleMetaTag(n *html.Node) {
	httpEquiv := strings.ToLower(getAttr(n, "http-equiv"))
	content := getAttr(n, "content")
	charset := getAttr(n, "charset")

	if charset != "" {
		w.visitor.onData(w.nextDataID(), n, "meta", map[string]string{"encoding": charset})
		return
	}

	if httpEquiv == "content-type" && content != "" {
		if cs := extractCharset(content); cs != "" {
			w.visitor.onData(w.nextDataID(), n, "meta", map[string]string{"encoding": cs})
			return
		}
	}

	if httpEquiv == "content-language" && content != "" {
		w.visitor.onData(w.nextDataID(), n, "meta", map[string]string{"language": content})
		return
	}

	if content != "" {
		if w.rules.translatable("meta", "content", nodeAttr(n)) {
			w.visitor.onMetaBlock(w.nextBlockID(), n)
		}
	}

	w.visitor.onData(w.nextDataID(), n, "meta", nil)
}

func (w *domWalker) extractLangAttribute(n *html.Node) {
	lang := getAttr(n, "lang")
	if lang == "" {
		lang = getAttrNS(n, "xml", "lang")
	}
	if lang != "" {
		w.visitor.onData(w.nextDataID(), n, n.Data, map[string]string{"language": lang})
	}
}

func (w *domWalker) extractTranslatableAttributes(n *html.Node, translateNo bool) {
	if translateNo {
		return
	}
	attr := nodeAttr(n)
	for _, key := range w.rules.translatableAttributes(n.Data, nodeAttrNames(n), attr) {
		if v, _ := attr(key); v != "" {
			w.visitor.onAttributeBlock(w.nextBlockID(), n, key)
		}
	}
}

func (w *domWalker) processBlockWithMixedContent(n *html.Node, translateNo bool) {
	preserveWS := w.cfg.PreserveWhitespace || w.rules.preserveWhitespace(n.Data, nodeAttr(n))

	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode || w.rules.inlineNode(child) {
			var textBuf strings.Builder
			idCounter := 0
			runStart := child
			// Collect the inline elements in this run so the standalone-inline
			// rule (documented below) can decide how the run is emitted.
			var inlineKids []*html.Node
			for child != nil && (child.Type == html.TextNode ||
				child.Type == html.CommentNode ||
				w.rules.inlineNode(child)) {
				switch child.Type {
				case html.TextNode:
					textBuf.WriteString(child.Data)
				case html.CommentNode:
					idCounter++
				case html.ElementNode:
					w.extractTranslatableAttributes(child, translateNo)
					w.walkInlineChildren(child, &idCounter, translateNo)
					inlineKids = append(inlineKids, child)
				}
				child = child.NextSibling
			}

			text := textBuf.String()
			if !preserveWS {
				text = collapseWhitespace(text)
				text = strings.TrimFunc(text, isHTMLWhitespace)
			}
			// hasDirectText: the run carries direct (sibling-level) non-
			// whitespace text gluing its inline elements into one unit.
			hasDirectText := text != ""

			// A mixed-content run is the text and inline elements between
			// two block-level children of a container. When the run has
			// direct text ("Lead <b>bold</b> tail"), its inline elements are
			// codes in one block. When it has none, only inline elements
			// separated by white space ("<button>Pay now</button> <a>Need
			// help?</a>"), each one with content is a block of its own, as on
			// the tokenizer path, so word counts and searches see the blocks
			// pseudo-translation writes (#721). A run of comments alone stays
			// one block, so its placeholder round-trips.
			switch {
			case hasDirectText || len(inlineKids) == 0:
				if text != "" || idCounter > 0 {
					w.visitor.onMixedContentBlock(w.nextBlockID(), n, runStart, child, preserveWS)
				}
			default:
				for _, inl := range inlineKids {
					if w.inlineHasTranslatableContent(inl) {
						w.visitor.onBlockElement(w.nextBlockID(), inl, preserveWS)
					}
				}
			}

			if child == nil {
				break
			}
		}

		w.walkNode(child, translateNo)
	}
}

// inlineHasTranslatableContent reports whether a standalone inline element
// holds content worth emitting as its own block. Unlike onBlockElement's emit
// decision for block-level elements (which also fires on a bare `id` anchor),
// a standalone inline element must carry actual text/inline-markup content
// (hasAnyContent). An empty inline element with only an `id` (e.g.
// `<span id="x"></span>`) is not translatable and is not emitted, matching
// the authoritative tokenizer path, which never emits an empty inline as a
// block.
func (w *domWalker) inlineHasTranslatableContent(n *html.Node) bool {
	return w.hasAnyContent(n)
}

// walkInlineChildren traverses inline content, counting spans and advancing
// attribute block counters. This mirrors collectFromNode's traversal order.
func (w *domWalker) walkInlineChildren(n *html.Node, idCounter *int, translateNo bool) {
	// Bound the inline-element recursion (e.g. deeply nested <b><b>…) on the
	// same shared depth guard as walkNode (see core/safeio).
	if w.depth.Enter() != nil {
		return
	}
	defer w.depth.Leave()

	for child := n.FirstChild; child != nil; child = child.NextSibling {
		switch child.Type {
		case html.CommentNode:
			*idCounter++

		case html.ElementNode:
			w.extractTranslatableAttributes(child, translateNo)

			if nonTranslatableElements[child.DataAtom] {
				*idCounter++
				continue
			}

			childTranslateNo := translateNo
			if excluded, set := w.rules.exclusion(child.Data, nodeAttr(child)); set {
				childTranslateNo = excluded
			}

			if w.rules.inlineNode(child) {
				if childTranslateNo && !translateNo && !w.rules.hasIncludedDescendant(child) {
					*idCounter++
					continue
				}

				if selfClosingElements[child.DataAtom] {
					*idCounter++
				} else {
					*idCounter++ // opening
					w.walkInlineChildren(child, idCounter, childTranslateNo)
					*idCounter++ // closing
				}
			}
		}
	}
}

// hasBlockLevelChildren returns true if the node has any non-inline element children.
func (w *domWalker) hasBlockLevelChildren(n *html.Node) bool {
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && !w.rules.inlineNode(child) && !nonTranslatableElements[child.DataAtom] {
			return true
		}
	}
	return false
}

// hasAnyContent returns true if the node contains any text or inline element content.
func (w *domWalker) hasAnyContent(n *html.Node) bool {
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			if strings.TrimFunc(child.Data, isHTMLWhitespace) != "" {
				return true
			}
		}
		if child.Type == html.ElementNode {
			if w.rules.inlineNode(child) {
				if selfClosingElements[child.DataAtom] {
					return true
				}
				if w.hasAnyContent(child) {
					return true
				}
			}
		}
	}
	return false
}
