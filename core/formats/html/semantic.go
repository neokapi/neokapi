package html

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
	"golang.org/x/net/html"
)

// writeSemantic reconstructs HTML from the ordered block + group event stream
// (Mode 3 — no skeleton, no original content). It is the cross-format export
// path: each block's normalized SemanticRole (WS1/WS2) selects an HTML element,
// and group brackets (list/table/row/picture) drive structural nesting. A block
// carrying a fragment-based skeleton (the same-format HTML fallback case) keeps
// its captured surrounding markup instead.
//
// fmtRoleTag maps a normalized SemanticRole to the HTML element wrapping a
// block. Roles needing context (heading level, table cell vs header, captions)
// are resolved in emitBlock rather than this table.
var blockRoleTag = map[string]string{
	model.RoleTitle:      "h1",
	model.RoleParagraph:  "p",
	model.RoleListItem:   "li",
	model.RoleCode:       "code", // wrapped in <pre>
	model.RoleFormula:    "p",
	model.RoleFootnote:   "p",
	model.RolePageHeader: "p",
	model.RolePageFooter: "p",
}

// htmlInlineTag maps a canonical inline run Type to its HTML open/close tags.
// This is the HTML format's own projection of the shared canonical type
// vocabulary (core/model/vocabularies); link:hyperlink and media:image are
// handled separately in renderInlineHTML because they carry attributes.
// TestHTMLInlineTagCoverage asserts this table covers every attribute-free
// formatting type the vocabulary defines, so a newly added type cannot silently
// fall through to plain text. The tags are the semantic document forms
// (<strong>/<em>), distinct from the terser <b>/<i> the vocabulary's `html`
// rendering uses for the MT wire (core/model/run_semantic_html.go).
var htmlInlineTag = map[string][2]string{
	"fmt:bold":          {"<strong>", "</strong>"},
	"fmt:italic":        {"<em>", "</em>"},
	"fmt:underline":     {"<u>", "</u>"},
	"fmt:strikethrough": {"<s>", "</s>"},
	"fmt:highlight":     {"<mark>", "</mark>"},
	"fmt:code":          {"<code>", "</code>"},
	"fmt:superscript":   {"<sup>", "</sup>"},
	"fmt:subscript":     {"<sub>", "</sub>"},
	"fmt:bidi":          {`<bdi dir="rtl">`, "</bdi>"},
	"fmt:handwriting":   {`<span class="handwriting">`, "</span>"},
}

// htmlAttr renders ` name="value"` (HTML-escaped) for a non-empty value, or ""
// when the value is empty — so absent attributes leave no trace in the markup.
func htmlAttr(name, val string) string {
	if val == "" {
		return ""
	}
	return " " + name + `="` + html.EscapeString(val) + `"`
}

// semanticState tracks the open container stack while emitting.
type semanticState struct {
	stack    []string // open HTML container tags ("ul"/"ol"/"table"/"tr"/"figure"/"" for transparent)
	autoList bool     // an auto-opened <ul> wrapping bare list-item blocks (no list group)

	// Table grid tracking for column-gap padding. CSV cells carry an explicit
	// "column" property and skip empty cells, so a row can have holes; the
	// first row establishes the width and later rows pad missing columns with
	// empty cells to keep the grid rectangular.
	tableCols int // column count from the first row; 0 until known
	rowsSeen  int // table-rows opened in the current table
	colCursor int // next column within the current row, from 1
	merged    model.MergedCells
	// cells and blanks are how many of each the table has so far.
	cells, blanks int
}

// fillTo writes an empty cell for every place of the current row before the
// column to that no cell stands in and none above covers. A document can claim
// any width, so once a table has far more blanks than cells, those beside one
// another are written as one.
func (w *Writer) fillTo(st *semanticState, to int) error {
	for {
		st.colCursor = st.merged.Free(st.rowsSeen, st.colCursor, to)
		if st.colCursor >= to {
			return nil
		}
		wide := 1
		if st.blanks++; st.blanks > 20*st.cells+1000 {
			wide = min(to-st.colCursor, projection.MostColumns)
		}
		if err := w.print("<td" + spanAttrs(wide, 1) + "></td>"); err != nil {
			return err
		}
		st.colCursor += wide
	}
}

func (s *semanticState) top() string {
	if n := len(s.stack); n > 0 {
		return s.stack[n-1]
	}
	return ""
}

func (s *semanticState) inContainer(tag string) bool {
	return slices.Contains(s.stack, tag)
}

// indentDepth is the number of indentation levels for a block placed on its own
// line at the current point in the stream. Only block-level containers
// (lists, tables, figures) increase it; a transparent group ("") and a table
// row ("tr", whose cells stay inline on the row's line) do not.
func (s *semanticState) indentDepth() int {
	d := 0
	for _, t := range s.stack {
		switch t {
		case "ul", "ol", "table", "figure":
			d++
		}
	}
	return d
}

func (w *Writer) writeSemantic(events []*model.Part, sourceLocale model.LocaleID) error {
	// The cross-format export path projects a foreign document (CSV, DocLang,
	// Docling, DOCX, …) to clean HTML. The role/group stream carries only
	// body-level content — no <html>/<head>/<body> scaffold ever appears in it
	// — so wrap the rendered body in a minimal, valid HTML5 document. (DocLang's
	// writer emits its own <?xml?>/<doclang> root for the same reason; Markdown
	// needs no wrapper.) Without this, `kconv x.csv --to html` produced a bare
	// fragment with no document element.
	if err := w.openDocument(events, sourceLocale); err != nil {
		return err
	}

	st := &semanticState{}
	if err := w.writeSemanticEvents(st, events); err != nil {
		return err
	}
	// Close any still-open auto list and containers (defensive — well-formed
	// input balances its groups).
	if err := w.closeAutoList(st); err != nil {
		return err
	}
	for range st.stack {
		if err := w.closeSemGroup(st); err != nil {
			return err
		}
	}
	return w.closeDocument()
}

// writeSemanticEvents renders a run of events into an already-open document. It
// is separate from writeSemantic so the streaming path can render the events
// that precede a table without also opening and closing the document around
// them.
func (w *Writer) writeSemanticEvents(st *semanticState, events []*model.Part) error {
	for i := 0; i < len(events); i++ {
		part := events[i]
		switch part.Type {
		case model.PartGroupStart:
			g, ok := part.Resource.(*model.GroupStart)
			if !ok {
				continue
			}
			// A table/index is rendered as a unit from the shared assembly
			// (rows of cells + lead caption), so its table-row groups and cells
			// are consumed here and the loop skips to the matching GroupEnd.
			if g.Type == "table" || g.Type == "index" {
				end, err := w.renderTableSemantic(st, events, i)
				if err != nil {
					return err
				}
				i = end
				continue
			}
			if err := w.openSemGroup(st, g); err != nil {
				return err
			}
		case model.PartGroupEnd:
			if err := w.closeSemGroup(st); err != nil {
				return err
			}
		case model.PartBlock:
			b, ok := part.Resource.(*model.Block)
			if !ok {
				continue
			}
			if err := w.emitBlock(st, b); err != nil {
				return err
			}
		}
	}
	return nil
}

// openDocument writes the HTML5 document scaffold up to (and including) the
// opening <body> tag. The <html> element carries a lang attribute derived from
// the writer's target locale (when retargeting) or the document's declared
// source locale; <title> is taken from the document's first title/heading block
// so the output is a self-describing standalone page.
func (w *Writer) openDocument(events []*model.Part, sourceLocale model.LocaleID) error {
	lang := sourceLocale
	if !w.Locale.IsEmpty() {
		lang = w.Locale
	}
	openHTML := "<html>"
	if !lang.IsEmpty() {
		openHTML = `<html lang="` + html.EscapeString(lang.String()) + `">`
	}
	title := html.EscapeString(documentTitle(events))
	return w.print("<!DOCTYPE html>\n" + openHTML + "\n<head>\n<meta charset=\"utf-8\">\n<title>" + title + "</title>\n</head>\n<body>\n")
}

// closeDocument writes the closing </body></html> tags that balance
// openDocument. In pretty mode each body block already ends in a newline, so the
// closing tags follow directly; in compact mode the body content has no trailing
// newline, so one is inserted to keep </body> on its own line.
func (w *Writer) closeDocument() error {
	if w.prettySemantic() {
		return w.print("</body>\n</html>\n")
	}
	return w.print("\n</body>\n</html>\n")
}

// documentTitle returns the page title for the exported document: the plain
// text of the first title or top-level heading block, or "Document" when the
// content has no heading. Inline formatting is flattened to text since <title>
// holds character data only.
func documentTitle(events []*model.Part) string {
	for _, part := range events {
		if part.Type != model.PartBlock {
			continue
		}
		b, ok := part.Resource.(*model.Block)
		if !ok {
			continue
		}
		switch b.SemanticRole() {
		case model.RoleTitle, model.RoleHeading:
			if t := strings.TrimSpace(b.SourceText()); t != "" {
				return t
			}
		}
	}
	return "Document"
}

// renderTableSemantic renders a whole <table> from the shared assembly
// (projection.AssembleTable), with an empty cell wherever a row has none.
// Returns the index of the table's GroupEnd.
func (w *Writer) renderTableSemantic(st *semanticState, events []*model.Part, start int) (end int, err error) {
	tableG, _ := events[start].Resource.(*model.GroupStart)
	if err = w.openSemGroup(st, tableG); err != nil {
		return start, err
	}
	end, table := projection.AssembleTable(events, start)
	for _, b := range table.Lead {
		if err = w.emitBlock(st, b); err != nil {
			return end, err
		}
	}
	if err = w.closeAutoList(st); err != nil {
		return end, err
	}
	for _, row := range table.Rows {
		if err = w.semLine(st, w.rowHTML(row)); err != nil {
			return end, err
		}
	}
	return end, w.closeSemGroup(st) // closes the <table>
}

// rowHTML is a table row on one line.
func (w *Writer) rowHTML(row projection.TableRow) string {
	var sb strings.Builder
	sb.WriteString("<tr>")
	for _, c := range row.Cells {
		if b := ownMarkup(c); b != nil {
			sb.WriteString(w.skeletonHTML(b))
			continue
		}
		tag := "td"
		if c.Header {
			tag = "th"
		}
		attrs := spanAttrs(c.ColSpan, c.RowSpan) + w.sideAttr(c.Blocks())
		sb.WriteString("<" + tag + attrs + ">" + w.cellHTML(c) + "</" + tag + ">")
	}
	sb.WriteString("</tr>")
	return sb.String()
}

// ownMarkup is the block whose captured markup is the cell element itself, as
// the HTML reader keeps it, and nil for any other cell.
func ownMarkup(c projection.TableCell) *model.Block {
	for _, part := range c.Content {
		if b := part.Block; b != nil && isCellBlock(b) && b.Skeleton != nil && b.Skeleton.Strategy == model.SkeletonFragmentBased {
			return b
		}
	}
	return nil
}

// cellHTML is what stands in a table cell. The text of a cell with one plain
// block is the cell's own; more than one, a heading, a list or a table inside
// the cell keep their elements.
func (w *Writer) cellHTML(c projection.TableCell) string {
	if len(c.Content) == 1 {
		if b := c.Content[0].Block; b != nil && isCellBlock(b) {
			return w.renderInlineHTML(b)
		}
	}
	var sb strings.Builder
	inList := false
	list := func(open bool) {
		if inList == open {
			return
		}
		if inList = open; open {
			sb.WriteString("<ul>")
		} else {
			sb.WriteString("</ul>")
		}
	}
	for _, part := range c.Content {
		if part.Table != nil {
			list(false)
			sb.WriteString("<table>")
			for _, b := range part.Table.Lead {
				sb.WriteString(w.blockHTML(b, roleOf(b), true))
			}
			for _, row := range part.Table.Rows {
				sb.WriteString(w.rowHTML(row))
			}
			sb.WriteString("</table>")
			continue
		}
		role := roleOf(part.Block)
		list(role == model.RoleListItem)
		sb.WriteString(w.blockHTML(part.Block, role, false))
	}
	list(false)
	return sb.String()
}

func isCellBlock(b *model.Block) bool {
	role := b.SemanticRole()
	return role == model.RoleTableCell || role == model.RoleTableHeader
}

// roleOf is what a block is: its semantic role, or its type where the reader
// recorded none.
func roleOf(b *model.Block) string {
	if role := b.SemanticRole(); role != "" {
		return role
	}
	return b.Type
}

func (w *Writer) openSemGroup(st *semanticState, g *model.GroupStart) error {
	// A group boundary terminates any auto-opened bare-list wrapper.
	if err := w.closeAutoList(st); err != nil {
		return err
	}
	var tag string
	switch g.Type {
	case "list", "ordered_list":
		tag = "ul"
		if g.Type == "ordered_list" || strings.EqualFold(g.Properties["class"], "ordered") || strings.Contains(g.Name, "ordered") {
			tag = "ol"
		}
	case "table", "index":
		tag = "table"
		st.tableCols = 0
		st.rowsSeen = 0
		st.merged = model.MergedCells{}
		st.cells, st.blanks = 0, 0
	case "table-row":
		tag = "tr"
		st.rowsSeen++
		st.colCursor = 1
	case "picture":
		tag = "figure"
	default:
		tag = "" // transparent grouping (group/field_region/…)
	}
	// Emit the open tag at the parent's depth (before the new container is
	// pushed), so its children indent one level deeper. A table row keeps its
	// cells inline on the same line; other containers open on their own line.
	switch tag {
	case "":
		// transparent grouping — no markup
	case "tr":
		if err := w.semOpenInline(st, "<tr>"); err != nil {
			return err
		}
	default:
		if err := w.semLine(st, "<"+tag+">"); err != nil {
			return err
		}
	}
	st.stack = append(st.stack, tag)
	return nil
}

func (w *Writer) closeSemGroup(st *semanticState) error {
	if len(st.stack) == 0 {
		return nil
	}
	tag := st.stack[len(st.stack)-1]
	st.stack = st.stack[:len(st.stack)-1]
	if tag == "tr" {
		// Pad any trailing columns missing from this row, then close it. The
		// first row establishes the table width. Padding cells stay inline.
		if err := w.fillTo(st, min(st.tableCols, model.MaxTableColumns)+1); err != nil {
			return err
		}
		if err := w.semCloseInline("</tr>"); err != nil {
			return err
		}
		if st.rowsSeen == 1 && st.tableCols == 0 {
			st.tableCols = st.colCursor - 1
		}
		return nil
	}
	if tag != "" {
		// The container is already popped, so the close tag lines up with its
		// matching open tag at the parent's depth.
		return w.semLine(st, "</"+tag+">")
	}
	return nil
}

func (w *Writer) closeAutoList(st *semanticState) error {
	if st.autoList {
		st.autoList = false
		// pop the auto <ul> we pushed
		if n := len(st.stack); n > 0 && st.stack[n-1] == "ul" {
			st.stack = st.stack[:n-1]
		}
		return w.semLine(st, "</ul>")
	}
	return nil
}

func (w *Writer) emitBlock(st *semanticState, b *model.Block) error {
	// Same-format HTML fallback: a fragment-based skeleton carries the block's
	// own surrounding markup — emit it verbatim, content spliced at the ref. The
	// assembled fragment is placed on its own line (treated atomically: its
	// captured whitespace is preserved as-is).
	if b.Skeleton != nil && b.Skeleton.Strategy == model.SkeletonFragmentBased {
		if err := w.closeAutoList(st); err != nil {
			return err
		}
		return w.semLine(st, w.skeletonHTML(b))
	}

	// A drawing's object name or alt text, a core property: kept about the
	// document, not a line of it. The image carries its alt text itself.
	if projection.IsMetadata(b) {
		return nil
	}

	role := roleOf(b)

	// list-item auto-wrapping: bare list items (e.g. from DOCX, which has no
	// list group) get a synthesised <ul>; items inside an explicit list group
	// are already under <ul>/<ol>.
	if role == model.RoleListItem {
		if t := st.top(); t != "ul" && t != "ol" {
			if !st.autoList {
				if err := w.semLine(st, "<ul>"); err != nil {
					return err
				}
				st.stack = append(st.stack, "ul")
				st.autoList = true
			}
		}
	} else if err := w.closeAutoList(st); err != nil {
		return err
	}

	switch role {
	case model.RoleTableCell, model.RoleTableHeader:
		if st.inContainer("table") || st.inContainer("tr") {
			// Pad the gap before this cell when it carries an explicit column
			// index (CSV skips empty cells), so the grid stays aligned. Cells
			// stay inline on their row's line.
			at := b.TablePlace()
			if err := w.fillTo(st, at.Column); err != nil {
				return err
			}
			if at.Column == 0 {
				st.colCursor = st.merged.Free(st.rowsSeen, st.colCursor, model.MaxTableColumns+1)
			}
			cell := "td"
			if role == model.RoleTableHeader {
				cell = "th"
			}
			// Merged cells carry their extent as colspan / rowspan; advance the
			// column cursor by the column span so following cells stay aligned.
			attrs := spanAttrs(at.Columns, at.Rows) + w.sideAttr([]*model.Block{b})
			st.cells++
			st.merged.Add(model.LimitPlace(st.rowsSeen, st.colCursor, at.Columns, at.Rows))
			st.colCursor += at.Columns
			return w.print("<" + cell + attrs + ">" + w.renderInlineHTML(b) + "</" + cell + ">")
		}
		return w.semLine(st, w.blockHTML(b, model.RoleParagraph, false)) // bare cell, no table context
	default:
		return w.semLine(st, w.blockHTML(b, role, st.top() == "table"))
	}
}

// skeletonHTML is a block inside the markup its own reader kept for it.
func (w *Writer) skeletonHTML(b *model.Block) string {
	text := w.getBlockText(b)
	var frag strings.Builder
	for _, sp := range b.Skeleton.Parts {
		switch p := sp.(type) {
		case *model.SkeletonText:
			frag.WriteString(p.Text)
		case *model.SkeletonRef:
			frag.WriteString(text)
		}
	}
	return frag.String()
}

// blockHTML is the element of a block with the role role. inTable is set for a
// block that stands in a table and outside its rows.
func (w *Writer) blockHTML(b *model.Block, role string, inTable bool) string {
	if b.Skeleton != nil && b.Skeleton.Strategy == model.SkeletonFragmentBased {
		return w.skeletonHTML(b)
	}
	body := w.renderInlineHTML(b)
	tag := blockRoleTag[role]
	switch {
	case role == model.RoleHeading:
		tag = "h" + strconv.Itoa(min(max(b.HeadingLevel(), 1), 6))
	case role == model.RoleCode:
		openTag := "<code>"
		if lang := b.CodeLanguage(); lang != "" {
			openTag = `<code class="language-` + html.EscapeString(lang) + `">`
		}
		// Emitted atomically: the indent precedes <pre>, but the code body's own
		// (significant) whitespace inside <pre>…</pre> is never touched.
		return "<pre>" + openTag + body + "</code></pre>"
	case role == model.RoleCaption && inTable:
		tag = "caption"
	case role == model.RoleCaption:
		tag = "figcaption"
	case tag == "":
		tag = "p"
	}
	return "<" + tag + ">" + body + "</" + tag + ">"
}

// spanAttrs is the colspan / rowspan attribute string of a merged cell.
func spanAttrs(columns, rows int) string {
	attrs := ""
	if columns > 1 {
		attrs += fmt.Sprintf(` colspan="%d"`, columns)
	}
	if rows > 1 {
		attrs += fmt.Sprintf(` rowspan="%d"`, rows)
	}
	return attrs
}

// sideAttr is the style attribute that puts the texts of a cell on their side,
// for the blocks of one cell.
func (w *Writer) sideAttr(cell []*model.Block) string {
	side := projection.SideOf(cell, w.displayRuns)
	if side == projection.SideNone {
		return ""
	}
	return ` style="text-align:` + string(side) + `"`
}

// renderInlineHTML renders a block's runs (target locale if set, else source)
// as escaped HTML inline content: text is HTML-escaped; inline formatting runs
// become HTML tags from their vocabulary type (so the same clean HTML results
// whatever the source format). An unrecognized PcOpen whose captured Data is
// already an HTML tag is emitted verbatim, preserving same-format inline markup.
// A spreadsheet value cell renders its formatted display in place of the
// stored value (projection.DisplayRuns).
func (w *Writer) renderInlineHTML(b *model.Block) string { return renderRunsHTML(w.displayRuns(b)) }

func (w *Writer) displayRuns(b *model.Block) []model.Run {
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	runs := src.Runs
	if !w.Locale.IsEmpty() {
		if t := b.TargetRuns(w.Locale); len(t) > 0 {
			runs = t
		}
	}
	return projection.DisplayRuns(b, runs)
}

// InlineHTML is a run sequence as inline HTML: text escaped, and each inline
// code as the element its vocabulary type names. A code no element stands for
// is left out and its content kept. A placeholder shows its name.
func InlineHTML(runs []model.Run) string { return renderRunsHTML(runs) }

// renderRunsHTML projects a run sequence to inline HTML via the shared decoder.
func renderRunsHTML(runs []model.Run) string {
	sink := &htmlInlineSink{}
	projection.WalkInline(runs, sink)
	sink.flush()
	return sink.sb.String()
}

// htmlInlineSink maps the shared inline-run stream (projection.WalkInline) to
// HTML, owning the open-tag stack the paired-code close behavior needs. It
// replaces the writer's former bespoke run loop; WalkInline now handles run
// decoding + plural/select 'other'-branch resolution.
type htmlInlineSink struct {
	sb   strings.Builder
	open []string // stack of emitted closing tags (or "" for dropped)
}

func (s *htmlInlineSink) Text(t string) { s.sb.WriteString(html.EscapeString(t)) }

func (s *htmlInlineSink) Open(r *model.PcOpenRun) {
	switch r.Type {
	case "link:hyperlink":
		s.sb.WriteString("<a" + htmlAttr("href", r.Attr(model.AttrHref)) + htmlAttr("title", r.Attr(model.AttrTitle)) + ">")
		s.open = append(s.open, "</a>")
	case "media:image", "link:image":
		// Paired image (e.g. read from Markdown): the alt text is the content.
		// Open the alt attribute; the content fills it; the matching close
		// finishes the void element.
		s.sb.WriteString("<img" + htmlAttr("src", r.Attr(model.AttrSrc)) + ` alt="`)
		s.open = append(s.open, `"`+htmlAttr("title", r.Attr(model.AttrTitle))+"/>")
	default:
		if tag, ok := htmlInlineTag[r.Type]; ok {
			s.sb.WriteString(tag[0])
			s.open = append(s.open, tag[1])
		} else if strings.HasPrefix(strings.TrimSpace(r.Data), "<") {
			s.sb.WriteString(r.Data)
			s.open = append(s.open, "") // closing comes from the matching PcClose Data
		} else {
			s.open = append(s.open, "")
		}
	}
}

func (s *htmlInlineSink) Close(r *model.PcCloseRun) {
	if n := len(s.open); n > 0 {
		closer := s.open[n-1]
		s.open = s.open[:n-1]
		if closer != "" {
			s.sb.WriteString(closer)
		} else if strings.HasPrefix(strings.TrimSpace(r.Data), "<") {
			s.sb.WriteString(r.Data)
		}
	}
}

func (s *htmlInlineSink) Placeholder(r *model.PlaceholderRun) {
	switch r.Type {
	case "media:image", "link:image":
		// Self-closing image (e.g. read from HTML <img>): alt lives in the run
		// attributes, not as paired content.
		s.sb.WriteString("<img" +
			htmlAttr("src", r.Attr(model.AttrSrc)) +
			htmlAttr("alt", r.Attr(model.AttrAlt)) +
			htmlAttr("title", r.Attr(model.AttrTitle)) + "/>")
	default:
		if r.Equiv != "" {
			s.sb.WriteString(html.EscapeString(r.Equiv))
		}
	}
}

// flush emits any trailing unclosed tags (defensive — well-formed runs balance).
func (s *htmlInlineSink) flush() {
	for _, v := range slices.Backward(s.open) {
		if v != "" {
			s.sb.WriteString(v)
		}
	}
}

// print writes a string to the writer's output.
func (w *Writer) print(s string) error {
	_, err := fmt.Fprint(w.Output, s)
	return err
}

// prettySemantic reports whether the semantic export path pretty-prints
// (indents block elements onto their own lines). On by default.
func (w *Writer) prettySemantic() bool {
	return w.cfg == nil || !w.cfg.CompactOutput
}

// indentUnit is the per-level indent string for pretty-printed semantic output.
func (w *Writer) indentUnit() string {
	if w.cfg != nil && w.cfg.IndentString != "" {
		return w.cfg.IndentString
	}
	return "  "
}

// semLine emits one block-level element on its own line, indented to the
// current structural depth, with a trailing newline. In compact mode it writes
// the element verbatim with no surrounding whitespace (legacy single-line
// output). The element string is treated atomically — any whitespace inside it
// (e.g. the significant newlines of a <pre> code block) is left untouched.
func (w *Writer) semLine(st *semanticState, s string) error {
	if !w.prettySemantic() {
		return w.print(s)
	}
	return w.print(strings.Repeat(w.indentUnit(), st.indentDepth()) + s + "\n")
}

// semOpenInline emits an open tag whose children stay inline on the same line
// (a table row): indented, but with no trailing newline.
func (w *Writer) semOpenInline(st *semanticState, s string) error {
	if !w.prettySemantic() {
		return w.print(s)
	}
	return w.print(strings.Repeat(w.indentUnit(), st.indentDepth()) + s)
}

// semCloseInline closes an inline-children element (a table row): the close tag
// trails its inline content directly, then a newline ends the line.
func (w *Writer) semCloseInline(s string) error {
	if !w.prettySemantic() {
		return w.print(s)
	}
	return w.print(s + "\n")
}
