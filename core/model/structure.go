package model

import "strconv"

// Structural metadata layer (WS1 of the Docling/DocLang scope).
//
// A document's logical structure (each block's role, page position and layout
// layer) is carried as two block-scoped stand-off payloads rather than
// top-level Block fields. Both ride the payload
// registry (annotation_registry.go), so they serialize over every
// annotation-aware path with no protobuf or KBF schema change. Readers fill
// them where the format carries the information, the Docling/DocLang path
// fills them from structure and provenance, and writers and the visual editor
// read them.
//
// The Role* and Layer* constants below are the canonical values, aligned with
// the DocLang taxonomy. Unknown values are permitted.

// Block-scoped annotation keys for the structural layer.
const (
	// AnnoStructure carries a *StructureAnnotation (role, plane, visibility, level).
	AnnoStructure = "structure"
	// AnnoGeometry carries a *GeometryAnnotation (page + bounding box), the
	// spatial anchor facet, for content from a rendered medium.
	AnnoGeometry = "geometry"
	// AnnoTiming carries a *TimingAnnotation (time span), the temporal anchor
	// facet, for content from timed media (audio, video).
	AnnoTiming = "timing"
	// AnnoRelations carries a *RelationAnnotation (cross-block edges: a caption's
	// figure, a footnote's marker, a label's field, a trigger's modal).
	AnnoRelations = "relations"
)

// Normalized semantic roles. Aligned with the DocLang / DoclingDocument
// taxonomy so a reader, the editor, an exporter, and a DocLang writer all speak
// the same role names. The set is open; these are the canonical values.
const (
	RoleParagraph   = "paragraph"
	RoleTitle       = "title"
	RoleHeading     = "heading"
	RoleCaption     = "caption"
	RoleFootnote    = "footnote"
	RoleList        = "list"
	RoleListItem    = "list-item"
	RoleTable       = "table"
	RoleTableCell   = "table-cell"
	RoleTableHeader = "table-header"
	RoleCode        = "code"
	RoleFormula     = "formula"
	RolePicture     = "picture"
	RolePageHeader  = "page-header"
	RolePageFooter  = "page-footer"
	RoleFormField   = "form-field"
	RoleSection     = "section"
	RoleIndex       = "index"  // a table of contents / index / glossary (DocLang <index>; OTSL-celled like a table)
	RoleMarker      = "marker" // a visible list/field glyph or number (DocLang <marker>)

	// Forms cluster, the canonical roles for AcroForm-style key/value/hint
	// fields (DocLang field_region/field_heading/field_item/key/value/hint/
	// checkbox). RoleFormField stays the coarse catch-all; these name the parts.
	RoleFieldRegion  = "field-region"  // a form-scoping container (DocLang <field_region>)
	RoleFieldHeading = "field-heading" // a heading scoped inside a field region (DocLang <field_heading>)
	RoleFieldItem    = "field-item"    // one key/value grouping inside a field region (DocLang <field_item>)
	RoleKey          = "key"           // a field's key/label text (DocLang <key>)
	RoleValue        = "value"         // a field's value text, read-only or fillable (DocLang <value>)
	RoleHint         = "hint"          // guidance text for a fillable field (DocLang <hint>)
	RoleCheckbox     = "checkbox"      // a selection control with a checked state (DocLang <checkbox>)
)

// Block.Properties convention keys for fine subtype / form state that has no
// typed home on StructureAnnotation but is faithfully carried as a string
// property. These are an open, normalized convention, readers populate them,
// writers and the editor consume them. Boolean-valued keys use "true"/"false".
const (
	// PropCheckboxChecked is "true" when a RoleCheckbox block is selected
	// (DocLang <checkbox class="selected">), "false"/absent when unselected.
	PropCheckboxChecked = "checkbox.checked"
	// PropFieldFillable is "true" when a RoleValue block is an editable/fillable
	// field, "false"/absent when read-only (DocLang <value class="fillable">).
	PropFieldFillable = "field.fillable"
	// PropCodeLanguage is the canonical programming-language key for code content
	// (DocLang <code> with a <label value="Python">; GitHub Linguist keys). A
	// do-not-translate / syntax-relevant signal for localization. On a RoleCode
	// block it is set/read via SetCodeLanguage/CodeLanguage; the same key names
	// the language on a non-extracted "code-block" Data part. It supersedes the
	// former format-local "language" property.
	PropCodeLanguage = "code.language"
	// PropPictureSubclass is the fine subclass of a RolePicture block, e.g. a
	// chart kind (bar/pie/line/…) (DocLang <picture class="chart"> + <label>).
	PropPictureSubclass = "picture.subclass"
	// PropTableHeaderKind names the OTSL header sub-kind of a RoleTableHeader
	// cell: TableHeaderColumn (ched), TableHeaderRow (rhed), TableHeaderCorner
	// (corn), or TableHeaderSection (srow). Absent = an unqualified header.
	PropTableHeaderKind = "table.header-kind"
	// PropContainerEntry is the slash-separated path of the archive entry a block
	// was read from, when the source document is a container (ZIP/TAR). The
	// archive reader stamps it on every block so consumers can attribute content
	// to `<archive>!<entry>` (the bang locator, AD-026 §6) without tracking the
	// enclosing child layer. Absent for blocks from a plain (non-container) file.
	PropContainerEntry = "container.entry"
	// PropTableVMerge marks a table cell that continues a vertical merge from the
	// cell above ("continue"): its content belongs to that cell, whose RowSpan
	// already covers this position, so the table assemblers drop it. The
	// originating cell carries the resolved RowSpan, not this property.
	PropTableVMerge = "table.vmerge"
	// PropCellDisplay is the text a spreadsheet value cell shows once its
	// number format is applied: the serial 44197 under mm-dd-yy is "01-01-21",
	// 0.125 under 0.0% is "12.5%", the boolean 1 is "TRUE". A reader stamps it
	// beside the raw stored value, which stays in the source runs so the
	// round-trip is untouched; the structural writers and the preview render
	// this text in the cell's place (projection.DisplayRuns). Absent on a text
	// cell and on a cell whose reader knows no format.
	PropCellDisplay = "cell.display"
	// PropCellFormat is the number-format code PropCellDisplay was rendered
	// with ("0.00%", "mm-dd-yy", "General"), so a consumer can tell why the
	// display differs from the value.
	PropCellFormat = "cell.format"
)

// OTSL table-header sub-kinds, the values PropTableHeaderKind takes. DocLang
// distinguishes column (ched), row (rhed), corner (corn), and section (srow)
// headers; the coarse RoleTableHeader role plus this property names which.
const (
	TableHeaderColumn  = "column"
	TableHeaderRow     = "row"
	TableHeaderCorner  = "corner"
	TableHeaderSection = "section"
)

// Layout layers, the PLANE axis: which visual stratum a block belongs to.
// Aligned with DocLang's <layer> values and extended for the strata reflowable
// documents add. Body is the main content; furniture is repeated/supplementary
// matter (running headers/footers, nav, page numbers); background is watermarks
// and the like; overlay is content stacked above the body (modal/dialog/popover/
// tooltip); metadata is content outside the rendered flow (HTML <title>, meta
// description, alt text). The set is open; these are the canonical values.
const (
	LayerBody       = "body"
	LayerFurniture  = "furniture"
	LayerBackground = "background"
	LayerOverlay    = "overlay"
	LayerMetadata   = "metadata"
)

// Visibility, the presence-condition axis: whether a block is shown, and under
// what condition. Orthogonal to the plane (a modal is plane=overlay,
// visibility=conditional). The empty value means visible/unconditional. The set
// is open; these are the canonical values.
const (
	VisibilityVisible     = "" // shown unconditionally (default)
	VisibilityConditional = "conditional"
	VisibilityHidden      = "hidden"
	VisibilityPrintOnly   = "print-only"
	VisibilityScreenOnly  = "screen-only"
)

// Relation types, the kinds of cross-block edges a RelationAnnotation carries.
// The set is open; these are the canonical values.
const (
	RelCaptionOf  = "caption-of"  // a caption block → the figure/table it describes
	RelFootnoteOf = "footnote-of" // a footnote body → its in-text marker
	RelLabelFor   = "label-for"   // a label → the field/input it labels
	RelTriggers   = "triggers"    // a button/link → the modal/panel it opens
	RelReferences = "references"  // a generic cross-reference
	RelContinues  = "continues"   // a fragment → the prior fragment of the same logical flow it threads from (DocLang <thread>/<h_thread>: content split across columns/pages)
)

// StructureAnnotation is the block-scoped record of a block's logical role.
// It is positionless (block-scoped), so a source rewrite never invalidates it.
type StructureAnnotation struct {
	// Role is the normalized semantic role (see Role* constants). "" = unset.
	Role string `json:"role,omitempty"`
	// Layer is the layout layer / plane (see Layer* constants). "" = body/unspecified.
	Layer string `json:"layer,omitempty"`
	// Visibility is the presence condition (see Visibility* constants). "" =
	// visible/unconditional.
	Visibility string `json:"visibility,omitempty"`
	// Level is the nesting/heading level where meaningful (heading 1–6, list
	// nesting depth). 0 = unset/not applicable.
	Level int `json:"level,omitempty"`
	// Marker is the number that the document shows before a list item, with the
	// characters around it, such as "3." or "b)". It is empty for an item with a
	// bullet, and for one whose number the reader does not know.
	Marker string `json:"marker,omitempty"`
	// ReadingOrder is an explicit reading-order index when the source provides
	// one. 0 = unset; fall back to Part-stream order.
	ReadingOrder int `json:"readingOrder,omitempty"`
	// ColSpan / RowSpan are the merged-cell extents of a table cell (DocLang
	// lcel/ucel/xcel). 0 or 1 = a normal single cell. Carried so spanned grids
	// reconstruct aligned; the Structure (G) axis certifies table *topology* at
	// G3, not span fidelity (see docs/internals/format-maturity.md §2.7).
	ColSpan int `json:"colSpan,omitempty"`
	RowSpan int `json:"rowSpan,omitempty"`
	// Cell is where the block sits in its table, for a block a reader read out
	// of a grid. Nil for any other block, and for a cell whose reader keeps no
	// grid: a position is recorded where it is known and never worked out from
	// the blocks around it, because a reader leaves out the empty cells and the
	// covered ones.
	Cell *CellPosition `json:"cell,omitempty"`
	// TablesBefore and TablesAfter are tables with no text in them, which stand
	// right before or right after the block. No block tells of such a table, and
	// a consumer that holds only blocks has no other way to know it. A reader
	// records one on the block before it, and on the block after it where the
	// document has none before (format.TableSizes).
	TablesBefore []TableSize `json:"tablesBefore,omitempty"`
	TablesAfter  []TableSize `json:"tablesAfter,omitempty"`
	// Address is the block's TRANSLATION-INVARIANT structural address: the same
	// path Block.Name describes, with every segment that came from another
	// block's TEXT replaced by that block's own structural identity. Set only
	// where the two genuinely differ, a format whose names carry no ancestor
	// text leaves it empty and its Name is already invariant.
	//
	// A structural name is readable because its ancestors' text is in it: a
	// paragraph under "What it reads" is addressed `what-it-reads/p`. Across
	// languages that breaks: the translated document calls the same paragraph
	// `hva-den-leser/p`, so pairing on Name alone fails under every translated
	// heading. The address writes each heading segment as the heading's own
	// identity (parent trail plus ordinal among siblings), so `h/h#2/p`
	// addresses the paragraph in both documents.
	//
	// Name stays the identity everything else is keyed by. The address answers
	// only whether two blocks in two languages are the same unit.
	Address string `json:"address,omitempty"`
}

// TypeName implements Payload.
func (*StructureAnnotation) TypeName() string { return AnnoStructure }

// CellPosition is where a table cell sits in its table. The extent of a merged
// cell is beside it (StructureAnnotation.ColSpan and RowSpan).
type CellPosition struct {
	// Table is the Name of the first block the reader read in the table. Blocks
	// with the same one are in the same table, and it reaches the table's first
	// row, which usually heads the columns.
	Table string `json:"table"`
	// Row and Column count from 1. Empty and covered cells count too, so the
	// blocks of a table can skip numbers. Two blocks of one cell share both.
	Row    int `json:"row"`
	Column int `json:"column"`
	// Columns is how many columns the table has, the ones with no text included.
	// It is 0 where the document does not say, as in a worksheet, whose grid has
	// no edge.
	Columns int `json:"columns,omitempty"`
	// Rows is how many rows the table has, and only the last block of a table
	// with rows after it says so: the rows before a block follow from its Row.
	Rows int `json:"rows,omitempty"`
	// Others is how many other cells of the document show the same text. A
	// spreadsheet holds such a text once. It is one block, at the first of its
	// cells that is not hidden, and a change to it changes them all.
	Others int `json:"others,omitempty"`
	// Repeats is the Name of the block whose text the cell shows, for each of
	// those other cells, which can come before it where they are hidden. The block
	// of such a cell is not translatable. Its text is the source text, for a
	// consumer that does not look the other block up.
	Repeats string `json:"repeats,omitempty"`
	// Blanks are the empty cells of the table with a colour of their own: the
	// ones since the block before, and on the last block of a table also the ones
	// after it.
	Blanks []BlankFill `json:"blanks,omitempty"`
}

// TableSize is how many rows and columns a table has.
type TableSize struct {
	Rows    int `json:"rows"`
	Columns int `json:"columns"`
	// Blanks are its cells with a colour of their own. All of them are empty.
	Blanks []BlankFill `json:"blanks,omitempty"`
}

// BlankFill is the colour of empty cells side by side in a row of a table. An
// empty cell has no block to carry it.
type BlankFill struct {
	// Row and Column are the first cell's, counting from 1.
	Row    int `json:"row"`
	Column int `json:"column"`
	// Columns is how many the cells reach over, and left out for one.
	Columns int `json:"columns,omitempty"`
	// Background is the colour.
	Background Color `json:"background"`
}

// MaxTableRows and MaxTableColumns are the rows and columns of the largest table
// a format records, a worksheet. A document can claim any number, so a reader
// records no position and no size past them.
const (
	MaxTableRows    = 1 << 20
	MaxTableColumns = 1 << 14
)

// Properties of the group of a table (GroupStart.Type RoleTable).
const (
	// PropTableColumns is how many columns the table has. A writer that needs
	// the number before the first row, and a consumer that draws the columns
	// with no text, read it here.
	PropTableColumns = "columns"
	// PropTableSheet is "true" on the group of a worksheet: a grid with no edge,
	// of any length, whose cells are placed from the sheet's first column. A
	// writer renders one row at a time and holds none of it.
	PropTableSheet = "sheet"
	// PropNestedColumn is the column, from 1, of the cell a table inside another
	// table stands in, where the reader knows it.
	PropNestedColumn = "cell.column"
)

// Rect is an axis-aligned bounding box in the coordinate space named by the
// owning GeometryAnnotation's Resolution/Origin.
type Rect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// OriginCellGrid is the GeometryAnnotation.Origin of a spreadsheet cell: the
// box's X and Y are the zero-based column and row, and W and H how many
// columns and rows the cell covers.
const OriginCellGrid = "cell-grid"

// GeometryAnnotation is the block-scoped record of where a block sits on a
// rendered page. It exists only for formats with intrinsic spatial layout
// (PDF, PPTX slide coordinates, XLSX cell grid, rendered HTML) or for content
// ingested from a layout-aware source (Docling/DocLang). It is read-only
// display/reconstruction metadata, native format writers ignore it; only the
// visual layout view and layout-target/DocLang serializers consume it.
type GeometryAnnotation struct {
	// Page is the 1-based page number. 0 = unpaginated/unknown.
	Page int `json:"page,omitempty"`
	// BBox is the bounding box (x_min, y_min, width, height) from the top-left.
	BBox Rect `json:"bbox"`
	// Resolution is the edge length of the normalized coordinate grid (DocLang
	// uses 512). 0 = coordinates are absolute pixels/points. When ResolutionY
	// is unset, Resolution is the bound on both axes.
	Resolution int `json:"resolution,omitempty"`
	// ResolutionY is the per-axis vertical bound when the grid is not square
	// (DocLang location@resolution defaults to default_resolution@width|height,
	// which may differ). 0 = the grid is square and Resolution bounds both axes;
	// when set, Resolution bounds X and ResolutionY bounds Y.
	ResolutionY int `json:"resolutionY,omitempty"`
	// Origin names the coordinate origin; "" defaults to "top-left".
	Origin string `json:"origin,omitempty"`
	// Z is the stacking order within the plane (higher = nearer the viewer). 0 =
	// unset/base plane; meaningful only where strata stack (e.g. overlays).
	Z int `json:"z,omitempty"`
	// SourceRef is an optional provenance pointer back to the originating item
	// (e.g. a DoclingDocument JSON pointer) for debugging/round-trip.
	SourceRef string `json:"sourceRef,omitempty"`
	// Glyphs is the optional per-character geometry within this block, in the
	// same coordinate space/origin as BBox. Empty by default; populated only
	// when a reader is asked for glyph-level geometry (e.g. the PDFium reader's
	// "glyphs" option). Lets a consumer render character-precise highlights
	// while blocks stay meaningful text units.
	Glyphs []GlyphBox `json:"glyphs,omitempty"`
}

// GlyphBox is one character's text and bounding box, used for per-glyph geometry
// (GeometryAnnotation.Glyphs).
type GlyphBox struct {
	Text string `json:"text,omitempty"`
	BBox Rect   `json:"bbox"`
}

// TypeName implements Payload.
func (*GeometryAnnotation) TypeName() string { return AnnoGeometry }

// TimingAnnotation is the block-scoped record of where a block sits in timed
// media, the temporal anchor facet, counterpart of GeometryAnnotation's spatial
// facet. Times are milliseconds from the start of the media. A block carries
// whichever facets its medium defines: on-screen text in a video frame carries
// both a GeometryAnnotation (where on the frame) and a TimingAnnotation (when).
// It is read-only reconstruction metadata: timed-text writers (WebVTT/SubRip/
// TTML) consume it; non-timed writers ignore it.
type TimingAnnotation struct {
	// StartMS is the cue start in milliseconds from media start.
	StartMS int64 `json:"startMs"`
	// EndMS is the cue end in milliseconds; 0 = open/unknown.
	EndMS int64 `json:"endMs,omitempty"`
	// SourceRef is an optional provenance pointer (e.g. a cue id) for round-trip.
	SourceRef string `json:"sourceRef,omitempty"`
}

// TypeName implements Payload.
func (*TimingAnnotation) TypeName() string { return AnnoTiming }

// Relation is a single typed edge from the owning block to another block,
// group, or layer (by ID). Edges capture non-containment relationships that the
// Layer/Group tree cannot, a caption's figure, a footnote's marker, a label's
// field, a trigger's modal.
type Relation struct {
	// Type is the edge kind (see Rel* constants).
	Type string `json:"type"`
	// Target is the ID of the related Block/Group/Layer.
	Target string `json:"target"`
}

// RelationAnnotation is the block-scoped set of outgoing relationship edges.
// Positionless (block-scoped), so a source rewrite never invalidates it.
type RelationAnnotation struct {
	Relations []Relation `json:"relations"`
}

// TypeName implements Payload.
func (*RelationAnnotation) TypeName() string { return AnnoRelations }

// --- Block accessors (field-like API over the stand-off payloads) ---

// Structure returns the block's StructureAnnotation, or (nil, false).
func (b *Block) Structure() (*StructureAnnotation, bool) {
	return AnnoAs[*StructureAnnotation](b, AnnoStructure)
}

// SetStructure stores the block's StructureAnnotation.
func (b *Block) SetStructure(s *StructureAnnotation) { b.SetAnno(AnnoStructure, s) }

// structureOrNew returns the existing StructureAnnotation or a fresh one.
func (b *Block) structureOrNew() *StructureAnnotation {
	if s, ok := b.Structure(); ok && s != nil {
		return s
	}
	return &StructureAnnotation{}
}

// SemanticRole returns the block's normalized role, or "" if unset.
func (b *Block) SemanticRole() string {
	if s, ok := b.Structure(); ok && s != nil {
		return s.Role
	}
	return ""
}

// HeadingLevel returns the block's heading / nesting level: the
// StructureAnnotation Level when set, else the legacy "level" property (a reader
// convention), else 0. The single source for the level a writer projects to its
// own markup (`<h2>`, `##`, `==`).
func (b *Block) HeadingLevel() int {
	if s, ok := b.Structure(); ok && s != nil && s.Level > 0 {
		return s.Level
	}
	if lv := b.Properties["level"]; lv != "" {
		if n, err := strconv.Atoi(lv); err == nil {
			return n
		}
	}
	return 0
}

// SetSemanticRole sets the block's normalized role (upserting the structure
// annotation). An optional level applies to roles that carry one (heading,
// list nesting); pass 0 when not applicable.
func (b *Block) SetSemanticRole(role string, level int) {
	s := b.structureOrNew()
	s.Role = role
	s.Level = level
	b.SetStructure(s)
}

// ListMarker returns the number that the document shows before the block, or ""
// for a block that is no list item or has none.
func (b *Block) ListMarker() string {
	if s, ok := b.Structure(); ok && s != nil && s.Role == RoleListItem {
		return s.Marker
	}
	return ""
}

// SetListMarker makes the block a list item with the number the document shows
// before it. The level is the one of the role (SetSemanticRole).
func (b *Block) SetListMarker(marker string) {
	s := b.structureOrNew()
	s.Role, s.Marker = RoleListItem, marker
	b.SetStructure(s)
}

// StructuralAddress returns the block's translation-invariant structural
// address, or "" when the block's Name is already invariant.
func (b *Block) StructuralAddress() string {
	if s, ok := b.Structure(); ok && s != nil {
		return s.Address
	}
	return ""
}

// UnitKey is the key a unit's decisions, history and review feedback are
// filed under: the resolved unit key, else the reader's name, else the
// reader's id. convergence.BlockKey answers with it.
func (b *Block) UnitKey() string {
	if b == nil {
		return ""
	}
	if b.Key != "" {
		return b.Key
	}
	if b.Name != "" {
		return b.Name
	}
	return b.ID
}

// ChainKey is the identity that links a block's successive approved
// translations into one chain, so a source that was rewritten can still find
// what it said before. It is the durable key reconciliation resolved, which
// survives edits and reorders and names a block of one document. Empty for a
// block that has none. A name or an address is no substitute: a block of
// another document has the same one, and a text added above a block takes its.
// What such a block said before is in the record of its document.
//
// One of four block identities, which disagree on purpose. See
// identity_ladders.go for which question each answers.
func (b *Block) ChainKey() string {
	if b == nil {
		return ""
	}
	return b.Key
}

// SetStructuralAddress records the block's translation-invariant structural
// address (upserting the structure annotation).
func (b *Block) SetStructuralAddress(address string) {
	s := b.structureOrNew()
	s.Address = address
	b.SetStructure(s)
}

// LayoutLayer returns the block's layout layer, or "" if unset.
func (b *Block) LayoutLayer() string {
	if s, ok := b.Structure(); ok && s != nil {
		return s.Layer
	}
	return ""
}

// SetLayoutLayer sets the block's layout layer (upserting the structure
// annotation).
func (b *Block) SetLayoutLayer(layer string) {
	s := b.structureOrNew()
	s.Layer = layer
	b.SetStructure(s)
}

// Visibility returns the block's presence condition, or "" (visible) if unset.
func (b *Block) Visibility() string {
	if s, ok := b.Structure(); ok && s != nil {
		return s.Visibility
	}
	return ""
}

// SetVisibility sets the block's presence condition (upserting the structure
// annotation).
func (b *Block) SetVisibility(v string) {
	s := b.structureOrNew()
	s.Visibility = v
	b.SetStructure(s)
}

// Geometry returns the block's GeometryAnnotation, or (nil, false).
func (b *Block) Geometry() (*GeometryAnnotation, bool) {
	return AnnoAs[*GeometryAnnotation](b, AnnoGeometry)
}

// SetGeometry stores the block's GeometryAnnotation.
func (b *Block) SetGeometry(g *GeometryAnnotation) { b.SetAnno(AnnoGeometry, g) }

// Timing returns the block's TimingAnnotation, or (nil, false).
func (b *Block) Timing() (*TimingAnnotation, bool) {
	return AnnoAs[*TimingAnnotation](b, AnnoTiming)
}

// SetTiming stores the block's TimingAnnotation.
func (b *Block) SetTiming(t *TimingAnnotation) { b.SetAnno(AnnoTiming, t) }

// Relations returns the block's relationship edges, or (nil, false).
func (b *Block) Relations() (*RelationAnnotation, bool) {
	return AnnoAs[*RelationAnnotation](b, AnnoRelations)
}

// setProp upserts a Block.Properties entry, allocating the map if needed.
func (b *Block) setProp(key, val string) {
	if b.Properties == nil {
		b.Properties = map[string]string{}
	}
	b.Properties[key] = val
}

// SetProperty upserts a Block.Properties entry, allocating the map if needed.
// The exported form of setProp, for readers stamping convention keys.
func (b *Block) SetProperty(key, val string) { b.setProp(key, val) }

// CheckboxChecked reports whether a RoleCheckbox block is selected.
func (b *Block) CheckboxChecked() bool { return b.Properties[PropCheckboxChecked] == "true" }

// SetCheckboxChecked records a checkbox's selected state (PropCheckboxChecked).
func (b *Block) SetCheckboxChecked(checked bool) {
	b.setProp(PropCheckboxChecked, strconv.FormatBool(checked))
}

// FieldFillable reports whether a RoleValue block is an editable/fillable field.
func (b *Block) FieldFillable() bool { return b.Properties[PropFieldFillable] == "true" }

// SetFieldFillable records a value field's fillable-vs-read-only state.
func (b *Block) SetFieldFillable(fillable bool) {
	b.setProp(PropFieldFillable, strconv.FormatBool(fillable))
}

// CodeLanguage returns a RoleCode block's language key, or "".
func (b *Block) CodeLanguage() string { return b.Properties[PropCodeLanguage] }

// SetCodeLanguage records a code block's programming-language key.
func (b *Block) SetCodeLanguage(lang string) { b.setProp(PropCodeLanguage, lang) }

// PictureSubclass returns a RolePicture block's fine subclass (e.g. chart kind).
func (b *Block) PictureSubclass() string { return b.Properties[PropPictureSubclass] }

// SetPictureSubclass records a picture's fine subclass.
func (b *Block) SetPictureSubclass(sub string) { b.setProp(PropPictureSubclass, sub) }

// TableHeaderKind returns a RoleTableHeader cell's OTSL sub-kind, or "".
func (b *Block) TableHeaderKind() string { return b.Properties[PropTableHeaderKind] }

// SetTableHeaderKind records a header cell's OTSL sub-kind (TableHeader* consts).
func (b *Block) SetTableHeaderKind(kind string) { b.setProp(PropTableHeaderKind, kind) }

// AddRelation appends a typed edge from this block to the target ID (upserting
// the relation annotation). Duplicate (type,target) pairs are ignored.
func (b *Block) AddRelation(relType, target string) {
	r := &RelationAnnotation{}
	if existing, ok := b.Relations(); ok && existing != nil {
		r = existing
		for _, e := range r.Relations {
			if e.Type == relType && e.Target == target {
				return
			}
		}
	}
	r.Relations = append(r.Relations, Relation{Type: relType, Target: target})
	b.SetAnno(AnnoRelations, r)
}
