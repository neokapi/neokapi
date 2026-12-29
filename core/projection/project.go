package projection

import (
	"strconv"

	"github.com/neokapi/neokapi/core/model"
)

// ProjectBlock projects a single Block to a render-AST leaf node — the
// block-first primitive of the projection layer. The result is a *fragment*: a
// table-cell projects to a table-cell node (valid only inside a row), a heading
// to a heading node, a list-item to a list-item node. A document serializer
// composes fragments inside the structural containers ProjectStream builds; a
// per-block consumer (kapi inspect --render, the convert-lab Blocks tab,
// per-block preview) renders the fragment directly within scaffolding it owns.
//
// Role resolution mirrors the writers' established chain: the canonical
// SemanticRole, falling back to the format-specific Block.Type. The full block
// is read (Properties, structure spans, geometry) so a tier-2 serializer can
// source format-specialized detail from the model rather than a foreign skeleton.
func ProjectBlock(b *model.Block) *RenderNode {
	role := b.SemanticRole()
	if role == "" {
		role = b.Type
	}
	n := &RenderNode{
		Role:    role,
		Runs:    DisplayRuns(b, b.SourceRuns()),
		BlockID: b.ID,
		Props:   nonEmptyProps(b.Properties),
	}
	if s, ok := b.Structure(); ok && s != nil {
		n.Level, n.Marker = s.Level, b.ListMarker()
		if at := b.TablePlace(); at.Columns > 1 || at.Rows > 1 {
			n.ColSpan, n.RowSpan = at.Columns, at.Rows
		}
	}
	if role == model.RoleTableHeader {
		n.Header = true
	}
	if g, ok := b.Geometry(); ok && g != nil {
		n.Geometry = g
	}
	if a := b.Appearance(); !a.IsZero() {
		n.Appearance = &a
	}
	// A cell's display replaces its runs, so nothing can point into them.
	if _, ok := b.Properties[model.PropCellDisplay]; !ok {
		n.Looks = b.TextLooks()
	}
	return n
}

// frame is one open container on the projection walk stack. node is where
// children attach; kind drives how matching End parts close it. A "layer" frame
// is transparent — its node is the enclosing container, so blocks inside an
// embedded-content layer attach to the layer's parent in the render tree.
type frame struct {
	node *RenderNode
	kind string // document | layer | table | table-row | list | group
	// columns is how many columns an open table states, 0 for none, and fills
	// are the colours of its empty cells.
	columns int
	fills   []model.BlankFill
}

// ProjectStream walks a Part stream (document order, as a reader emits it) once
// and assembles the normalized render AST rooted at a RoleDocument node. It is
// the generative-projection counterpart of editor.BuildContentTree: where that
// preserves the raw Layer/Group/Block anatomy for inspection, this normalizes it
// into a render model — tables as rows-of-cells, lists as items, headings with
// levels — that every serializer and the preview render identically.
//
// Table topology is taken from the canonical group shape (GroupStart Type
// "table" → "table-row" → cells, as the docling/asciidoc/csv/doclang readers and
// the normalized markdown reader emit). A run of bare table-cell blocks with no
// enclosing row group is tolerated via a best-effort flat-cell fallback (see
// flushFlatCells) so an un-normalized reader degrades to a single-row table
// rather than to standalone paragraphs.
//
// Skeleton replay is a separate path and never calls this; ProjectStream is the
// generative path only.
func ProjectStream(parts []*model.Part) *RenderNode {
	root := &RenderNode{Role: RoleDocument}
	stack := []frame{{node: root, kind: "document"}}

	cur := func() *frame { return &stack[len(stack)-1] }
	attach := func(n *RenderNode) { cur().node.Children = append(cur().node.Children, n) }
	push := func(n *RenderNode, kind string) { stack = append(stack, frame{node: n, kind: kind}) }
	// places is the cell a node stands in, for the nodes whose reader recorded
	// one.
	places := map[*RenderNode]model.CellPosition{}
	// pendingCells buffers a run of bare table-cell blocks under the current
	// container so flushFlatCells can wrap them into a synthetic table once the
	// run ends (a non-cell part, or the container closing).
	var pendingCells []*RenderNode
	flush := func() {
		if len(pendingCells) == 0 {
			return
		}
		attach(flushFlatCells(pendingCells, places))
		pendingCells = nil
	}
	// popUntil closes frames down to (and including) the innermost frame of one
	// of the given kinds, flushing any pending flat cells first.
	popGroup := func() {
		flush()
		if len(stack) > 1 && cur().kind != "document" && cur().kind != "layer" {
			if cur().kind == "table" {
				layOutNode(cur().node, cur().columns, places, cur().fills)
			}
			stack = stack[:len(stack)-1]
		}
	}

	for _, p := range parts {
		if p == nil || p.Resource == nil {
			continue
		}
		switch p.Type {
		case model.PartLayerStart:
			// Transparent: a layer groups structurally but does not render as a
			// node. Children attach to the enclosing container.
			push(cur().node, "layer")

		case model.PartLayerEnd:
			flush()
			if len(stack) > 1 && cur().kind == "layer" {
				stack = stack[:len(stack)-1]
			}

		case model.PartGroupStart:
			g, ok := p.Resource.(*model.GroupStart)
			if !ok {
				continue
			}
			flush()
			node, kind := groupNode(g)
			attach(node)
			push(node, kind)
			if kind == "table" {
				cur().columns = g.TableColumns()
				places[node] = model.CellPosition{Column: g.NestedColumn()}
			}

		case model.PartGroupEnd:
			popGroup()

		case model.PartBlock:
			b, ok := p.Resource.(*model.Block)
			if !ok {
				continue
			}
			if s, ok := b.Structure(); ok && s != nil && s.Cell != nil && len(s.Cell.Blanks) > 0 {
				for i := len(stack) - 1; i > 0; i-- {
					if stack[i].kind == "table" {
						stack[i].fills = append(stack[i].fills, s.Cell.Blanks...)
						break
					}
				}
			}
			// Drop a cell that only continues a vertical merge from above — the
			// originating cell's RowSpan already covers this position.
			if b.Properties[model.PropTableVMerge] == "continue" {
				continue
			}
			if IsMetadata(b) {
				continue
			}
			n := ProjectBlock(b)
			if at := positionOf(b); at.Column > 0 {
				places[n] = at
				// A list or a quote in a cell stands where its first block does.
				for i := len(stack) - 1; i > 0 && (stack[i].kind == "list" || stack[i].kind == "group"); i-- {
					if _, placed := places[stack[i].node]; placed {
						break
					}
					places[stack[i].node] = at
				}
			}
			// A bare table cell whose enclosing frame is not a row means the
			// reader did not emit row groups; buffer it for flat-cell assembly.
			if isCellRole(n.Role) && cur().kind != "table-row" {
				pendingCells = append(pendingCells, n)
				continue
			}
			flush()
			attach(n)

		// Data and Media parts carry no generative render content (skeleton /
		// binary); the projection skips them. The preview surfaces media via the
		// content tree's Media leaves, not the render AST.
		case model.PartData, model.PartMedia:
			continue
		}
	}
	// Close out any trailing buffered cells.
	if len(pendingCells) > 0 {
		root.Children = append(root.Children, flushFlatCells(pendingCells, places))
	}
	return root
}

// positionOf is the cell a block stands in, with the zero Column where its reader
// recorded none.
func positionOf(b *model.Block) model.CellPosition {
	at := b.TablePlace()
	p := model.CellPosition{Row: at.Row, Column: at.Column}
	if s, ok := b.Structure(); ok && s != nil && s.Cell != nil {
		p.Columns = s.Cell.Columns
	}
	return p
}

// layOutNode puts what stands in every row of a table into cells, and a blank
// cell wherever the row has none (layOut), so a row's children are its cells in
// order. A cell of one block is that block's own node; the node of any other
// cell has the content as its children, and a blank one has nothing. columns is
// how many the table states, places what the readers recorded, and fills the
// colours of the empty cells.
func layOutNode(table *RenderNode, columns int, places map[*RenderNode]model.CellPosition, fills []model.BlankFill) {
	var rows []*RenderNode
	var slots [][]slot
	for _, row := range table.Children {
		if row.Role != RoleTableRow {
			continue
		}
		line := make([]slot, len(row.Children))
		for i, n := range row.Children {
			line[i] = slot{column: places[n].Column, colSpan: n.ColSpan, rowSpan: n.RowSpan}
		}
		rows, slots = append(rows, row), append(slots, line)
	}
	_, laid := layOut(columns, slots, fills...)
	for r, across := range laid {
		in := rows[r].Children
		cells := make([]*RenderNode, 0, len(across))
		for _, at := range across {
			cell := &RenderNode{Role: model.RoleTableCell}
			if at.fill.Value != "" {
				cell.Appearance = &model.AppearanceAnnotation{CellBackground: at.fill}
			}
			if len(at.slots) == 1 && isCellRole(in[at.slots[0]].Role) {
				cell = in[at.slots[0]]
			} else {
				for _, i := range at.slots {
					n := in[i]
					if n.Header {
						cell.Role, cell.Header = model.RoleTableHeader, true
					}
					if isCellRole(n.Role) {
						n.Role, n.Header = model.RoleParagraph, false
					}
					n.ColSpan, n.RowSpan = 0, 0
					// The colour of the cell goes from its texts to the cell.
					if a := n.Appearance; a != nil && a.CellBackground.Value != "" {
						if cell.Appearance == nil {
							cell.Appearance = &model.AppearanceAnnotation{CellBackground: a.CellBackground}
						}
						if a.CellBackground = (model.Color{}); a.IsZero() {
							n.Appearance = nil
						}
					}
					cell.Children = append(cell.Children, n)
				}
			}
			cell.ColSpan, cell.RowSpan = 0, 0
			if at.colSpan > 1 {
				cell.ColSpan = at.colSpan
			}
			if at.rowSpan > 1 {
				cell.RowSpan = at.rowSpan
			}
			cells = append(cells, cell)
		}
		rows[r].Children = cells
	}
}

// groupNode maps a GroupStart to its render node and stack kind. Table and list
// groups become topology-bearing nodes; any other group type is preserved as a
// generic structural node under its own role name (section, picture, …).
func groupNode(g *model.GroupStart) (*RenderNode, string) {
	switch g.Type {
	case model.RoleTable:
		return &RenderNode{Role: model.RoleTable, BlockID: g.ID}, "table"
	case RoleTableRow:
		return &RenderNode{Role: RoleTableRow, BlockID: g.ID}, "table-row"
	case model.RoleList, "ordered-list", "unordered-list":
		return &RenderNode{Role: model.RoleList, BlockID: g.ID, Ordered: g.Type == "ordered-list"}, "list"
	default:
		return &RenderNode{Role: g.Type, BlockID: g.ID, Props: nonEmptyProps(g.Properties)}, "group"
	}
}

// flushFlatCells wraps a run of bare table-cell nodes (a reader that did not emit
// row groups) into a table. Without row-group delimiters the row topology is not
// recoverable from the block stream alone, so this is best-effort: cells split
// into rows on the place or the row hint a cell carries, else collapse to a
// single row. Readers should emit table/table-row groups (the canonical shape)
// to get faithful multi-row tables; this keeps an un-normalized reader from
// degrading all the way to standalone paragraphs.
func flushFlatCells(cells []*RenderNode, places map[*RenderNode]model.CellPosition) *RenderNode {
	table := &RenderNode{Role: model.RoleTable}
	var row *RenderNode
	lastRow := ""
	for _, c := range cells {
		rk, hasHint := c.Props[propFlatRow]
		if at := places[c]; !hasHint && at.Row > 0 {
			rk, hasHint = strconv.Itoa(at.Row), true
		}
		if row == nil || (hasHint && rk != lastRow) {
			row = &RenderNode{Role: RoleTableRow}
			table.Children = append(table.Children, row)
			lastRow = rk
		}
		row.Children = append(row.Children, c)
	}
	layOutNode(table, places[cells[0]].Columns, places, nil)
	return table
}

// PropFlatRow is the optional per-cell row-index hint a reader may stamp on a
// flat (un-grouped) table cell so flat-cell assembly can recover rows. A reader
// that knows each cell's address but does not bracket rows (a spreadsheet
// worksheet, whose rows are an addressing fact rather than a markup container)
// stamps this instead, and every consumer of the flat-cell path recovers the
// same grid from it.
const PropFlatRow = "table.row"

// propFlatRow is the package-internal spelling of PropFlatRow.
const propFlatRow = PropFlatRow

func isCellRole(role string) bool {
	return role == model.RoleTableCell || role == model.RoleTableHeader
}

// nonEmptyProps returns props, or nil when empty, so a node omits an empty map.
func nonEmptyProps(props map[string]string) map[string]string {
	if len(props) == 0 {
		return nil
	}
	return props
}
