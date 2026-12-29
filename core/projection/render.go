package projection

import "github.com/neokapi/neokapi/core/model"

// RoleTableRow is the projection-tree role for a table row. The content model
// has no first-class table-row Block role (rows are carried as GroupStart parts
// with Type "table-row", or inferred from a flat run of table-cell blocks); the
// projection tree makes the row an explicit structural node so every serializer
// renders rows the same way. RoleDocument is the synthetic root.
const (
	RoleDocument = "document"
	RoleTableRow = "table-row"
)

// RenderNode is one node in the normalized render AST (see package doc). A node
// is either structural (carries Children: document, table, table-row, list) or a
// leaf (carries Runs: paragraph, heading, table-cell, list-item, code, …).
// Roles are the canonical model.Role* vocabulary plus the two projection-local
// roles above; unknown roles are permitted and degrade to a generic block.
// The JSON tags make RenderNode the wire form shipped over the anatomy/inspect
// boundary (ContentTree.Render): the TS preview kit consumes this projected tree
// directly instead of re-deriving structure from the content tree. Runs marshal
// to the same discriminated-union shape the preview already reads on
// ContentNode.source, so the existing TS Run type applies unchanged.
type RenderNode struct {
	// Role is the canonical semantic role (model.Role* or a projection role).
	Role string `json:"role,omitempty"`
	// Level is the heading level (1–6) or list nesting depth; 0 when n/a.
	Level int `json:"level,omitempty"`
	// Runs is the inline content of a leaf node (paragraph/heading/cell/list
	// item/caption/code). Structural nodes leave it nil.
	Runs []model.Run `json:"runs,omitempty"`
	// Children are the structural children (rows of a table, items of a list,
	// cells of a row, blocks of the document).
	Children []*RenderNode `json:"children,omitempty"`

	// Props carries the source block's Properties verbatim (code.language,
	// table.header-kind, checkbox.checked, picture.subclass, …) so a tier-2
	// serializer can read format-specialized detail from the model rather than a
	// foreign skeleton. Nil when the block had none.
	Props map[string]string `json:"props,omitempty"`
	// Geometry is the optional spatial anchor (layout view / layout-target
	// serializers); nil for reflowable content.
	Geometry *model.GeometryAnnotation `json:"geometry,omitempty"`

	// ColSpan / RowSpan are the merged-cell extents, meaningful only for
	// table-cell / table-header nodes. 0 or 1 = a normal single cell. The cells
	// of a row fill it: a cell with no text, or a place where the document has no
	// cell, is a table-cell node with no BlockID, no Runs and no Children. A cell
	// that holds several blocks, or a table, has them as its Children.
	ColSpan int `json:"colSpan,omitempty"`
	RowSpan int `json:"rowSpan,omitempty"`
	// Header marks a header cell (RoleTableHeader). HeaderKind (PropTableHeaderKind)
	// names the OTSL sub-kind when known.
	Header bool `json:"header,omitempty"`
	// Ordered marks an ordered (numbered) list; meaningful only on RoleList.
	Ordered bool `json:"ordered,omitempty"`
	// Marker is the number the document shows before a list item, such as "3." or
	// "b)". It is empty for an item with a bullet. A preview draws it.
	Marker string `json:"marker,omitempty"`

	// Appearance is how the text of a node looks in the document, and on a cell
	// the colour of the cell (CellBackground). Looks are the parts of Runs that
	// look different. Both are colours and names, never markup, and nil for text
	// that looks like the rest of its document. A preview draws them; a serializer
	// leaves them out.
	Appearance *model.AppearanceAnnotation `json:"appearance,omitempty"`
	Looks      []model.TextLook            `json:"looks,omitempty"`

	// BlockID is the source block's ID, carried so the preview can anchor
	// run-indexed overlays and so inspect can cross-reference the content tree.
	BlockID string `json:"blockId,omitempty"`
}

// IsLeaf reports whether the node carries inline content rather than structural
// children. A node with neither (an empty paragraph) is still a leaf.
func (n *RenderNode) IsLeaf() bool { return len(n.Children) == 0 }

// HeaderKind returns the OTSL header sub-kind of a header cell (column/row/
// corner/section), or "" when unset or not a header.
func (n *RenderNode) HeaderKind() string {
	if n == nil || n.Props == nil {
		return ""
	}
	return n.Props[model.PropTableHeaderKind]
}

// Text returns the plain-text flattening of a leaf node's runs (text runs only;
// inline codes contribute nothing), a convenience for plaintext serialization
// and tests. Structural nodes return "".
func (n *RenderNode) Text() string {
	if n == nil {
		return ""
	}
	return model.RunsText(n.Runs)
}

// Leaves are the nodes with content under n, in order, or n itself when it has no
// children. A blank cell has none.
func (n *RenderNode) Leaves() []*RenderNode {
	if n == nil || n.IsLeaf() && len(n.Runs) == 0 {
		return nil
	}
	if n.IsLeaf() {
		return []*RenderNode{n}
	}
	var leaves []*RenderNode
	for _, c := range n.Children {
		leaves = append(leaves, c.Leaves()...)
	}
	return leaves
}

// TableNodeCell is a cell of a table's render tree and the column it starts in,
// from 0.
type TableNodeCell struct {
	Node   *RenderNode
	Column int
}

// TableCells are the cells of a table's rows, and how many columns the table
// has. A column that a merged cell covers from above has no cell in the row.
func TableCells(table *RenderNode) (rows [][]TableNodeCell, width int) {
	slots := make([][]slot, len(table.Children))
	for r, row := range table.Children {
		slots[r] = make([]slot, len(row.Children))
		for i, c := range row.Children {
			slots[r][i] = slot{colSpan: c.ColSpan, rowSpan: c.RowSpan}
		}
	}
	width, laid := layOut(0, slots)
	rows = make([][]TableNodeCell, len(laid))
	for r, across := range laid {
		for _, at := range across {
			for _, i := range at.slots {
				rows[r] = append(rows[r], TableNodeCell{Node: table.Children[r].Children[i], Column: at.column})
			}
		}
	}
	return rows, width
}

// Walk visits n and every descendant in pre-order, invoking fn on each. A fn
// returning false prunes that node's subtree.
func (n *RenderNode) Walk(fn func(*RenderNode) bool) {
	if n == nil || !fn(n) {
		return
	}
	for _, c := range n.Children {
		c.Walk(fn)
	}
}
