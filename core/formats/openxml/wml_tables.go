// Table structure in WordprocessingML: the w:tbl / w:tr / w:tc group frames
// the parser pushes and pops, the place of every cell in its table with the
// horizontal (w:gridSpan) and vertical (w:vMerge) merges read from a captured
// w:tcPr, and the row-level element dispatch.

package openxml

import (
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// gridSpanRe extracts the w:val of a <w:gridSpan> inside a captured <w:tcPr>.
var gridSpanRe = regexp.MustCompile(`<w:gridSpan[^>]*\bw:val="(\d+)"`)

// gridSpanFromTcPr returns the horizontal cell span declared by a captured
// <w:tcPr> (ECMA-376 §17.4.17 CT_TcPrBase/gridSpan), or 0 when unspecified.
func gridSpanFromTcPr(raw string) int { return gridCount(gridSpanRe, raw) }

// gridBeforeRe and gridAfterRe extract how many grid columns a row leaves out
// before its first cell and after its last (ECMA-376-1 §17.4.15 and §17.4.14),
// from a captured <w:trPr>.
var (
	gridBeforeRe = regexp.MustCompile(`<w:gridBefore[^>]*\bw:val="(\d+)"`)
	gridAfterRe  = regexp.MustCompile(`<w:gridAfter[^>]*\bw:val="(\d+)"`)
)

// gridCount reads the number of grid columns re captures in raw, 0 when it
// states none and never more than the largest table has.
func gridCount(re *regexp.Regexp, raw string) int {
	m := re.FindStringSubmatch(raw)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return min(n, model.MaxTableColumns)
}

// vMergeRe matches a <w:vMerge> inside a captured <w:tcPr>, capturing its
// optional w:val. A bare <w:vMerge/> (no val) means "continue".
var vMergeRe = regexp.MustCompile(`<w:vMerge(?:\s+w:val="([a-z]+)")?\s*/?>`)

// vMergeFromTcPr returns the vertical-merge state of a captured <w:tcPr>
// (ECMA-376 §17.4.85 CT_VMerge): "restart" begins a merge, "continue" (the
// default when w:val is absent) extends the one above, "" when no vMerge.
func vMergeFromTcPr(raw string) string {
	m := vMergeRe.FindStringSubmatch(raw)
	if m == nil {
		return ""
	}
	if m[1] == "restart" {
		return "restart"
	}
	return "continue"
}

// structFrame is one open table-structure group on the parser's stack.
type structFrame struct {
	kind string // "table" | "table-row"
	id   string
}

// wmlTable is what the parser knows of an open table.
type wmlTable struct {
	// group is the table's group, which gets the number of columns once the
	// last row is read.
	group *model.GroupStart
	grid  model.Grid
	cells []*model.CellPosition
	// row counts the rows opened, and columns is how far the widest one
	// reaches. Every row says so itself: its cells, the empty ones too, stand in
	// the file, and w:gridBefore and w:gridAfter count what it leaves out. The
	// w:tblGrid of a generated file often does not match its rows.
	row, columns int
	// rowHeader is set by the open row's <w:trPr><w:tblHeader/>, Word's
	// statement that the row repeats as a header on every page, so its cells
	// take the table-header role rather than the table-cell role.
	rowHeader bool
	// cellCol is the 0-based grid column of the open cell, and cellSpan how many
	// columns it covers. rowAfter is the open row's w:gridAfter.
	cellCol, cellSpan, rowAfter int
	// pendingColSpan and pendingVMerge are the open cell's merges until its
	// first block takes them. pendingVMerge is "restart" where a vertical merge
	// begins and "continue" where the cell belongs to the one above.
	pendingColSpan int
	pendingVMerge  string
	// vmergeOpen maps a grid column to the block that began a vertical merge
	// there, whose RowSpan every "continue" cell below makes longer. The block is
	// held back until the table ends (format.TableSizes.Hold).
	vmergeOpen map[int]*model.StructureAnnotation
	// vMerged is set where the open cell belongs to the one above it.
	vMerged bool
	look    wmlTableStyle
}

func (p *wmlParser) nextGroupID() string {
	p.groupCounter++
	return fmt.Sprintf("tg%d", p.groupCounter)
}

// openTableStruct emits a table/table-row Group (or bumps cell depth) when the
// parser enters a w:tbl / w:tr / w:tc. Additive — no skeleton bytes, so the
// byte-exact round-trip is unaffected. No-op when emitPart is unset.
func (p *wmlParser) openTableStruct(name string) {
	if p.controls == 0 {
		switch name {
		case "tbl":
			p.path.push("table")
		case "tr":
			p.path.push("row")
		case "tc":
			p.path.push("cell")
		}
	}
	if p.emitPart == nil {
		return
	}
	switch name {
	case "tbl":
		if p.sizes != nil {
			p.sizes.Hold()
		}
		id := p.nextGroupID()
		g := &model.GroupStart{ID: id, Name: "table", Type: "table", Properties: map[string]string{}}
		if p.cellDepth > 0 {
			g.Properties[model.PropNestedColumn] = strconv.Itoa(p.cellCol + 1)
		}
		p.structStack = append(p.structStack, structFrame{kind: "table", id: id})
		p.emitPart(&model.Part{Type: model.PartGroupStart, Resource: g})
		p.outer = append(p.outer, p.wmlTable)
		under := shade{}
		if p.looks != nil && p.cellDepth > 0 && p.group != nil {
			under = p.cellLook().cell.over(p.look.under)
		}
		p.wmlTable = wmlTable{group: g, cellSpan: 1, vmergeOpen: map[int]*model.StructureAnnotation{}}
		p.openTableLook(under)
	case "tr":
		id := p.nextGroupID()
		p.structStack = append(p.structStack, structFrame{kind: "table-row", id: id})
		p.emitPart(&model.Part{Type: model.PartGroupStart, Resource: &model.GroupStart{ID: id, Name: "table-row", Type: "table-row"}})
		p.row++
		p.cellCol, p.rowAfter = 0, 0
		p.rowHeader = false
		p.look.lastRow = false
	case "tc":
		p.cellDepth++
		p.pendingColSpan = 0 // a fresh cell; its tcPr (if any) sets the span
		p.pendingVMerge = ""
		p.cellSpan = 1
		p.vMerged = false
		p.look.cellProps, p.look.cellRead, p.look.cellText = "", false, false
	}
}

// openRowProps reads the open row's captured w:trPr.
func (p *wmlParser) openRowProps(raw string) {
	p.rowHeader = trPrHasHeader(raw)
	p.cellCol = gridCount(gridBeforeRe, raw)
	p.rowAfter = gridCount(gridAfterRe, raw)
	p.look.lastRow = inLastRow(raw)
}

// openCellProps reads the open cell's captured w:tcPr. A cell that continues a
// vertical merge makes the cell above longer, and any other cell ends a merge in
// its column. One that begins a merge is registered by its first block
// (placeInCell), which holds the RowSpan to grow.
func (p *wmlParser) openCellProps(raw string) {
	p.pendingColSpan = gridSpanFromTcPr(raw)
	p.cellSpan = max(1, p.pendingColSpan)
	p.pendingVMerge = vMergeFromTcPr(raw)
	p.vMerged = p.pendingVMerge == "continue"
	p.look.cellProps = raw
	if p.pendingVMerge != "continue" {
		delete(p.vmergeOpen, p.cellCol)
	} else if s := p.vmergeOpen[p.cellCol]; s != nil {
		s.RowSpan++
	}
}

// placeInCell records where in its table a block sits, and gives the first block
// of the cell the cell's merges. A drawing's name or alt text takes the place
// alone, because no surface draws it.
func (p *wmlParser) placeInCell(block *model.Block) {
	if p.cellDepth == 0 || p.group == nil {
		return
	}
	columns := p.pendingColSpan
	if projection.IsMetadata(block) {
		columns = 0
	}
	p.grid.PlaceMerged(block, p.row, p.cellCol+1, columns, 1)
	s, ok := block.Structure()
	if !ok || s == nil {
		return
	}
	if s.Cell != nil {
		p.cells = append(p.cells, s.Cell)
	}
	if projection.IsMetadata(block) {
		return
	}
	p.look.cellText = true
	switch p.pendingVMerge {
	case "restart":
		s.RowSpan = max(s.RowSpan, 1)
		p.vmergeOpen[p.cellCol] = s
	case "continue":
		// A continuation that is not empty: its content belongs to the cell
		// above, so mark it for the table assemblers to drop.
		block.SetProperty(model.PropTableVMerge, "continue")
	}
	p.pendingColSpan, p.pendingVMerge = 0, ""
}

// closeTableStruct closes the matching table/table-row Group (or drops cell
// depth) when the parser leaves a w:tbl / w:tr / w:tc. Driven from the single
// main-loop EndElement site, through which every such close flows.
func (p *wmlParser) closeTableStruct(name string) {
	if p.controls == 0 {
		switch name {
		case "tbl":
			p.path.pop("table")
		case "tr":
			p.path.pop("row")
		case "tc":
			p.path.pop("cell")
		}
	}
	if p.emitPart == nil {
		return
	}
	switch name {
	case "tbl", "tr":
		kind := "table"
		if name == "tr" {
			kind = "table-row"
		}
		n := len(p.structStack)
		if n == 0 || p.structStack[n-1].kind != kind {
			return
		}
		if name == "tr" {
			p.columns = max(p.columns, p.cellCol+p.rowAfter)
		} else {
			p.closeTable()
		}
		f := p.structStack[n-1]
		p.structStack = p.structStack[:n-1]
		p.emitPart(&model.Part{Type: model.PartGroupEnd, Resource: &model.GroupEnd{ID: f.id}})
		if name == "tbl" && p.sizes != nil {
			p.sizes.Release()
		}
	case "tc":
		if p.cellDepth > 0 {
			p.cellDepth--
		}
		if p.group != nil {
			p.closeCellLook()
		}
		// Advance the column cursor past this cell. A file can claim any span.
		p.cellCol = min(p.cellCol+p.cellSpan, model.MaxTableColumns)
		p.cellSpan = 1
	}
}

// closeTable writes the width of the table that ends on its group and its cells,
// and returns to the table around it.
func (p *wmlParser) closeTable() {
	columns := min(p.columns, model.MaxTableColumns)
	p.group.Properties[model.PropTableColumns] = strconv.Itoa(columns)
	for _, cell := range p.cells {
		cell.Columns = columns
	}
	if n := len(p.outer); n > 0 {
		p.wmlTable, p.outer = p.outer[n-1], p.outer[:n-1]
	}
}

// handleTableRow processes a <w:tr> start element, deciding whether the
// entire row should be dropped because <w:trPr> carries a <w:del> child
// (revision tracking, ECMA-376 Part 1 §17.13.5.13). When a row-deletion
// marker is found AND AutomaticallyAcceptRevisions is true, the helper
// drains tokens through the matching </w:tr> end and emits no skeleton.
//
// If the row is NOT a deletion candidate, the helper emits the <w:tr>
// start element, any whitespace/comments seen before the first child,
// and then either the <w:trPr> raw bytes (if present) or the first
// non-trPr child (re-dispatched). The caller's outer loop continues
// reading the rest of the row's cell content.
//
// Mirrors upstream Okapi StyledTextPart.process() lines 530-551
// (revisionPropertyTableRowDeletedSkippableElements + delayedTableMarkup
// removal) and lines 515-528
// (revisionPropertyTableRowInsertedSkippableElements drain-only).
func (p *wmlParser) handleTableRow(d *rawDecoder, start xml.StartElement) error {
	// The row's own start tag, kept so the skeleton can replay it once the
	// row is known not to be a deleted one.
	p.names().register(start.Attr)
	startRaw := d.RawString()

	// Peek at the first child token. Per ECMA-376 §17.4.79 (CT_Row),
	// the row's child sequence is tblPrEx? trPr? content* — so trPr
	// is at most the second child. We tolerate an optional tblPrEx
	// preceding it. Whitespace between elements is preserved in the
	// skeleton so we capture it as we go.
	var pending []string // serialised whitespace / comments seen before first child

	emitPending := func() {
		for _, s := range pending {
			p.skelText(s)
		}
	}

	// Drain to matching </w:tr> end without emitting anything.
	skipRowToEnd := func() error {
		depth := 1
		for depth > 0 {
			tok, err := d.Token()
			if err != nil {
				return err
			}
			switch tt := tok.(type) {
			case xml.StartElement:
				if tt.Name.Local == "tr" {
					depth++
				}
			case xml.EndElement:
				if tt.Name.Local == "tr" {
					depth--
				}
			}
		}
		return nil
	}

	for {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch tt := tok.(type) {
		case xml.CharData, xml.Comment:
			// Held as source bytes, so the whitespace and the comment go
			// back exactly as they were written.
			pending = append(pending, d.RawString())
		case xml.StartElement:
			// Found the first child element.
			if tt.Name.Local == "trPr" {
				// Capture raw and inspect for a top-level <w:del> child.
				raw, err := captureRawElement(d, tt)
				if err != nil {
					return err
				}
				if trPrHasRowDeletion(raw) {
					// Drain the rest of the row and emit nothing. A replay
					// region open across the row would put it back.
					if p.regionOpen {
						p.regionEligible = false
					}
					return skipRowToEnd()
				}
				// Not a deleted row — emit row start, any pending
				// whitespace/comments, then the trPr raw. Caller
				// continues normal processing for the rest of the row.
				p.skelWriteString(startRaw)
				p.openTableStruct("tr")
				p.openRowProps(raw)
				emitPending()
				p.skelText(raw)
				return nil
			}
			// First child wasn't trPr — could be tblPrEx or a content
			// cell (no row-property block at all). Either way, the
			// row carries no row-revision marker; emit row start, any
			// pending whitespace, the child start element, then
			// hand back to the outer loop.
			p.skelWriteString(startRaw)
			p.openTableStruct("tr")
			emitPending()
			return p.dispatchInRow(d, tt)
		case xml.EndElement:
			// Empty row (no children at all). Emit row start and
			// row end, return — caller continues.
			p.skelWriteString(startRaw)
			emitPending()
			p.skelWriteEndElement(d)
			return nil
		}
	}
}

// dispatchInRow forwards a start element seen as the first non-trPr
// child of <w:tr> to the appropriate parsePart handler. Mirrors the
// switch in parsePart for the elements that legitimately appear inside
// a row (typically <w:tc> via the default branch, or another
// <w:trPr>-less child).
func (p *wmlParser) dispatchInRow(d *rawDecoder, t xml.StartElement) error {
	switch t.Name.Local {
	case "sdt":
		// The cells of a content control that a row without properties starts
		// with are cells of that row, unless the row is in a control itself.
		p.skelWriteStartElement(d, t)
		if p.controls > 0 {
			p.controls++
		}
	case "tcPr":
		raw, err := captureRawElement(d, t)
		if err != nil {
			return err
		}
		p.skelText(raw)
	case "tc":
		// First cell of an accept-revisions row: track cell depth so its
		// paragraphs tag RoleTableCell (the matching close flows through the
		// main-loop EndElement site).
		p.skelWriteStartElement(d, t)
		p.openTableStruct("tc")
	default:
		p.skelWriteStartElement(d, t)
	}
	return nil
}

// trPrHasRowDeletion reports whether raw (the captured XML of a
// <w:trPr> element) contains a top-level <w:del> child — the row
// deletion revision marker per ECMA-376 Part 1 §17.13.5.13. Top-level
// is determined by a single-element-deep scan: the marker appears as
// a direct child of <w:trPr>, not inside any nested element. The
// scan tolerates whitespace, attribute variations, and self-closing
// or open/close empty forms.
//
// Mirrors upstream Okapi's
// SkippableElement.RevisionProperty.TABLE_ROW_DELETED entry
// (SkippableElement.java line 245) keyed on QName "del" with
// parent QName "trPr" via
// SkippableElements.RevisionProperty.CONTEXT_AWARE_REVISION_SKIPPABLE_ELEMENTS
// (SkippableElements.java line 528-531).
func trPrHasRowDeletion(raw string) bool {
	// Strip the outer <w:trPr ...> and </w:trPr> wrapper, then scan
	// only the immediate-child layer for <w:del. We use a simple
	// depth tracker since the trPr content is small (revision
	// markers, height, cantSplit, etc.) and rarely deeply nested.
	dec := newRawDecoderString(raw)
	depth := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch tt := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 2 && tt.Name.Local == "del" {
				return true
			}
		case xml.EndElement:
			depth--
			if depth == 0 {
				return false
			}
		}
	}
}

// tblHeaderRE matches a <w:tblHeader> row property with its attribute list.
var tblHeaderRE = regexp.MustCompile(`<w:tblHeader\b([^>]*)>`)

// onOffValRE picks the w:val out of a raw attribute list.
var onOffValRE = regexp.MustCompile(`\bw:val="([^"]*)"`)

// trPrHasHeader reports whether the captured XML of a <w:trPr> marks the row as
// a header row (ECMA-376-1 §17.4.49): a <w:tblHeader/> whose w:val is absent or
// on.
func trPrHasHeader(raw string) bool {
	m := tblHeaderRE.FindStringSubmatch(raw)
	if m == nil {
		return false
	}
	v := onOffValRE.FindStringSubmatch(m[1])
	if v == nil {
		return true
	}
	return onOffValue(v[1])
}

// tblHeaderOn reads a <w:tblHeader> start element's w:val the same way.
func tblHeaderOn(t xml.StartElement) bool {
	for _, a := range t.Attr {
		if a.Name.Local == "val" {
			return onOffValue(a.Value)
		}
	}
	return true
}

// onOffValue interprets an ST_OnOff value (ECMA-376-1 §17.17.4).
func onOffValue(v string) bool {
	switch v {
	case "0", "false", "off":
		return false
	}
	return true
}
