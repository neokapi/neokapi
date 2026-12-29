package markdown

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
	"github.com/neokapi/neokapi/core/translatability"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	xhtml "golang.org/x/net/html"
)

// htmlEntityRE matches a single HTML entity reference: a named entity
// (`&amp;`), a numeric entity (`&#160;`), or a hex entity (`&#xA0;`).
// Used by addTextWithEntities to detect entity references in plain text
// for decoding (mirroring okapi MarkdownFilter line 379, which routes
// TEXT tokens through DecodeUtil.fromPlainTextHTML before adding them
// to the text unit).
var htmlEntityRE = regexp.MustCompile(`&(?:[A-Za-z][A-Za-z0-9]*|#[0-9]+|#[xX][0-9A-Fa-f]+);`)

// addTextWithEntities appends plain text to a runBuilder, decoding any
// HTML entity references inline so the text unit holds the resolved
// character (e.g. `&#39;` → `'`, `&amp;` → `&`). Mirrors okapi
// MarkdownFilter.handleAtomTextUnitToken's
// `DecodeUtil.fromPlainTextHTML(token.getContent())` call
// (MarkdownFilter.java line 379) and the HTML subfilter's
// AbstractMarkupFilter.handleNumericEntity / handleCharacterEntity
// behaviour, which decode entities by default unless
// `preserve_character_entities` is set on the filter config (the
// markdown HTML subfilter config leaves it unset).
//
// On round-trip the decoded character flows through the markdown
// writer's MarkdownEncoder (which does not re-escape) so the entity
// reference is dropped — exactly matching okapi's reference output. The
// `idCounter` parameter is a no-op for pure-text input, kept for API
// stability.
func addTextWithEntities(b *runBuilder, text string, idCounter *int) {
	if text == "" {
		return
	}
	if !strings.Contains(text, "&") || !htmlEntityRE.MatchString(text) {
		b.AddText(text)
		return
	}
	// An entity is markup, not prose. Left as text it is offered to the
	// translator as words — `&amp;` came back pseudo-translated to `&àḿþ;` —
	// and rewriting it to its character changes bytes the writer cannot put
	// back, which costs the surrounding span its byte-exact rebuild and, with
	// it, every translatable block it had.
	//
	// So each entity becomes a placeholder carrying its source bytes, with the
	// decoded character as the equivalent so a translator and a length check
	// still see one "&" rather than five characters of markup.
	cursor := 0
	for _, loc := range htmlEntityRE.FindAllStringIndex(text, -1) {
		b.AddText(text[cursor:loc[0]])
		raw := text[loc[0]:loc[1]]
		*idCounter++
		// xhtml.UnescapeString covers all HTML5 named entities plus
		// decimal/hex numeric character references. If the lookup fails
		// (unknown name) it returns the input unchanged.
		b.AddPh(strconv.Itoa(*idCounter), "code:html", subTypeEntity, raw,
			"", xhtml.UnescapeString(raw), false, false, false)
		cursor = loc[1]
	}
	b.AddText(text[cursor:])
}

// BlockPropLinePrefix is the per-block property holding the per-line
// continuation prefix for multi-line paragraphs (e.g. `> ` for
// blockquote bodies, indentation for list-item continuations). The
// writer re-emits this prefix after every "\n" in the rendered block
// text so the round-tripped output preserves the original line shape.
// Unset when the paragraph is single-line or its continuation lines
// have inconsistent prefixes.
const BlockPropLinePrefix = "md:line-prefix"

// BlockPropQuoteMarker is the per-block property holding the blockquote
// marker that opens the block's FIRST line in source, markers of every
// enclosing quote included (">> ", "> > "). The skeleton path takes those
// bytes from the gap before the block and never reads this; the rebuild path
// has no gap, so a single-line quote had nothing to write back and ">> a" came
// out as a bare paragraph, losing the quote structure (#2464). Unset when the
// block's first line opens no quote.
//
// Separate from BlockPropLinePrefix because the two answer different lines: a
// soft-break body already carries its continuation markers in the run text, and
// re-using the continuation property would emit them twice.
//
// The indent before the first marker is kept inside a list item, where it is
// the item's content column, and dropped at the top level, where CommonMark
// 5.1 allows up to three spaces of it and it means nothing.
const BlockPropQuoteMarker = "md:quote-marker"

// BlockPropHeadingID is the per-block property holding a heading's explicit id
// as the source spells it (`{#install}`). The id is the anchor of the heading
// and no part of its text. The skeleton holds it, and the rebuild path, which
// has none, writes it from here.
const BlockPropHeadingID = "md:heading-id"

// BlockPropFrontMatterQuote is the per-block property recording the quote
// character ('"' or "'") that wrapped a front matter value in the source.
// The skeleton drops the quotes (the block text is the unquoted value);
// the writer re-applies them — and adds quoting when an unquoted value's
// translation needs it to stay a valid YAML scalar.
const BlockPropFrontMatterQuote = "md:fm-quote"

// Reader implements DataFormatReader for Markdown files.
type Reader struct {
	format.BaseFormatReader
	cfg           *Config
	vocab         *model.VocabularyRegistry
	skeletonStore *format.SkeletonStore
	skelBuf       bytes.Buffer // coalescing buffer for skeleton text
	skelCursor    int          // current position in source for skeleton tracking
	// tables passes the parts on to the stream (emit).
	tables *format.TableSizes
	// items counts the items read so far of each numbered list.
	items map[*ast.List]int

	source       []byte
	blockCounter int
	dataCounter  int
	groupCounter int

	// naming composes each block's structural name (see naming.go). It points
	// at ownNaming unless an embedding format shared its own through
	// ShareNaming, which is how MDX keeps one namespace across the several
	// markdown spans that make up one document.
	naming    *NamingState
	ownNaming NamingState

	// nonTranslatableDepth, when >0, marks every Block emitted as
	// Translatable:false. It is raised while walking a sub-tree whose
	// content is contextual rather than translatable (e.g. a blockquote
	// surfaced as non-translatable content under
	// ExtractNonTranslatableContent). A counter (not a bool) so nested
	// regions restore the outer state correctly on exit.
	nonTranslatableDepth int

	// visibleRefs is the case-sensitive set of reference labels that
	// appear as the displayed text of a shortcut or collapsed LinkRef
	// (`[text]` or `[text][]`). When the matching link reference
	// definition is encountered, its label is extracted as a translatable
	// Block — okapi MarkdownFilter does this so the rendered shortcut and
	// its definition stay in sync. Full LinkRefs (`[anchor][label]`) do
	// NOT make their label visible: the anchor is what's translated, the
	// `[label]` portion stays verbatim.
	visibleRefs map[string]bool

	// usedRefs is the lowercased set of labels referenced by any LinkRef
	// or ImageRef. The link-reference definition's title is extracted as
	// translatable only when its label appears in this set — okapi's
	// behaviour for unused (dead) reference definitions is to treat the
	// title as untranslatable skeleton bytes.
	usedRefs map[string]bool

	// fragmentDefs is the lowercased set of labels whose definition the
	// parser registered from lines it emits again as a paragraph, so that
	// the definition's own node covers a fragment of them: "[" over a line
	// of its own, with the rest of the label, the destination and the title
	// below it. Such a definition replays as its bytes and a reference to it
	// is text, since the lines it is read from are the paragraph's.
	fragmentDefs map[string]bool
}

// Ensure Reader implements SkeletonStoreEmitter.
var _ format.SkeletonStoreEmitter = (*Reader)(nil)

// NewReader creates a new Markdown reader.
func NewReader() *Reader {
	cfg := &Config{}
	cfg.Reset()
	return &Reader{
		FormatName:        "markdown",
		FormatDisplayName: "Markdown",
		FormatMimeType:    "text/markdown",
		FormatExtensions:  []string{".md", ".markdown"},
		Cfg:               cfg,
		cfg:               cfg,
		vocab:             model.DefaultVocabulary(),
	}
}

// ShareNaming makes this reader compose block names into state instead of its
// own, and stops it resetting that state at the start of a read.
//
// MDX reads one document through several markdown.Readers — one per prose span
// between the JSX and ESM regions it owns itself. Without a shared state each
// span would restart the heading trail and the ordinals, so two spans of the
// same document would both name a paragraph "p" and two blocks would share a
// context hash. Pass one state for the whole document.
func (r *Reader) ShareNaming(state *NamingState) {
	if state != nil {
		r.naming = state
	}
}

// headingIDRE matches an explicit heading id at the end of a heading's text
// (`## Title {#title}`), with the whitespace before it, as Docusaurus reads one.
var headingIDRE = regexp.MustCompile(`\s*\{#[\w-]+\}$`)

// splitHeadingID takes the trailing explicit id off a heading block's runs and
// returns it, with the whitespace before it, as the source spells it. It
// returns "" and leaves the block as it is when the heading has no id, when
// its last run is not the text the id ends, or when the id is all it holds.
func splitHeadingID(block *model.Block, line []byte) string {
	loc := headingIDRE.FindIndex(line)
	if loc == nil {
		return ""
	}
	suffix := string(line[loc[0]:])
	runs := block.SourceRuns()
	if len(runs) == 0 {
		return ""
	}
	last := runs[len(runs)-1].Text
	if last == nil || !strings.HasSuffix(last.Text, suffix) {
		return ""
	}
	kept := strings.TrimSuffix(last.Text, suffix)
	runs = slices.Clone(runs[:len(runs)-1])
	if kept != "" {
		runs = append(runs, model.TextR(kept))
	}
	if !hasWords(runs) {
		return ""
	}
	block.SetSourceRuns(runs)
	return suffix
}

// hasWords reports whether runs hold text other than whitespace.
func hasWords(runs []model.Run) bool {
	for _, r := range runs {
		if r.Text == nil || strings.TrimSpace(r.Text.Text) != "" {
			return true
		}
	}
	return false
}

// MarkdownConfig returns the reader's markdown-specific config for customization.
func (r *Reader) MarkdownConfig() *Config {
	return r.cfg
}

// SetSkeletonStore sets the skeleton store for streaming skeleton output.
func (r *Reader) SetSkeletonStore(store *format.SkeletonStore) {
	r.skeletonStore = store
}

// Signature returns detection metadata for this format.
func (r *Reader) Signature() format.FormatSignature {
	return format.FormatSignature{
		MIMETypes:  []string{"text/markdown", "text/x-markdown"},
		Extensions: []string{".md", ".markdown"},
	}
}

// Open opens a RawDocument for reading.
func (r *Reader) Open(ctx context.Context, doc *model.RawDocument) error {
	if doc == nil || doc.Reader == nil {
		return errors.New("markdown: nil document or reader")
	}
	r.Doc = doc
	return nil
}

// Read returns a channel of PartResults.
func (r *Reader) Read(ctx context.Context) <-chan model.PartResult {
	return format.StreamParts(ctx, func(ctx context.Context, ch chan<- model.PartResult) error {
		r.tables = format.NewTableSizes(ctx, ch)
		defer r.tables.Flush()
		return r.readContent(ctx, ch)
	})
}

func (r *Reader) readContent(ctx context.Context, ch chan<- model.PartResult) error {
	locale := r.Doc.SourceLocale
	if locale.IsEmpty() {
		locale = model.LocaleEnglish
	}

	layer := &model.Layer{
		ID:       "doc1",
		Name:     r.Doc.URI,
		Format:   "markdown",
		Locale:   locale,
		Encoding: r.Doc.Encoding,
		MimeType: "text/markdown",
	}
	if !r.emit(ctx, ch, &model.Part{Type: model.PartLayerStart, Resource: layer}) {
		return nil
	}

	// Bound the whole-input read with the shared safeio byte budget so an
	// unbounded/oversized stream fails with a typed error (identical limit
	// across CLI/server/WASM — see core/safeio).
	content, err := io.ReadAll(safeio.DefaultBudget().Reader(r.Doc.Reader))
	if err != nil {
		return fmt.Errorf("markdown: reading: %w", err)
	}
	bom, content := format.SplitBOM(content)
	r.source = content
	r.skelCursor = 0
	r.skelText(string(bom))

	r.blockCounter = 0
	r.items = nil
	r.dataCounter = 0
	r.groupCounter = 0
	if r.naming == nil {
		r.naming = &r.ownNaming
	}
	if r.naming == &r.ownNaming {
		// A shared state spans several reads by design; our own must not.
		r.naming.Reset()
	}

	// Handle YAML front matter.
	bodyOffset := r.handleFrontMatter(ctx, ch, content)

	// Parse the markdown body with GFM extensions (tables, strikethrough).
	body := content[bodyOffset:]
	doc, err := parseMarkdownChecked(body, r.Doc.URI)
	if err != nil {
		return fmt.Errorf("markdown: parsing: %w", err)
	}

	r.scanReferenceVisibility(doc)
	r.walkNode(ctx, ch, doc, body, bodyOffset)

	// Flush remaining source bytes as skeleton text.
	if r.skeletonStore != nil && r.skelCursor < len(content) {
		r.skelText(string(content[r.skelCursor:]))
	}
	r.skelFlush()
	if r.skeletonStore != nil {
		if err := r.skeletonStore.Flush(); err != nil {
			return err
		}
	}

	r.emit(ctx, ch, &model.Part{Type: model.PartLayerEnd, Resource: layer})
	return nil
}

// handleFrontMatter detects and processes YAML front matter (--- delimited).
// Returns the byte offset where the markdown body starts.
func (r *Reader) handleFrontMatter(ctx context.Context, ch chan<- model.PartResult, content []byte) int {
	searchStart, closingIdx, endOfFrontMatter, ok := frontMatterBounds(content)
	if !ok {
		return 0
	}

	frontMatterRaw := string(content[:endOfFrontMatter])

	if r.cfg.TranslateFrontMatter {
		yamlContent := string(content[searchStart:closingIdx])
		r.skelText(string(content[:searchStart]))
		r.emitFrontMatterBlocks(ctx, ch, yamlContent)
		endMarker := string(content[closingIdx:endOfFrontMatter])
		r.skelText(endMarker)
	} else if r.cfg.ExtractNonTranslatableContent() {
		// Surface the known prose scalars (title/description/summary) as
		// non-translatable content; keys, dates, slugs, and the `---`
		// fences stay skeleton. Byte-identical round-trip to the Data path.
		yamlContent := string(content[searchStart:closingIdx])
		r.skelText(string(content[:searchStart]))
		r.emitFrontMatterContentBlocks(ctx, ch, yamlContent)
		endMarker := string(content[closingIdx:endOfFrontMatter])
		r.skelText(endMarker)
	} else {
		r.dataCounter++
		data := &model.Data{
			ID:   fmt.Sprintf("d%d", r.dataCounter),
			Name: "front-matter",
			Properties: map[string]string{
				"content": frontMatterRaw,
			},
		}
		r.skelText(frontMatterRaw)
		r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data})
	}

	r.skelAdvance(endOfFrontMatter)
	return endOfFrontMatter
}

// frontMatterBounds locates YAML front matter (--- delimited) at the start of
// content: where its YAML starts, where its closing --- starts, and where the
// markdown body starts. ok is false, and every offset zero, when content opens
// with no front matter.
func frontMatterBounds(content []byte) (yamlStart, closingIdx, bodyStart int, ok bool) {
	if !bytes.HasPrefix(content, []byte("---\n")) && !bytes.HasPrefix(content, []byte("---\r\n")) {
		return 0, 0, 0, false
	}
	yamlStart = 4
	if len(content) > 4 && content[3] == '\r' {
		yamlStart = 5
	}
	closingIdx = -1
	for i := yamlStart; i < len(content); i++ {
		if content[i] == '-' && i+3 <= len(content) && string(content[i:i+3]) == "---" {
			if i == 0 || content[i-1] == '\n' {
				endIdx := i + 3
				if endIdx >= len(content) || content[endIdx] == '\n' || content[endIdx] == '\r' {
					closingIdx = i
					break
				}
			}
		}
	}
	if closingIdx < 0 {
		return 0, 0, 0, false
	}
	bodyStart = closingIdx + 3
	if bodyStart < len(content) && content[bodyStart] == '\r' {
		bodyStart++
	}
	if bodyStart < len(content) && content[bodyStart] == '\n' {
		bodyStart++
	}
	return yamlStart, closingIdx, bodyStart, true
}

// frontMatterProseKeys are the front-matter scalar keys whose values are
// human prose worth surfacing as non-translatable content (visible to
// ingestion, skipped by MT) when TranslateFrontMatter is off but
// ExtractNonTranslatableContent is on. Everything else — dates, slugs,
// numbers, tag lists, identifiers — stays opaque skeleton.
var frontMatterProseKeys = map[string]bool{
	"title":       true,
	"description": true,
	"summary":     true,
}

// emitFrontMatterBlocks emits each YAML value as a translatable block.
func (r *Reader) emitFrontMatterBlocks(ctx context.Context, ch chan<- model.PartResult, yaml string) {
	// Optional key allowlist: when FrontMatterKeys is set, only those keys
	// become blocks; everything else stays skeleton.
	allow := map[string]bool{}
	for _, k := range r.cfg.FrontMatterKeys {
		allow[k] = true
	}
	r.emitFrontMatterScalars(ctx, ch, yaml, allow, true)
}

// emitFrontMatterContentBlocks surfaces the known prose front-matter
// scalars (title/description/summary) as non-translatable content blocks,
// keeping every other key — and the `key:` markers themselves — as
// skeleton. The block stream/skeleton layout matches the translatable
// path exactly (the writer restores YAML quoting from block.Type), so the
// round-trip stays byte-exact whether the value is translated or not.
func (r *Reader) emitFrontMatterContentBlocks(ctx context.Context, ch chan<- model.PartResult, yaml string) {
	r.emitFrontMatterScalars(ctx, ch, yaml, frontMatterProseKeys, false)
}

// emitFrontMatterScalars splits YAML front matter into per-key skeleton +
// blocks. A key becomes a Block (with the given translatable flag) when it
// is allowed (empty allow = every scalar, the historical translate-all
// behavior); otherwise the line stays skeleton. The `key:` prefix and any
// leading value whitespace always ride the skeleton so only the scalar
// value travels in the block.
func (r *Reader) emitFrontMatterScalars(ctx context.Context, ch chan<- model.PartResult, yaml string, allow map[string]bool, translatable bool) {
	// strings.Split (not SplitSeq): the trailing empty element after the
	// final newline must be dropped or the skeleton gains a blank line.
	lines := strings.Split(yaml, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	for _, line := range lines {
		colonIdx := strings.Index(line, ":")
		if colonIdx < 0 {
			r.skelText(line + "\n")
			continue
		}
		key := strings.TrimSpace(line[:colonIdx])
		value := strings.TrimSpace(line[colonIdx+1:])
		if value == "" || key == "" || (len(allow) > 0 && !allow[key]) {
			r.skelText(line + "\n")
			continue
		}

		unquoted := value
		quote := ""
		if (strings.HasPrefix(value, "\"") && strings.HasSuffix(value, "\"")) ||
			(strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'")) {
			quote = value[:1]
			unquoted = value[1 : len(value)-1]
		}

		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		block := model.NewBlock(blockID, unquoted)
		block.Name = "fm_" + key
		block.Type = "front-matter"
		block.Translatable = translatable
		block.Properties["key"] = key
		if quote != "" {
			block.Properties[BlockPropFrontMatterQuote] = quote
		}

		prefix := line[:colonIdx+1]
		valuePart := line[colonIdx+1:]
		leadingSpace := ""
		var leadingSpaceSb245 strings.Builder
		for _, c := range valuePart {
			if c == ' ' || c == '\t' {
				leadingSpaceSb245.WriteString(string(c))
			} else {
				break
			}
		}
		leadingSpace += leadingSpaceSb245.String()
		// The whitespace after the value is the skeleton's too, or a key
		// written as "title: a " came back as "title: a".
		trailingSpace := valuePart[len(strings.TrimRight(valuePart, " \t")):]
		r.skelText(prefix + leadingSpace)
		r.skelRef(blockID)
		r.skelText(trailingSpace + "\n")

		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
	}
}

// blockRange returns the full byte range of a block node including its prefix
// markers (like "# " for headings, "- " for list items) and trailing newlines.
// For nodes with Lines(), this is the range from the line start to line end.
// The returned range is relative to source (body), not absolute.
func blockRange(node ast.Node, source []byte) (int, int) {
	lines := node.Lines()
	if lines.Len() > 0 {
		first := lines.At(0)
		last := lines.At(lines.Len() - 1)
		return first.Start, last.Stop
	}
	// For container nodes (List, ListItem, Blockquote), compute from children.
	start := len(source)
	end := 0
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		cs, ce := blockRange(child, source)
		if cs < start {
			start = cs
		}
		if ce > end {
			end = ce
		}
	}
	if start >= end {
		return 0, 0
	}
	return start, end
}

func (r *Reader) walkNode(ctx context.Context, ch chan<- model.PartResult, node ast.Node, source []byte, baseOffset int) {
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		switch n := child.(type) {
		case *ast.Heading:
			r.emitHeading(ctx, ch, n, source, baseOffset)

		case *ast.Paragraph:
			r.emitParagraph(ctx, ch, n, source, baseOffset)

		case *ast.ListItem:
			r.emitListItem(ctx, ch, n, source, baseOffset)

		case *ast.FencedCodeBlock:
			r.emitFencedCodeBlock(ctx, ch, n, source, baseOffset)

		case *ast.CodeBlock:
			r.emitIndentedCodeBlock(ctx, ch, n, source, baseOffset)

		case *ast.HTMLBlock:
			r.emitHTMLBlock(ctx, ch, n, source, baseOffset)

		case *ast.ThematicBreak:
			r.emitThematicBreak(ctx, ch, n, source, baseOffset)

		case *ast.List:
			// A list owns its items' ordinals: adding an item to one list must
			// not re-address the items of the next.
			pop := r.naming.Push(scopeList)
			r.walkNode(ctx, ch, child, source, baseOffset)
			pop()

		case *ast.Blockquote:
			if r.cfg.TranslateBlockQuotes() {
				pop := r.naming.Push(scopeQuote)
				r.walkNode(ctx, ch, child, source, baseOffset)
				pop()
			} else if r.cfg.ExtractNonTranslatableContent() {
				r.emitBlockquoteAsContent(ctx, ch, child, source, baseOffset)
			} else {
				r.emitBlockquoteAsData(ctx, ch, n, source, baseOffset)
			}

		case *ast.LinkReferenceDefinition:
			r.emitLinkReferenceDefinition(ctx, ch, n, source, baseOffset)

		default:
			if child.Kind() == east.KindTable {
				r.emitTable(ctx, ch, child, source, baseOffset)
			} else {
				r.walkNode(ctx, ch, child, source, baseOffset)
			}
		}
	}
}

// scanReferenceVisibility populates r.visibleRefs and r.usedRefs by
// pre-walking every Link, Image, LinkRef and ImageRef node in the
// document. Mirrors the okapi MarkdownParser.preVisitor pass:
//
//   - A reference label is "visible" (and therefore translatable in the
//     matching reference definition) iff at least one shortcut or
//     collapsed LinkRef uses it. Full LinkRefs (`[anchor][label]`) keep
//     the anchor translatable but leave the bracketed label verbatim,
//     so they do NOT mark the label visible.
//   - A reference label is "used" iff any LinkRef or ImageRef points at
//     it, case-folded for matching. Definitions for unused labels keep
//     their title as opaque skeleton bytes.
func (r *Reader) scanReferenceVisibility(doc ast.Node) {
	r.visibleRefs = map[string]bool{}
	r.usedRefs = map[string]bool{}
	r.fragmentDefs = map[string]bool{}
	// A paragraph the parser forms over lines an earlier sibling already
	// consumed (a definition's failed title line, emitted again) is skipped
	// by emitParagraph, so the references it holds make nothing visible.
	maxEnd := map[ast.Node]int{}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if n.Type() == ast.TypeBlock && n.Parent() != nil {
			if lines := n.Lines(); lines != nil && lines.Len() > 0 {
				start, stop := lines.At(0).Start, lines.At(lines.Len()-1).Stop
				if _, isPara := n.(*ast.Paragraph); isPara && start < maxEnd[n.Parent()] {
					return ast.WalkSkipChildren, nil
				}
				maxEnd[n.Parent()] = max(maxEnd[n.Parent()], stop)
			}
		}
		if p, isPara := n.(*ast.Paragraph); isPara && admonitionOpener(p, r.source) {
			// An admonition's title and body are text to the reader, so a
			// reference the parser formed in them resolves to nothing it
			// offers: "::: [0]:0" over a definition of "0" made the label
			// visible through the title alone, and the rebuild, writing the
			// title as text, lost the label's block.
			return ast.WalkSkipChildren, nil
		}
		// A reference and its definition match by the normalized label
		// (CommonMark 6.6): case folded, with the whitespace runs inside it,
		// line endings included, as one space. "[0][" over "0]" refers to
		// the definition of "[ 0]". Keyed by its spelling, the title block
		// of a definition the rebuild spelled on one line was gone.
		// Visibility keeps the label's case (visibleRefKey).
		switch node := n.(type) {
		case *ast.Link:
			if ref := node.Reference; ref != nil {
				label := string(ref.Value)
				r.usedRefs[normalizeRefLabel(label)] = true
				if ref.Type == ast.ReferenceLinkShortcut || ref.Type == ast.ReferenceLinkCollapsed {
					r.visibleRefs[visibleRefKey(label)] = true
				}
			}
		case *ast.Image:
			if ref := node.Reference; ref != nil {
				label := string(ref.Value)
				r.usedRefs[normalizeRefLabel(label)] = true
				if ref.Type == ast.ReferenceLinkShortcut || ref.Type == ast.ReferenceLinkCollapsed {
					r.visibleRefs[visibleRefKey(label)] = true
				}
			}
		}
		return ast.WalkContinue, nil
	})
}

// The parts a link reference definition travels as: a Data part carrying its
// resolved label, destination and title, then a block for the label when a
// shortcut or collapsed reference shows it and one for the title when any
// reference uses the label.
const (
	dataLinkReferenceDefinition = "link-reference-definition"
	blockTypeRefLabel           = "link-reference-label"
	blockTypeRefTitle           = "link-reference-title"
)

// emitLinkReferenceDefinition emits one `[label]: url "title"` block. The
// label and title are extracted as translatable text runs when the
// matching shortcut/collapsed reference is visible (label) or any
// reference uses the label (title); otherwise they are passed through as
// opaque skeleton bytes. Mirrors okapi MarkdownParser.visitReferenceDefinition.
//
// Native goldmark places the AST node's Start at the position of `[`
// (after any leading indent), matching okapi's behaviour of stripping
// 1-3 spaces of indentation from the rendered output.
func (r *Reader) emitLinkReferenceDefinition(ctx context.Context, ch chan<- model.PartResult, n *ast.LinkReferenceDefinition, source []byte, baseOffset int) {
	lines := n.Lines()
	if lines.Len() == 0 {
		return
	}
	first := lines.At(0)
	last := lines.At(lines.Len() - 1)

	defStart := first.Start + baseOffset
	defEnd := last.Stop + baseOffset

	// fullLineStart points at the first byte of the source line that holds the
	// `[label]:` marker. Whatever sits between it and the definition belongs to
	// the skeleton: the 0-3 spaces of indent CommonMark 4.7 allows, and a list
	// item's or blockquote's own marker when the definition sits inside one.
	// Dropping those bytes cost the container and, in a list item, the
	// definition with it: "- [d]: /docs" came back as "-" (#2482).
	fullLineStart := defStart
	for fullLineStart > 0 && r.source[fullLineStart-1] != '\n' {
		fullLineStart--
	}
	r.skelEmitGap(fullLineStart)
	if lead := max(fullLineStart, r.skelCursor); lead < defStart {
		r.skelText(string(r.source[lead:defStart]))
	}
	r.skelAdvance(defEnd)

	label := string(n.Label)
	labelVisible := r.visibleRefs[visibleRefKey(label)]

	def := r.source[defStart:defEnd]
	// A whole definition of a label settles the references to it, whatever
	// fragment of the same label came before: "[" over "0]:0" and a later
	// "[0]:0" is a fragment and a definition, and "![0]" refers to the
	// definition.
	delete(r.fragmentDefs, normalizeRefLabel(label))
	if refDefColon(def) < 0 {
		// The node's own lines do not reach the end of the label: the parser
		// took the label's rest, the destination and the title from lines it
		// emits again as a paragraph. The bytes here are a fragment and
		// replay as they are, and the references the parser resolved to this
		// definition are text in the paragraph that holds them.
		r.fragmentDefs[normalizeRefLabel(label)] = true
		r.skelText(string(def))
		if defEnd < len(r.source) && r.source[defEnd] == '\n' {
			r.skelText("\n")
			r.skelAdvance(defEnd + 1)
		}
		return
	}
	// Reconstruct the URL slice. Reference definitions written with
	// `<url>` angle brackets must preserve that wrapping; goldmark's
	// Destination field is the unwrapped URL, so we sniff the source
	// bytes immediately after the `:` separator to decide.
	urlLiteral := referenceDefinitionURLLiteral(n.Destination, def)
	// CommonMark 4.7 allows a line ending between the label, the destination
	// and the title, so a definition can span several lines. Locating each part
	// in source is what lets the bytes between them replay; rebuilt from the
	// parser's label, destination and title, a definition spread over three
	// lines came back on one (#2462).
	spans, located := scanRefDefinition(def)
	// CommonMark 4.7 ends a definition at its destination when the line after
	// it is not a title alone, and the parser emits that line as a paragraph
	// while still recording its quoted part as the title. The title is the
	// one the definition's own bytes spell. When those bytes hold no
	// destination either, the parser took it from a line it emits as a
	// paragraph too, and the definition is written as it stands: its label,
	// placed by the scan, and the rest of its bytes.
	title := string(n.Title)
	labelOnly := !located && spans.labelEnd > 0 && spans.labelEnd < len(def)
	if (located && spans.titleStart < 0) || labelOnly {
		title = ""
	}
	if labelOnly {
		spans.titleStart, spans.titleEnd = -1, -1
		located = true
	}
	titleUsed := title != "" && r.usedRefs[normalizeRefLabel(label)]

	// The definition rides the stream as Data whether or not any of it is
	// translatable: the non-skeleton write path spells a reference link as a
	// reference, so it needs the definition to resolve it (#2635). A
	// translatable label or title follows as a block of its own, and the
	// writer fills it in.
	r.dataCounter++
	data := &model.Data{
		ID:   fmt.Sprintf("d%d", r.dataCounter),
		Name: dataLinkReferenceDefinition,
		Properties: map[string]string{
			"label":       label,
			"destination": urlLiteral,
			"title":       title,
		},
	}

	// The simple case: no translatable parts, so the skeleton path replays
	// the definition's own bytes.
	if !labelVisible && !titleUsed {
		// Nothing here is translatable, so the definition's own source bytes go
		// straight into the skeleton whether or not the scanner could place its
		// parts. Rebuilding it from the resolved values spelled "[a]: dest"
		// with one space whatever the source had (#2507).
		r.skelText(string(def))
		// preserve a trailing newline only when source had one (always
		// true for non-EOF defs; goldmark already trimmed the line value
		// so we add it back here).
		if defEnd < len(r.source) && r.source[defEnd] == '\n' {
			r.skelText("\n")
			r.skelAdvance(defEnd + 1)
		}
		r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data})
		return
	}

	// Translatable case: emit individual blocks for label and/or title,
	// interleaved with skeleton text containing the structural bytes.
	// Mirrors okapi's `addToQueue(refText, isVisibleRef(refText), REFERENCE)`
	// + `addToQueue(node.getTitle().toString(), isRefTextUsed(refText), REFERENCE)`
	// pattern: each translatable atom becomes its own short text unit so
	// the content memory keys cleanly off the source string.
	r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data})
	if !located {
		r.emitRebuiltReferenceDefinition(ctx, ch, n, def, label, urlLiteral, labelVisible, titleUsed)
		if defEnd < len(r.source) && r.source[defEnd] == '\n' {
			r.skelText("\n")
			r.skelAdvance(defEnd + 1)
		}
		return
	}

	labelText := string(def[spans.labelStart:spans.labelEnd])
	structEnd := len(def)
	if spans.titleStart >= 0 {
		structEnd = spans.titleStart
	}
	r.skelText(string(def[:spans.labelStart]))
	if labelVisible {
		r.emitRefAtom(ctx, ch, labelText, kindRefLabel, blockTypeRefLabel)
	} else {
		r.skelText(labelText)
	}
	r.skelText(string(def[spans.labelEnd:structEnd]))
	if spans.titleStart >= 0 {
		titleText := string(def[spans.titleStart:spans.titleEnd])
		if titleUsed {
			r.emitRefAtom(ctx, ch, titleText, kindRefTitle, blockTypeRefTitle)
		} else {
			r.skelText(titleText)
		}
		r.skelText(string(def[spans.titleEnd:]))
	}
	if defEnd < len(r.source) && r.source[defEnd] == '\n' {
		r.skelText("\n")
		r.skelAdvance(defEnd + 1)
	}
}

// emitRefAtom emits one translatable atom of a link reference definition (its
// label or its title) as a block the skeleton refers to.
func (r *Reader) emitRefAtom(ctx context.Context, ch chan<- model.PartResult, text, nameKind, blockType string) {
	r.blockCounter++
	blockID := fmt.Sprintf("tu%d", r.blockCounter)
	block := model.NewBlock(blockID, text)
	block.Name = r.naming.Name(nameKind)
	block.Type = blockType
	r.skelRef(blockID)
	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// emitRebuiltReferenceDefinition writes a definition whose parts the scanner
// could not place, rebuilding the structural bytes from the parser's resolved
// label, destination and title.
func (r *Reader) emitRebuiltReferenceDefinition(ctx context.Context, ch chan<- model.PartResult,
	n *ast.LinkReferenceDefinition, def []byte, label, urlLiteral string, labelVisible, titleUsed bool) {

	r.skelText("[")
	if labelVisible {
		r.emitRefAtom(ctx, ch, label, kindRefLabel, blockTypeRefLabel)
	} else {
		r.skelText(label)
	}
	r.skelText("]:" + refDefSeparator(def) + urlLiteral)
	if len(n.Title) == 0 {
		return
	}
	// Detect title delimiter from source so `'`, `"`, and `(...)` forms all
	// round-trip exactly.
	open, close := titleDelimiters(def, string(n.Title))
	r.skelText(" " + open)
	if titleUsed {
		r.emitRefAtom(ctx, ch, string(n.Title), kindRefTitle, blockTypeRefTitle)
	} else {
		r.skelText(string(n.Title))
	}
	r.skelText(close)
}

// refDefSpans locates the parts of a link reference definition inside the
// source bytes that spell it. Offsets are relative to those bytes; titleStart
// and titleEnd are -1 when the definition carries no title.
type refDefSpans struct {
	labelStart, labelEnd int // between the brackets
	titleStart, titleEnd int // between the title's delimiters
}

// scanRefDefinition reads `[label]: destination "title"` following CommonMark
// 4.7: a bracketed label, a colon, optional whitespace with up to one line
// ending, a destination in angle brackets or bare, and an optional title in
// double quotes, single quotes or parentheses separated from the destination by
// whitespace. ok is false when the bytes are not such a definition, and the
// caller rebuilds from the parser's resolved values instead.
func scanRefDefinition(def []byte) (refDefSpans, bool) {
	s := refDefSpans{titleStart: -1, titleEnd: -1}
	if len(def) == 0 || def[0] != '[' {
		return s, false
	}
	closeBracket := indexUnescaped(def, 1, ']')
	if closeBracket < 0 || closeBracket+1 >= len(def) || def[closeBracket+1] != ':' {
		return s, false
	}
	s.labelStart, s.labelEnd = 1, closeBracket

	i := skipLinkWhitespace(def, closeBracket+2)
	destStart := i
	if i < len(def) && def[i] == '<' {
		i++
		for i < len(def) && def[i] != '>' {
			if def[i] == '\n' || def[i] == '<' {
				return s, false
			}
			if def[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(def) {
			return s, false
		}
		i++
	} else {
		for i < len(def) && def[i] > ' ' {
			if def[i] == '\\' && i+1 < len(def) {
				i++
			}
			i++
		}
	}
	if i == destStart {
		return s, false
	}

	destEnd := i
	i = skipLinkWhitespace(def, i)
	if i == destEnd || i >= len(def) {
		return s, true
	}
	var closer byte
	switch def[i] {
	case '"':
		closer = '"'
	case '\'':
		closer = '\''
	case '(':
		closer = ')'
	default:
		return s, true
	}
	j := indexUnescaped(def, i+1, closer)
	if j < 0 {
		return s, false
	}
	s.titleStart, s.titleEnd = i+1, j
	return s, true
}

// refDefSeparator returns the literal whitespace bytes between the
// `]:` and the destination URL on the source line. Returns " " when
// the line is malformed (no colon found) so callers always get at
// least the canonical single-space separator.
func refDefSeparator(defLine []byte) string {
	colon := refDefColon(defLine)
	if colon < 0 {
		return " "
	}
	i := colon + 1
	start := i
	for i < len(defLine) && (defLine[i] == ' ' || defLine[i] == '\t') {
		i++
	}
	if i == start {
		return " "
	}
	return string(defLine[start:i])
}

// referenceDefinitionURLLiteral returns the URL as it appeared in the
// source line (`<url>` or bare `url`). Goldmark's Destination field is
// always the unwrapped URL, so we sniff the bytes immediately after the
// `:` separator for a leading `<` to decide.
func referenceDefinitionURLLiteral(dest []byte, defLine []byte) string {
	d := string(dest)
	colon := refDefColon(defLine)
	if colon < 0 {
		return d
	}
	// Skip past `:` and the whitespace before the destination, which may
	// hold one line ending and the next line's container prefix (CommonMark
	// 4.7): "[0]:" over an empty "<>" on the line below is a definition with
	// an empty destination, which only its brackets can spell.
	i := skipLinkWhitespace(defLine, colon+1)
	if i < len(defLine) && defLine[i] == '<' {
		return "<" + d + ">"
	}
	return d
}

// refDefColon returns the offset of the colon that follows a definition's
// label, or -1. The label itself may hold a colon ("[:<]: dest"), so the first
// colon of the line is not it.
func refDefColon(defLine []byte) int {
	if len(defLine) == 0 || defLine[0] != '[' {
		return bytes.IndexByte(defLine, ':')
	}
	close := indexUnescaped(defLine, 1, ']')
	if close < 0 || close+1 >= len(defLine) || defLine[close+1] != ':' {
		return -1
	}
	return close + 1
}

// titleDelimiters returns the opening and closing characters used to
// wrap the link-reference-definition's title in source. Markdown allows
// `"..."`, `'...'`, and `(...)`. We sniff the bytes immediately before
// the title text to choose; default to double-quotes when the slice
// doesn't contain a recognisable delimiter pair (defensive — should
// never happen for valid CommonMark).
func titleDelimiters(defLine []byte, title string) (string, string) {
	if title == "" {
		return `"`, `"`
	}
	idx := bytes.Index(defLine, []byte(title))
	if idx <= 0 {
		return `"`, `"`
	}
	switch defLine[idx-1] {
	case '\'':
		return "'", "'"
	case '(':
		return "(", ")"
	default:
		return `"`, `"`
	}
}

// skelAdvance moves the skeleton cursor to pos. The reader emits in source
// order, so the cursor only ever moves forward: a node whose range resolves to
// an earlier position (a block goldmark reports no lines for, a setext heading
// whose underline a table already consumed) would otherwise rewind it and the
// next gap would write the bytes between a second time (#2495).
func (r *Reader) skelAdvance(pos int) {
	if pos > r.skelCursor {
		r.skelCursor = pos
	}
}

// skelEmitGap emits any source bytes between the current cursor and the given
// absolute position as skeleton text.
func (r *Reader) skelEmitGap(absPos int) {
	if r.skeletonStore == nil {
		return
	}
	if absPos > r.skelCursor {
		r.skelText(string(r.source[r.skelCursor:absPos]))
		r.skelCursor = absPos
	}
}

// nodeAbsRange returns the absolute byte range of a node's lines content,
// accounting for the baseOffset from the body start.
func nodeAbsRange(node ast.Node, source []byte, baseOffset int) (int, int) {
	s, e := blockRange(node, source)
	return s + baseOffset, e + baseOffset
}

// softBreakContinuation returns the literal source bytes that bridge two
// inline runs across a soft line break: the whitespace the line ends in, the
// newline, and any blockquote (`>` / `> `) or indentation prefix that
// introduces the continuation line. This preserves okapi-parity for
// paragraphs and blockquotes whose hard wraps must round-trip verbatim:
// okapi's MarkdownFilter keeps the literal `\n` (and continuation marker)
// rather than collapsing per CommonMark 6.7.
//
// pos is where the parser's text stops, which is before a single trailing
// space or tab and before the carriage return of a CRLF line ending; those
// bytes are part of the break and are kept, or a Windows-authored page and
// any wrapped line with trailing whitespace came back with the break
// collapsed to a space (#2431). Falls back to a single space when no
// newline follows (defensive; a SoftLineBreak Text node always has one).
// softBreakContinuationBounded is softBreakContinuation stopped at limit, the
// offset where the parser's next text begins. Inside a quote or a list item the
// parser strips the continuation prefix and the two agree; on a lazy
// continuation line it strips nothing, so the marker the bridge would carry is
// in the run text as well and "A line\n    > quoted" gained one (#2516). A
// negative limit means the next node records no position of its own.
func softBreakContinuationBounded(source []byte, pos, limit int) string {
	s := softBreakContinuation(source, pos)
	if limit >= pos && limit < pos+len(s) {
		return string(source[pos:limit])
	}
	return s
}

// nextTextStart returns the offset where n's next sibling's text begins, or -1
// when the sibling records no segment.
func nextTextStart(n ast.Node) int {
	if t, ok := n.NextSibling().(*ast.Text); ok {
		return t.Segment.Start
	}
	return -1
}

func softBreakContinuation(source []byte, pos int) string {
	if pos < 0 || pos > len(source) {
		return " "
	}
	nl := pos
	for nl < len(source) && (source[nl] == ' ' || source[nl] == '\t' || source[nl] == '\r') {
		nl++
	}
	if nl >= len(source) || source[nl] != '\n' {
		return " "
	}
	end := nl + 1
	for end < len(source) {
		c := source[end]
		switch c {
		case ' ', '\t', '\r':
			// A carriage return that FOLLOWS the line ending is a line ending
			// of its own to the parser, which skips it; keeping it is what
			// stops a bare CR disappearing from the block and the file (#2506).
			end++
			continue
		case '>':
			end++
			// A single optional space follows `>` per CommonMark §5.1.
			if end < len(source) && source[end] == ' ' {
				end++
			}
			continue
		}
		break
	}
	return string(source[pos:end])
}

// insideListItem reports whether n has a list item among its ancestors.
func insideListItem(n ast.Node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if _, ok := p.(*ast.ListItem); ok {
			return true
		}
	}
	return false
}

// quoteMarkerBefore returns the blockquote marker that opens the source line
// holding pos: the run of ">" characters, each with the optional single space
// and up to three spaces of indent CommonMark 5.1 allows, that the parser
// stripped before the block's content. It returns "" when anything else sits
// between the line start and pos, which is how a list item's marker or an
// indented continuation keeps its own restoration.
func quoteMarkerBefore(source []byte, pos int) string {
	if pos < 0 || pos > len(source) {
		return ""
	}
	start := pos
	for start > 0 && source[start-1] != '\n' {
		start--
	}
	line := string(source[start:pos])
	marker := blockquoteMarkerPrefix(line)
	if marker == "" || strings.TrimLeft(line[len(marker):], " \t\r") != "" {
		return ""
	}
	// Up to three spaces of the content's own indent may follow the markers,
	// as may a bare carriage return, which the parser treats as whitespace;
	// they belong to the first line's prefix too, or a rebuild that supplied
	// the markers alone re-read the quote one level shallow.
	return line
}

// fullNodeAbsRange returns the absolute byte range of a node including
// any prefix characters (like "# " for headings). This scans backward
// from the line start to find the actual start of the markdown line.
func fullNodeAbsRange(node ast.Node, source []byte, baseOffset int) (int, int) {
	lines := node.Lines()
	if lines.Len() == 0 {
		return nodeAbsRange(node, source, baseOffset)
	}
	first := lines.At(0)
	last := lines.At(lines.Len() - 1)

	// Scan backward from line content start to find the beginning of the
	// source line (to capture prefixes like "# ", "- ", "> ", "1. ").
	lineStart := first.Start
	for lineStart > 0 && source[lineStart-1] != '\n' {
		lineStart--
	}

	return lineStart + baseOffset, last.Stop + baseOffset
}

// hardBreakLinePrefix returns the continuation prefix a paragraph's hard
// breaks rely on the writer to restore, or "" when the paragraph carries the
// prefix in its runs instead. A paragraph whose line breaks are all hard ones
// emits a bare "\n" per break and hands the writer one shared prefix through
// BlockPropLinePrefix; a paragraph with a soft break already bakes the prefix
// into every soft-break newline (see softBreakContinuation), and its hard
// breaks bake theirs the same way (see addHardBreakRuns), so the property
// would double it. The same goes for a paragraph whose continuation lines
// disagree on their prefix, which no single property could describe.
func hardBreakLinePrefix(node ast.Node, source []byte) string {
	if !hasOnlyHardBreaks(node) {
		return ""
	}
	return detectLinePrefix(node, source)
}

// hasOnlyHardBreaks reports whether the inline subtree under node
// contains at least one hard line break and no soft line breaks. A node
// with no breaks at all returns false (single line — no continuation
// prefix to apply anywhere).
func hasOnlyHardBreaks(node ast.Node) bool {
	hardSeen := false
	softSeen := false
	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if t, ok := n.(*ast.Text); ok {
			if t.SoftLineBreak() {
				softSeen = true
			}
			if t.HardLineBreak() {
				hardSeen = true
			}
		}
		return ast.WalkContinue, nil
	})
	return hardSeen && !softSeen
}

// detectLinePrefix returns the inter-line prefix shared by every
// continuation line of the given node (e.g. "> " for a blockquote
// paragraph, "  " for an indented continuation inside a list item).
// The prefix is computed from the source bytes between consecutive
// line ranges: for line i+1 to logically continue line i with the
// same paragraph, goldmark's parser strips a per-line prefix that
// sits between the LF that ends line i's content and the start of
// line i+1's content. We take that slice from each pair, then keep
// it only when every gap has the same prefix.
//
// Returns "" when the paragraph has only one line, when the
// continuation lines have inconsistent prefixes (e.g. one line is
// `> ` and another is just empty), or when the gap is empty
// (single-line paragraphs the parser split internally — there's no
// per-line prefix to re-emit).
func detectLinePrefix(node ast.Node, source []byte) string {
	lines := node.Lines()
	if lines.Len() < 2 {
		return ""
	}
	var prefix string
	first := true
	for i := range lines.Len() - 1 {
		curStop := lines.At(i).Stop
		nextStart := lines.At(i + 1).Start
		if curStop > nextStart || nextStart > len(source) {
			return ""
		}
		gap := source[curStop:nextStart]
		// gap typically begins with the LF that ended the previous line,
		// followed by the per-line prefix. Strip the leading LF so the
		// returned prefix is what we want to re-emit AFTER each "\n"
		// in the block's text.
		if len(gap) > 0 && gap[0] == '\n' {
			gap = gap[1:]
		}
		if first {
			prefix = string(gap)
			first = false
		} else if string(gap) != prefix {
			// Inconsistent — bail out and let the writer emit just LFs.
			return ""
		}
	}
	return prefix
}

func (r *Reader) emitHeading(ctx context.Context, ch chan<- model.PartResult, n *ast.Heading, source []byte, baseOffset int) {
	// A heading the skeleton cannot place emits nothing and lets its line ride
	// the gap as source bytes (#2495). Two shapes reach here: an ATX heading
	// with no text ("#" on a line of its own), whose range resolves to (0, 0)
	// and rewound the cursor to the start of the document; and a setext heading
	// goldmark forms over lines an earlier block already consumed, whose
	// content the skeleton would write a second time.
	if start, end := nodeAbsRange(n, source, baseOffset); end <= start || end <= r.skelCursor {
		return
	}
	r.blockCounter++
	blockID := fmt.Sprintf("tu%d", r.blockCounter)
	textContent := r.extractInlineText(n, source)
	block := model.NewBlock(blockID, textContent)
	r.addInlineRuns(block, n, source)
	var headingID string
	if r.cfg.HeadingIDs() {
		lineStart, lineEnd := nodeAbsRange(n, source, baseOffset)
		if headingID = splitHeadingID(block, r.source[lineStart:lineEnd]); headingID != "" {
			textContent = strings.TrimSuffix(textContent, headingID)
		}
	}
	// The heading opens the section that addresses everything under it, so the
	// trail advances here, before any of those blocks are named.
	block.Name = r.naming.Heading(n.Level, textContent)
	block.Type = "heading"
	block.Properties["level"] = strconv.Itoa(n.Level)
	block.SetSemanticRole(model.RoleHeading, n.Level)
	if markupOnly(block.SourceRuns()) || whitespaceParagraph(n, source) {
		// A heading that is one autolink has nothing to translate, and
		// neither has one whose text is whitespace, as a paragraph's rule
		// goes: its lines replay from source, and the section it opens stays
		// on the trail. A setext heading over lines of form feeds inside a
		// blockquote carried the quote markers as its text, and the ATX line
		// the rebuild folds it onto read back as no block.
		r.blockCounter--
		return
	}
	// A setext heading spans the lines of the paragraph it underlines, and
	// its hard breaks contribute a bare "\n" the way a paragraph's do, so the
	// continuation prefix the parser stripped reaches the writer the same way
	// (#3104). See emitParagraph for why a soft break leaves it unset.
	if prefix := hardBreakLinePrefix(n, source); prefix != "" {
		block.Properties[BlockPropLinePrefix] = prefix
	}

	if headingID != "" {
		block.Properties[BlockPropHeadingID] = strings.TrimSpace(headingID)
	}

	absStart, _ := fullNodeAbsRange(n, source, baseOffset)
	lineStart, lineEnd := nodeAbsRange(n, source, baseOffset)

	// Emit gap from cursor to the node's full start (includes blank lines before)
	r.skelEmitGap(absStart)
	// Emit prefix (e.g. "# ") as skeleton text
	r.skelText(string(r.source[absStart:lineStart]))
	// Emit block ref for the inline content
	r.skelRef(blockID)
	// The heading's explicit id follows its text on the same line.
	r.skelText(headingID)
	// Advance cursor past the lines. An ATX heading's optional closing
	// sequence (CommonMark 4.2: whitespace, one or more `#`, then optional
	// whitespace) follows the content the parser hands back, and the gap
	// before the next block replays it on the heading's own line. Written on a
	// line of its own, it re-read as a second, empty heading (#2430).
	r.skelAdvance(lineEnd)

	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// admonitionHeaderRE matches a MkDocs/Material admonition opener:
//
//	!!! type
//	!!! type "Title"
//	??? type "Title"        (collapsible variant)
//	???+ type "Title"       (collapsible, open-by-default)
//
// Group 1 is the marker (`!!!`, `???`, `???+`). Group 2 is the type
// keyword (`note`, `danger`, `tip`, …). Group 3 (when present) is the
// quoted title — the inner-quote group `4` carries its content.
//
// Mirrors okapi MarkdownParser's admonition recognition: when the line
// has a non-empty quoted title, the keyword stays as skeleton bytes and
// the title is the translatable atom; when there's no title, the keyword
// itself becomes translatable; when the title is `""` the whole header
// line is skeleton.
var admonitionHeaderRE = regexp.MustCompile(`^(!!!|\?\?\?\+?)[ \t]+([A-Za-z][A-Za-z0-9_-]*)([ \t]+"([^"]*)")?[ \t]*$`)

// docusaurusAdmonRE matches a Docusaurus-style `:::keyword` line, with
// or without trailing inline title text.
//
//	:::note
//	:::note Some title text
//	:::                       (closing marker)
//
// Group 1 is the keyword (when present). Group 2 (when present) is the
// trailing title text — extracted as a translatable atom; the keyword
// itself stays as skeleton.
var docusaurusAdmonRE = regexp.MustCompile(`^:::([A-Za-z][A-Za-z0-9_-]*)?(?:[ \t]+(.+))?[ \t]*$`)

// admonitionBodyGaps returns the per-line goldmark-stripped indent of
// each body line (line 1 onwards). The slice's length is lines.Len()-1
// — entry i is the indent of body line i+1 in the paragraph. Lines for
// which the gap can't be reconstructed are omitted (returns nil).
func admonitionBodyGaps(n ast.Node, source []byte) []string {
	lines := n.Lines()
	if lines.Len() < 2 {
		return nil
	}
	out := make([]string, 0, lines.Len()-1)
	for i := range lines.Len() - 1 {
		curStop := lines.At(i).Stop
		nextStart := lines.At(i + 1).Start
		if curStop > nextStart || nextStart > len(source) {
			return nil
		}
		gap := source[curStop:nextStart]
		if len(gap) > 0 && gap[0] == '\n' {
			gap = gap[1:]
		}
		out = append(out, string(gap))
	}
	return out
}

// commonLeadingSpaces returns the longest run of leading whitespace
// (' ' or '\t') shared by every string in xs. Returns "" on an empty
// input or when any string has no leading whitespace.
func commonLeadingSpaces(xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	min := xs[0]
	for _, s := range xs[1:] {
		// Walk both strings byte-by-byte; stop at the first divergence
		// or first non-whitespace character.
		i := 0
		for i < len(min) && i < len(s) && min[i] == s[i] && (min[i] == ' ' || min[i] == '\t') {
			i++
		}
		min = min[:i]
		if min == "" {
			return ""
		}
	}
	// Trim any trailing non-whitespace bytes from min (defensive — the
	// loop already guarantees this, but keeps the function correct in
	// the single-element case).
	end := len(min)
	for end > 0 && min[end-1] != ' ' && min[end-1] != '\t' {
		end--
	}
	return min[:end]
}

// emitAdmonition handles a `!!! type "Title"` (or `??? type "Title"`)
// admonition opener that goldmark parsed as a single Paragraph. The
// header line (line 0) is split into skeleton + translatable atoms per
// the rules described on admonitionHeaderRE. The body lines (line 1+)
// are re-emitted as a continuation paragraph block whose per-line
// prefix matches the body's indentation, so the writer round-trips
// the indented body verbatim.
//
// Returns true when the paragraph was recognised and emitted as an
// admonition; false leaves the paragraph for the regular emitParagraph
// path.
func (r *Reader) emitAdmonition(ctx context.Context, ch chan<- model.PartResult, n *ast.Paragraph, source []byte, baseOffset int) bool {
	lines := n.Lines()
	if lines.Len() == 0 {
		return false
	}
	first := lines.At(0)
	headerLine := source[first.Start:first.Stop]
	// Trim a trailing LF before regex matching — the regex expects a
	// "single line" with no terminator.
	headerNoLF := bytes.TrimRight(headerLine, "\n")
	m := admonitionHeaderRE.FindSubmatch(headerNoLF)
	if m == nil {
		return false
	}
	marker := string(m[1])  // !!!, ???, ???+
	keyword := string(m[2]) // note, danger, …
	hasTitleGroup := len(m[3]) > 0
	title := ""
	if len(m[4]) > 0 {
		title = string(m[4])
	}

	headerAbsStart := first.Start + baseOffset
	headerAbsEnd := first.Stop + baseOffset

	r.skelEmitGap(headerAbsStart)

	// Header skeleton + translatable atoms.
	switch {
	case hasTitleGroup && title != "":
		// `!!! type "Title"` → keyword is skeleton, title translates.
		r.skelText(marker + " " + keyword + ` "`)
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		block := model.NewBlock(blockID, title)
		block.Name = r.naming.Name(kindAdmonTitle)
		block.Type = "admonition-title"
		r.skelRef(blockID)
		r.skelText(`"`)
		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})

	case hasTitleGroup && title == "":
		// `!!! type ""` → entire header line is skeleton.
		r.skelText(string(headerNoLF))

	default:
		// `!!! type` (no title) → keyword itself is the translatable atom.
		r.skelText(marker + " ")
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		block := model.NewBlock(blockID, keyword)
		block.Name = r.naming.Name(kindAdmonKeyword)
		block.Type = "admonition-keyword"
		r.skelRef(blockID)
		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
	}

	// Trailing LF of the header line, if any.
	if first.Stop > first.Start && source[first.Stop-1] == '\n' {
		r.skelText("\n")
	}
	r.skelAdvance(headerAbsEnd)

	// Body lines: lines[1..N]. We emit one block carrying the body's
	// inline text joined by literal LFs (matching emitParagraph's
	// behaviour for soft line breaks), and stash the body indent as the
	// per-line prefix so the writer re-emits each `\n` as `\n<indent>`.
	if lines.Len() < 2 {
		return true
	}

	gaps := admonitionBodyGaps(n, source)
	bodyIndent := commonLeadingSpaces(gaps)
	bodyAbsEnd := lines.At(lines.Len()-1).Stop + baseOffset

	// Emit the body's leading indent (e.g. `    `) as skeleton — the
	// writer re-emits it for line 2+ via the line-prefix property, but
	// line 1's prefix has to come from the skeleton because
	// BlockPropLinePrefix only fires AFTER each "\n" in the rendered
	// block text.
	if bodyIndent != "" {
		r.skelText(bodyIndent)
	}

	r.blockCounter++
	bodyID := fmt.Sprintf("tu%d", r.blockCounter)
	bodyText, perLineExcess := r.extractAdmonitionBodyText(n, source, bodyIndent)
	bodyBlock := model.NewBlock(bodyID, bodyText)
	bodyBlock.Name = r.naming.Name(kindAdmonBody)
	bodyBlock.Type = "admonition-body"
	// Convert body text into runs so structural keywords inside the
	// body — fenced-code language tags (`\`\`\` python`) and nested
	// admonition keywords (`!!! danger`, `??? note`, `:::tip`) —
	// become opaque inline placeholders. Without this they'd be
	// pseudo-translated alongside ordinary prose, e.g. `python` →
	// `ƥŷţĥōń`. Mirrors okapi MarkdownParser, which detects these
	// constructs inside admonition bodies and excludes their tag
	// fragments from translation.
	if runs := admonitionBodyRuns(bodyText); runs != nil {
		bodyBlock.SetSourceRuns(runs)
	}
	// perLineExcess indicates whether any body line carries indent
	// beyond the outer admonition indent. When every body line sits at
	// exactly the outer indent we can rely on BlockPropLinePrefix alone
	// to round-trip; otherwise the per-line excess is already embedded
	// in bodyText so we must NOT also apply the outer prefix at write
	// time (it would double up). Mirrors okapi MarkdownParser, which
	// extracts each body line at its source column once the outer
	// indent has been stripped.
	if bodyIndent != "" && !perLineExcess {
		bodyBlock.Properties[BlockPropLinePrefix] = bodyIndent
	}
	r.skelRef(bodyID)
	r.skelAdvance(bodyAbsEnd)

	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: bodyBlock})
	return true
}

// admonitionBodyKeywordRE matches structural keyword patterns inside
// an admonition body that must NOT be pseudo-translated:
//
//	!!! note         (any !!!/??? admonition opener; group 1 is the keyword)
//	??? danger
//	``` python       (fenced-code-block info string; group 1 is the language)
//	~~~ go
//	:::tip           (Docusaurus admonition opener)
//
// The whole match — marker + space + keyword — is treated as one
// opaque placeholder so the writer renders the bytes verbatim through
// pseudo-translation. The marker (group 0 prefix) and keyword (group
// 1 capture) round-trip together to keep the construct recognisable.
var admonitionBodyKeywordRE = regexp.MustCompile(`(?:!!!\+?|\?\?\?\+?|\x60{3,}|~{3,}|:::)[ \t]*[A-Za-z][A-Za-z0-9_-]*`)

// admonitionBodyRuns returns a Run sequence for the given admonition
// body text where structural keyword patterns (see
// admonitionBodyKeywordRE) are emitted as opaque placeholders. Returns
// nil when the body text contains no keyword patterns — the caller
// then keeps the default plain-text segment NewBlock provides.
func admonitionBodyRuns(text string) []model.Run {
	matches := admonitionBodyKeywordRE.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	b := newRunBuilder()
	id := 0
	pos := 0
	for _, m := range matches {
		start, end := m[0], m[1]
		if start > pos {
			b.AddText(text[pos:start])
		}
		id++
		b.AddPh(
			strconv.Itoa(id),
			"code:keyword",
			"md:admon-keyword",
			text[start:end],
			"", "",
			false, false, false,
		)
		pos = end
	}
	if pos < len(text) {
		b.AddText(text[pos:])
	}
	return b.Runs()
}

// admonitionBodyStructuralMarkerRE matches a body line whose
// (post-outerIndent-strip) content begins with a structural marker:
// fenced-code fence (`\`\`\“, `~~~`), nested admonition opener
// (`!!!`, `???`), or Docusaurus marker (`:::`). Lines that match are
// NOT joined into the preceding paragraph for indent-doubling purposes
// — they belong to a separate inner block in okapi's sub-parsed view.
var admonitionBodyStructuralMarkerRE = regexp.MustCompile(`^(?:\x60{3,}|~{3,}|!!!\+?|\?\?\?\+?|:::)`)

// extractAdmonitionBodyText returns the body's text content plus a
// flag indicating whether any body line had indent beyond outerIndent.
//
// Two strategies depending on the body shape:
//
//   - When every body line sits at exactly outerIndent (the simple case
//     for plain-text admonition bodies), the returned text contains
//     just the line content joined with `\n` — the writer re-applies
//     outerIndent on every newline via BlockPropLinePrefix, so the
//     round-trip recovers the original 4-space indent.
//
//   - When some body lines have extra indent (e.g. an inner code block
//     at 8 spaces, or a nested admonition), the returned text embeds
//     the *full* per-line indent verbatim (including outerIndent on
//     every continuation line). The caller must then NOT set
//     BlockPropLinePrefix — doing so would double-apply outerIndent.
//
// Within the second strategy we additionally double the gap of
// "intra-paragraph soft break" pairs — adjacent body lines that both
// sit at outerIndent and don't begin a structural marker. This
// mirrors okapi MarkdownParser, which sub-parses the body and lets
// the writer apply outerIndent twice to such continuation lines (once
// from the per-line gap stored in the TextUnit, once from the writer's
// line-prefix pass).
//
// The hasExcess return flag lets the caller make that choice.
func (r *Reader) extractAdmonitionBodyText(n ast.Node, source []byte, outerIndent string) (text string, hasExcess bool) {
	lines := n.Lines()
	if lines.Len() < 2 {
		return "", false
	}
	gaps := admonitionBodyGaps(n, source)

	// Decide strategy: if any gap exceeds outerIndent, embed full gaps.
	for _, g := range gaps {
		if g != outerIndent {
			hasExcess = true
			break
		}
	}

	// Pre-compute each line's structural-marker status (after stripping
	// outerIndent) so the join loop below can decide whether to double
	// an intra-paragraph gap or keep it verbatim.
	isStructural := make([]bool, lines.Len())
	for i := range lines.Len() {
		line := lines.At(i)
		segment := bytes.TrimRight(source[line.Start:line.Stop], "\n")
		// Strip outerIndent from the content's leading whitespace —
		// some lines (code-block content with extra indent) won't have
		// outerIndent stripped already (gap > outerIndent), but for
		// goldmark the line.Start already points past outerIndent for
		// every body line, so we treat the segment directly.
		isStructural[i] = admonitionBodyStructuralMarkerRE.Match(segment)
	}

	var buf strings.Builder
	for i := 1; i < lines.Len(); i++ {
		if i > 1 {
			buf.WriteByte('\n')
			gapIdx := i - 1
			if hasExcess && gapIdx < len(gaps) {
				gap := gaps[gapIdx]
				// Intra-paragraph soft break: prev and current lines
				// are both plain prose (no structural markers). Double
				// the gap by emitting outerIndent + gap so the writer's
				// line-prefix pass produces (outer + per-line) total
				// indent on writeback. Mirrors okapi's sub-parser
				// behaviour for continuation lines.
				if !isStructural[i-1] && !isStructural[i] && gap == outerIndent {
					buf.WriteString(outerIndent)
				}
				buf.WriteString(gap)
			}
		}
		line := lines.At(i)
		segment := source[line.Start:line.Stop]
		segment = bytes.TrimRight(segment, "\n")
		buf.Write(segment)
	}
	text = buf.String()
	return text, hasExcess
}

// admonitionOpener reports whether the paragraph is one the reader emits as
// an admonition rather than as inline content: a one-line Docusaurus opener
// (emitDocusaurusAdmonition) or a MkDocs opener with its body (emitParagraph).
func admonitionOpener(n *ast.Paragraph, source []byte) bool {
	lines := n.Lines()
	if lines.Len() == 0 {
		return false
	}
	first := lines.At(0)
	lineNoLF := bytes.TrimRight(source[first.Start:first.Stop], "\n")
	if lines.Len() == 1 && bytes.HasPrefix(lineNoLF, []byte(":::")) && docusaurusAdmonRE.Match(lineNoLF) {
		return true
	}
	return admonitionHeaderRE.Match(lineNoLF)
}

// emitDocusaurusAdmonition handles a single-line `:::keyword [title]`
// (or bare `:::` closer) that goldmark parsed as a one-line paragraph.
// Returns true when the paragraph was recognised and emitted as a
// Docusaurus admonition marker; false leaves it for emitParagraph.
//
// Match rules:
//
//	:::            → entire line is skeleton (closing marker)
//	:::tip         → entire line is skeleton (opening marker, no inline title)
//	:::note Title  → `:::note ` is skeleton, `Title` is the translatable atom
func (r *Reader) emitDocusaurusAdmonition(ctx context.Context, ch chan<- model.PartResult, n *ast.Paragraph, source []byte, baseOffset int) bool {
	lines := n.Lines()
	if lines.Len() != 1 {
		return false
	}
	first := lines.At(0)
	lineBytes := source[first.Start:first.Stop]
	lineNoLF := bytes.TrimRight(lineBytes, "\n")
	if !bytes.HasPrefix(lineNoLF, []byte(":::")) {
		return false
	}
	m := docusaurusAdmonRE.FindSubmatchIndex(lineNoLF)
	if m == nil {
		return false
	}

	absStart := first.Start + baseOffset
	absEnd := first.Stop + baseOffset
	r.skelEmitGap(absStart)

	// Group 2 is the title. It is greedy, so it runs to the end of the line
	// and takes the trailing whitespace with it; that whitespace is skeleton.
	titleStart, titleEnd := m[4], m[5]
	if titleStart >= 0 {
		titleEnd = titleStart + len(bytes.TrimRight(lineNoLF[titleStart:titleEnd], " \t\r"))
	}

	if titleStart < 0 || titleEnd == titleStart {
		// `:::` or `:::keyword` with no inline title — entire line is
		// skeleton, no translatable atom.
		r.skelText(string(lineNoLF))
	} else {
		// `:::keyword Title` — the marker, the keyword and the whitespace
		// between them and the title are skeleton as the source spells them
		// (a tab, two spaces); the title is the translatable atom; the
		// whitespace after it is skeleton again.
		r.skelText(string(lineNoLF[:titleStart]))
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		block := model.NewBlock(blockID, string(lineNoLF[titleStart:titleEnd]))
		block.Name = r.naming.Name(kindDocuAdmon)
		block.Type = "docusaurus-admonition-title"
		r.skelRef(blockID)
		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
		r.skelText(string(lineNoLF[titleEnd:]))
	}

	// Trailing LF of the line, if any.
	if first.Stop > first.Start && source[first.Stop-1] == '\n' {
		r.skelText("\n")
	}
	r.skelAdvance(absEnd)
	return true
}

func (r *Reader) emitParagraph(ctx context.Context, ch chan<- model.PartResult, n *ast.Paragraph, source []byte, baseOffset int) {
	// MkDocs/Material `!!! type "Title"` and `??? type "Title"` opener
	// (with body indented underneath) is a single goldmark Paragraph
	// because admonition syntax isn't part of CommonMark. Detect and
	// route to emitAdmonition so the keyword stays as skeleton and the
	// title + body extract as separate translatable atoms — mirrors
	// okapi MarkdownParser's admonition handling.
	if r.emitAdmonition(ctx, ch, n, source, baseOffset) {
		return
	}
	// Docusaurus `:::note [Title]` (and the bare `:::` closer) is a
	// single-line paragraph in goldmark — same routing.
	if r.emitDocusaurusAdmonition(ctx, ch, n, source, baseOffset) {
		return
	}
	// A paragraph the parser forms over lines an earlier block already
	// consumed, as it does when a link reference definition's title line
	// fails and the lines after its label are emitted again, has those bytes
	// in the skeleton already: it emits no block and its lines ride the gap,
	// as a heading over such lines does.
	if start, _ := nodeAbsRange(n, source, baseOffset); start < r.skelCursor {
		return
	}

	r.blockCounter++
	blockID := fmt.Sprintf("tu%d", r.blockCounter)
	textContent := r.extractInlineText(n, source)
	block := model.NewBlock(blockID, textContent)
	block.Name = r.naming.Name(kindParagraph)
	r.addInlineRuns(block, n, source)
	if markupOnly(block.SourceRuns()) || whitespaceParagraph(n, source) {
		// A paragraph that is one autolink or one entity has nothing to
		// translate: its bytes replay from source with the gap before the
		// next block, and its ordinal stays consumed (#2429). The same goes
		// for one whose text is whitespace and line breaks alone.
		r.blockCounter--
		return
	}

	// Multi-line paragraphs (e.g. blockquote bodies, indented
	// continuation lines) carry a per-line prefix in source — `> ` for
	// blockquotes, indentation for list-item continuations. Soft-break
	// continuations already have the literal `\n` + prefix baked into
	// the runs by softBreakContinuation; storing the same prefix here
	// too would let the writer prepend it a second time after every
	// "\n", yielding `\n> > ` for blockquotes. Only hand the prefix to
	// the writer when no soft break carries it (i.e. hard breaks, where
	// the run sequence emits a bare "\n" and the writer must reinject
	// the marker). When a paragraph mixes both kinds the runs carry the
	// prefix after every newline, hard or soft, and the property stays
	// unset.
	if prefix := hardBreakLinePrefix(n, source); prefix != "" {
		block.Properties[BlockPropLinePrefix] = prefix
	}

	lineStart, lineEnd := nodeAbsRange(n, source, baseOffset)

	if marker := quoteMarkerBefore(r.source, lineStart); marker != "" {
		if !insideListItem(n) && !strings.Contains(marker, "\t") {
			// The indent before a quote's first marker places the quote
			// inside a list item's content, and nowhere else: at the top
			// level CommonMark 5.1 allows it and it means nothing. Recorded,
			// it put the quote of "* 0", an empty heading and "  >0" over
			// ">0" inside the item once the heading between them, which
			// emits no block, was gone from the rebuild. A tab later in the
			// marker reaches a column the indent sets, so such a marker
			// keeps it: "   >   " and a tab before ">0" is a paragraph, and
			// without the three spaces the tab reached the next stop and
			// ">0" was indented code.
			marker = strings.TrimLeft(marker, " ")
		}
		block.Properties[BlockPropQuoteMarker] = marker
	}

	r.skelEmitGap(lineStart)
	r.skelRef(blockID)
	r.skelAdvance(lineEnd)

	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// whitespaceParagraph reports whether a paragraph's inline content is text
// nodes alone whose bytes are whitespace: a form feed under two hard breaks
// in a blockquote, say. The continuation markers baked into such a block's
// text would be its only content, and no rebuild reads them back as a block.
func whitespaceParagraph(n ast.Node, source []byte) bool {
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if html, ok := child.(*ast.RawHTML); ok {
			// Inline HTML is markup, which the rebuild drops: a quote of a
			// vertical tab over a marked line holding a tag had the marker
			// as its only content once the tag was gone. A tag that carries
			// a translatable attribute value or a CDATA body has text of its
			// own, as "<a href=x><img alt=y></a>" on a line has its alt
			// text, and the paragraph is not whitespace.
			if rawHTMLHasText(rawHTMLSpan(html, source)) {
				return false
			}
			continue
		}
		t, ok := child.(*ast.Text)
		if !ok {
			return false
		}
		if strings.TrimSpace(string(t.Segment.Value(source))) != "" {
			return false
		}
	}
	return true
}

// listMarker counts the item n of a numbered list and returns its number, with
// the character the document writes after it. It is empty for an item with a
// bullet. Only the first number of a list is taken from the document, as in
// every page made from it.
func (r *Reader) listMarker(n *ast.ListItem) string {
	list, ok := n.Parent().(*ast.List)
	if !ok || !list.IsOrdered() {
		return ""
	}
	if r.items == nil {
		r.items = map[*ast.List]int{}
	}
	before := r.items[list]
	r.items[list]++
	return strconv.Itoa(list.Start+before) + string(list.Marker)
}

func (r *Reader) emitListItem(ctx context.Context, ch chan<- model.PartResult, n *ast.ListItem, source []byte, baseOffset int) {
	marker := r.listMarker(n)
	// Check for nested blocks (sublists, code blocks, HTML blocks).
	// When present, the list item carries both leading inline text
	// (a TextBlock or Paragraph) and one or more nested block-level
	// children. We must still extract the leading inline text as its
	// own translatable block — otherwise "- item two\n  - sublist"
	// loses the "item two" translation. Mirrors okapi
	// MarkdownParser.visitListItem, which emits the inline header line
	// before recursing into nested children.
	// A "mixed" list item is one whose body is more than a single
	// inline text run — anything that needs its own block emit (sublist,
	// code block, HTML block, blockquote, table) or a "loose-list"
	// continuation paragraph (paragraph siblings beyond the first). The
	// simple-emit path below handles only one Paragraph/TextBlock and
	// silently drops everything else, so we route every multi-child or
	// non-paragraph case through emitListItemMixed which walks ALL
	// children. Mirrors okapi MarkdownParser.visitListItem
	// (MarkdownParser.java:1062–1083) which calls
	// visitor.visitChildren(listItem) unconditionally — every child node
	// gets visited regardless of type or count.
	hasNestedBlocks := false
	paragraphLikeCount := 0
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		switch child.(type) {
		case *ast.List, *ast.FencedCodeBlock, *ast.CodeBlock, *ast.HTMLBlock, *ast.Blockquote, *ast.Heading, *ast.ThematicBreak,
			*ast.LinkReferenceDefinition:
			hasNestedBlocks = true
		case *ast.Paragraph, *ast.TextBlock:
			paragraphLikeCount++
		default:
			// Tables and other non-inline nodes also need their own
			// block emit; route through the mixed path so walkSingle
			// can dispatch them.
			if child.Kind() == east.KindTable {
				hasNestedBlocks = true
			}
		}
	}
	if paragraphLikeCount > 1 {
		hasNestedBlocks = true
	}

	if hasNestedBlocks {
		r.emitListItemMixed(ctx, ch, n, marker, source, baseOffset)
		return
	}

	// Empty list items (e.g. a bare "5. " on its own line) have no
	// inline children, so blockRange returns (0, 0) — using that as the
	// skeleton position would reset skelCursor to 0 and cause the next
	// emit to re-flush the entire document as skeleton text. There's
	// nothing to translate either, so consume the marker line directly
	// into skeleton text and advance the cursor.
	if n.FirstChild() == nil {
		// The item carries no text, but it still occupies its slot in the list:
		// consume the ordinal so the items after it are addressed by position
		// rather than by how many neighbours happened to be empty.
		r.naming.Skip(kindListItem)
		// Find the marker line: skip any blank lines from the cursor,
		// then take the next line as the empty marker.
		i := r.skelCursor
		for i < len(r.source) && r.source[i] == '\n' {
			i++
		}
		lineEnd := i
		for lineEnd < len(r.source) && r.source[lineEnd] != '\n' {
			lineEnd++
		}
		if i >= len(r.source) || lineEnd <= i {
			return
		}
		// Emit pending blank lines as-is, then the marker line's own bytes,
		// trailing whitespace included: "- " is what the file says (#2496).
		if i > r.skelCursor {
			r.skelText(string(r.source[r.skelCursor:i]))
		}
		r.skelText(string(r.source[i:lineEnd]))
		if lineEnd < len(r.source) && r.source[lineEnd] == '\n' {
			r.skelText("\n")
			lineEnd++
		}
		r.skelAdvance(lineEnd)
		return
	}

	r.blockCounter++
	blockID := fmt.Sprintf("tu%d", r.blockCounter)
	textContent := r.extractListItemText(n, source)
	block := model.NewBlock(blockID, textContent)
	block.Name = r.naming.Name(kindListItem)
	block.Type = "list-item"
	block.SetListMarker(marker)

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if p, ok := child.(*ast.Paragraph); ok {
			r.addInlineRuns(block, p, source)
			if prefix := hardBreakLinePrefix(p, source); prefix != "" {
				block.Properties[BlockPropLinePrefix] = prefix
			}
			break
		}
		if tb, ok := child.(*ast.TextBlock); ok {
			r.addInlineRuns(block, child, source)
			if prefix := hardBreakLinePrefix(tb, source); prefix != "" {
				block.Properties[BlockPropLinePrefix] = prefix
			}
			break
		}
	}
	if markupOnly(block.SourceRuns()) {
		// An item that is one autolink has nothing to translate: its marker
		// line replays from source, and its ordinal stays consumed.
		r.blockCounter--
		return
	}

	// For list items: find the text block range and include the list marker prefix
	lineStart, lineEnd := nodeAbsRange(n, source, baseOffset)
	absStart := lineStart
	// Scan backward to find the list marker
	for absStart > 0 && r.source[absStart-1] != '\n' {
		absStart--
	}

	r.skelEmitGap(absStart)
	// The prefix (e.g. "- " or "1. ") goes as skeleton text
	r.skelText(string(r.source[absStart:lineStart]))
	r.skelRef(blockID)
	r.skelAdvance(lineEnd)

	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// emitListItemMixed handles a list item whose body mixes a leading
// inline text node (TextBlock/Paragraph) with one or more nested
// block-level children (sublist, fenced code, HTML block, …). The
// leading text becomes a list-item block in its own right (so the
// translation lands on the marker line), and remaining children walk
// through walkNode as siblings — that way nested sublists, code
// blocks, etc. emit their own blocks with correct skeleton offsets.
func (r *Reader) emitListItemMixed(ctx context.Context, ch chan<- model.PartResult, n *ast.ListItem, marker string, source []byte, baseOffset int) {
	// Locate the leading inline node, if any. Nested children come
	// after it — we walk them after emitting the header.
	var headerNode ast.Node
	first := n.FirstChild()
	if first != nil {
		switch first.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			headerNode = first
		}
	}

	// Everything nested under the item — a sublist, a code block — is addressed
	// under the item itself, so editing one item's sublist cannot re-address
	// another's. The item's own name is the segment, allocated before the
	// header block is emitted so both agree even when there is no header.
	itemName := r.naming.Name(kindListItem)
	defer r.naming.PushName(itemName)()

	if headerNode != nil {
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		textContent := r.extractInlineText(headerNode, source)
		block := model.NewBlock(blockID, textContent)
		block.Name = itemName
		block.Type = "list-item"
		block.SetListMarker(marker)
		r.addInlineRuns(block, headerNode, source)
		if prefix := hardBreakLinePrefix(headerNode, source); prefix != "" {
			block.Properties[BlockPropLinePrefix] = prefix
		}

		if markupOnly(block.SourceRuns()) {
			// A header that is one autolink has nothing to translate: its
			// marker line replays from source with the next gap.
			r.blockCounter--
		} else {
			// Use the header node's line range so we don't accidentally
			// claim bytes belonging to the trailing nested children. Scan
			// backward to capture the list marker prefix ("- ", "1. ").
			lineStart, lineEnd := nodeAbsRange(headerNode, source, baseOffset)
			absStart := lineStart
			for absStart > 0 && r.source[absStart-1] != '\n' {
				absStart--
			}

			r.skelEmitGap(absStart)
			r.skelText(string(r.source[absStart:lineStart]))
			r.skelRef(blockID)
			r.skelAdvance(lineEnd)

			r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
		}
	}

	// Walk the remaining children. If we emitted a header, skip it on
	// the recursion; otherwise walk all children. We can't reuse
	// walkNode directly (it walks every child), so iterate manually
	// and dispatch via the same switch.
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if child == headerNode {
			continue
		}
		r.walkSingle(ctx, ch, child, source, baseOffset)
	}
}

// walkSingle dispatches a single AST child through the same switch
// walkNode uses. Extracted so emitListItemMixed can iterate the
// children manually while skipping the header node it already emitted.
func (r *Reader) walkSingle(ctx context.Context, ch chan<- model.PartResult, child ast.Node, source []byte, baseOffset int) {
	switch n := child.(type) {
	case *ast.Heading:
		r.emitHeading(ctx, ch, n, source, baseOffset)
	case *ast.Paragraph:
		r.emitParagraph(ctx, ch, n, source, baseOffset)
	case *ast.ListItem:
		r.emitListItem(ctx, ch, n, source, baseOffset)
	case *ast.FencedCodeBlock:
		r.emitFencedCodeBlock(ctx, ch, n, source, baseOffset)
	case *ast.CodeBlock:
		r.emitIndentedCodeBlock(ctx, ch, n, source, baseOffset)
	case *ast.HTMLBlock:
		r.emitHTMLBlock(ctx, ch, n, source, baseOffset)
	case *ast.ThematicBreak:
		r.emitThematicBreak(ctx, ch, n, source, baseOffset)
	case *ast.List:
		pop := r.naming.Push(scopeList)
		r.walkNode(ctx, ch, child, source, baseOffset)
		pop()
	case *ast.Blockquote:
		if r.cfg.TranslateBlockQuotes() {
			pop := r.naming.Push(scopeQuote)
			r.walkNode(ctx, ch, child, source, baseOffset)
			pop()
		} else if r.cfg.ExtractNonTranslatableContent() {
			r.emitBlockquoteAsContent(ctx, ch, child, source, baseOffset)
		} else {
			r.emitBlockquoteAsData(ctx, ch, n, source, baseOffset)
		}
	case *ast.LinkReferenceDefinition:
		r.emitLinkReferenceDefinition(ctx, ch, n, source, baseOffset)
	default:
		if child.Kind() == east.KindTable {
			r.emitTable(ctx, ch, child, source, baseOffset)
		} else {
			r.walkNode(ctx, ch, child, source, baseOffset)
		}
	}
}

func (r *Reader) emitFencedCodeBlock(ctx context.Context, ch chan<- model.PartResult, n *ast.FencedCodeBlock, source []byte, baseOffset int) {
	// A fence with no content lines has no parser range either, and the fence
	// arithmetic below is all relative to that range (#2495). The fence rides
	// the gap that follows.
	if n.Lines().Len() == 0 {
		return
	}
	// The block's content is the source's own lines. Upstream
	// MarkdownParser.java:413-424 (FencedCodeBlock visitor) skips any line
	// matching NEWLINE_ONLY_PATTERN, so okapi's round-tripped fences drop the
	// blank lines inside them; the skeleton refers to this content for the
	// whole fence body, so mirroring that skip lost the spacing of every code
	// sample with a blank line in it (#2509). MarkdownCanonical folds okapi's
	// skip instead, so parity still holds.
	content := fenceContent(n, source)
	lang := ""
	if l := n.Language(source); l != nil {
		lang = string(l)
	}

	// For fenced code blocks, we need the full range including the ``` fences.
	// The Lines() only contain the code content, not the fence lines.
	// We need to find the fence lines in the source.
	lineStart, lineEnd := nodeAbsRange(n, source, baseOffset)

	// Scan backward from the code content to find the opening fence
	fenceStart := lineStart
	for fenceStart > 0 && r.source[fenceStart-1] != '\n' {
		fenceStart--
	}
	// Go one more line back to find the opening fence line itself
	if fenceStart > 0 {
		// fenceStart is at the start of the first code content line,
		// the opening ``` is the line before
		openFenceStart := fenceStart
		if openFenceStart > 0 {
			openFenceStart--
			for openFenceStart > 0 && r.source[openFenceStart-1] != '\n' {
				openFenceStart--
			}
		}
		fenceStart = openFenceStart
	}

	// The line after the content is the closing fence when it spells one
	// inside the same containers as the opener. A fence that is never closed
	// runs to the end of its container, and the line after it belongs to
	// whatever follows: taken for the closer, a paragraph's first line was
	// written twice, once as skeleton and once as its block (#3203).
	closeFenceEnd := lineEnd
	if end, ok := fenceCloserEnd(n, r.source, lineEnd, r.source[fenceStart:lineStart]); ok {
		closeFenceEnd = end
	}

	if r.cfg.TranslateCodeBlocks {
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		block := model.NewBlock(blockID, content)
		block.Name = r.naming.Name(kindCode)
		block.Type = "code-block"
		// Normalized structure layer (WS1) so cross-format export (e.g. DocLang
		// <code> + the recommended Linguist language <label>) carries the role
		// and language, not just the markdown-local skeleton fence.
		block.SetSemanticRole(model.RoleCode, 0)
		if lang != "" {
			block.SetCodeLanguage(lang)
		}

		r.skelEmitGap(fenceStart)
		// Opening fence as skeleton text
		r.skelText(string(r.source[fenceStart:lineStart]))
		r.skelRef(blockID)
		// Closing fence as skeleton text
		r.skelText(string(r.source[lineEnd:closeFenceEnd]))
		r.skelAdvance(closeFenceEnd)

		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
	} else if r.cfg.ExtractNonTranslatableContent() {
		// Surface the code as non-translatable RoleCode content (visible to
		// ingestion, skipped by MT); fences stay skeleton, body rides a ref.
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		block := model.NewBlock(blockID, content)
		block.Name = r.naming.Name(kindCode)
		block.Type = "code-block"
		block.Translatable = false
		block.PreserveWhitespace = true
		block.SetSemanticRole(model.RoleCode, 0)
		if lang != "" {
			block.SetCodeLanguage(lang)
		}

		r.skelEmitGap(fenceStart)
		r.skelText(string(r.source[fenceStart:lineStart]))
		r.skelRef(blockID)
		r.skelText(string(r.source[lineEnd:closeFenceEnd]))
		r.skelAdvance(closeFenceEnd)

		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
	} else {
		r.dataCounter++
		data := &model.Data{
			ID:   fmt.Sprintf("d%d", r.dataCounter),
			Name: "code-block",
			Properties: map[string]string{
				"content": content,
			},
		}
		if lang != "" {
			data.Properties[model.PropCodeLanguage] = lang
		}

		r.skelEmitGap(fenceStart)
		r.skelText(string(r.source[fenceStart:closeFenceEnd]))
		r.skelAdvance(closeFenceEnd)

		r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data})
	}
}

// fenceContent returns a fence's content as the source spells it: the bytes
// from the first content line's start to the last one's end. goldmark's line
// segments leave out the prefix a container strips from each line, a list
// item's indent or a blockquote's marker, and the skeleton refers to this
// content for the whole fence body, so content assembled from the segments
// alone lost the indent of every line after the first (#3203). The first
// line's prefix rides the skeleton with the opening fence. A segment that
// ends the input carries no newline the file does not have (#2498).
func fenceContent(n ast.Node, source []byte) string {
	lines := n.Lines()
	first, last := lines.At(0), lines.At(lines.Len()-1)
	return string(source[first.Start:last.Stop])
}

// fenceCloserEnd reports whether the line at from closes the fence n opened,
// and where that line ends. opener is the opening fence line, container
// prefix included, which spells the fence's character and length.
//
// The closer must sit inside the containers the fence sits in: a blockquote's
// line carries its `>` marker, a list item's line is indented to the item's
// content. Then it is up to three spaces of indent, a run of the fence's
// character at least as long as the opener's (CommonMark 4.5) and nothing but
// whitespace. A line that fails any of this belongs to the construct after
// an unterminated fence, and the fence closes with its content.
func fenceCloserEnd(n ast.Node, source []byte, from int, opener []byte) (int, bool) {
	fenceStart := bytes.IndexAny(opener, "`~")
	if fenceStart < 0 {
		return 0, false
	}
	fenceChar := opener[fenceStart]
	fenceLen := 0
	for fenceStart+fenceLen < len(opener) && opener[fenceStart+fenceLen] == fenceChar {
		fenceLen++
	}

	i, col, ok := skipFenceContainerPrefixes(n, source, from)
	if !ok {
		return 0, false
	}
	// Up to three spaces of indent before the fence, counted from where the
	// innermost container's content begins.
	indent := 0
	for i < len(source) && (source[i] == ' ' || source[i] == '\t') {
		indent += tabStop(source[i], col+indent)
		i++
	}
	if indent >= 4 {
		return 0, false
	}
	run := 0
	for i+run < len(source) && source[i+run] == fenceChar {
		run++
	}
	if run < fenceLen {
		return 0, false
	}
	i += run
	for i < len(source) && source[i] != '\n' {
		if source[i] != ' ' && source[i] != '\t' && source[i] != '\r' {
			return 0, false
		}
		i++
	}
	if i < len(source) {
		i++
	}
	return i, true
}

// skipFenceContainerPrefixes consumes, at the start of the line at from, the
// prefix each container around n asks of its continuation lines, outermost
// first: for a blockquote up to three spaces, the `>` and the space after it;
// for a list item whitespace up to the item's content column, tabs stopping
// every four columns the way goldmark's IndentWidth counts them. It returns
// the offset after the prefixes and the column reached, or ok false when the
// line does not carry them.
func skipFenceContainerPrefixes(n ast.Node, source []byte, from int) (pos, col int, ok bool) {
	var containers []ast.Node
	for p := n.Parent(); p != nil && p.Kind() != ast.KindDocument; p = p.Parent() {
		containers = append(containers, p)
	}
	i := from
	for _, container := range slices.Backward(containers) {
		switch c := container.(type) {
		case *ast.Blockquote:
			indent := 0
			for i < len(source) && source[i] == ' ' && indent < 3 {
				indent++
				col++
				i++
			}
			if i >= len(source) || source[i] != '>' {
				return 0, 0, false
			}
			i++
			col++
			if i < len(source) && source[i] == ' ' {
				i++
				col++
			}
		case *ast.ListItem:
			target := col + c.Offset
			for col < target {
				if i >= len(source) || (source[i] != ' ' && source[i] != '\t') {
					return 0, 0, false
				}
				col += tabStop(source[i], col)
				i++
			}
		}
	}
	return i, col, true
}

// tabStop returns the columns a space or a tab at column col advances: one
// for a space, and for a tab the distance to the next multiple of four.
func tabStop(c byte, col int) int {
	if c == '\t' {
		return 4 - col%4
	}
	return 1
}

func (r *Reader) emitIndentedCodeBlock(ctx context.Context, ch chan<- model.PartResult, n *ast.CodeBlock, source []byte, baseOffset int) {
	content := r.extractRawLines(n, source)

	// For indented code blocks, the Lines() include the indented content.
	// Scan backward to find the real start including indentation.
	lineStart, lineEnd := nodeAbsRange(n, source, baseOffset)
	absStart := lineStart
	for absStart > 0 && r.source[absStart-1] != '\n' {
		absStart--
	}

	if r.cfg.TranslateCodeBlocks {
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		// Use the literal source slice from the first line content
		// (after the 4-space indent already emitted as skeleton) to the
		// last line's end. This preserves per-line indentation on
		// continuation lines (goldmark's Lines().Value() strips the
		// 4-space prefix uniformly, so a "    code\n         deeper"
		// indented block would lose the 5-space relative indent on
		// "deeper"). The source slice carries those bytes verbatim,
		// including any blank lines between content lines.
		blockContent := string(r.source[lineStart:lineEnd])
		// okapi MarkdownFilterWriter re-indents blank lines within an
		// indented code block to the same prefix as content lines. The
		// CommonMark source typically writes blank lines unindented
		// ("...\n\n    next line"), but okapi's text-unit content
		// carries the prefix on every line — including the blanks — so
		// the round-tripped output has a "    \n    next line"
		// rectangle. Mirror that here so the block's text round-trips
		// byte-equal with okapi.
		prefix := string(r.source[absStart:lineStart])
		if prefix != "" && strings.Contains(blockContent, "\n\n") {
			blockContent = strings.ReplaceAll(blockContent, "\n\n", "\n"+prefix+"\n")
		}
		block := model.NewBlock(blockID, blockContent)
		block.Name = r.naming.Name(kindCode)
		block.Type = "code-block"
		block.SetSemanticRole(model.RoleCode, 0) // WS1 role (indented code has no language)

		r.skelEmitGap(absStart)
		r.skelText(prefix)
		r.skelRef(blockID)
		r.skelAdvance(lineEnd)

		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
	} else if r.cfg.ExtractNonTranslatableContent() {
		// Surface as non-translatable RoleCode content; the 4-space indent stays
		// skeleton, the verbatim body rides a ref (byte-exact round-trip).
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		prefix := string(r.source[absStart:lineStart])
		blockContent := string(r.source[lineStart:lineEnd])
		block := model.NewBlock(blockID, blockContent)
		block.Name = r.naming.Name(kindCode)
		block.Type = "code-block"
		block.Translatable = false
		block.PreserveWhitespace = true
		block.SetSemanticRole(model.RoleCode, 0)

		r.skelEmitGap(absStart)
		r.skelText(prefix)
		r.skelRef(blockID)
		r.skelAdvance(lineEnd)

		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
	} else {
		r.dataCounter++
		data := &model.Data{
			ID:   fmt.Sprintf("d%d", r.dataCounter),
			Name: "code-block",
			Properties: map[string]string{
				"content": content,
			},
		}

		r.skelEmitGap(absStart)
		r.skelText(string(r.source[absStart:lineEnd]))
		r.skelAdvance(lineEnd)

		r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data})
	}
}

func (r *Reader) emitHTMLBlock(ctx context.Context, ch chan<- model.PartResult, n *ast.HTMLBlock, source []byte, baseOffset int) {
	content := r.extractRawLines(n, source)
	lineStart, lineEnd := nodeAbsRange(n, source, baseOffset)

	// HTML blocks also have a ClosureLine that may contain the closing tag
	if n.HasClosure() {
		cl := n.ClosureLine
		closureEnd := cl.Stop + baseOffset
		if closureEnd > lineEnd {
			content += string(cl.Value(source))
			lineEnd = closureEnd
		}
	}

	if r.cfg.TranslateHTMLBlocks {
		r.blockCounter++
		blockID := fmt.Sprintf("tu%d", r.blockCounter)
		block := model.NewBlock(blockID, content)
		block.Name = r.naming.Name(kindHTML)
		block.Type = "html-block"

		r.skelEmitGap(lineStart)
		r.skelRef(blockID)
		r.skelAdvance(lineEnd)

		r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
		return
	}

	// Default path: route HTML block through the in-process HTML subfilter
	// (text content + select translatable attributes become Blocks; tags
	// remain skeleton). Mirrors okapi MarkdownFilter.processByHtmlFilter
	// (MarkdownFilter.java line 604) which delegates HTML blocks to
	// HtmlFilter via okf_html@for_markdown.fprm so only inline content is
	// extracted while tag structure passes through verbatim.
	r.skelEmitGap(lineStart)
	// The subfilter emits one block per text run and per translatable
	// attribute; the HTML block they came out of is what scopes them.
	pop := r.naming.Push(scopeHTML)
	r.processHTMLBlockSubfilter(ctx, ch, r.source[lineStart:lineEnd])
	pop()
	r.skelAdvance(lineEnd)
}

// htmlExcludedElements are elements whose content (and any nested
// content) is not translated. Mirrors okf_html@for_markdown.fprm's
// EXCLUDE rule for math, script, style, stylesheet.
var htmlExcludedElements = map[string]bool{
	"math":       true,
	"script":     true,
	"style":      true,
	"stylesheet": true,
}

// htmlTranslatableAttrs maps a tag name to the set of attributes whose
// values should be extracted as translatable Blocks. Mirrors the
// translatableAttributes map in okf_html@for_markdown.fprm. We cover
// only the high-impact attrs (alt, title, value) on the elements that
// appear in upstream markdown fixtures; the full okapi rule set is
// larger but parity-tested fixtures don't exercise it.
var htmlTranslatableAttrs = map[string]map[string]bool{
	"a":      {"title": true},
	"abbr":   {"title": true},
	"area":   {"alt": true, "title": true},
	"applet": {"alt": true, "title": true},
	"img":    {"alt": true, "title": true},
}

// processHTMLBlockSubfilter tokenizes the raw bytes of an HTML block and
// emits one Block per translatable text run + one Block per translatable
// attribute value, preserving tag structure (and the verbatim bytes of
// any non-translatable text such as whitespace, content inside excluded
// elements, or entity references) as skeleton text. Mirrors okapi's
// processByHtmlFilter path which routes HTML block content through an
// HtmlFilter subfilter rather than translating the whole block as one
// opaque text unit.
func (r *Reader) processHTMLBlockSubfilter(ctx context.Context, ch chan<- model.PartResult, content []byte) {
	z := xhtml.NewTokenizer(bytes.NewReader(content))
	z.SetMaxBuf(0)

	extractMath := r.cfg.ExtractNonTranslatableContent()
	excludeDepth := 0 // >0 when inside script/style — text becomes skeleton
	mathDepth := 0    // >0 when accumulating a <math> body as RoleFormula content
	var mathBuf strings.Builder
	// flushMath emits the accumulated <math> body as a non-translatable
	// RoleFormula content block (visible to ingestion, skipped by MT); a
	// whitespace-only body rides the skeleton verbatim so round-trip stays
	// byte-exact.
	flushMath := func() {
		body := mathBuf.String()
		mathBuf.Reset()
		if hasNonWhitespace([]byte(body)) {
			r.emitMathFormulaBlock(ctx, ch, body)
		} else {
			r.skelText(body)
		}
	}
	// consumed counts the bytes the tokenizer has handed back, so the tail it
	// could not tokenize can be recovered at EOF.
	consumed := 0
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			// Unterminated <math> at EOF: flush whatever accumulated so the
			// bytes still round-trip rather than vanishing.
			if mathDepth > 0 {
				flushMath()
			}
			// A tag the input ends inside ("<p" at EOF) tokenizes to nothing,
			// and the caller advances the cursor past the whole HTML block, so
			// those bytes reach neither a block nor the skeleton and the write
			// path drops them (#2497). Whatever the tokenizer left rides the
			// skeleton verbatim.
			if consumed < len(content) {
				r.skelText(string(content[consumed:]))
			}
			return
		}
		raw := z.Raw()
		// Copy raw because subsequent Next() calls invalidate the slice.
		rawBytes := append([]byte(nil), raw...)
		consumed += len(rawBytes)

		// While inside a surfaced <math> element, every token's bytes
		// accumulate into the formula body until the matching close. The
		// opening <math…> and closing </math> tags themselves stay
		// skeleton (delimiters), so only the body rides the content block.
		if mathDepth > 0 {
			if tt == xhtml.StartTagToken || tt == xhtml.EndTagToken {
				tagBytes, _ := z.TagName()
				if strings.EqualFold(string(tagBytes), "math") {
					if tt == xhtml.StartTagToken {
						mathDepth++
						mathBuf.Write(rawBytes)
						continue
					}
					// End </math>.
					mathDepth--
					if mathDepth == 0 {
						flushMath()
						r.skelText(string(rawBytes))
						continue
					}
					mathBuf.Write(rawBytes)
					continue
				}
			}
			mathBuf.Write(rawBytes)
			continue
		}

		switch tt {
		case xhtml.TextToken:
			if excludeDepth > 0 || !hasNonWhitespace(rawBytes) {
				r.skelText(string(rawBytes))
				continue
			}
			r.emitHTMLSubfilterTextBlock(ctx, ch, rawBytes)

		case xhtml.StartTagToken, xhtml.SelfClosingTagToken, xhtml.EndTagToken:
			tagBytes, _ := z.TagName()
			tag := strings.ToLower(string(tagBytes))
			if tt == xhtml.EndTagToken {
				if htmlExcludedElements[tag] && excludeDepth > 0 {
					excludeDepth--
				}
				r.skelText(string(rawBytes))
				continue
			}
			// Open <math>: surface the MathML body as a RoleFormula content
			// block. The tag stays skeleton; the body accumulates until the
			// matching close. When extraction is off, fall through to the
			// generic excluded-element path (body → skeleton).
			if tt == xhtml.StartTagToken && tag == "math" && extractMath {
				r.skelText(string(rawBytes))
				mathDepth = 1
				continue
			}
			// Start or self-closing tag: maybe extract attributes.
			if tt == xhtml.StartTagToken && htmlExcludedElements[tag] {
				excludeDepth++
				r.skelText(string(rawBytes))
				continue
			}
			r.emitHTMLSubfilterTag(ctx, ch, tag, rawBytes)

		case xhtml.CommentToken:
			// `<![CDATA[...]]>` arrives here (html.Tokenizer reports it
			// as a comment token). Mirror okapi's HTML_CDATA_PAT path
			// which extracts the CDATA payload as a translatable text
			// block while keeping the `<![CDATA[` and `]]>` markers as
			// skeleton bytes.
			if open, body, close, ok := splitCDATA(rawBytes); ok && excludeDepth == 0 {
				r.skelText(string(open))
				if hasNonWhitespace(body) {
					r.emitHTMLSubfilterTextBlock(ctx, ch, body)
				} else {
					r.skelText(string(body))
				}
				r.skelText(string(close))
				continue
			}
			r.skelText(string(rawBytes))

		default:
			// Doctype, etc. — pass through verbatim.
			r.skelText(string(rawBytes))
		}
	}
}

// emitHTMLSubfilterTextBlock emits one translatable Block for a text token
// of an HTML block. Each character reference in it (`&#39;`, `&amp;`) is a
// placeholder carrying the source spelling, with the decoded character as
// its equivalent, the way addTextWithEntities spells one in a paragraph: a
// translator sees one "&", and the skeleton path writes the reference back
// as the source spelled it. Okapi's HTML subfilter decodes the reference
// into the text unit instead (AbstractMarkupFilter.handleCharacterEntity,
// with `preserve_character_entities` unset in okf_html@for_markdown.fprm),
// and mirroring that wrote the decoded character in place of the reference
// on an untranslated round trip (#3201). The skeleton stream gets a single
// Ref so the writer substitutes the translation in place.
func (r *Reader) emitHTMLSubfilterTextBlock(ctx context.Context, ch chan<- model.PartResult, text []byte) {
	r.blockCounter++
	blockID := fmt.Sprintf("tu%d", r.blockCounter)
	b := newRunBuilder()
	idCounter := 0
	addTextWithEntities(b, string(text), &idCounter)
	block := model.NewRunsBlock(blockID, b.Runs())
	block.Name = r.naming.Name(kindHTMLText)
	block.Type = "html-text"

	r.skelRef(blockID)
	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// emitMathFormulaBlock emits the verbatim MathML body of an HTML-block
// <math> element as a non-translatable RoleFormula content block: visible
// to ingestion, skipped by MT. The body is a single verbatim run (no
// inline parse, whitespace preserved) and rides the skeleton via a ref so
// the <math>…</math> delimiters round-trip byte-exact.
func (r *Reader) emitMathFormulaBlock(ctx context.Context, ch chan<- model.PartResult, body string) {
	r.blockCounter++
	blockID := fmt.Sprintf("tu%d", r.blockCounter)
	block := model.NewBlock(blockID, body)
	block.Name = r.naming.Name(kindMath)
	block.Type = "math"
	block.Translatable = false
	block.PreserveWhitespace = true
	block.SetSemanticRole(model.RoleFormula, 0)
	r.skelRef(blockID)
	r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
}

// emitHTMLSubfilterTag writes a start/self-closing tag's raw bytes to
// skeleton, splitting around any translatable attribute values to emit
// Block refs in their place. Attribute names that aren't translatable
// for the given tag pass through verbatim.
func (r *Reader) emitHTMLSubfilterTag(ctx context.Context, ch chan<- model.PartResult, tag string, raw []byte) {
	transAttrs := htmlTranslatableAttrs[tag]
	if len(transAttrs) == 0 {
		r.skelText(string(raw))
		return
	}
	// Find each attribute value's position inside `raw` and split around
	// translatable ones. We re-scan the raw tag bytes because the html
	// Tokenizer's TagAttr returns decoded values without offsets.
	cursor := 0
	for _, m := range htmlAttrRE.FindAllSubmatchIndex(raw, -1) {
		// Group 1: attribute name; group 3: double-quoted value;
		// group 4: single-quoted value; group 5: unquoted value.
		nameStart, nameEnd := m[2], m[3]
		name := strings.ToLower(string(raw[nameStart:nameEnd]))
		if !transAttrs[name] {
			continue
		}
		var valStart, valEnd int
		switch {
		case m[6] >= 0:
			valStart, valEnd = m[6], m[7]
		case m[8] >= 0:
			valStart, valEnd = m[8], m[9]
		case m[10] >= 0:
			valStart, valEnd = m[10], m[11]
		default:
			continue
		}
		if valStart <= valEnd && valStart < len(raw) {
			value := raw[valStart:valEnd]
			if !hasNonWhitespace(value) {
				continue
			}
			// Emit raw bytes up to the value start (includes attr name +
			// `=` + opening quote).
			if valStart > cursor {
				r.skelText(string(raw[cursor:valStart]))
			}
			r.blockCounter++
			blockID := fmt.Sprintf("tu%d", r.blockCounter)
			block := model.NewBlock(blockID, string(value))
			block.Name = r.naming.Name(kindHTMLAttr)
			block.Type = "html-attr"
			block.Properties["attr"] = name
			r.skelRef(blockID)
			r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
			cursor = valEnd
		}
	}
	if cursor < len(raw) {
		r.skelText(string(raw[cursor:]))
	}
}

// htmlAttrRE matches a single HTML attribute inside a tag. Group 1 is
// the attribute name; one of groups 4/5/6 holds the value (double,
// single, or unquoted). The pattern intentionally tolerates messy real-
// world attributes including bare names and unquoted values. It does
// NOT match across `>` because the tokenizer always feeds a complete
// tag (including any quoted-string contents).
var htmlAttrRE = regexp.MustCompile(`([a-zA-Z_:][-a-zA-Z0-9_:.]*)(\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)

// hasNonWhitespace reports whether b contains any byte that is not a
// space, tab, CR, or LF. Used to decide whether a TextToken or
// attribute value warrants extraction (pure whitespace stays skeleton).
func hasNonWhitespace(b []byte) bool {
	for _, c := range b {
		switch c {
		case ' ', '\t', '\r', '\n':
		default:
			return true
		}
	}
	return false
}

// splitCDATA recognises a `<![CDATA[...]]>` token and returns its
// opening (`<![CDATA[`), payload, and closing (`]]>`) byte slices.
// Used by the HTML-block subfilter to route only the CDATA payload
// through the translation channel — mirrors okapi MarkdownFilter's
// HTML_CDATA_PAT handling (MarkdownFilter.java line 296).
func splitCDATA(raw []byte) (open, body, close []byte, ok bool) {
	const startMarker = "<![CDATA["
	const endMarker = "]]>"
	if !bytes.HasPrefix(raw, []byte(startMarker)) || !bytes.HasSuffix(raw, []byte(endMarker)) {
		return nil, nil, nil, false
	}
	return raw[:len(startMarker)], raw[len(startMarker) : len(raw)-len(endMarker)], raw[len(raw)-len(endMarker):], true
}

func (r *Reader) emitThematicBreak(ctx context.Context, ch chan<- model.PartResult, n *ast.ThematicBreak, source []byte, baseOffset int) {
	r.dataCounter++
	data := &model.Data{
		ID:   fmt.Sprintf("d%d", r.dataCounter),
		Name: "thematic-break",
	}
	// ThematicBreak has no Lines(). The break text (e.g. "---\n") is in the
	// gap between the previous and next nodes. Since thematic break is Data
	// (non-translatable), we don't need a ref — skelEmitGap from the next
	// node will capture this gap as skeleton text.
	r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data})
}

// emitBlockquoteAsContent surfaces a non-translatable blockquote
// (TranslateBlockQuotes off) as contextual content rather than an opaque
// Data part: it walks the blockquote's children exactly like the
// translatable path — one Block per paragraph/list-item, the `>` marker
// and continuation prefixes preserved in skeleton — but every emitted
// Block is demoted to Translatable:false (visible to ingestion, skipped
// by MT). Gated by the caller on ExtractNonTranslatableContent so the
// flag-off path keeps emitting the byte-identical Data part.
func (r *Reader) emitBlockquoteAsContent(ctx context.Context, ch chan<- model.PartResult, node ast.Node, source []byte, baseOffset int) {
	r.nonTranslatableDepth++
	pop := r.naming.Push(scopeQuote)
	r.walkNode(ctx, ch, node, source, baseOffset)
	pop()
	r.nonTranslatableDepth--
}

func (r *Reader) emitBlockquoteAsData(ctx context.Context, ch chan<- model.PartResult, n *ast.Blockquote, source []byte, baseOffset int) {
	r.dataCounter++
	absStart, absEnd := nodeAbsRange(n, source, baseOffset)
	// Scan backward to include the > prefix
	for absStart > 0 && r.source[absStart-1] != '\n' {
		absStart--
	}
	rawContent := string(r.source[absStart:absEnd])
	data := &model.Data{
		ID:   fmt.Sprintf("d%d", r.dataCounter),
		Name: "blockquote",
		Properties: map[string]string{
			"content": rawContent,
		},
	}
	r.skelEmitGap(absStart)
	r.skelText(rawContent)
	r.skelAdvance(absEnd)
	r.emit(ctx, ch, &model.Part{Type: model.PartData, Resource: data})
}

func (r *Reader) emitTable(ctx context.Context, ch chan<- model.PartResult, node ast.Node, source []byte, baseOffset int) {
	// Every byte of the table that is not a cell's content replays from
	// source: the pipes and the padding around each cell, the delimiter row,
	// the blockquote marker or list indent in front of a row, an empty cell,
	// a cell beyond the delimiter row's column count (which the parser
	// discards), and the whitespace after a row's last pipe. The skeleton
	// path is the byte-exact path, and a table used to come back with its
	// padding collapsed to one space, its container marker dropped and a
	// header-only table's delimiter row doubled (#1661).

	// Wrap the cells in the canonical table / table-row group shape (matching
	// the docling/asciidoc/csv readers and core/projection). The group parts
	// carry no skeleton bytes — md→md round-trip stays byte-exact via skeleton
	// replay, which ignores them — but they give cross-format writers (HTML,
	// AsciiDoc) and the preview the row topology they need to rebuild a grid
	// instead of collapsing cells to standalone paragraphs (preview-fidelity #2).
	r.groupCounter++
	tableID := fmt.Sprintf("g%d", r.groupCounter)
	// Every row has as many cells as the delimiter row: the parser fills up a
	// short one and drops what is too many.
	columns := 0
	if head := node.FirstChild(); head != nil {
		columns = head.ChildCount()
	}
	grid := model.NewGrid(columns)
	r.emit(ctx, ch, &model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{
		ID: tableID, Name: "table", Type: "table", Properties: grid.Properties(),
	}})

	// A cell is addressed by its table, its row and its column — the grid IS
	// the structure — so an edit to one row cannot re-address another's cells.
	defer r.naming.Push(scopeTable)()

	// The header row's line end, when the header emitted a cell: the cursor
	// moves past the delimiter row that follows it even when no body row
	// emitted anything, so a header-only table keeps its delimiter row.
	headerLineEnd := -1
	rowNum := 0
	for row := node.FirstChild(); row != nil; row = row.NextSibling() {
		if row.Kind() != east.KindTableHeader && row.Kind() != east.KindTableRow {
			continue
		}
		rowNum++
		isHeaderRow := row.Kind() == east.KindTableHeader

		r.groupCounter++
		rowID := fmt.Sprintf("g%d", r.groupCounter)
		rowGroup := &model.GroupStart{ID: rowID, Name: "table-row", Type: "table-row"}
		if isHeaderRow {
			// Carry header-ness on the row group, not only on the header cells'
			// RoleTableHeader. An all-empty header row emits no cell blocks
			// (empty cells are skipped below), so without this the writer loses
			// the header flag, synthesises a fresh blank header, and demotes the
			// original empty header to a body row — one extra "| |" row per
			// round-trip (#1651). projection.AssembleTable already reads this
			// property.
			rowGroup.Properties = map[string]string{"header": "true"}
		}
		r.emit(ctx, ch, &model.Part{Type: model.PartGroupStart, Resource: rowGroup})

		popRow := r.naming.Push(scopeRow)
		colNum := 0
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			if cell.Kind() != east.KindTableCell {
				continue
			}
			colNum++
			cellText := r.extractInlineText(cell, source)
			start, stop, hasBytes := r.tableCellSpan(cell, baseOffset)
			if !hasBytes || strings.TrimSpace(cellText) == "" {
				// An empty cell, or one whose only content is markup (an HTML
				// comment): its bytes replay with the gap before the next cell.
				// It still holds its column, so it consumes the column's
				// ordinal.
				r.naming.Skip(kindCell)
				continue
			}
			r.blockCounter++
			blockID := fmt.Sprintf("tu%d", r.blockCounter)
			block := model.NewBlock(blockID, cellText)
			block.Name = r.naming.Name(kindCell)
			block.Type = "table-cell"
			// WS1 role so cross-format writers emit <th>/<td> (or AsciiDoc
			// header rows) correctly; header cells live in the GFM header row.
			if isHeaderRow {
				block.SetSemanticRole(model.RoleTableHeader, 0)
				block.SetTableHeaderKind(model.TableHeaderColumn)
			} else {
				block.SetSemanticRole(model.RoleTableCell, 0)
			}
			grid.Place(block, rowNum, colNum)
			r.addInlineRuns(block, cell, source)
			block.MarkAppearance(model.AppearanceAnnotation{Align: cellAlign(cell, block.SourceText())}, nil)
			r.skelEmitGap(start)
			r.skelRef(blockID)
			r.skelAdvance(stop)
			if isHeaderRow {
				headerLineEnd = lineEndAfter(r.source, stop)
			}
			r.emit(ctx, ch, &model.Part{Type: model.PartBlock, Resource: block})
		}
		popRow()

		r.emit(ctx, ch, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: rowID}})
	}

	// Move past the closing pipe, the trailing whitespace and the newline of
	// the last row that emitted a cell, and past the delimiter row when the
	// header was the only such row, so the next block's gap starts on a line
	// of its own.
	end := lineEndAfter(r.source, r.skelCursor)
	if headerLineEnd >= 0 {
		if delimiterEnd := lineEndAfter(r.source, headerLineEnd); delimiterEnd > end {
			end = delimiterEnd
		}
	}
	r.skelEmitGap(end)

	r.emit(ctx, ch, &model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: tableID}})
}

// cellAlign is the alignment the delimiter row gives the column of a cell, for
// the text of the cell.
func cellAlign(cell ast.Node, text string) model.Align {
	c, ok := cell.(*east.TableCell)
	if !ok {
		return ""
	}
	switch c.Alignment {
	case east.AlignCenter:
		return model.AlignCenter
	case east.AlignLeft, east.AlignRight:
		return model.AlignAt(c.Alignment == east.AlignRight, text)
	case east.AlignNone:
	}
	return ""
}

// tableCellSpan returns the absolute byte range of a cell's content, without
// the padding around it, as the table parser recorded it. ok is false for a
// cell the parser synthesised to fill a short row, which has no bytes of its
// own, and for a range that does not fit the document.
func (r *Reader) tableCellSpan(cell ast.Node, baseOffset int) (start, stop int, ok bool) {
	lines := cell.Lines()
	if lines.Len() == 0 {
		return 0, 0, false
	}
	start = lines.At(0).Start + baseOffset
	stop = lines.At(lines.Len()-1).Stop + baseOffset
	if start < 0 || start > stop || stop > len(r.source) {
		return 0, 0, false
	}
	return start, stop, true
}

// lineEndAfter returns the index just past the newline that ends the line
// containing pos, or len(source) when that line is the last one.
func lineEndAfter(source []byte, pos int) int {
	if pos >= len(source) {
		return len(source)
	}
	if i := bytes.IndexByte(source[pos:], '\n'); i >= 0 {
		return pos + i + 1
	}
	return len(source)
}

// --- Skeleton store helpers ---

func (r *Reader) skelText(s string) {
	if r.skeletonStore != nil {
		r.skelBuf.WriteString(s)
	}
}

func (r *Reader) skelRef(id string) {
	if r.skeletonStore != nil {
		if r.skelBuf.Len() > 0 {
			r.skeletonStore.WriteText(r.skelBuf.Bytes())
			r.skelBuf.Reset()
		}
		r.skeletonStore.WriteRef(id)
	}
}

func (r *Reader) skelFlush() {
	if r.skeletonStore != nil && r.skelBuf.Len() > 0 {
		r.skeletonStore.WriteText(r.skelBuf.Bytes())
		r.skelBuf.Reset()
	}
}

// --- Inline text extraction ---

func (r *Reader) extractInlineText(node ast.Node, source []byte) string {
	var buf strings.Builder
	r.collectInlineText(&buf, node, source)
	return buf.String()
}

// nextIsHardBreak reports whether n's next sibling is a hard line break. For a
// line ending in more than two spaces goldmark splits the marker off into a
// trailing empty *ast.Text carrying HardLineBreak, leaving the excess spaces on
// n; the callers trim them so the captured text does not depend on the source's
// exact space count (#1652).
func nextIsHardBreak(n ast.Node) bool {
	if t, ok := n.NextSibling().(*ast.Text); ok {
		return t.HardLineBreak()
	}
	return false
}

// addHardBreakRuns appends the runs for a hard line break: a placeholder
// holding the bytes that spell it (the two or more spaces, or the backslash,
// before the newline) and then the newline itself as text.
//
// The spelling is markup, so it rides a placeholder. The block's text keeps
// the bare "\n" it always carried, which leaves its content key and every
// content-memory match on it unchanged, while the skeleton path puts the
// exact source bytes back (#1661). The placeholder's equivalent is empty
// because the newline that follows it is the break's text: the rebuild path
// renders equivalents, so it still emits a soft break, and re-reading its
// output is a fixed point however many spaces the source used (#1652).
//
// The newline is written the way a soft break's is. It stays bare when the
// block carries BlockPropLinePrefix (every break in the paragraph is a hard
// one and the writer restores the continuation prefix after each newline),
// and takes the continuation prefix with it otherwise, so a blockquote or
// list item that mixes hard and soft breaks keeps its marker on every line.
// The prefix stops where the next text node begins, as a soft break's does:
// on a continuation line the parser kept whole, the ">" after the indent is
// the text's own.
func (r *Reader) addHardBreakRuns(b *runBuilder, n *ast.Text, source []byte, idCounter *int) {
	spelling, nl, ok := hardBreakSpelling(source, n.Segment.Stop)
	if !ok {
		b.AddText("\n")
		return
	}
	if spelling != "" {
		*idCounter++
		info := r.vocab.LookupOrFallback("struct:break")
		b.AddPh(strconv.Itoa(*idCounter), "struct:break", "md:hard-break", spelling,
			info.Display.Placeholder, "", info.Constraints.Deletable, info.Constraints.Cloneable,
			info.Constraints.Reorderable)
	}
	if b.inlineBreakPrefix {
		b.AddText(softBreakContinuationBounded(source, nl, nextTextStart(n)))
		return
	}
	b.AddText("\n")
}

// hardBreakSpelling returns the bytes that spell the hard line break whose
// newline is the first one at or after pos, and the index of that newline.
// The parser leaves the spelling in the gap between the text it hands back
// and the newline: a run of spaces (some of which may sit on the preceding
// text node, which the caller trims), one backslash, and a carriage return
// when the line ends in CRLF. ok is false when no newline follows.
//
// The backslash form (CommonMark 6.7) begins AT the backslash. Walking on past
// it over the whitespace run in front took the line's own leading space into
// the spelling, and the skeleton wrote that space twice: once as the
// indentation it replays for the line, once inside the placeholder the break
// rides. " \\\n0" came back as "  \\\n0" (#2529).
//
// The whitespace form takes every space, tab and bare carriage return the
// parser trimmed off the text node. goldmark ends a line on "\n" alone, so a
// "\r" before the two spaces is whitespace inside the line: it left the text
// with the spaces, and a walk that stopped at it left it in neither the text
// nor the placeholder. "One line\r  \n" came back one byte short (#3196).
func hardBreakSpelling(source []byte, pos int) (spelling string, nl int, ok bool) {
	if pos < 0 || pos > len(source) {
		return "", 0, false
	}
	i := bytes.IndexByte(source[pos:], '\n')
	if i < 0 {
		return "", 0, false
	}
	nl = pos + i
	start := nl
	if start > 0 && source[start-1] == '\r' {
		start--
	}
	if start > 0 && source[start-1] == '\\' {
		return string(source[start-1 : nl]), nl, true
	}
	for start > 0 && (source[start-1] == ' ' || source[start-1] == '\t' || source[start-1] == '\r') {
		start--
	}
	return string(source[start:nl]), nl, true
}

// hardBreakSpelledByWhitespace reports whether a hard break is spelled by the
// trailing whitespace of its line rather than by a backslash. Only then does
// the text node before it carry spaces that belong to the break rather than to
// the content.
func hardBreakSpelledByWhitespace(spelling string) bool {
	return spelling != "" && !strings.Contains(spelling, "\\")
}

// endsInTheHardBreak reports whether a text node ending at pos reaches the hard
// break's own spelling: the trailing whitespace or backslash before the line
// ending.
//
// goldmark splits a line into several text nodes and flags the LAST of them as
// the break, so the flag alone does not say which node the trailing spaces
// belong to. Trimming a node that merely precedes the break took the spaces
// between two words with it, and "a   b  \nc" reached the translator as
// "a b" (#2515).
func endsInTheHardBreak(source []byte, pos int) bool {
	spelling, nl, ok := hardBreakSpelling(source, pos)
	if !ok || !hardBreakSpelledByWhitespace(spelling) {
		return false
	}
	return pos >= nl-len(spelling) && pos <= nl
}

func (r *Reader) collectInlineText(buf *strings.Builder, node ast.Node, source []byte) {
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		switch n := child.(type) {
		case *ast.Text:
			val := n.Segment.Value(source)
			if (n.HardLineBreak() || nextIsHardBreak(n)) && endsInTheHardBreak(source, n.Segment.Stop) {
				// A hard break is captured as "\n"; trim the trailing spaces
				// that spell it so the text is the same whatever the source
				// used — goldmark leaves "0  \n" for five spaces but "0\n" for
				// two, which otherwise makes the round-trip converge only after
				// a second pass (#1652). The spaces may sit on this node or on
				// the following empty hard-break node. A bare carriage return
				// before them is the break's too (#3196).
				val = bytes.TrimRight(val, " \t\r")
			}
			buf.Write(val)
			if n.SoftLineBreak() {
				buf.WriteString(softBreakContinuationBounded(source, n.Segment.Stop, nextTextStart(n)))
			}
			if n.HardLineBreak() {
				buf.WriteByte('\n')
			}
		case *ast.String:
			buf.Write(n.Value)
		case *ast.CodeSpan:
			for gc := n.FirstChild(); gc != nil; gc = gc.NextSibling() {
				if t, ok := gc.(*ast.Text); ok {
					buf.Write(t.Segment.Value(source))
				}
			}
		case *ast.Image:
			// With the alt text not offered for translation it is not part of
			// the block's text either; it rides the image's opening code and
			// its alt attribute instead (#2447).
			if r.cfg.TranslateImageAlt() {
				r.collectInlineText(buf, child, source)
			}
		case *ast.AutoLink:
			// A bracketed autolink is a placeholder in the runs and contributes
			// no text; a bare one is text, spelled as the source spells it.
			if _, bracketed, ok := autoLinkSourceSpelling(n, source); !ok || !bracketed {
				buf.Write(n.Label(source))
			}
		case *east.TaskCheckBox:
			buf.WriteString(taskCheckBoxRaw(n, source))
		case *ast.Link:
			if n.Reference != nil {
				if text, ok := r.fragmentReferenceText(n, n.Reference, 1, source); ok {
					buf.WriteString(text)
					continue
				}
			}
			r.collectInlineText(buf, child, source)
		default:
			r.collectInlineText(buf, child, source)
		}
	}
}

// taskCheckBoxRaw returns a task-list checkbox exactly as the source spells it.
//
// east.TaskCheckBox carries only IsChecked and no segment, so rendering from
// the bool would normalize `[X]` to `[x]` and lose the span's byte-exactness —
// which costs the whole file its translation, the very failure this fixes. The
// bytes are read instead from between the parent block's first line and the
// text that follows: goldmark starts that line at the checkbox, having already
// consumed the list marker.
func taskCheckBoxRaw(n *east.TaskCheckBox, source []byte) string {
	rendered := "[ ] "
	if n.IsChecked {
		rendered = "[x] "
	}
	parent := n.Parent()
	if parent == nil || parent.Lines().Len() == 0 {
		return rendered
	}
	start := parent.Lines().At(0).Start
	// An item with nothing after its checkbox has no text sibling to bound the
	// spelling, and the canonical form carries a trailing space the source does
	// not have ("- [ ]" came back as "- [ ] ").
	end := -1
	switch next := n.NextSibling(); {
	case next == nil:
		// Nothing follows the checkbox, so its spelling ends with it. The
		// whitespace after it belongs to the line, and to the hard break when
		// there are two spaces of it ("- [ ]" came back as "- [ ] "). A form
		// feed is the exception: the parser keeps it inside the line and
		// gives it to no text node.
		end = start + 3
		for end < len(source) && source[end] == '\f' {
			end++
		}
	default:
		if t, ok := next.(*ast.Text); ok {
			end = t.Segment.Start
			break
		}
		// A sibling that records no segment of its own — a code span, a link —
		// still follows the space the checkbox carries.
		if e, ok := taskCheckBoxEnd(n, source); ok {
			end = e
		}
	}
	if end <= start || end > len(source) {
		return rendered
	}
	raw := string(source[start:end])
	if !isTaskCheckBoxSpelling(raw) {
		return rendered
	}
	return raw
}

// isTaskCheckBoxSpelling reports whether raw is a checkbox followed by nothing
// but the whitespace of its line and, when the text after it begins on the
// next line, that line ending and the continuation prefix the parser stripped.
// It is the guard that keeps a surprising parse from splicing arbitrary source
// into a block.
func isTaskCheckBoxSpelling(raw string) bool {
	if len(raw) < 3 || raw[0] != '[' || raw[2] != ']' {
		return false
	}
	switch raw[1] {
	case ' ', 'x', 'X':
	default:
		return false
	}
	rest := strings.TrimLeft(raw[3:], " \t\f")
	if rest == "" {
		return true
	}
	return rest[0] == '\n' && isLinePrefixGap([]byte(rest))
}

func (r *Reader) extractListItemText(item *ast.ListItem, source []byte) string {
	var buf strings.Builder
	for child := item.FirstChild(); child != nil; child = child.NextSibling() {
		switch n := child.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			r.collectInlineText(&buf, child, source)
		case *ast.Text:
			buf.Write(n.Segment.Value(source))
		default:
			r.collectInlineText(&buf, child, source)
		}
	}
	return buf.String()
}

func (r *Reader) extractRawLines(node ast.Node, source []byte) string {
	var buf strings.Builder
	lines := node.Lines()
	for i := range lines.Len() {
		line := lines.At(i)
		buf.Write(rawLineValue(line, source))
	}
	return buf.String()
}

// rawLineValue returns a line's source bytes. goldmark's Segment.Value appends
// a newline to the last line of a block that runs to the end of the input
// (ForceNewline), which is a byte the file does not have: a fenced code block
// with no closing fence came back one newline longer than the source (#2498).
func rawLineValue(line text.Segment, source []byte) []byte {
	v := line.Value(source)
	atEOF := line.Stop >= len(source)
	sourceEndsWithNewline := len(source) > 0 && source[len(source)-1] == '\n'
	if atEOF && !sourceEndsWithNewline && len(v) > 0 && v[len(v)-1] == '\n' {
		return v[:len(v)-1]
	}
	return v
}

// --- Inline run building ---

func (r *Reader) addInlineRuns(block *model.Block, node ast.Node, source []byte) {
	b := newRunBuilder()
	b.inlineBreakPrefix = hardBreakLinePrefix(node, source) == ""
	idCounter := 0
	r.buildCodedRuns(b, node, source, &idCounter)
	if b.HasInlineCodes() {
		block.SetSourceRuns(b.Runs())
	}
}

func (r *Reader) buildCodedRuns(b *runBuilder, node ast.Node, source []byte, idCounter *int) {
	// excludeStack tracks open RawHTML tags whose content is non-
	// translatable (math, script, style — see htmlExcludedElements).
	// While the stack is non-empty, every sibling node — Text, RawHTML,
	// even nested elements — is folded into one accumulating opaque
	// PlaceholderRun so the original bytes round-trip verbatim through
	// pseudo-translation. Mirrors okapi's HTML-subfilter EXCLUDE
	// handling for inline RawHTML segments inside Markdown paragraphs.
	var excludeStack []string
	var excludeBuf strings.Builder
	var excludeIsMath bool
	// dntDepth counts open elements whose text the W3C table classifies
	// non-translatable: <code>, <kbd>, <samp>, <var>. Kept apart from
	// excludeStack, which mirrors okapi's EXCLUDE rule and folds content into
	// an opaque placeholder. That would hide the text from content memory and
	// the term checks; these keep their text in the block and mark it, the way
	// a backtick span does.
	dntDepth := 0
	flushExclude := func() {
		if excludeBuf.Len() == 0 {
			return
		}
		*idCounter++
		id := strconv.Itoa(*idCounter)
		data := excludeBuf.String()
		// Inline <math> (MathML) is tagged distinctly from generic excluded
		// inline HTML (script/style) so editors and markdown preview can
		// recognize and render the formula. The full markup rides in the
		// placeholder's Data either way (and round-trips verbatim).
		sem, sub := "fmt:html", "md:html-inline"
		if excludeIsMath {
			sem, sub = "fmt:math", "md:math-inline"
		}
		b.AddPcOpen(id, sem, sub, data, "", "", false, false, false)
		b.AddPcClose(id, sem, sub, "", "")
		excludeBuf.Reset()
		excludeIsMath = false
	}

	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		// While inside an excluded RawHTML element, accumulate every
		// child's source bytes into the opaque placeholder.
		if len(excludeStack) > 0 {
			r.appendNodeRawBytes(&excludeBuf, child, source)
			if rh, ok := child.(*ast.RawHTML); ok {
				switch rawHTMLTagKind(rh, source) {
				case rawHTMLOpenExcluded:
					excludeStack = append(excludeStack, "")
				case rawHTMLClose:
					excludeStack = excludeStack[:len(excludeStack)-1]
					if len(excludeStack) == 0 {
						flushExclude()
					}
				}
			}
			continue
		}
		switch n := child.(type) {
		case *ast.Text:
			seg := n.Segment.Value(source)
			if (n.HardLineBreak() || nextIsHardBreak(n)) && endsInTheHardBreak(source, n.Segment.Stop) {
				// See collectInlineText: trim the trailing spaces that spell a
				// hard break so the captured runs are stable across a round-trip
				// regardless of how many spaces the source used (#1652).
				seg = bytes.TrimRight(seg, " \t\r")
			}
			if dntDepth > 0 {
				b.AddDNTText(string(seg))
			} else {
				addTextWithEntities(b, string(seg), idCounter)
			}
			if n.SoftLineBreak() {
				b.AddText(softBreakContinuationBounded(source, n.Segment.Stop, nextTextStart(n)))
			}
			if n.HardLineBreak() {
				r.addHardBreakRuns(b, n, source, idCounter)
			}
		case *ast.String:
			addTextWithEntities(b, string(n.Value), idCounter)

		case *ast.Emphasis:
			r.buildEmphasisRuns(b, n, source, idCounter)

		case *ast.CodeSpan:
			r.buildCodeSpanRuns(b, n, source, idCounter)

		case *east.TaskCheckBox:
			// `- [ ] item`. The checkbox is list structure, not prose, so it is
			// kept verbatim and marked do-not-translate. Dropped instead, the
			// span stops rebuilding byte-for-byte and the whole file falls back
			// to source — eight of these cost a 6.4KB page its translation.
			b.AddDNTText(taskCheckBoxRaw(n, source))

		case *ast.Link:
			r.buildLinkRuns(b, n, source, idCounter)

		case *ast.Image:
			r.buildImageRuns(b, n, source, idCounter)

		case *ast.AutoLink:
			r.buildAutoLinkRuns(b, n, source, idCounter)

		case *ast.RawHTML:
			if rawHTMLTagKind(n, source) == rawHTMLOpenExcluded {
				// Outermost excluded open (the stack is empty here) sets the
				// region kind so flushExclude can tag inline <math> distinctly.
				excludeIsMath = rawHTMLTagName(n, source) == "math"
				r.appendNodeRawBytes(&excludeBuf, n, source)
				excludeStack = append(excludeStack, "")
				continue
			}
			dntDepth += rawHTMLDNTDelta(n, source, dntDepth)
			r.buildRawHTMLRuns(b, n, source, idCounter)

		default:
			if child.Kind() == east.KindStrikethrough {
				r.buildStrikethroughRuns(b, child, source, idCounter)
			} else {
				r.buildCodedRuns(b, child, source, idCounter)
			}
		}
	}
	flushExclude()
}

type rawHTMLKind int

const (
	rawHTMLOther rawHTMLKind = iota
	rawHTMLOpenExcluded
	rawHTMLClose
)

// rawHTMLTagKind classifies a goldmark RawHTML inline node so the
// paragraph builder can detect openings and closings of excluded
// elements (math, script, style). Self-closing tags and non-tag
// fragments (comments, processing instructions) report rawHTMLOther.
func rawHTMLTagKind(n *ast.RawHTML, source []byte) rawHTMLKind {
	var raw bytes.Buffer
	for i := range n.Segments.Len() {
		seg := n.Segments.At(i)
		raw.Write(seg.Value(source))
	}
	s := raw.Bytes()
	if len(s) < 2 || s[0] != '<' {
		return rawHTMLOther
	}
	closing := false
	idx := 1
	if s[1] == '/' {
		closing = true
		idx = 2
	}
	end := idx
	for end < len(s) {
		c := s[end]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == ':' {
			end++
			continue
		}
		break
	}
	tag := strings.ToLower(string(s[idx:end]))
	if tag == "" {
		return rawHTMLOther
	}
	if closing {
		if htmlExcludedElements[tag] {
			return rawHTMLClose
		}
		return rawHTMLOther
	}
	// Self-closing tags don't open a region.
	if bytes.HasSuffix(bytes.TrimSpace(s), []byte("/>")) {
		return rawHTMLOther
	}
	if htmlExcludedElements[tag] {
		return rawHTMLOpenExcluded
	}
	return rawHTMLOther
}

// rawHTMLDNTDelta reports how an inline HTML tag changes the do-not-translate
// depth: +1 opening an element whose text the W3C table classifies
// non-translatable, -1 closing one, 0 otherwise.
//
// It does not reuse rawHTMLTagKind, which answers a narrower question: that one
// reports a close only for the okapi EXCLUDE set, so </code> comes back as
// "other" and would raise the depth a second time.
func rawHTMLDNTDelta(n *ast.RawHTML, source []byte, depth int) int {
	var raw bytes.Buffer
	for i := range n.Segments.Len() {
		seg := n.Segments.At(i)
		raw.Write(seg.Value(source))
	}
	s := raw.Bytes()
	if len(s) < 2 || s[0] != '<' {
		return 0
	}
	closing := s[1] == '/'
	if translatability.Classify(rawHTMLTagName(n, source)) != translatability.No {
		return 0
	}
	if closing {
		if depth > 0 {
			return -1
		}
		return 0
	}
	// A self-closing tag opens nothing.
	if bytes.HasSuffix(bytes.TrimSpace(s), []byte("/>")) {
		return 0
	}
	return 1
}

// rawHTMLTagName returns the lowercased element name of a RawHTML open/close
// tag (e.g. "math"), or "" when the fragment is not a simple tag. Used to tag
// inline <math> placeholders distinctly from script/style.
func rawHTMLTagName(n *ast.RawHTML, source []byte) string {
	var raw bytes.Buffer
	for i := range n.Segments.Len() {
		seg := n.Segments.At(i)
		raw.Write(seg.Value(source))
	}
	s := raw.Bytes()
	if len(s) < 2 || s[0] != '<' {
		return ""
	}
	idx := 1
	if s[1] == '/' {
		idx = 2
	}
	end := idx
	for end < len(s) {
		c := s[end]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == ':' {
			end++
			continue
		}
		break
	}
	return strings.ToLower(string(s[idx:end]))
}

// appendNodeRawBytes writes a node's source bytes to dst. Text and RawHTML
// carry segment ranges; any other inline node is located through the offset
// resolver, and a block node falls back to its Lines() span.
//
// The split by node type is the whole point. goldmark's BaseInline.Lines()
// panics by design, so calling it on the emphasis in `a <script>*b*</script> c`
// crashed the reader's goroutine, and with it the process (#2444).
func (r *Reader) appendNodeRawBytes(dst *strings.Builder, n ast.Node, source []byte) {
	switch v := n.(type) {
	case *ast.Text:
		dst.Write(v.Segment.Value(source))
		if v.SoftLineBreak() {
			dst.WriteString(softBreakContinuationBounded(source, v.Segment.Stop, nextTextStart(v)))
		}
		if v.HardLineBreak() {
			dst.WriteByte('\n')
		}
	case *ast.String:
		dst.Write(v.Value)
	case *ast.RawHTML:
		dst.WriteString(rawHTMLSpan(v, source))
	default:
		if n.Type() == ast.TypeInline {
			r.appendInlineRawBytes(dst, n, source)
			return
		}
		lines := n.Lines()
		for i := range lines.Len() {
			seg := lines.At(i)
			dst.Write(seg.Value(source))
		}
	}
}

// appendInlineRawBytes writes the source span of an inline node that records no
// segments of its own: an emphasis, a link, a code span, an autolink between an
// excluded element's open and close tag. The span comes from the offset
// resolver, which locates a node from its neighbours; when the node cannot be
// located, its children still contribute their own bytes, so the markup around
// them is what is lost rather than the text inside.
func (r *Reader) appendInlineRawBytes(dst *strings.Builder, n ast.Node, source []byte) {
	start, okStart := inlineNodeStart(n, source)
	end, okEnd := inlineNodeEnd(n, source)
	if okStart && okEnd && start >= 0 && start <= end && end <= len(source) {
		dst.Write(source[start:end])
		return
	}
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		r.appendNodeRawBytes(dst, child, source)
	}
}

func (r *Reader) buildEmphasisRuns(b *runBuilder, n *ast.Emphasis, source []byte, idCounter *int) {
	delim := emphasisDelimiter(n, source)
	var semType, subType, data string
	if n.Level == 2 {
		semType = "fmt:bold"
		subType = "md:strong"
		data = strings.Repeat(string(delim), 2)
	} else {
		semType = "fmt:italic"
		subType = "md:emphasis"
		data = string(delim)
	}
	*idCounter++
	id := strconv.Itoa(*idCounter)
	info := r.vocab.LookupOrFallback(semType)
	b.AddPcOpen(id, semType, subType, data, info.Display.Open, info.Equiv,
		info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
	r.buildCodedRuns(b, n, source, idCounter)
	b.AddPcClose(id, semType, subType, data, info.Equiv)
}

// emphasisDelimiter returns the byte ('*' or '_') used as the emphasis marker
// in the source. goldmark's ast.Emphasis carries the delimiter level (1 or 2)
// and not which character spelled it, so the byte comes from the source at the
// offset the resolver places the node at.
//
// The resolver answers for an emphasis whose first child is not a text node,
// which reading back from the child's own segment could not: `_[a](b)_` came
// back as `*[a](b)*`, and `_*a*_` as `**a**`, which re-reads as strong and
// changes the block (#2446). Defaults to '*' when the node cannot be located
// (a programmatically-built one, above all).
func emphasisDelimiter(n *ast.Emphasis, source []byte) byte {
	// The opener sits immediately before the content, so a Text first child
	// pins it exactly. Two emphasis nodes that touch resolve to the same start
	// through their neighbours, and the second inherited the first's spelling
	// ("_0__*0*" came back as "_0___0_", #2499).
	if t, ok := n.FirstChild().(*ast.Text); ok {
		start := t.Segment.Start - n.Level
		if start >= 0 && start < len(source) {
			c := source[start]
			if c == '*' || c == '_' {
				return c
			}
		}
	}
	// A node whose first child carries no segment of its own — an emphasis
	// around a link, an image or another emphasis — is placed through its
	// neighbours instead (#2446).
	if start, ok := inlineNodeStart(n, source); ok && start >= 0 && start < len(source) {
		if c := source[start]; c == '*' || c == '_' {
			return c
		}
	}
	return '*'
}

func (r *Reader) buildCodeSpanRuns(b *runBuilder, n *ast.CodeSpan, source []byte, idCounter *int) {
	*idCounter++
	id := strconv.Itoa(*idCounter)
	info := r.vocab.LookupOrFallback("fmt:code")
	// CommonMark §6.1: a code span's opening and closing fences are a
	// run of backticks; the length must avoid any backtick run in the
	// content. The fence is also followed by an optional padding space
	// when the content begins/ends with a backtick. Reconstruct the
	// exact fence + padding from source so `` ` `` (literal backtick
	// surrounded by 2-backtick fences with single padding space)
	// round-trips intact instead of collapsing to ``` (3 backticks).
	openMarker, closeMarker := codeSpanFences(n, source)
	b.AddPcOpen(id, "fmt:code", "md:code", openMarker, info.Display.Open, info.Equiv,
		info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
	// Join the child segments AND the source that sits between them. A code
	// span may wrap across a line, and the continuation prefix the parser
	// strips — "> " in a blockquote, the indent in a list item — lives in that
	// gap. Dropping it fails the span's byte-exact rebuild, which costs the
	// whole surrounding region its translatable blocks.
	//
	// The gap, rather than one verbatim slice of the whole span: inside a table
	// cell the parser hands back segments with `\|` already unescaped, and
	// re-reading those bytes from source would put the backslash back for the
	// writer to escape a second time.
	prevStop := -1
	for gc := n.FirstChild(); gc != nil; gc = gc.NextSibling() {
		t, isText := gc.(*ast.Text)
		if !isText {
			continue
		}
		if prevStop >= 0 && t.Segment.Start > prevStop && t.Segment.Start <= len(source) {
			// Restore the gap only when it is spelled like a line prefix: the
			// newline, indentation, and the blockquote markers that
			// softBreakContinuation accepts. The other gap the parser leaves
			// is an escape it deliberately dropped — the `\` of a `\|` in a
			// table cell — and putting that back hands the writer a backslash
			// to escape a second time.
			if gap := source[prevStop:t.Segment.Start]; isLinePrefixGap(gap) {
				b.AddDNTText(string(gap))
			}
		}
		// A code span's content is a command, a path or an identifier. The
		// W3C table says so for <code>, and the backtick is its markdown
		// spelling: core/translatability.Classify("code") is No.
		b.AddDNTText(string(t.Segment.Value(source)))
		prevStop = t.Segment.Stop
	}
	b.AddPcClose(id, "fmt:code", "md:code", closeMarker, info.Equiv)
}

// isLinePrefixGap reports whether every byte of gap could belong to a line
// continuation prefix, which is what separates "the parser stripped the `> `
// that continues this blockquote" from "the parser dropped an escape".
func isLinePrefixGap(gap []byte) bool {
	if len(gap) == 0 {
		return false
	}
	for _, c := range gap {
		switch c {
		case '\n', '\r', ' ', '\t', '>':
		default:
			return false
		}
	}
	return true
}

// codeSpanFences returns the opening and closing markers (each a run
// of “ ` “ plus an optional padding space) for the given CodeSpan as
// they appear in source. Falls back to "`" / "`" when boundaries
// can't be determined (defensive — should not happen for a well-formed
// CodeSpan).
func codeSpanFences(n *ast.CodeSpan, source []byte) (string, string) {
	first := n.FirstChild()
	last := n.LastChild()
	if first == nil || last == nil {
		return "`", "`"
	}
	firstText, ok1 := first.(*ast.Text)
	lastText, ok2 := last.(*ast.Text)
	if !ok1 || !ok2 {
		return "`", "`"
	}
	contentStart := firstText.Segment.Start
	contentEnd := lastText.Segment.Stop
	if contentStart >= len(source) || contentEnd > len(source) || contentStart > contentEnd {
		return "`", "`"
	}
	// Walk back from contentStart over the optional padding space, a line
	// ending with its continuation prefix, and the backticks. CommonMark 6.1
	// turns a line ending inside a code span into a space, so the parser's
	// content is shorter than the source spelled and those bytes are the
	// marker's to carry (#2481).
	openEnd := contentStart
	openStart := contentStart
	if openStart > 0 && source[openStart-1] == ' ' {
		openStart--
	}
	openStart = backOverContinuationPrefix(source, openStart)
	if openStart > 0 && source[openStart-1] == ' ' {
		openStart--
	}
	// A backslash-escaped backtick is a literal, not a fence character
	// (CommonMark 2.4), so the walk stops at one: "\``code`" opens with one
	// tick, and counting the escaped one made the rebuilt opener a tick longer
	// than the source spelled (#2618).
	ticks := 0
	for openStart > 0 && source[openStart-1] == '`' && !backslashEscaped(source, openStart-1) {
		openStart--
		ticks++
	}
	open := "`"
	if ticks > 0 {
		open = string(source[openStart:openEnd])
	}
	// Walk forward from contentEnd over the same shapes. The content may
	// already carry the line ending, in which case the continuation prefix sits
	// at contentEnd with no line ending in front of it to recognise it by: a
	// code span closing on the next line of a blockquote left the "> " to
	// neither the content nor the fence, and the rebuilt second line opened
	// with no marker (#2525).
	//
	// The prefix comes before the padding space: taking one space as padding
	// first left the walk standing after a space rather than a line ending,
	// so a fence indented by two or more spaces, or by a bare carriage return,
	// was never reached and the span fell back to a bare backtick (#3105).
	closeStart := contentEnd
	closeEnd := forwardOverLinePrefix(source, contentEnd)
	if closeEnd < len(source) && source[closeEnd] == ' ' {
		closeEnd++
	}
	closeEnd = forwardOverContinuationPrefix(source, closeEnd)
	if closeEnd < len(source) && source[closeEnd] == ' ' {
		closeEnd++
	}
	// No escape check here: a backslash inside the content is a literal that
	// never escapes the fence after it, and a backslash past the fence stops
	// the walk before it reaches the backtick it escapes.
	ticks = 0
	for closeEnd < len(source) && source[closeEnd] == '`' {
		closeEnd++
		ticks++
	}
	close := "`"
	if ticks > 0 {
		close = string(source[closeStart:closeEnd])
	}
	return open, close
}

// backOverContinuationPrefix steps back over a line ending and the
// continuation prefix that follows it — the indentation and blockquote markers
// the parser strips from a wrapped line. It returns i unchanged when no line
// ending is crossed, so it never eats a marker's own padding.
func backOverContinuationPrefix(source []byte, i int) int {
	j := i
	for j > 0 && (source[j-1] == ' ' || source[j-1] == '\t' || source[j-1] == '>') {
		j--
	}
	if j > 0 && source[j-1] == '\n' {
		j--
		if j > 0 && source[j-1] == '\r' {
			j--
		}
		return j
	}
	return i
}

// forwardOverContinuationPrefix is backOverContinuationPrefix in the other
// direction: a line ending, then the prefix of the line that continues.
// forwardOverLinePrefix steps over the continuation prefix of a line the
// caller is ALREADY on — the indentation and blockquote markers that follow a
// line ending the content itself carried. It returns i unchanged when the byte
// before i is not a line ending, so it never eats a marker's own padding.
//
// A carriage return after the line ending is a line ending of its own to the
// parser, which skips it with the indentation (see softBreakContinuation), so
// the walk takes it the same way.
func forwardOverLinePrefix(source []byte, i int) int {
	if i <= 0 || i > len(source) || source[i-1] != '\n' {
		return i
	}
	return skipLinePrefix(source, i)
}

func forwardOverContinuationPrefix(source []byte, i int) int {
	j := i
	if j < len(source) && source[j] == '\r' {
		j++
	}
	if j < len(source) && source[j] == '\n' {
		return skipLinePrefix(source, j+1)
	}
	return i
}

// skipLinePrefix steps from i, the first byte of a line, over the bytes the
// parser strips before a continuation line's content: indentation, blockquote
// markers and bare carriage returns.
func skipLinePrefix(source []byte, i int) int {
	j := i
	for j < len(source) && (source[j] == ' ' || source[j] == '\t' || source[j] == '\r' || source[j] == '>') {
		j++
	}
	return j
}

// linkImageAttrs builds the format-neutral attribute map carried on a link or
// image PcOpen so a writer for a different format can re-synthesize the
// construct without parsing the Markdown-literal Data. destKey is model.AttrHref
// for links, model.AttrSrc for images.
func linkImageAttrs(destKey string, dest, title, alt []byte) map[string]string {
	attrs := map[string]string{}
	if len(dest) > 0 {
		attrs[destKey] = string(dest)
	}
	if len(title) > 0 {
		attrs[model.AttrTitle] = string(title)
	}
	if len(alt) > 0 {
		attrs[model.AttrAlt] = string(alt)
	}
	if len(attrs) == 0 {
		return nil
	}
	return attrs
}

func (r *Reader) buildLinkRuns(b *runBuilder, n *ast.Link, source []byte, idCounter *int) {
	*idCounter++
	id := strconv.Itoa(*idCounter)
	info := r.vocab.LookupOrFallback("link:hyperlink")

	// Reference-style links (`[text]`, `[text][]`, `[text][label]`)
	// must round-trip in their reference form. Goldmark resolves the
	// destination eagerly so the AST always carries the URL, but we
	// detect the reference form via n.Reference and rebuild the closing
	// marker as `]`, `][]`, or `][label]` accordingly. Mirrors okapi
	// MarkdownParser.visitRefLink which emits the LINK_REF tokens
	// verbatim from the source markers.
	if n.Reference != nil {
		if text, ok := r.fragmentReferenceText(n, n.Reference, 1, source); ok {
			*idCounter--
			b.AddText(text)
			return
		}
		closing := referenceCloseSpelling(n, n.Reference, 1, source)
		b.AddPcOpen(id, "link:hyperlink", "md:link-ref", "[", info.Display.Open, info.Equiv,
			info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
		b.SetLastAttrs(linkImageAttrs(model.AttrHref, n.Destination, n.Title, nil))
		r.buildCodedRuns(b, n, source, idCounter)
		b.AddPcClose(id, "link:hyperlink", "md:link-ref", closing, info.Equiv)
		return
	}

	b.AddPcOpen(id, "link:hyperlink", "md:link", "[", info.Display.Open, info.Equiv,
		info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
	b.SetLastAttrs(linkImageAttrs(model.AttrHref, cellDestination(n, n.Destination), n.Title, nil))
	r.buildCodedRuns(b, n, source, idCounter)
	r.addLinkCloseRuns(b, n, id, "link:hyperlink", "md:link", subTypeLinkTitle, 1, info.Equiv, source, idCounter)
}

// cellDestination is the destination of an inline link or image as GFM reads
// it: in a table cell, where `\|` is how the row spells a pipe, the backslash
// is not part of it. Goldmark's Destination keeps the document's spelling
// (escapes included) and is what the reader records elsewhere; in a cell it
// keeps the pipe's backslash too, which the writer adds back when it writes
// the cell (escapeCellPipes).
func cellDestination(n ast.Node, dest []byte) []byte {
	if !bytes.Contains(dest, []byte(`\|`)) {
		return dest
	}
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Kind() == east.KindTableCell {
			return bytes.ReplaceAll(dest, []byte(`\|`), []byte("|"))
		}
	}
	return dest
}

// addLinkCloseRuns appends the runs that close an inline link or image after
// its text. When the link has a title, the closing marker is split so the
// title becomes a translatable text run between two paired codes:
//
//	pc-open `[` / link text / pc-close `]` /
//	pc-open `](url '` / title text / pc-close `')`
//
// This mirrors okapi's MarkdownFilter, which extracts the link or image title
// as a translatable string. Without the split the title would round-trip
// untranslated as part of the closing skeleton.
//
// The bytes come from source, located through the inline offset resolver:
// the destination as spelled, the whitespace around it, and the title's own
// delimiters, which CommonMark 6.6 allows to be double quotes, single quotes
// or parentheses. Rebuilt from the parser's resolved values, a single-quoted
// title came back double-quoted and one of two links to the same destination
// took the other's angle brackets (#2432). The title text is the raw bytes
// between its delimiters, so an escape inside it survives. When the closer
// cannot be located the runs are rebuilt from the resolved values, with the
// destination as the document spells it.
func (r *Reader) addLinkCloseRuns(b *runBuilder, n ast.Node, id, semType, subType, titleSubType string, openerLen int, equiv string, source []byte, idCounter *int) {
	var dest, title []byte
	switch v := n.(type) {
	case *ast.Link:
		dest, title = v.Destination, v.Title
	case *ast.Image:
		dest, title = v.Destination, v.Title
	}

	if contentEnd, c, ok := linkCloser(n, openerLen, len(title) > 0, source); ok {
		// An empty title ("[x](a '')") carries nothing to translate, so its
		// delimiters ride the closing code rather than a title pair. The
		// closer used to be rebuilt from the resolved values instead, which
		// dropped them (#2502).
		if c.titleOpen < 0 || c.title == "" {
			b.AddPcClose(id, semType, subType, string(source[contentEnd:c.end]), equiv)
			return
		}
		b.AddPcClose(id, semType, subType, "]", equiv)
		*idCounter++
		titleID := strconv.Itoa(*idCounter)
		b.AddPcOpen(titleID, semType, titleSubType, string(source[contentEnd+1:c.titleOpen+1]), "", "", false, false, false)
		b.AddText(c.title)
		b.AddPcClose(titleID, semType, titleSubType, string(source[c.titleClose:c.end]), "")
		return
	}

	destLiteral := linkDestinationLiteral(dest, source)
	if len(title) > 0 {
		b.AddPcClose(id, semType, subType, "]", equiv)
		*idCounter++
		titleID := strconv.Itoa(*idCounter)
		b.AddPcOpen(titleID, semType, titleSubType, "("+destLiteral+` "`, "", "", false, false, false)
		b.AddText(string(title))
		b.AddPcClose(titleID, semType, titleSubType, `")`, "")
		return
	}
	b.AddPcClose(id, semType, subType, "]("+destLiteral+")", equiv)
}

// linkCloser locates the closing markup of an inline link or image in source
// and checks it agrees with what the parser resolved: a title is present in
// the source exactly when the node carries one. ok is false when the closer
// cannot be located.
func linkCloser(n ast.Node, openerLen int, hasTitle bool, source []byte) (contentEnd int, c inlineLinkCloser, ok bool) {
	contentEnd, ok = linkContentEnd(n, openerLen, source)
	if !ok {
		return 0, c, false
	}
	c, ok = scanInlineLinkCloser(source, contentEnd)
	// The closer must agree with what the parser resolved: a node carrying a
	// title needs one in the source. The other direction is not a disagreement,
	// because an empty title resolves to nothing (#2502).
	if !ok || (hasTitle && c.titleOpen < 0) {
		return 0, c, false
	}
	return contentEnd, c, true
}

func (r *Reader) buildImageRuns(b *runBuilder, n *ast.Image, source []byte, idCounter *int) {
	*idCounter++
	id := strconv.Itoa(*idCounter)
	info := r.vocab.LookupOrFallback("media:image")

	// Reference-style images (`![alt]`, `![alt][]`, `![alt][label]`)
	// follow the same preserve-reference-form rule as buildLinkRuns: the
	// closing marker becomes `]`, `][]`, or `][label]` instead of the
	// resolved `](url)`. Note that for `![][label]` (empty alt) we still
	// produce an empty pc-pair around no inline content, matching the
	// shape okapi MarkdownParser uses for IMAGE_REF nodes whose text is
	// undefined.
	// With the alt text offered for translation it is the paired content
	// between the image's codes; without, it rides the opening code and the
	// canonical alt attribute, so the skeleton path puts the source bytes back
	// and a writer for another format still has the alt to re-synthesize.
	alt := ""
	if !r.cfg.TranslateImageAlt() {
		alt = r.untranslatedAltText(n, source)
	}

	if n.Reference != nil {
		if text, ok := r.fragmentReferenceText(n, n.Reference, 2, source); ok {
			*idCounter--
			b.AddText(text)
			return
		}
		closing := referenceCloseSpelling(n, n.Reference, 2, source)
		b.AddPcOpen(id, "media:image", "md:image-ref", "!["+alt, info.Display.Open, info.Equiv,
			info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
		b.SetLastAttrs(linkImageAttrs(model.AttrSrc, n.Destination, n.Title, []byte(alt)))
		if r.cfg.TranslateImageAlt() {
			r.buildCodedRuns(b, n, source, idCounter)
		}
		b.AddPcClose(id, "media:image", "md:image-ref", closing, info.Equiv)
		return
	}

	b.AddPcOpen(id, "media:image", "md:image", "!["+alt, info.Display.Open, info.Equiv,
		info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
	b.SetLastAttrs(linkImageAttrs(model.AttrSrc, cellDestination(n, n.Destination), n.Title, []byte(alt)))
	if r.cfg.TranslateImageAlt() {
		r.buildCodedRuns(b, n, source, idCounter)
	}
	// Same title split as a link, so image titles are extracted as
	// translatable text rather than baked into the closing skeleton.
	r.addLinkCloseRuns(b, n, id, "media:image", "md:image", subTypeImageTitle, 2, info.Equiv, source, idCounter)
}

// untranslatedAltText returns an image's alt text for a configuration that does
// not offer it for translation. The flag determines whose the alt text is, not
// whether it survives: with it off the alt bytes were in neither the runs nor
// the skeleton, so the writer had nothing to put back and `![alt](s)` came out
// as `![](s)` (#2447).
//
// The bytes come from source between the image's `![` and the `]` that closes
// its alt, so an escape or an inline construct inside the alt keeps its
// spelling; the parser's own text answers for an image the resolver cannot
// place.
func (r *Reader) untranslatedAltText(n *ast.Image, source []byte) string {
	if start, ok := inlineNodeStart(n, source); ok {
		if end, ok := linkContentEnd(n, 2, source); ok && start+2 <= end && end <= len(source) {
			return string(source[start+2 : end])
		}
	}
	var buf strings.Builder
	r.collectInlineText(&buf, n, source)
	return buf.String()
}

// visibleRefKey keys a label for visibleRefs: its whitespace runs collapsed to
// one space and the ends trimmed, with its case kept. A definition's label is a
// block only when a shortcut or collapsed reference shows the same spelling, as
// Okapi's MarkdownParser decides. "[John Gruber]" over "[john gruber]: /x"
// resolves, but the definition's label is skeleton: a block of its own let a
// translation of it drift from the reference's text, which then had no
// definition.
func visibleRefKey(label string) string {
	return strings.Join(strings.Fields(label), " ")
}

// normalizeRefLabel folds a link label the way labels are matched (CommonMark
// 4.7): case-folded, with its whitespace runs collapsed to one space and the
// ends trimmed.
func normalizeRefLabel(label string) string {
	return strings.ToLower(strings.Join(strings.Fields(label), " "))
}

// fragmentReferenceText returns a reference-style link or image as the text
// it is when its definition is a fragment (fragmentDefs): the node's source
// bytes, from the opening bracket to the end of its label. ok is false for a
// reference to a whole definition, or for a node the resolver cannot place.
func (r *Reader) fragmentReferenceText(n ast.Node, ref *ast.ReferenceLink, openerLen int, source []byte) (string, bool) {
	if !r.fragmentDefs[normalizeRefLabel(string(ref.Value))] {
		return "", false
	}
	start, ok := inlineNodeStart(n, source)
	if !ok {
		return "", false
	}
	end, ok := linkNodeEnd(n, ref, openerLen, source)
	if !ok || end <= start || end > len(source) {
		return "", false
	}
	return string(source[start:end]), true
}

// referenceCloseSpelling returns the bytes that close a reference-style link or
// image as the source spells them: from the `]` that ends its text to the end
// of its label. The label may hold a line ending, and inside a container the
// parser strips that line's prefix from the label it resolves, so a rebuild
// from the resolved value dropped it ("> [a][\n> b]" came back as
// "> [a][\nb]", #2461). referenceCloseMarker answers for a node the resolver
// cannot place.
func referenceCloseSpelling(n ast.Node, ref *ast.ReferenceLink, openerLen int, source []byte) string {
	contentEnd, ok := linkContentEnd(n, openerLen, source)
	if !ok {
		return referenceCloseMarker(ref)
	}
	end, ok := linkNodeEnd(n, ref, openerLen, source)
	if !ok || end <= contentEnd || end > len(source) {
		return referenceCloseMarker(ref)
	}
	return string(source[contentEnd:end])
}

// referenceCloseMarker returns the closing-marker bytes for a
// reference-style link or image, given the resolved Reference info from
// goldmark's AST. The three CommonMark forms map as follows:
//
//	[text]            (Shortcut)  → "]"
//	[text][]          (Collapsed) → "][]"
//	[text][label]     (Full)      → "][label]"
//
// The label preserves the source casing exactly via Reference.Value, so
// the round-trip output matches the original form even when the link
// text was case-folded by translation.
func referenceCloseMarker(ref *ast.ReferenceLink) string {
	switch ref.Type {
	case ast.ReferenceLinkShortcut:
		return "]"
	case ast.ReferenceLinkCollapsed:
		return "][]"
	default: // ReferenceLinkFull
		return "][" + string(ref.Value) + "]"
	}
}

// linkDestinationLiteral returns the destination URL as it appeared in
// the source: bare (`http://example.com`) or wrapped in angle brackets
// (`<http://example.com>`). goldmark's ast.Link/Image carries only the
// resolved Destination string; we peek at the source bytes for the
// inline-link form so round-trips preserve angle-bracket-wrapped URLs
// (e.g. `[Link](<https://...> "title")`). This is the fallback for a link
// whose closer the inline offset resolver could not locate; it answers for
// the document, so two links to one destination spelled differently get the
// same answer.
func linkDestinationLiteral(dest []byte, source []byte) string {
	d := string(dest)
	if d == "" {
		// Empty destination keeps its angle-wrapped form when the
		// source authored `](<>)` — the bare `]()` form is a separate
		// syntactic choice the parser collapses to the same empty
		// string. Preserving the source's choice keeps round-trip
		// faithfulness for placeholder/anchor links.
		if bytes.Contains(source, []byte("](<>)")) {
			return "<>"
		}
		return d
	}
	// Match the destination only in inline-link context: the `](<dest`
	// substring uniquely belongs to the inline `[text](<url>)` form.
	// Searching for the bare `<dest>` would also match autolinks
	// (`<http://...>`) elsewhere in the document, which would wrongly
	// upgrade a bare-form inline link to angle-wrapped just because the
	// same URL appears somewhere as an autolink.
	if bytes.Contains(source, []byte("](<"+d+">")) {
		return "<" + d + ">"
	}
	return d
}

func (r *Reader) buildAutoLinkRuns(b *runBuilder, n *ast.AutoLink, source []byte, idCounter *int) {
	// Standard CommonMark `<url>` autolinks are opaque non-translatable
	// inline codes: okapi MarkdownParser emits AUTO_LINK / MAIL_LINK tokens
	// with translatable=false, so the `<url>` travels through pseudo
	// translation as verbatim bytes. Goldmark's linkify extension also
	// surfaces bare-URL matches (e.g. `https://...` without angle brackets)
	// as AutoLink nodes, but okapi (which uses flexmark's matching set of
	// extensions) treats those bare URLs as plain TEXT and DOES
	// pseudo-translate them. Mirror that split:
	//   - source had `<url>`: opaque placeholder
	//   - source had a bare URL (linkify): plain text
	// Either way the run carries the bytes the source spelled. The node
	// records no position, so autoLinkSourceSpelling locates it from its
	// neighbours, which is how a paragraph that is only an autolink keeps
	// its brackets (#2429), and a bare `www.` host stays the host rather
	// than the URL the extension resolves it to.
	spelling, bracketed, ok := autoLinkSourceSpelling(n, source)
	if ok && bracketed {
		*idCounter++
		id := strconv.Itoa(*idCounter)
		info := r.vocab.LookupOrFallback("link:hyperlink")
		b.AddPh(id, "link:hyperlink", "md:autolink", spelling,
			info.Display.Open, info.Equiv,
			info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
		return
	}
	b.AddText(string(n.Label(source)))
}

func (r *Reader) buildRawHTMLRuns(b *runBuilder, n *ast.RawHTML, source []byte, idCounter *int) {
	tag := rawHTMLSpan(n, source)

	// Mirrors okapi HTML-subfilter ATTRIBUTE_TRANS handling for inline
	// RawHTML tags inside Markdown paragraphs: when a tag carries a
	// translatable attribute (img alt, a title, …), split the raw bytes
	// around the value so the value lands in the runs as a TextRun while
	// the surrounding tag bytes stay opaque PlaceholderRun data.
	if extracted := r.emitInlineHTMLWithAttrs(b, tag, idCounter); extracted {
		return
	}

	// `<![CDATA[...]]>` payload is translatable text per okapi
	// MarkdownFilter HTML_CDATA_PAT — split the markers off as opaque
	// codes around the inner text run.
	if open, body, close, ok := splitCDATA([]byte(tag)); ok && hasNonWhitespace(body) {
		*idCounter++
		id := strconv.Itoa(*idCounter)
		b.AddPcOpen(id, "fmt:html", "md:html-cdata", string(open), "", "", false, false, false)
		b.AddText(string(body))
		b.AddPcClose(id, "fmt:html", "md:html-cdata", string(close), "")
		return
	}

	// Raw inline HTML has no vocabulary entry, so emit with empty
	// display/equiv and zero-valued (all-false) RunConstraints.
	*idCounter++
	id := strconv.Itoa(*idCounter)
	b.AddPcOpen(id, "fmt:html", "md:html-inline", tag, "", "", false, false, false)
	b.AddPcClose(id, "fmt:html", "md:html-inline", "", "")
}

// rawHTMLSpan returns the source bytes an inline HTML node covers, from its
// first segment's start to its last segment's end. A tag may wrap onto the
// next line (CommonMark 6.6), and the parser records that line without the
// whitespace it strips from a continuation line, so joining the segments
// lost the tab or carriage return the line began with.
func rawHTMLSpan(n *ast.RawHTML, source []byte) string {
	if n.Segments == nil || n.Segments.Len() == 0 {
		return ""
	}
	start := n.Segments.At(0).Start
	stop := n.Segments.At(n.Segments.Len() - 1).Stop
	if start < 0 || stop > len(source) || start > stop {
		return ""
	}
	return string(source[start:stop])
}

// htmlAttrValue is the byte range of one attribute value inside a tag.
type htmlAttrValue struct {
	start, end int
}

// htmlTranslatableAttrValues returns the ranges of the translatable attribute
// values an opening tag carries (img alt, a title, ...) that hold more than
// whitespace, in source order. It returns nil for a closing tag, a comment, a
// processing instruction, or a tag with no such value.
func htmlTranslatableAttrValues(raw []byte) []htmlAttrValue {
	if len(raw) < 2 || raw[0] != '<' || raw[1] == '/' || raw[1] == '!' || raw[1] == '?' {
		return nil
	}
	// Locate tag name to look up its translatable-attribute set.
	idx := 1
	end := idx
	for end < len(raw) {
		c := raw[end]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == ':' {
			end++
			continue
		}
		break
	}
	tagName := strings.ToLower(string(raw[idx:end]))
	transAttrs := htmlTranslatableAttrs[tagName]
	if len(transAttrs) == 0 {
		return nil
	}

	var values []htmlAttrValue
	for _, m := range htmlAttrRE.FindAllSubmatchIndex(raw, -1) {
		nameStart, nameEnd := m[2], m[3]
		if nameStart < end {
			continue // skip the tag name itself
		}
		name := strings.ToLower(string(raw[nameStart:nameEnd]))
		if !transAttrs[name] {
			continue
		}
		var vs, ve int
		switch {
		case m[6] >= 0:
			vs, ve = m[6], m[7]
		case m[8] >= 0:
			vs, ve = m[8], m[9]
		case m[10] >= 0:
			vs, ve = m[10], m[11]
		default:
			continue
		}
		if vs < 0 || vs >= ve || !hasNonWhitespace(raw[vs:ve]) {
			continue
		}
		values = append(values, htmlAttrValue{vs, ve})
	}
	return values
}

// rawHTMLHasText reports whether an inline HTML tag carries text the reader
// extracts from it: a translatable attribute value or a CDATA section's body.
func rawHTMLHasText(tag string) bool {
	if len(htmlTranslatableAttrValues([]byte(tag))) > 0 {
		return true
	}
	_, body, _, ok := splitCDATA([]byte(tag))
	return ok && hasNonWhitespace(body)
}

// emitInlineHTMLWithAttrs detects translatable attributes on an inline
// HTML tag and splits the raw bytes so attribute values become inline
// TextRuns surrounded by opaque PlaceholderRuns. Returns false for
// closing tags, comments, processing instructions, or tags that carry
// no translatable attributes. In those cases the caller falls back to
// emitting the whole tag as one opaque placeholder.
func (r *Reader) emitInlineHTMLWithAttrs(b *runBuilder, tag string, idCounter *int) bool {
	raw := []byte(tag)
	values := htmlTranslatableAttrValues(raw)
	if len(values) == 0 {
		return false
	}
	// Emit a sequence of PlaceholderRun(opaque-bytes) + TextRun(value)
	// segments. The closing PlaceholderRun matches the last open id so the
	// runs form a balanced open/close pair around the value sequence.
	cursor := 0
	*idCounter++
	id := strconv.Itoa(*idCounter)
	for i, v := range values {
		preData := string(raw[cursor:v.start])
		// Open code carrying the bytes leading up to the value (or
		// between values). The first iteration's data includes the tag
		// name + leading attrs; subsequent iterations carry the bytes
		// between attributes.
		if i == 0 {
			b.AddPcOpen(id, "fmt:html", "md:html-inline", preData, "", "", false, false, false)
		} else {
			*idCounter++
			placeholderID := strconv.Itoa(*idCounter)
			b.AddPh(placeholderID, "code:html", "md:html-inline-bytes", preData, "", "", false, false, false)
		}
		b.AddText(string(raw[v.start:v.end]))
		cursor = v.end
	}
	tail := string(raw[cursor:])
	b.AddPcClose(id, "fmt:html", "md:html-inline", tail, "")
	return true
}

func (r *Reader) buildStrikethroughRuns(b *runBuilder, node ast.Node, source []byte, idCounter *int) {
	*idCounter++
	id := strconv.Itoa(*idCounter)
	info := r.vocab.LookupOrFallback("fmt:strikethrough")
	// Goldmark's GFM strikethrough accepts both `~` (subscript-style)
	// and `~~` (standard) delimiters. Detect the actual marker length
	// from source so `H~2~O` (single tildes) round-trips intact rather
	// than getting normalized to `H~~2~~O`. Mirrors okapi
	// MarkdownParser which preserves the source delimiter verbatim.
	openMarker, closeMarker := strikethroughFences(node, source)
	b.AddPcOpen(id, "fmt:strikethrough", "md:strikethrough", openMarker, info.Display.Open, info.Equiv,
		info.Constraints.Deletable, info.Constraints.Cloneable, info.Constraints.Reorderable)
	r.buildCodedRuns(b, node, source, idCounter)
	b.AddPcClose(id, "fmt:strikethrough", "md:strikethrough", closeMarker, info.Equiv)
}

// strikethroughFences returns the source-literal opening/closing
// `~` runs that delimit the strikethrough node. Falls back to `~~` /
// `~~` when boundaries can't be determined.
func strikethroughFences(node ast.Node, source []byte) (string, string) {
	first := node.FirstChild()
	if first == nil {
		return "~~", "~~"
	}
	contentStart, ok := inlineContentStart(first, source)
	if !ok {
		// An autolink records no segment, so a pair whose first child is one
		// cannot be located from its content. The pair's own start can be,
		// from the sibling before it or its parent, and the tilde run there
		// is the opener. Resolved from the default spelling instead, the
		// autolink's start landed one byte in and "~<https://x>~" came back
		// as "~~https://x~~" (#3202).
		start, ok := inlineNodeStart(node, source)
		if !ok {
			return "~~", "~~"
		}
		if open := tildeRunAt(source, start); open != "" {
			return open, open
		}
		return "~~", "~~"
	}
	if contentStart <= 0 || contentStart > len(source) {
		return "~~", "~~"
	}
	// The tilde run before the content is the opener, bounded by what the
	// previous sibling already spells: GFM lets a strikethrough open with one
	// tilde or two, so a greedy walk over "~~a~" claimed the tilde the text run
	// before it carries and the pair came back spelled three times (#2500).
	openStart := contentStart
	for openStart > 0 && source[openStart-1] == '~' {
		openStart--
	}
	if prev := node.PreviousSibling(); prev != nil {
		if end, ok := prevSiblingEnd(prev, source); ok && end > openStart && end <= contentStart {
			openStart = end
		}
	}
	open := string(source[openStart:contentStart])
	// A sibling's segment can start ON the delimiter it follows, which leaves
	// the bound with nothing between it and the content. One tilde is what sits
	// there, and GFM spells a strikethrough with one or two.
	if open == "" {
		open = tildeOrPair(source, contentStart-1)
	}
	// GFM pairs a strikethrough's closing run with an opening run of the same
	// length, so the closer is spelled like the opener. Reading it from the
	// bytes after the content instead means asking the last child where it
	// ends, and a link there asks its parent — this node — where it begins,
	// which recurses until the stack runs out. A closer that follows a plain
	// text child can be read, and it bounds the opener: two nested pairs
	// opened by one run of two tildes each own one of them.
	if n := strikethroughCloserLen(node, source); n > 0 && n < len(open) {
		open = open[len(open)-n:]
	}
	return open, open
}

// strikethroughCloserLen returns the length of the tilde run that closes node,
// read from the bytes between its last child's text and the start of the
// sibling after it, or 0 when either end cannot be placed.
func strikethroughCloserLen(node ast.Node, source []byte) int {
	last, ok := node.LastChild().(*ast.Text)
	if !ok {
		return 0
	}
	end := last.Segment.Stop
	limit := len(source)
	if next := node.NextSibling(); next != nil {
		start, ok := inlineContentStart(next, source)
		if !ok {
			return 0
		}
		limit = min(start, limit)
	}
	n := 0
	for n < 2 && end+n < limit && source[end+n] == '~' {
		n++
	}
	return n
}

// prevSiblingEnd bounds a node's opener by what the sibling before it spells.
// It answers only for a sibling that records a segment of its own: resolving a
// link's or an image's end asks its parent for its own start, and the parent
// asking back is a cycle.
func prevSiblingEnd(prev ast.Node, source []byte) (int, bool) {
	switch v := prev.(type) {
	case *ast.Text:
		return textNodeEnd(v, source), true
	case *ast.RawHTML:
		if v.Segments == nil || v.Segments.Len() == 0 {
			return 0, false
		}
		return v.Segments.At(v.Segments.Len() - 1).Stop, true
	}
	return 0, false
}

// tildeRunAt returns the run of one or two tildes at source[i], which is every
// run GFM accepts as a strikethrough delimiter, or "" when no tilde is there.
func tildeRunAt(source []byte, i int) string {
	n := 0
	for n < 2 && i+n < len(source) && source[i+n] == '~' {
		n++
	}
	return string(source[i : i+n])
}

// tildeOrPair returns "~" when source[i] is a tilde and "~~" otherwise.
func tildeOrPair(source []byte, i int) string {
	if i >= 0 && i < len(source) && source[i] == '~' {
		return "~"
	}
	return "~~"
}

// inlineContentStart returns the offset where n's own spelling begins, walking
// down to the first descendant that records a segment and stepping back over
// the openers of the nodes between. It answers for a node whose first child is
// itself markup, where inlineNodeStart would have to ask the parent and the
// parent is the node whose opener is being resolved.
func inlineContentStart(n ast.Node, source []byte) (int, bool) {
	switch v := n.(type) {
	case *ast.Text:
		return v.Segment.Start, true
	case *ast.RawHTML:
		if v.Segments == nil || v.Segments.Len() == 0 {
			return 0, false
		}
		return v.Segments.At(0).Start, true
	}
	first := n.FirstChild()
	if first == nil {
		return 0, false
	}
	start, ok := inlineContentStart(first, source)
	if !ok {
		return 0, false
	}
	opener, ok := inlineOpenerLen(n, source)
	if !ok {
		return 0, false
	}
	return start - opener, true
}

// --- Emit helper ---

func (r *Reader) emit(ctx context.Context, _ chan<- model.PartResult, part *model.Part) bool {
	// Within a non-translatable sub-tree (e.g. a blockquote surfaced as
	// contextual content), demote every Block to non-translatable. The
	// block still rides the skeleton via its ref, so round-trip is
	// unchanged — only the MT/translation contract flips.
	if part.Type == model.PartBlock && r.nonTranslatableDepth > 0 {
		if block, ok := part.Resource.(*model.Block); ok {
			block.Translatable = false
		}
	}
	// Stamp the translation-invariant address of the block's name, so a source
	// file and its translation can be paired unit by unit even though a
	// translated heading rewrites the readable name of everything beneath it.
	// One site, because every named block passes here.
	if part.Type == model.PartBlock {
		if block, ok := part.Resource.(*model.Block); ok && block.Name != "" {
			if addr := r.naming.AddressOf(block.Name); addr != "" {
				block.SetStructuralAddress(addr)
			}
		}
	}
	// Apply inline code finder to blocks if enabled
	if part.Type == model.PartBlock && r.cfg.UseCodeFinder {
		if block, ok := part.Resource.(*model.Block); ok {
			r.applyCodeFinder(block)
		}
	}
	if block, ok := part.Resource.(*model.Block); ok && part.Type == model.PartBlock {
		markSpanFacts(block)
	}
	return r.tables.Emit(part) && ctx.Err() == nil
}

// applyCodeFinder replaces each span the configured code finder patterns
// match in a block's text with a code.
func (r *Reader) applyCodeFinder(block *model.Block) {
	format.FindCodesInBlock(block, r.cfg.CodeFinderPatterns())
}

// Close releases resources.
func (r *Reader) Close() error {
	if r.Doc != nil && r.Doc.Reader != nil {
		return r.Doc.Reader.Close()
	}
	return nil
}
