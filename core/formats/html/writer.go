package html

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/rootpath"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Writer implements DataFormatWriter for HTML files.
type Writer struct {
	format.BaseFormatWriter
	sourcePath string
	// root is the project directory, when the run has one (SetProjectRoot).
	root string
	// streamed records that the generative path already opened the document to
	// stream a table, so the events after it render into that document rather
	// than starting a second one. semState is that document's open-container
	// stack, shared across the chunks.
	streamed        bool
	semState        *semanticState
	originalContent []byte
	skeletonStore   *format.SkeletonStore
	cfg             *Config
}

// SetSkeletonStore sets the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) {
	w.skeletonStore = store
}

// NewWriter creates a new HTML writer.
func NewWriter() *Writer {
	return &Writer{
		FormatName: "html",
		cfg:        &Config{},
	}
}

// SetConfig replaces the writer's config, used to control the semantic
// (cross-format) export path's pretty-printing (CompactOutput, IndentString).
func (w *Writer) SetConfig(cfg *Config) {
	if cfg != nil {
		w.cfg = cfg
	}
}

// SetSourcePath sets the path to the original document for re-parse mode.
func (w *Writer) SetSourcePath(path string) {
	w.sourcePath = path
}

// SetProjectRoot sets the project directory. A source path beneath it is read
// through it, so a link that leads out of the project is refused.
func (w *Writer) SetProjectRoot(root string) {
	w.root = root
}

// SetOriginalContent sets the original document bytes for re-parse mode.
func (w *Writer) SetOriginalContent(content []byte) {
	w.originalContent = content
}

// Write consumes Parts from a channel and writes reconstructed HTML.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	// Collect an ordered event stream of blocks and group brackets (for the
	// semantic block-only mode) and capture source locale. The by-ID index is
	// built only for the modes that look blocks up in it, the skeleton and
	// reparse paths, both decidable here. The cross-format path renders the
	// stream in order and never asks, so on a spreadsheet the index would be an
	// entry per cell that nothing reads.
	byID := w.skeletonStore != nil || w.originalContent != nil || w.sourcePath != ""
	var blocks map[string]*model.Block
	if byID {
		blocks = make(map[string]*model.Block)
	}
	var events []*model.Part
	var sourceLocale model.LocaleID
	// A declared-width table on the generative path is streamed rather than
	// collected: the semantic writer emits tags in stream order anyway, so a
	// worksheet with a million cells need cost one row rather than a million
	// blocks. st is non-nil only while such a table is open.
	var st *semanticStream
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				goto done
			}
			if st != nil {
				finished, serr := st.consume(part)
				if serr != nil {
					return serr
				}
				if finished {
					st = nil
				}
				continue
			}
			if !byID && isStreamableTable(part) {
				var serr error
				if st, serr = w.beginStreamedTable(events, sourceLocale, part); serr != nil {
					return serr
				}
				events = nil
				continue
			}
			switch part.Type {
			case model.PartBlock:
				if b, ok := part.Resource.(*model.Block); ok && blocks != nil {
					blocks[b.ID] = b
				}
				events = append(events, part)
			case model.PartGroupStart, model.PartGroupEnd:
				events = append(events, part)
			case model.PartLayerStart:
				if l, ok := part.Resource.(*model.Layer); ok && !l.Locale.IsEmpty() {
					sourceLocale = l.Locale
				}
			}
		}
	}
done:
	if st != nil {
		// The stream ended inside a table; close what it opened.
		if err := st.finish(); err != nil {
			return err
		}
		return w.closeDocument()
	}
	if w.streamed {
		// A table was streamed earlier, so the document is already open and
		// everything after it has been written in order.
		if err := w.writeSemanticRest(events); err != nil {
			return err
		}
		return w.closeDocument()
	}

	// A lang rewrite is needed when a target locale is set and differs from
	// the document's declared source locale.
	needsLangRewrite := !w.Locale.IsEmpty() && !sourceLocale.IsEmpty() && w.Locale != sourceLocale

	// Mode 1: Skeleton store (optimal, byte-exact).
	//
	// lang/xml:lang attribute declarations are stored as typed SkeletonLang
	// entries carrying the source-locale value (#604). The writer retargets
	// them structurally in writeFromSkeleton, no post-serialization regex,
	// no output buffering.
	if w.skeletonStore != nil {
		if err := w.skeletonStore.Flush(); err != nil {
			return fmt.Errorf("html writer: flush skeleton: %w", err)
		}
		return w.writeFromSkeleton(w.skeletonStore, blocks, sourceLocale, needsLangRewrite)
	}

	// Modes 2 and 3 build a golang.org/x/net/html node tree (or render
	// blocks directly), so they rewrite lang/xml:lang structurally on the
	// DOM before html.Render, no post-serialization regex, no buffering.
	if content, err := w.loadOriginalContent(); err != nil {
		return err
	} else if content != nil {
		// Mode 2: Re-parse original content. Lang attributes are rewritten
		// structurally on the DOM (see writerVisitor.onData).
		return w.writeReparse(content, blocks, sourceLocale)
	}
	// Mode 3: Block-only output. Reconstructs HTML from the content model +
	// the structural layer (role-driven semantic export, WS6), this is the
	// cross-format path (DocLang/Docling/DOCX → clean HTML). Same-format HTML
	// blocks carrying a fragment skeleton keep their captured surrounding
	// markup. The body is wrapped in a full HTML5 document scaffold whose
	// <html lang> is emitted directly from the target (or source) locale, so
	// no post-serialization lang rewrite is needed here.
	return w.writeSemantic(events, sourceLocale)
}

// loadOriginalContent returns original content bytes, or nil if unavailable.
func (w *Writer) loadOriginalContent() ([]byte, error) {
	if w.originalContent != nil {
		return w.originalContent, nil
	}
	if w.sourcePath != "" {
		data, err := rootpath.ReadFile(w.root, w.sourcePath)
		if err != nil {
			return nil, fmt.Errorf("html writer: read source: %w", err)
		}
		return data, nil
	}
	return nil, nil
}

// writeFromSkeleton reads skeleton entries and fills in block content.
// This produces byte-exact output, only translated text (and, when
// retargeting, lang/xml:lang declarations) differ from the original.
//
// sourceLocale is the document's declared source locale; needsLangRewrite is
// true when the writer targets a different locale. SkeletonLang entries carry
// the original source-locale lang value: when retargeting and the stored
// value is the same LANGUAGE as the source locale (region/script-insensitive,
// mirroring writerVisitor.retargetLangAttr and Okapi's sameLanguageAs), the
// target locale is emitted; otherwise the stored value is emitted verbatim so
// unrelated declarations (e.g. lang="de" in an en→fr document) and the
// no-target case stay byte-exact.
func (w *Writer) writeFromSkeleton(store *format.SkeletonStore, blocks map[string]*model.Block, sourceLocale model.LocaleID, needsLangRewrite bool) error {
	// pendingOriginal holds the source bytes of the SkeletonOriginal entry the
	// next ref may replay, alongside the rendering that entry expects while the
	// block is unedited.
	var pendingOriginal, pendingRendered []byte
	// lastRefRendered is what the most recent ref rendered to before encoding,
	// which a following SkeletonTrimmed entry compares its own expectation
	// against. lastRefResolved separates "rendered to the empty string" from
	// "no ref has been replayed yet".
	lastRefRendered, lastRefResolved := "", false
	// lastTextByte is the final byte of the skeleton text written before the
	// current entry. Before an attribute value's ref it is the value's opening
	// quote, or '=' when the source left the value unquoted.
	var lastTextByte byte
	for {
		entry, err := store.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("html writer: read skeleton: %w", err)
		}
		// An original applies to the ref that immediately follows it; any
		// other entry in between means there is no such ref.
		if entry.Type != format.SkeletonOriginal && entry.Type != format.SkeletonRef {
			pendingOriginal, pendingRendered = nil, nil
		}
		quote := lastTextByte
		lastTextByte = 0
		switch entry.Type {
		case format.SkeletonInserted:
			// The bytes the reader adds to a document that lacks them (the
			// Content-Type meta) belong to a translation the writer
			// produces. A write of the document's own language edits the
			// file in place and adds nothing the source does not hold.
			if w.Locale.IsEmpty() {
				continue
			}
			if _, err := w.Output.Write(entry.Data); err != nil {
				return err
			}
			if n := len(entry.Data); n > 0 {
				lastTextByte = entry.Data[n-1]
			}
		case format.SkeletonText:
			if _, err := w.Output.Write(entry.Data); err != nil {
				return err
			}
			if n := len(entry.Data); n > 0 {
				lastTextByte = entry.Data[n-1]
			}
		case format.SkeletonOriginal:
			// An original writes nothing, so the byte before the ref it
			// precedes is still the attribute value's opening quote.
			lastTextByte = quote
			rendered, original, ok := format.DecodeSkeletonPair(entry.Data)
			if !ok {
				continue
			}
			pendingRendered, pendingOriginal = rendered, original
		case format.SkeletonTrimmed:
			rendered, trimmed, ok := format.DecodeSkeletonPair(entry.Data)
			if !ok || !lastRefResolved || string(rendered) != lastRefRendered {
				continue
			}
			if _, err := w.Output.Write(trimmed); err != nil {
				return err
			}
		case format.SkeletonRef:
			original, expected := pendingOriginal, pendingRendered
			pendingOriginal, pendingRendered = nil, nil
			block, ok := blocks[string(entry.Data)]
			// An attribute value's ref (an <img alt> inside the text unit)
			// leaves the comparison alone: the whitespace a SkeletonTrimmed
			// entry restores belongs to the last text block, which may sit
			// before the inline tag carrying the attribute.
			if !ok || !block.IsReferent {
				lastRefRendered, lastRefResolved = "", false
			}
			if ok {
				text := w.getBlockText(block)
				if !block.IsReferent {
					lastRefRendered, lastRefResolved = text, true
				}
				if block.Translatable {
					// Extraction normalized this block's whitespace, and
					// nothing has edited it since: replay the bytes the
					// document held rather than the normalized join, so an
					// untouched document round-trips byte-for-byte. Attribute
					// refs still substitute, a translated title= inside an
					// inline tag belongs in the replayed span, but the
					// encoding pass does not run, because the original bytes
					// are already the document's own.
					replay, replayOK := replayOriginal(text, expected, original)
					switch {
					case replayOK:
						text = w.substituteBlockRefs(replay, blocks)
					case block.IsReferent:
						// An attribute value holds no markup, so every quote
						// in it is text. htmlEncodeBlockText's span tracking
						// would read a '<' in the value as the start of a tag
						// and leave the quotes after it unescaped, ending the
						// value early.
						text = encodeAttrValue(text, quote, "&quot;")
					case !sourceEdited(block) && w.writesSourceAsRead(block):
						// A block nothing edited and nothing translated is
						// replayed as the reader read it: its runs hold the
						// document's bytes, and the encoding pass would
						// respell its quotes and join its lines.
						text = w.substituteBlockRefs(w.renderSourceRuns(block), blocks)
					default:
						if patched, asRead, ok := w.patchedSource(block, original); ok {
							// The edit as a patch of the block's own bytes,
							// and the whitespace trimmed after it, as
							// unedited.
							text = w.substituteBlockRefs(patched, blocks)
							lastRefRendered = asRead
							break
						}
						text = w.substituteBlockRefs(text, blocks)
						text = htmlEncodeBlockText(text, block)
					}
				}
				// Non-translatable content (a <noscript> fallback subtree, a
				// JSON data island) was surfaced verbatim; write its bytes back
				// untouched so the round-trip stays byte-exact, quote-escaping,
				// whitespace-collapse, or ref substitution would corrupt JSON or
				// markup bodies.
				if _, err := io.WriteString(w.Output, text); err != nil {
					return err
				}
			}
		case format.SkeletonLang:
			lang := string(entry.Data)
			if needsLangRewrite && sameLanguage(lang, sourceLocale.String()) {
				lang = w.Locale.String()
			}
			if _, err := io.WriteString(w.Output, lang); err != nil {
				return err
			}
		}
	}
	return nil
}

// replayOriginal returns the bytes a SkeletonOriginal recorded for a block,
// when the block renders to what the entry expected. A text block's trailing
// whitespace can be trimmed after its original was recorded; the trimmed
// bytes follow the ref as a SkeletonTrimmed entry, so the replay leaves them
// off when the rendering is the expectation without that whitespace.
func replayOriginal(text string, expected, original []byte) (string, bool) {
	if original == nil {
		return "", false
	}
	if text == string(expected) {
		return string(original), true
	}
	tail, ok := strings.CutPrefix(string(expected), text)
	if !ok || strings.TrimLeftFunc(tail, isHTMLWhitespace) != "" || !strings.HasSuffix(string(original), tail) {
		return "", false
	}
	return string(original[:len(original)-len(tail)]), true
}

// writesSourceAsRead reports whether the writer puts block's source wording in
// the output: a write in the document's own language, a block with no target
// for the writer's locale, or a target whose runs equal the source's.
func (w *Writer) writesSourceAsRead(block *model.Block) bool {
	if w.Locale.IsEmpty() || !block.HasTarget(w.Locale) {
		return true
	}
	src, _ := block.Edition(block.Authoritative(model.AuthorityPolicy{}))
	return model.RenderRunsWithData(block.TargetRuns(w.Locale)) == model.RenderRunsWithData(src.Runs)
}

// sourceEdited reports whether an edit changed block's source since the reader
// read it.
func sourceEdited(block *model.Block) bool {
	_, edited := block.SourceAsRead()
	return edited
}

// htmlEncodeBlockText post-processes a rendered block's text the same
// way okapi's HtmlSkeletonWriter does before splicing it back into the
// output stream:
//
//   - ASCII double-quotes (`"`) outside `<…>` placeholder spans become
//     `&quot;`. This both matches okapi's text-content escaping (for
//     shortcode-style text like `[vc_column width="1/2"]`) and keeps
//     attribute values well-formed when block text lands inside
//     `attr="…"` via the skeleton.
//   - Inside `<script>…</script>`, `<style>…</style>`, and `<textarea>…
//     </textarea>` placeholder spans, leave `"` alone. These elements'
//     content is CDATA-like (script/style) or user input (textarea); per
//     HTML5 §13.2.5.1 the tokenizer treats `<script>` body as raw text,
//     and `&quot;` inside script source would be syntactically invalid
//     JavaScript. Okapi's HtmlSkeletonWriter (NekoHTML-backed) preserves
//     bare quotes in these contexts.
//   - For blocks that don't preserve whitespace (i.e. not <pre>/<textarea>
//     and not flagged via Config.PreserveWhitespace), runs of HTML
//     whitespace outside `<…>` placeholders collapse to a single space,
//     mirroring okapi's HTML5 whitespace normalisation on text-units that
//     mix text and inline tags.
func htmlEncodeBlockText(s string, block *model.Block) string {
	collapseWS := block != nil && !block.PreserveWhitespace && !attrBlockTypes[block.Type]
	if !collapseWS && !strings.ContainsAny(s, `"`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	depth := 0
	inWS := false
	// rawTextElement is non-empty while we're inside a raw-text element
	// span (`<script>`, `<style>`, `<textarea>`, `<title>`). HTML5
	// §13.2.5.1 (the "script data state" and similar) consume raw bytes
	// until the matching close tag, ignoring `<` for nesting.
	var rawTextElement string
	for i := 0; i < len(s); i++ {
		c := s[i]
		// While inside script/style/textarea/title content, emit bytes
		// verbatim and only check for the matching `</tag>` close.
		if rawTextElement != "" {
			if c == '<' && i+1 < len(s) && s[i+1] == '/' {
				closeTag := "</" + rawTextElement
				if strings.EqualFold(s[i:min(i+len(closeTag), len(s))], closeTag) {
					rawTextElement = ""
					// Fall through to normal `<` handling so the close
					// tag's bytes go through depth tracking.
				} else {
					b.WriteByte(c)
					continue
				}
			} else {
				b.WriteByte(c)
				continue
			}
		}
		switch {
		case c == '<':
			depth++
			inWS = false
			b.WriteByte(c)
			// Detect open tag for a raw-text element so subsequent
			// content (including `"`) passes through untouched.
			if name := scanTagName(s, i+1); name != "" {
				lname := strings.ToLower(name)
				if lname == "script" || lname == "style" || lname == "textarea" || lname == "title" {
					// Find the closing `>` of this open tag, then
					// switch to raw-text mode. Attribute values inside
					// the open tag still need their own quote handling
					// (depth>0 already protects them).
					if closeIdx := strings.IndexByte(s[i:], '>'); closeIdx >= 0 {
						// Copy through the close `>` (including any
						// attribute quotes which are at depth>0).
						end := i + closeIdx
						b.WriteString(s[i+1 : end+1])
						depth = 0
						i = end
						rawTextElement = lname
						inWS = false
						continue
					}
				}
			}
		case c == '>' && depth > 0:
			depth--
			inWS = false
			b.WriteByte(c)
		case depth == 0 && c == '"':
			b.WriteString("&quot;")
			inWS = false
		case depth == 0 && collapseWS && isHTMLWhitespace(rune(c)):
			if !inWS {
				b.WriteByte(' ')
				inWS = true
			}
		default:
			inWS = false
			b.WriteByte(c)
		}
	}
	return b.String()
}

// scanTagName reads an ASCII tag name starting at offset i in s. Returns
// the tag name if the byte at i is a letter, otherwise empty. Stops at
// any non-name character (whitespace, `>`, `/`, `=`, `"`, `'`).
func scanTagName(s string, i int) string {
	if i >= len(s) {
		return ""
	}
	c := s[i]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return ""
	}
	end := i
	for end < len(s) {
		c := s[end]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			end++
			continue
		}
		break
	}
	return s[i:end]
}

// substituteBlockRefs replaces every `\x00BLOCK:tuN\x00` sentinel in s
// with the named block's translated text. A sentinel that carries the value's
// bytes (`\x00BLOCK:tuN\x01raw\x00`) is replaced with them while nothing
// edited or translated the block. Reader-side
// rewriteInlineTagWithRefs embeds these sentinels into inline-element
// placeholder data so attribute values get substituted with translations
// at write time. Sentinels survive pseudo-translation because tools treat
// placeholder Data as opaque.
//
// rewriteInlineTagWithRefs always positions sentinels inside HTML
// attribute values, so the substituted text needs attribute-value
// encoding for the quoting the source gave the value: any `"` becomes
// `&#34;` (matching okapi's HtmlEncoder NUMERIC_SINGLE_QUOTES default),
// a `'` inside a single-quoted value becomes `&#39;`, and an unquoted
// value that needs quoting gets it (see encodeAttrValue). An edited value's
// `&` was escaped when the block was rendered (renderSourceRuns).
func (w *Writer) substituteBlockRefs(s string, blocks map[string]*model.Block) string {
	const sentinel = "\x00BLOCK:"
	if !strings.Contains(s, sentinel) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for {
		i := strings.Index(s, sentinel)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		rest := s[i+len(sentinel):]
		before, after, ok := strings.Cut(rest, "\x00")
		if !ok {
			// Malformed: keep the rest as-is.
			b.WriteString(s[i:])
			return b.String()
		}
		blockID, raw, hasRaw := strings.Cut(before, blockRefRawSep)
		if blk, ok := blocks[blockID]; ok {
			var quote byte
			if i > 0 {
				quote = s[i-1]
			}
			if hasRaw && !sourceEdited(blk) && w.writesSourceAsRead(blk) {
				// The value as the file spelled it: the tokenizer decoded
				// its character references and line endings.
				b.WriteString(raw)
			} else {
				b.WriteString(encodeAttrValue(w.getBlockText(blk), quote, "&#34;"))
			}
		}
		s = after
	}
}

// encodeAttrValue makes a rendered attribute value safe in the position the
// source gave it. quote is the byte before the value: the opening double or
// single quote of a quoted value, any other byte for an unquoted one.
//
// A double quote is spelled dq (okapi writes `&quot;` in a block element's
// attribute and `&#34;` in an inline one's). A single quote is escaped only
// inside single quotes, so an apostrophe in a double-quoted value keeps its
// bytes. An unquoted value carrying a character that would end it
// (whitespace, a quote, '=', '<', '>' or '`'), or an empty one, is wrapped in
// double quotes; the value the reader left never carries one, so an untouched
// value keeps its bytes. '<' and '>' are text inside quotes, and the block's
// rendering has already escaped every '&' of an edited value
// (renderSourceRuns).
func encodeAttrValue(v string, quote byte, dq string) string {
	switch quote {
	case '"':
		return strings.ReplaceAll(v, `"`, dq)
	case '\'':
		return strings.ReplaceAll(strings.ReplaceAll(v, `"`, dq), "'", "&#39;")
	}
	if v != "" && !strings.ContainsAny(v, " \t\n\f\r\"'=<>`") {
		return v
	}
	return `"` + strings.ReplaceAll(v, `"`, dq) + `"`
}

// writeReparse re-parses the original HTML, patches translations, and renders.
//
// sourceLocale is the document's declared source locale (may be empty). When
// the writer targets a different locale, lang/xml:lang attributes carrying the
// source locale are rewritten to the target locale structurally on the DOM
// (see writerVisitor.onData) before html.Render, no post-serialization regex.
func (w *Writer) writeReparse(content []byte, blocks map[string]*model.Block, sourceLocale model.LocaleID) error {
	doc, err := html.Parse(strings.NewReader(string(content)))
	if err != nil {
		return fmt.Errorf("html writer: parse original: %w", err)
	}

	visitor := &writerVisitor{writer: w, blocks: blocks, sourceLocale: sourceLocale}
	walker := newDOMWalker(w.cfg, visitor)
	walker.walk(doc)

	// A fragment goes back a fragment. html.Parse promotes any input to a full
	// document tree (§13.2 tree construction inserts html, head and body
	// whether or not the input spelled them), so rendering that tree around
	// content that arrived as `<p>…</p>` would wrap it in a shell the source
	// never had, which is what an HTML value inside another document, an XML
	// element or a JSON string, actually is. When the source declared none of
	// the shell, only the body's children are rendered.
	if isFragmentSource(content) {
		if body := findBodyNode(doc); body != nil {
			for n := body.FirstChild; n != nil; n = n.NextSibling {
				if err := html.Render(w.Output, n); err != nil {
					return err
				}
			}
			return nil
		}
	}

	return html.Render(w.Output, doc)
}

// isFragmentSource reports whether content declared none of the document shell
// , no doctype, no <html>, <head> or <body> start tag.
func isFragmentSource(content []byte) bool {
	lower := strings.ToLower(string(content))
	for _, marker := range []string{"<!doctype", "<html", "<head", "<body"} {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	return true
}

// findBodyNode returns the <body> element of a parsed document, or nil.
func findBodyNode(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.DataAtom == atom.Body {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findBodyNode(c); found != nil {
			return found
		}
	}
	return nil
}

// writerVisitor implements walkVisitor for the writer, patching DOM nodes
// with translated content.
type writerVisitor struct {
	writer       *Writer
	blocks       map[string]*model.Block
	sourceLocale model.LocaleID
}

// onContainerStart / onContainerEnd are no-ops for the writer's re-parse path:
// it reconstructs output from the original DOM + block text, not from the
// projection group shape. The grouping is a reader-side concern.
func (v *writerVisitor) onContainerStart(groupID, groupType string, props map[string]string) {}
func (v *writerVisitor) onContainerEnd(groupID string)                                       {}

func (v *writerVisitor) onData(dataID string, n *html.Node, dataName string, props map[string]string) {
	// lang/xml:lang declarations surface here with props["language"] set
	// (see domWalker.extractLangAttribute). When retargeting to a different
	// locale, rewrite the declaration structurally on the node so the
	// rendered document reports the output language, mirroring okapi's
	// behaviour without touching serialized bytes.
	if props != nil && props["language"] != "" {
		v.retargetLangAttr(n)
	}
	// Other structural elements (doctype, comment, script/style, meta) are
	// preserved as-is in the DOM.
}

// retargetLangAttr rewrites lang/xml:lang attribute values on n from the
// source locale to the writer's target locale. As in the skeleton path's
// SkeletonLang handling, only attributes whose value is the same LANGUAGE as
// the source locale are rewritten, so unrelated declarations (e.g. lang="de"
// in an en→fr document) are preserved.
func (v *writerVisitor) retargetLangAttr(n *html.Node) {
	tgt := v.writer.Locale
	src := v.sourceLocale
	if tgt.IsEmpty() || src.IsEmpty() || tgt == src {
		return
	}
	for i, attr := range n.Attr {
		if attr.Key != "lang" && attr.Key != "xml:lang" {
			continue
		}
		if sameLanguage(attr.Val, src.String()) {
			n.Attr[i].Val = tgt.String()
		}
	}
}

// sameLanguage reports whether two BCP-47 tags share the same primary
// language subtag, ignoring region/script and case. It mirrors Okapi's
// LocaleId.sameLanguageAs, which GenericSkeletonWriter uses to decide whether
// a Property.LANGUAGE value is the document's own (input) language and should
// be retargeted to the output locale. A document-language declaration of
// "en-US" in an en→fr roundtrip is therefore retargeted, while a foreign-
// language inline declaration ("ja") is left untouched.
func sameLanguage(a, b string) bool {
	return strings.EqualFold(primaryLanguageSubtag(a), primaryLanguageSubtag(b))
}

// primaryLanguageSubtag returns the primary language subtag of a BCP-47 tag,
// the portion before the first '-' or '_' separator (BCP-47 §2.2.1).
func primaryLanguageSubtag(tag string) string {
	if i := strings.IndexAny(tag, "-_"); i >= 0 {
		return tag[:i]
	}
	return tag
}

// onContentBlock is a no-op for the re-parse writer: a surfaced
// non-translatable content block (a <noscript> fallback subtree, a JSON data
// island) carries no translation, so the re-parsed node is left verbatim and
// rendered unchanged. The walker still allocates its block ID here so reader and
// writer ID streams stay aligned.
func (v *writerVisitor) onContentBlock(blockID string, n *html.Node, role, body string) {}

func (v *writerVisitor) onTextBlock(blockID string, n *html.Node) {
	if block, ok := v.blocks[blockID]; ok {
		n.Data = v.writer.getBlockValue(block)
	}
}

func (v *writerVisitor) onAttributeBlock(blockID string, n *html.Node, attrKey string) {
	if block, ok := v.blocks[blockID]; ok {
		setAttr(n, attrKey, v.writer.getBlockValue(block))
	}
}

func (v *writerVisitor) onMetaBlock(blockID string, n *html.Node) {
	if block, ok := v.blocks[blockID]; ok {
		setAttr(n, "content", v.writer.getBlockValue(block))
	}
}

func (v *writerVisitor) onBlockElement(blockID string, n *html.Node, preserveWS bool) {
	if block, ok := v.blocks[blockID]; ok {
		v.replaceElementContent(n, block)
	}
}

func (v *writerVisitor) onMixedContentBlock(blockID string, parent *html.Node, runStart, runEnd *html.Node, preserveWS bool) {
	if block, ok := v.blocks[blockID]; ok {
		v.replaceInlineRun(parent, runStart, runEnd, block)
	}
}

// replaceElementContent replaces a block element's children with translated content.
func (v *writerVisitor) replaceElementContent(n *html.Node, block *model.Block) {
	text := v.writer.getBlockText(block)

	for n.FirstChild != nil {
		n.RemoveChild(n.FirstChild)
	}

	nodes, err := html.ParseFragment(strings.NewReader(text), n)
	if err != nil {
		n.AppendChild(&html.Node{Type: html.TextNode, Data: text})
		return
	}
	for _, child := range nodes {
		n.AppendChild(child)
	}
}

// replaceInlineRun replaces a run of inline nodes with translated content.
func (v *writerVisitor) replaceInlineRun(parent *html.Node, runStart, runEnd *html.Node, block *model.Block) {
	text := v.writer.getBlockText(block)

	for runStart != nil && runStart != runEnd {
		next := runStart.NextSibling
		parent.RemoveChild(runStart)
		runStart = next
	}

	nodes, err := html.ParseFragment(strings.NewReader(text), parent)
	if err != nil {
		node := &html.Node{Type: html.TextNode, Data: text}
		parent.InsertBefore(node, runEnd)
		return
	}
	for _, child := range nodes {
		parent.InsertBefore(child, runEnd)
	}
}

// attrBlockTypes are the block.Type values that originate from HTML
// attribute extraction (META content, title=, alt=, …). Okapi normalises
// HTML attribute values by collapsing runs of HTML whitespace to a single
// space; mirror that on the translated render so output bytes match. The
// untranslated path keeps the original raw bytes via the skeleton, so the
// no-translation round-trip stays byte-exact (test attr_double_space).
var attrBlockTypes = map[string]bool{
	"content":     true,
	"title":       true,
	"alt":         true,
	"label":       true,
	"placeholder": true,
	"value":       true,
}

// getBlockText returns a block's content as HTML markup to splice into the
// document: the target for the writer's locale when the block has one,
// otherwise the source.
func (w *Writer) getBlockText(block *model.Block) string {
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		text := w.renderTargetRuns(block, w.Locale)
		if attrBlockTypes[block.Type] {
			text = collapseWhitespace(text)
		}
		return text
	}
	return w.renderSourceRuns(block)
}

// getBlockValue returns the same content unescaped, for a DOM text node or
// attribute that html.Render escapes itself.
func (w *Writer) getBlockValue(block *model.Block) string {
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		text := model.RenderRunsWithData(block.TargetRuns(w.Locale))
		if attrBlockTypes[block.Type] {
			text = collapseWhitespace(text)
		}
		return text
	}
	src, _ := block.Edition(block.Authoritative(model.AuthorityPolicy{}))
	return model.RenderRunsWithData(src.Runs)
}

// renderTargetRuns reconstructs the full text from a block's target
// runs, splicing inline-code Data back into the output.
//
// TextRun content is escaped, inline-code Data is not. The reader models every
// markup construct, tags and character references alike, as a code run
// carrying its source bytes, so what remains in a TextRun is plain text: a `&`
// or `<` there came from a tool, and writing it raw would be read back as
// markup. The source path deliberately skips the escape so an untouched block
// replays its original bytes.
func (w *Writer) renderTargetRuns(block *model.Block, locale model.LocaleID) string {
	runs := block.TargetRuns(locale)
	if len(runs) == 0 {
		return w.renderSourceRuns(block)
	}
	var b strings.Builder
	renderRunsEscapingText(&b, runs)
	return b.String()
}

// renderRunsEscapingText mirrors model.RenderRunsWithData with `&` and `<`
// escaped in text position.
//
// `>` stays literal: it is legal in HTML character data, and the reader leaves
// a source `>` in a TextRun, so escaping it would change the bytes of content
// nothing edited.
func renderRunsEscapingText(b *strings.Builder, runs []model.Run) {
	for _, r := range runs {
		switch r.Kind() {
		case model.RunKindText:
			writeEscapedHTMLText(b, r.Text.Text)
		case model.RunKindPh:
			b.WriteString(r.Ph.Data)
		case model.RunKindPcOpen:
			b.WriteString(r.PcOpen.Data)
		case model.RunKindPcClose:
			b.WriteString(r.PcClose.Data)
		case model.RunKindSub:
			b.WriteString(r.Sub.Ref)
		case model.RunKindPlural:
			if form, ok := r.Plural.Forms[model.PluralOther]; ok {
				renderRunsEscapingText(b, form)
				continue
			}
			for _, form := range r.Plural.Forms {
				renderRunsEscapingText(b, form)
				break
			}
		case model.RunKindSelect:
			if form, ok := r.Select.Cases["other"]; ok {
				renderRunsEscapingText(b, form)
				continue
			}
			for _, form := range r.Select.Cases {
				renderRunsEscapingText(b, form)
				break
			}
		}
	}
}

func writeEscapedHTMLText(b *strings.Builder, s string) {
	for i := range len(s) {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		default:
			b.WriteByte(s[i])
		}
	}
}

// renderSourceRuns renders a block's source as markup. Inline codes re-emit
// the markup the reader captured. A block nobody edited is written as it was
// read: its text runs hold the document's own bytes, including the bare
// ampersands, the '<' that opens no tag and the tag-like text inside a title
// or a textarea that HTML reads as text.
//
// A block an edit rewrote (`kapi apply`, `ksed`, MCP apply_edits; see
// model.Block.SourceAsRead) holds wording, which is text: inline codes
// travel as their own runs, so every '<' and '&' in a text run is a
// character, and each is written as a reference. Element content, a title and
// a textarea decode references, so the page shows the character typed. An
// attribute value has its '&' escaped here and its quotes by encodeAttrValue.
//
// A non-translatable content block (a <noscript> fallback, a JSON data island)
// carries its markup verbatim in one run and is written back as it was read.
func (w *Writer) renderSourceRuns(block *model.Block) string {
	src, _ := block.Edition(block.Authoritative(model.AuthorityPolicy{}))
	if _, edited := block.SourceAsRead(); !edited || !block.Translatable {
		return model.RenderRunsWithData(src.Runs)
	}
	escaper := htmlTextEscaper
	if block.IsReferent {
		escaper = htmlAttrTextEscaper
	}
	var b strings.Builder
	model.RenderRunsWith(&b, src.Runs, &model.RunRenderer{
		Text: func(b *strings.Builder, text string) { _, _ = escaper.WriteString(b, text) },
	})
	return b.String()
}

// htmlTextEscaper encodes an edit's text for element content.
var htmlTextEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;")

// htmlAttrTextEscaper encodes an edit's text for an attribute value, before
// encodeAttrValue encodes it for the value's quoting.
var htmlAttrTextEscaper = strings.NewReplacer("&", "&amp;")

// setAttr sets an attribute value on an HTML node, adding it if not present.
func setAttr(n *html.Node, key, val string) {
	for i, attr := range n.Attr {
		if attr.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

// collectPlainText collects plain text from a node's children (for the walker's
// block-emission check), without building spans.
func collectPlainText(n *html.Node, preserveWS bool) string {
	var buf strings.Builder
	collectPlainTextRecur(n, &buf)
	text := buf.String()
	if !preserveWS {
		text = collapseWhitespace(text)
		text = strings.TrimFunc(text, isHTMLWhitespace)
	}
	return text
}

func collectPlainTextRecur(n *html.Node, buf *strings.Builder) {
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			buf.WriteString(child.Data)
		} else if child.Type == html.ElementNode && isInlineElement(child) {
			collectPlainTextRecur(child, buf)
		}
	}
}
