package doclang

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// Writer implements DataFormatWriter for DocLang documents. It serializes the
// content model + structural layer (SemanticRole, GeometryAnnotation,
// LayoutLayer, RelationAnnotation, ColSpan/RowSpan, and the Block.Properties
// conventions) back to DocLang v0.6.
//
// Inline formatting is rendered from each run's vocabulary Type (not its
// captured Data), so the writer produces the SAME DocLang regardless of the
// source format — faithful DocLang↔DocLang round-trip and native→DocLang
// projection alike. A <location> block is emitted only when a block carries
// geometry (it is optional in DocLang), so reflowable content projects to a
// valid geometry-less DocLang.
//
// The writer drains the whole Part stream before rendering: this lets it assign
// <thread> ids across RelContinues edges (the continuation graph is only fully
// known at the end) and reconstruct OTSL merged-cell spans (lcel/ucel/xcel),
// which span across rows.
type Writer struct {
	format.BaseFormatWriter
	cfg        *Config
	groupStack []string
	// layerDepth tracks layer nesting. A source format may emit nested layers
	// (e.g. openxml's root document layer plus body/header/footer sub-document
	// layers); DocLang has a single document root, so the root element is
	// emitted only at the outermost boundary and inner layers are flattened.
	layerDepth int
	// tableCaption buffers caption text inside the current <table>/<index>. The
	// schema's element_head permits at most one <caption>, but a Docling table
	// can carry several caption refs; we fold them into a single <caption>
	// emitted before the first cell (flushTableCaption).
	tableCaption []string
	// threadOf maps a block ID to the <thread> id it shares with the fragments
	// it continues from / to (assigned in assignThreads). 0 = not threaded.
	threadOf map[string]int
}

// NewWriter creates a new DocLang writer.
func NewWriter() *Writer {
	cfg := &Config{}
	cfg.Reset()
	return &Writer{
		FormatName: "doclang",
		cfg:        cfg,
		threadOf:   map[string]int{},
	}
}

// SetConfig replaces the writer's config — used to control indentation
// (CompactOutput, IndentString) and geometry/caption emission.
func (w *Writer) SetConfig(cfg *Config) {
	if cfg != nil {
		w.cfg = cfg
	}
}

// roleElem maps a normalized SemanticRole to its DocLang block element name and
// whether the element carries a level attribute.
func roleElem(role string) (elem string, hasLevel bool) {
	switch role {
	case model.RoleHeading, model.RoleTitle:
		// DocLang has no <title> body element (a <title> is only legal inside
		// <head>); a document title projects to a level-1 <heading>, matching
		// the HTML projection (RoleTitle → <h1>).
		return "heading", true
	case model.RoleFootnote:
		return "footnote", false
	case model.RoleCode:
		return "code", false
	case model.RoleFormula:
		return "formula", false
	case model.RolePageHeader:
		return "page_header", false
	case model.RolePageFooter:
		return "page_footer", false
	case model.RoleFieldHeading:
		return "field_heading", true
	case model.RoleKey:
		return "key", false
	case model.RoleValue:
		return "value", false
	case model.RoleHint:
		return "hint", false
	case model.RoleMarker:
		return "marker", false
	default: // paragraph, list-item, or unset
		return "text", false
	}
}

// typeToDocTag maps an inline run's vocabulary type to a DocLang formatting tag.
var typeToDocTag = map[string]string{
	"fmt:bold":          "bold",
	"fmt:italic":        "italic",
	"fmt:underline":     "underline",
	"fmt:strikethrough": "strikethrough",
	"fmt:superscript":   "superscript",
	"fmt:subscript":     "subscript",
	"fmt:bidi":          "rtl",
	"fmt:handwriting":   "handwriting",
}

var bodyEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Write consumes Parts and serializes a DocLang document.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	var all []*model.Part
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				w.assignThreads(all)
				var b strings.Builder
				for i := 0; i < len(all); i++ {
					if g, ok := all[i].Resource.(*model.GroupStart); ok && (g.Type == model.RoleTable || g.Type == model.RoleIndex) {
						i = w.writeTable(&b, all, i)
						continue
					}
					w.render(&b, all[i])
				}
				_, err := w.Output.Write([]byte(b.String()))
				return err
			}
			all = append(all, part)
		}
	}
}

// render serializes one Part into the document builder.
func (w *Writer) render(b *strings.Builder, part *model.Part) {
	switch part.Type {
	case model.PartLayerStart:
		if w.layerDepth == 0 {
			b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
			fmt.Fprintf(b, "<doclang xmlns=%q version=\"0.6\">\n", Namespace)
		}
		w.layerDepth++
	case model.PartLayerEnd:
		if w.layerDepth > 0 {
			w.layerDepth--
		}
		if w.layerDepth == 0 {
			b.WriteString("</doclang>\n")
		}
	case model.PartGroupStart:
		if g, ok := part.Resource.(*model.GroupStart); ok {
			w.openGroup(b, g)
		}
	case model.PartGroupEnd:
		w.closeGroup(b)
	case model.PartBlock:
		if blk, ok := part.Resource.(*model.Block); ok {
			w.writeBlock(b, blk)
		}
	}
}

func (w *Writer) parentGroup() string {
	if n := len(w.groupStack); n > 0 {
		return w.groupStack[n-1]
	}
	return ""
}

// pretty reports whether nested elements are indented. On by default.
func (w *Writer) pretty() bool { return w.cfg == nil || !w.cfg.CompactOutput }

// indentUnit is the per-level indent string. Defaults to two spaces.
func (w *Writer) indentUnit() string {
	if w.cfg != nil && w.cfg.IndentString != "" {
		return w.cfg.IndentString
	}
	return "  "
}

// padN writes n levels of indentation. The document root <doclang> is level 0,
// so its direct children (a top-level <heading>/<text>/<list>/<table>) are
// level 1, and content one group deeper is level 2, and so on. No-op in compact
// mode. The reader strips this leading whitespace, so it never affects the model.
func (w *Writer) padN(b *strings.Builder, n int) {
	if !w.pretty() {
		return
	}
	for range n {
		b.WriteString(w.indentUnit())
	}
}

func (w *Writer) openGroup(b *strings.Builder, g *model.GroupStart) {
	// A nested group/list that is a direct child of a <list> is the body of a
	// list_item and must be preceded by <ldiv/> (schema: list = element_head +
	// list_item*, each item starting with <ldiv/>). Text children get their
	// <ldiv/> in writeBlock; group/list/table children get it here. When pretty-
	// printing, the <ldiv/> carries the line's indentation and the container tag
	// follows it inline; otherwise the container tag carries its own indent.
	inList := w.parentGroup() == "list"
	if inList {
		w.padN(b, 1+len(w.groupStack))
		b.WriteString("<ldiv/>")
	}
	w.groupStack = append(w.groupStack, g.Type)
	// A container element sits at its own nesting level (= len(groupStack) now
	// that it is on the stack).
	if !inList {
		w.padN(b, len(w.groupStack))
	}
	switch g.Type {
	case "list":
		class := g.Properties["class"]
		if class == "" {
			class = "unordered"
		}
		fmt.Fprintf(b, "<list class=%q>\n", class)
	case "table", "index":
		fmt.Fprintf(b, "<%s>\n", g.Type)
	case "group", "field_region", "field_item":
		fmt.Fprintf(b, "<%s>\n", g.Type)
	case "picture":
		if sub := g.Properties[model.PropPictureSubclass]; sub == "chart" || g.Properties["class"] == "chart" {
			b.WriteString("<picture class=\"chart\">\n")
		} else {
			b.WriteString("<picture>\n")
		}
		// A finer chart kind (bar_chart/pie_chart/…) rides as a <label> on its
		// own line at the picture's child level.
		if sub := g.Properties[model.PropPictureSubclass]; sub != "" && sub != "chart" && sub != "undefined" {
			w.padN(b, 1+len(w.groupStack))
			fmt.Fprintf(b, "<label value=%q/>\n", sub)
		}
	}
}

func (w *Writer) closeGroup(b *strings.Builder) {
	if len(w.groupStack) == 0 {
		return
	}
	// selfLevel is the closing container's own nesting level (captured before the
	// pop).
	selfLevel := len(w.groupStack)
	t := w.groupStack[len(w.groupStack)-1]
	w.groupStack = w.groupStack[:len(w.groupStack)-1]
	switch t {
	case "list", "group", "field_region", "field_item", "picture", "table", "index":
		w.padN(b, selfLevel)
		fmt.Fprintf(b, "</%s>\n", t)
	}
}

// flushTableCaption emits the buffered caption(s) of the current table/index as
// a single <caption> (the schema permits at most one), then clears the buffer.
// level is the caption's indentation level (a child of the table).
func (w *Writer) flushTableCaption(b *strings.Builder, level int) {
	if len(w.tableCaption) == 0 {
		return
	}
	w.padN(b, level)
	fmt.Fprintf(b, "<caption>%s</caption>\n", strings.Join(w.tableCaption, " "))
	w.tableCaption = nil
}

// typeToRole bridges a few common Block.Type values to a normalized role, so a
// source format that records a kind on Block.Type but does not set the
// SemanticRole standoff layer still projects to the right DocLang element.
var typeToRole = map[string]string{
	"code-block": model.RoleCode,
	"code":       model.RoleCode,
	"codeblock":  model.RoleCode,
	"pre":        model.RoleCode,
}

// formulaLaTeX returns bare LaTeX for a formula block sourced from a foreign
// format — a placeholder run carrying it in Disp. Empty when the block already
// holds the LaTeX as text (native doclang), so the normal body is used.
func formulaLaTeX(blk *model.Block) string {
	src, _ := blk.Edition(blk.Authoritative(model.AuthorityPolicy{}))
	for _, r := range src.Runs {
		if r.Ph != nil && r.Ph.Disp != "" {
			return r.Ph.Disp
		}
	}
	return ""
}

func (w *Writer) writeBlock(b *strings.Builder, blk *model.Block) {
	// "omml-nor" blocks are an OpenXML equation's translatable prose spans
	// (surfaced for docx write-back); the prose is already in the formula's
	// LaTeX, so skip them in cross-format output to avoid duplication.
	if blk.Type == "omml-nor" {
		return
	}
	// A drawing's object name or alt text, a core property: kept about the
	// document, not a line of it.
	if projection.IsMetadata(blk) {
		return
	}
	role := blk.SemanticRole()
	if role == "" {
		role = typeToRole[blk.Type]
	}

	// A <table>/<index> may contain only element-head content + OTSL cell
	// tokens — never a body <text>/<heading>. A caption block is buffered and
	// emitted as a single <caption> in the element head (flushTableCaption);
	// any other (non-caption) block directly under a table/index is dropped
	// rather than emitted as illegal content. No reader produces the latter.
	if pg := w.parentGroup(); pg == "table" || pg == "index" {
		if role == model.RoleCaption {
			w.tableCaption = append(w.tableCaption, renderXMLBody(w.blockRuns(blk)))
		}
		return
	}

	// A checkbox is an empty selection control, not translatable text.
	if role == model.RoleCheckbox {
		w.padN(b, 1+len(w.groupStack))
		if w.parentGroup() == "list" {
			b.WriteString("<ldiv/>")
		}
		class := "unselected"
		if blk.CheckboxChecked() {
			class = "selected"
		}
		fmt.Fprintf(b, "<checkbox class=%q/>\n", class)
		return
	}

	body := renderXMLBody(w.blockRuns(blk))
	elem, hasLevel := roleElem(role)

	// A RoleFormula block sourced from a foreign format (e.g. OpenXML OMML)
	// carries its math as a placeholder run whose Disp holds bare LaTeX. DocLang
	// mandates LaTeX inside <formula> (no $…$ wrapping), so use that bare LaTeX
	// for the body rather than the markdown-wrapped Equiv. Native doclang formula
	// blocks hold the LaTeX as text and keep the normal body.
	if role == model.RoleFormula {
		if latex := formulaLaTeX(blk); latex != "" {
			body = bodyEscaper.Replace(latex)
		}
	}

	// The block element sits at the current nesting level (a child of the open
	// group, or of the document root). Every direct child of a <list> is a
	// list_item and MUST begin with <ldiv/> (per the schema's list content
	// model), whatever its role; the <ldiv/> follows the line's indentation.
	w.padN(b, 1+len(w.groupStack))
	if w.parentGroup() == "list" {
		b.WriteString("<ldiv/>")
	}

	openAttrs := ""
	if hasLevel {
		level := 1
		if s, ok := blk.Structure(); ok && s != nil && s.Level > 0 {
			level = s.Level
		}
		openAttrs = fmt.Sprintf(" level=\"%d\"", level)
	}
	// A fillable value field carries class="fillable" (default read_only).
	if role == model.RoleValue && blk.FieldFillable() {
		openAttrs += " class=\"fillable\""
	}
	fmt.Fprintf(b, "<%s%s>", elem, openAttrs)
	w.writeHead(b, blk)
	b.WriteString(body)
	fmt.Fprintf(b, "</%s>\n", elem)
}

// writeHead emits the element-head properties we model, in DocLang's fixed
// element_head order: <label> (code language), <thread> (continuation), <layer>,
// then the 4-value <location> block (geometry).
func (w *Writer) writeHead(b *strings.Builder, blk *model.Block) {
	// Code language → recommended Linguist <label> (DocLang Recommendations), for
	// code blocks only, from the canonical code.language convention.
	if blk.SemanticRole() == model.RoleCode || typeToRole[blk.Type] == model.RoleCode {
		if lang := blk.CodeLanguage(); lang != "" {
			fmt.Fprintf(b, "<label value=%q/>", lang)
		}
	}
	if id := w.threadOf[blk.ID]; id > 0 {
		fmt.Fprintf(b, "<thread thread_id=\"%d\"/>", id)
	}
	if layer := blk.LayoutLayer(); layer != "" && layer != model.LayerBody {
		fmt.Fprintf(b, "<layer value=%q/>", layer)
	}
	if !w.cfg.EmitGeometry {
		return
	}
	g, ok := blk.Geometry()
	if !ok || g == nil || (g.BBox == model.Rect{}) {
		return // page-only geometry carries no <location> block
	}
	x0 := int(g.BBox.X)
	y0 := int(g.BBox.Y)
	x1 := int(g.BBox.X + g.BBox.W)
	y1 := int(g.BBox.Y + g.BBox.H)
	resX, resY := g.Resolution, g.ResolutionY
	if resY == 0 {
		resY = resX
	}
	// An asymmetric grid must spell out BOTH axes (even a default 512), or the
	// reader would infer the missing axis from the other and lose the asymmetry.
	force := resX != resY
	// The 4 <location> values alternate axes: x0, y0, x1, y1.
	w.writeLocation(b, x0, resX, force)
	w.writeLocation(b, y0, resY, force)
	w.writeLocation(b, x1, resX, force)
	w.writeLocation(b, y1, resY, force)
}

// writeLocation emits one <location> value, attaching resolution when the axis
// grid is non-default (DocLang's default_resolution is 512) or when force is set
// (an asymmetric grid, where the default must be made explicit to round-trip).
func (w *Writer) writeLocation(b *strings.Builder, value, res int, force bool) {
	if res != 0 && (force || res != 512) {
		fmt.Fprintf(b, "<location value=\"%d\" resolution=\"%d\"/>", value, res)
		return
	}
	fmt.Fprintf(b, "<location value=\"%d\"/>", value)
}

// blockRuns returns the runs to serialize: the target for the writer's locale
// when present, else the source.
func (w *Writer) blockRuns(blk *model.Block) []model.Run {
	src, _ := blk.Edition(blk.Authoritative(model.AuthorityPolicy{}))
	runs := src.Runs
	if !w.Locale.IsEmpty() {
		if t := blk.TargetRuns(w.Locale); t != nil {
			runs = t
		}
	}
	// A spreadsheet value cell shows its formatted display, never the stored
	// value (projection.DisplayRuns).
	return projection.DisplayRuns(blk, runs)
}

// renderXMLBody serializes a run sequence as DocLang inline content: text is
// XML-escaped; inline formatting runs become DocLang tags derived from their
// vocabulary type (balanced via a tag stack, so the same output results whether
// the runs came from DocLang or any other source).
func renderXMLBody(runs []model.Run) string {
	sink := &doclangInlineSink{}
	projection.WalkInline(runs, sink)
	sink.flush()
	return sink.sb.String()
}

// doclangInlineSink maps the shared inline-run stream (projection.WalkInline) to
// DocLang body markup, owning the open-tag stack the paired-code close needs. It
// replaces the writer's former bespoke run loop; WalkInline now handles run
// decoding + plural/select 'other'-branch resolution. Types with no DocLang tag
// (link/image/code/highlight) drop their wrapper but keep their content.
type doclangInlineSink struct {
	sb   strings.Builder
	open []string // stack of element names ("" for a dropped wrapper)
}

func (s *doclangInlineSink) Text(t string) { s.sb.WriteString(bodyEscaper.Replace(t)) }

func (s *doclangInlineSink) Open(r *model.PcOpenRun) {
	tag := typeToDocTag[r.Type]
	s.open = append(s.open, tag)
	if tag != "" {
		s.sb.WriteString("<" + tag + ">")
	}
}

func (s *doclangInlineSink) Close(*model.PcCloseRun) {
	if n := len(s.open); n > 0 {
		tag := s.open[n-1]
		s.open = s.open[:n-1]
		if tag != "" {
			s.sb.WriteString("</" + tag + ">")
		}
	}
}

func (s *doclangInlineSink) Placeholder(r *model.PlaceholderRun) {
	if r.Equiv != "" {
		s.sb.WriteString(bodyEscaper.Replace(r.Equiv))
	}
}

func (s *doclangInlineSink) flush() {
	for _, v := range slices.Backward(s.open) {
		if v != "" {
			s.sb.WriteString("</" + v + ">")
		}
	}
}

// --- OTSL span-aware table emission ---

// writeTable writes the table that opens at parts[start] and returns the index
// of the part that closes it. The rows are the ones every writer lays out
// (projection.AssembleTable). OTSL has a token for each column of a row: the cell
// itself, <ecel/> where the row has none, <lcel/> for the columns a cell covers
// beside it, and <ucel/> and <xcel/> for what a cell of a row above covers.
func (w *Writer) writeTable(b *strings.Builder, parts []*model.Part, start int) int {
	g, _ := parts[start].Resource.(*model.GroupStart)
	w.openGroup(b, g)
	end, table := projection.AssembleTable(parts, start)
	level := 1 + len(w.groupStack)
	for _, blk := range table.Lead {
		w.writeBlock(b, blk)
	}
	w.flushTableCaption(b, level)

	var rows otslRows
	rows.width = table.Columns
	for _, row := range table.Rows {
		w.padN(b, level)
		rows.write(row.Cells, b, w.writeCell)
		b.WriteString("<nl/>\n")
	}
	w.closeGroup(b)
	return end
}

// otslRows writes the rows of one table from top to bottom.
type otslRows struct {
	width int
	ends  projection.RowEnds
	// open are the cells of the rows above that reach into the next row, from left
	// to right.
	open []openCell
	// steps counts the work, for the tests.
	steps int
}

// openCell is a cell that covers rows more rows below, in the columns from from to
// to, without to.
type openCell struct{ from, to, rows int }

// write writes the tokens of one row. The work follows the cells of the row, the
// ones open above it, and the tokens it writes.
func (o *otslRows) write(cells []projection.TableCell, b *strings.Builder, writeCell func(*strings.Builder, projection.TableCell)) {
	last, filled := 0, 0
	if n := len(o.open); n > 0 {
		last = o.open[n-1].to
	}
	for _, cell := range cells {
		if len(cell.Content) > 0 {
			last = max(last, cell.Column+cell.ColSpan)
			filled++
		}
	}
	last = o.ends.End(filled, last, o.width)

	put := func(token string, from, to int) {
		for range min(to, last) - from {
			b.WriteString(token)
			o.steps++
		}
	}
	open := make([]openCell, 0, len(o.open))
	keep := func(c openCell) {
		if o.steps++; c.rows > 0 {
			open = append(open, c)
		}
	}
	above := o.open
	covered := func(until int) {
		for ; len(above) > 0 && above[0].from < until; above = above[1:] {
			c := above[0]
			put("<ucel/>", c.from, c.from+1)
			put("<xcel/>", c.from+1, c.to)
			c.rows--
			keep(c)
		}
	}
	for _, cell := range cells {
		covered(cell.Column)
		to := cell.Column + cell.ColSpan
		if len(cell.Content) == 0 {
			put("<ecel/>", cell.Column, to)
		} else {
			writeCell(b, cell)
			put("<lcel/>", cell.Column+1, to)
		}
		keep(openCell{cell.Column, to, cell.RowSpan - 1})
	}
	covered(o.width)
	o.open = open
}

// writeCell writes the token of a cell and its text. A cell holds text alone, so
// the texts of several blocks, and of a table or a list inside it, are one.
func (w *Writer) writeCell(b *strings.Builder, cell projection.TableCell) {
	blocks := cell.Blocks()
	bodies := make([]string, len(blocks))
	token := "fcel"
	for i, blk := range blocks {
		bodies[i] = renderXMLBody(w.blockRuns(blk))
		if i == 0 {
			token = roleToOTSLToken(blk)
		}
	}
	fmt.Fprintf(b, "<%s/>%s", token, strings.Join(bodies, " "))
}

// roleToOTSLToken maps a cell block's role + header sub-kind to its OTSL token.
func roleToOTSLToken(blk *model.Block) string {
	if blk.SemanticRole() != model.RoleTableHeader {
		return "fcel"
	}
	switch blk.TableHeaderKind() {
	case model.TableHeaderColumn:
		return "ched"
	case model.TableHeaderRow:
		return "rhed"
	case model.TableHeaderCorner:
		return "corn"
	case model.TableHeaderSection:
		return "srow"
	default:
		return "ched"
	}
}

// --- thread assignment ---

// assignThreads scans the drained Part stream for RelContinues edges and assigns
// a shared <thread> id to every block in each continuation component (the origin
// plus its continuations), so the round-trip re-links them. Components of one
// block (no continuation) get no id.
func (w *Writer) assignThreads(parts []*model.Part) {
	uf := newUnionFind()
	seen := map[string]bool{}
	for _, p := range parts {
		blk, ok := p.Resource.(*model.Block)
		if !ok || p.Type != model.PartBlock {
			continue
		}
		seen[blk.ID] = true
		rel, has := blk.Relations()
		if !has || rel == nil {
			continue
		}
		for _, e := range rel.Relations {
			if e.Type == model.RelContinues && e.Target != "" {
				uf.union(blk.ID, e.Target)
			}
		}
	}
	// Group members by root, then assign ids to multi-member components in a
	// deterministic order (sorted roots) so output is stable.
	groups := map[string][]string{}
	for id := range seen {
		if uf.has(id) {
			root := uf.find(id)
			groups[root] = append(groups[root], id)
		}
	}
	roots := make([]string, 0, len(groups))
	for root := range groups {
		roots = append(roots, root)
	}
	sort.Strings(roots)
	next := 1
	for _, root := range roots {
		if len(groups[root]) < 2 {
			continue
		}
		for _, id := range groups[root] {
			w.threadOf[id] = next
		}
		next++
	}
}

// unionFind is a tiny union-find over block IDs for grouping RelContinues edges.
type unionFind struct{ parent map[string]string }

func newUnionFind() *unionFind { return &unionFind{parent: map[string]string{}} }

func (u *unionFind) has(x string) bool { _, ok := u.parent[x]; return ok }

func (u *unionFind) find(x string) string {
	if _, ok := u.parent[x]; !ok {
		u.parent[x] = x
	}
	for u.parent[x] != x {
		u.parent[x] = u.parent[u.parent[x]]
		x = u.parent[x]
	}
	return x
}

func (u *unionFind) union(a, b string) {
	ra, rb := u.find(a), u.find(b)
	if ra != rb {
		u.parent[ra] = rb
	}
}
