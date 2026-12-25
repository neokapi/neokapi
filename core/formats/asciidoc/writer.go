package asciidoc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// Writer implements DataFormatWriter for AsciiDoc (.adoc) documents.
//
// Output strategy mirrors the reader's SkeletonStore round-trip:
//
//   - Mode 1 (skeleton): the primary, byte-exact path used by the file runner
//     and `kapi merge`. The reader's skeleton stream is replayed verbatim and
//     each Ref is resolved to its block's rendered (target-else-source) runs via
//     model.RenderRunsWithData. An untouched document round-trips byte-for-byte.
//   - Mode 2 (no skeleton): a normalized projection used when no skeleton is
//     wired (e.g. cross-format export). Blocks render with canonical AsciiDoc
//     markers from their semantic role; non-translatable Data parts replay their
//     raw bytes. This is intentionally NOT byte-exact: the byte-faithful path
//     is Mode 1.
type Writer struct {
	format.BaseFormatWriter
	cfg           *Config
	skeletonStore *format.SkeletonStore
	original      []byte
}

// Ensure Writer implements SkeletonStoreConsumer and OriginalContentSetter.
var (
	_ format.SkeletonStoreConsumer = (*Writer)(nil)
	_ format.OriginalContentSetter = (*Writer)(nil)
)

// NewWriter creates a new AsciiDoc writer.
func NewWriter() *Writer {
	cfg := &Config{}
	cfg.Reset()
	return &Writer{
		FormatName: "asciidoc",
		cfg:        cfg,
	}
}

// SetSkeletonStore wires the skeleton store for byte-exact output.
func (w *Writer) SetSkeletonStore(store *format.SkeletonStore) { w.skeletonStore = store }

// SetOriginalContent supplies the source document bytes so a writer with no
// externally-wired skeleton store can still produce byte-exact output: it
// regenerates the skeleton by re-reading the original (the reader assigns the
// same deterministic block ids), then splices the translated runs back in. This
// is the merge-from-source path the spec runner uses.
func (w *Writer) SetOriginalContent(content []byte) { w.original = content }

// Write consumes Parts and writes the reconstructed AsciiDoc document.
func (w *Writer) Write(ctx context.Context, parts <-chan *model.Part) error {
	blocksByID := make(map[string]*model.Block)
	var events []*model.Part // blocks + data + group brackets, in stream order

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-parts:
			if !ok {
				goto done
			}
			switch part.Type {
			case model.PartBlock:
				if block, ok := part.Resource.(*model.Block); ok {
					blocksByID[block.ID] = block
					events = append(events, part)
				}
			case model.PartData, model.PartGroupStart, model.PartGroupEnd:
				events = append(events, part)
			}
		}
	}
done:
	// Mode 1: byte-exact skeleton replay (externally-wired store, e.g. the file
	// runner / merge).
	if w.skeletonStore != nil {
		if err := w.skeletonStore.Flush(); err != nil {
			return fmt.Errorf("asciidoc writer: flush skeleton: %w", err)
		}
		return w.writeFromSkeleton(blocksByID)
	}

	// Mode 1b: byte-exact from the original source bytes: regenerate the
	// skeleton by re-reading the original, then splice translated runs in.
	if len(w.original) > 0 {
		if err := w.writeFromOriginal(ctx, blocksByID); err == nil {
			return nil
		} else if !errors.Is(err, errNoSkeleton) {
			return err
		}
		// fall through to the normalized projection on skeleton failure
	}

	// Mode 2: normalized projection from the ordered event stream.
	return w.writeFromEvents(events)
}

// errNoSkeleton signals that the original-content path could not build a
// skeleton (so the caller should fall back to the normalized projection).
var errNoSkeleton = errors.New("asciidoc writer: could not regenerate skeleton")

// writeFromOriginal regenerates the skeleton by re-reading the original source
// (the reader assigns deterministic block ids matching those in blocksByID),
// then replays it splicing the translated runs back in for a byte-exact result.
func (w *Writer) writeFromOriginal(ctx context.Context, blocksByID map[string]*model.Block) error {
	store, err := format.NewSkeletonStore()
	if err != nil {
		return errNoSkeleton
	}
	defer store.Close()

	rdr := NewReader()
	rdr.SetSkeletonStore(store)
	doc := &model.RawDocument{Encoding: "UTF-8", Reader: io.NopCloser(bytes.NewReader(w.original))}
	if err := rdr.Open(ctx, doc); err != nil {
		return errNoSkeleton
	}
	for pr := range rdr.Read(ctx) {
		if pr.Error != nil {
			_ = rdr.Close()
			return errNoSkeleton
		}
	}
	_ = rdr.Close()

	if err := store.Flush(); err != nil {
		return fmt.Errorf("asciidoc writer: flush regenerated skeleton: %w", err)
	}
	w.skeletonStore = store
	return w.writeFromSkeleton(blocksByID)
}

// writeFromSkeleton replays the skeleton stream, writing each SkeletonText entry
// verbatim and resolving each SkeletonRef to its block's rendered runs. Every
// block is rendered before the first byte is written, so a block the writer
// cannot write refuses the document whole.
func (w *Writer) writeFromSkeleton(blocks map[string]*model.Block) error {
	rendered := make(map[string][]byte, len(blocks))
	for id, block := range blocks {
		text, err := w.blockText(block)
		if err != nil {
			return err
		}
		rendered[id] = []byte(text)
	}
	out := &cellWriter{out: w.Output}
	renderRef := func(block *model.Block) ([]byte, error) {
		// A nil block contributes nothing, matching a map miss.
		if block == nil {
			return nil, nil
		}
		out.cell = block.Type == blockTypeCell
		return rendered[block.ID], nil
	}
	return format.BufferedSkeletonWrite(w.skeletonStore, blocks, out, renderRef, nil)
}

// blockText renders a block's content for the byte-exact skeleton path: the
// target runs for the active locale when present, otherwise the source runs,
// with inline markup spliced back via RenderRunsWithData (the run's captured
// source Data). A source an edit rewrote has the markup the edit added
// escaped (see editSyntax), so its wording reads as text. An image's
// alternative text in a translation or an edit is spelled for the macro
// attribute list it sits in (macroAttrValue).
//
// A translation or an edit is written as the format keeps it (KeptRuns): a
// line break at an end of a block, which would end the block or its macro,
// is left out. A space at an end the document cannot hold as a space is
// written as an attribute reference (spellEdgeSpaces).
func (w *Writer) blockText(block *model.Block) (string, error) {
	var text string
	// locale is the edition being written, for a refusal: empty for the
	// source.
	var locale model.LocaleID
	src, _ := block.Edition(block.Authoritative(model.AuthorityPolicy{}))
	switch read, edited := block.SourceAsRead(); {
	case !w.Locale.IsEmpty() && block.HasTarget(w.Locale):
		runs, err := spellImageAlts(w.KeptRuns(block, block.TargetRuns(w.Locale)))
		if err != nil {
			return "", w.altError(block, err)
		}
		locale = w.Locale
		text = model.RenderRunsWithData(runs)
	case edited:
		runs, err := spellImageAlts(w.KeptRuns(block, src.Runs))
		if err != nil {
			return "", w.altError(block, err)
		}
		text = format.RenderEditedRuns(runs, read, editSyntax)
	default:
		return spellEdgeSpaces(block.Type, model.RenderRunsWithData(src.Runs)), nil
	}
	if block.Type == blockTypeCell {
		text = escapeCellPipes(text)
	}
	if block.Type == blockTypeAlt {
		spelled, err := macroAttrValue(text, block.Properties[propAltQuoted] == "true", false)
		if err != nil {
			return "", format.RefuseBlock("asciidoc", locale, block, err)
		}
		text = spelled
	}
	return spellEdgeSpaces(block.Type, text), nil
}

// altError refuses the block an inline image's alternative text belongs to.
// The edition is the one being written: the translation when the block holds
// one in the writer's locale.
func (w *Writer) altError(block *model.Block, err error) error {
	var locale model.LocaleID
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		locale = w.Locale
	}
	return format.RefuseBlock("asciidoc", locale, block, err)
}

// blockTextNormalized renders a block's content for the normalized
// (cross-format) path: inline markup is authored from each run's canonical Type
// (renderInlineAsciidoc), not echoed from the source format's Data, so a foreign
// document projects to clean AsciiDoc.
func (w *Writer) blockTextNormalized(block *model.Block) string {
	return renderInlineAsciidoc(w.runsNormalized(block))
}

// runsNormalized are the runs of a block in the language that is written. A
// spreadsheet value cell shows its formatted display, never the stored value
// (projection.DisplayRuns).
func (w *Writer) runsNormalized(block *model.Block) []model.Run {
	src, _ := block.Edition(block.Authoritative(model.AuthorityPolicy{}))
	runs := src.Runs
	if !w.Locale.IsEmpty() && block.HasTarget(w.Locale) {
		runs = block.TargetRuns(w.Locale)
	}
	return projection.DisplayRuns(block, runs)
}

// writeFromEvents renders a normalized AsciiDoc document from the ordered block
// + data + group event stream. Not byte-exact (see the Mode 2 note on Write).
func (w *Writer) writeFromEvents(events []*model.Part) error {
	first := true
	sep := func() error {
		if !first {
			if _, err := io.WriteString(w.Output, "\n"); err != nil {
				return err
			}
		}
		first = false
		return nil
	}

	for i := 0; i < len(events); i++ {
		part := events[i]
		switch part.Type {
		case model.PartGroupStart:
			// A table is rendered as a unit from the shared assembly; its
			// table-row groups and cells are consumed here, so the main loop
			// skips to the matching GroupEnd. Other groups (lists, …) carry no
			// AsciiDoc markup: their items render block-by-block.
			if g, _ := part.Resource.(*model.GroupStart); g != nil && g.Type == "table" {
				end, err := w.writeTableNormalized(events, i, sep)
				if err != nil {
					return err
				}
				i = end
			}
		case model.PartGroupEnd:
			// no-op (a table's GroupEnd is consumed by writeTableNormalized)
		case model.PartData:
			if d, ok := part.Resource.(*model.Data); ok {
				if raw := d.Properties["raw"]; raw != "" {
					if _, err := io.WriteString(w.Output, raw); err != nil {
						return err
					}
					first = false
				}
			}
		case model.PartBlock:
			block, ok := part.Resource.(*model.Block)
			if !ok {
				continue
			}
			if err := w.writeBlockNormalized(block, sep); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeTableNormalized renders a whole AsciiDoc table from the shared assembly
// (projection.AssembleTable): the |=== delimiters wrap any lead blocks (a
// caption) and each row's cells, rendered by the same writeBlockNormalized used
// for streamed content. Returns the index of the table's GroupEnd.
func (w *Writer) writeTableNormalized(events []*model.Part, start int, sep func() error) (end int, err error) {
	if err = sep(); err != nil {
		return start, err
	}
	end, table := projection.AssembleTable(events, start)

	// Emit a `cols` attribute so AsciiDoc groups the per-line cells into rows of
	// the right width. Without it, and with each cell rendered on its own line,
	// AsciiDoc has no blank-line row boundary to infer the column count from, so
	// it collapses the grid into a single column (the reported bug). Promote the
	// first row to a header when it is one.
	sides := table.ColumnSides(w.runsNormalized)
	if cols := table.Columns; cols > 0 {
		attr := ""
		if len(table.Rows) > 0 && table.Rows[0].Header {
			attr = "%header,"
		}
		if _, err = fmt.Fprintf(w.Output, "[%scols=%s]\n", attr, colsValue(cols, sides)); err != nil {
			return end, err
		}
	}

	if _, err = io.WriteString(w.Output, "|===\n"); err != nil {
		return end, err
	}
	for _, b := range table.Lead {
		if err = w.writeBlockNormalized(b, sep); err != nil {
			return end, err
		}
	}
	for _, row := range table.Rows {
		for _, c := range row.Cells {
			var lines []string
			blocks := c.Blocks()
			for _, b := range blocks {
				lines = append(lines, escapeCellPipes(w.proseNormalized(b)))
			}
			spec := cellSpan(c.ColSpan, c.RowSpan)
			if side := projection.SideOf(blocks, w.runsNormalized); side != sides[c.Column] && len(blocks) > 0 {
				if side == projection.SideNone {
					side = projection.StartSide(blocks[0], w.runsNormalized)
				}
				spec += sideMark[side]
			}
			if _, err = io.WriteString(w.Output, cellLine(spec, lines)); err != nil {
				return end, err
			}
		}
	}
	_, err = io.WriteString(w.Output, "|===\n")
	return end, err
}

// sideMark is how AsciiDoc writes the side of a column or a cell.
var sideMark = map[projection.Side]string{
	projection.SideLeft: "<", projection.SideCenter: "^", projection.SideRight: ">",
}

// colsValue is the value of a cols attribute for a table of columns columns.
func colsValue(columns int, sides map[int]projection.Side) string {
	if len(sides) == 0 {
		return strconv.Itoa(columns)
	}
	// The columns are in groups that begin at from and stand on one side. A table
	// can claim far more columns than it has cells, so only those with a side are
	// gone through.
	type group struct {
		from int
		mark string
	}
	var groups []group
	add := func(from int, mark string) {
		if len(groups) == 0 || groups[len(groups)-1].mark != mark {
			groups = append(groups, group{from, mark})
		}
	}
	next := 0
	for _, column := range slices.Sorted(maps.Keys(sides)) {
		if column > next {
			add(next, "")
		}
		add(column, sideMark[sides[column]])
		next = column + 1
	}
	if next < columns {
		add(next, "")
	}
	specs := make([]string, len(groups))
	for i, g := range groups {
		to := columns
		if i+1 < len(groups) {
			to = groups[i+1].from
		}
		specs[i] = g.mark + "1"
		if n := to - g.from; n > 1 {
			specs[i] = strconv.Itoa(n) + "*" + specs[i]
		}
	}
	return `"` + strings.Join(specs, ",") + `"`
}

// cellLine is a table cell on a line of its own, after its specifier. Its blocks
// are lines of it, and a cell with none is empty.
func cellLine(spec string, lines []string) string {
	line := spec + "|"
	if len(lines) > 0 {
		line += " " + strings.Join(lines, " +\n")
	}
	return line + "\n"
}

// cellSpan returns the AsciiDoc cell-span prefix for a merged table cell
// (e.g. "2+" colspan, ".2+" rowspan, "2.3+" both), or "" when unmerged.
func cellSpan(colSpan, rowSpan int) string {
	if colSpan <= 1 && rowSpan <= 1 {
		return ""
	}
	col, row := "", ""
	if colSpan > 1 {
		col = strconv.Itoa(colSpan)
	}
	if rowSpan > 1 {
		row = "." + strconv.Itoa(rowSpan)
	}
	return col + row + "+"
}

// proseNormalized is a block's text with authored inline markup. A space that
// starts a line of prose would make a paragraph literal, and is lost after a
// marker (see spaceRef).
func (w *Writer) proseNormalized(block *model.Block) string {
	text := w.blockTextNormalized(block)
	if rest, ok := strings.CutPrefix(text, " "); ok {
		return spaceRef + rest
	}
	return text
}

// writeBlockNormalized renders one block with canonical AsciiDoc markers keyed
// on its semantic role.
func (w *Writer) writeBlockNormalized(block *model.Block, sep func() error) error {
	// A drawing's object name or alt text, a core property: kept about the
	// document, not a line of it.
	if projection.IsMetadata(block) {
		return nil
	}
	role := block.SemanticRole()

	// Code blocks render their verbatim source text (no inline-markup
	// projection); every other role authors inline markup from canonical types.
	text := w.proseNormalized(block)
	if role == model.RoleCode {
		var err error
		if text, err = w.blockText(block); err != nil {
			return err
		}
	}

	switch role {
	case model.RoleTableHeader, model.RoleTableCell:
		at := block.TablePlace()
		_, err := io.WriteString(w.Output, cellLine(cellSpan(at.Columns, at.Rows), []string{text}))
		return err
	case model.RoleListItem:
		level := max(block.HeadingLevel(), 1)
		_, err := fmt.Fprintf(w.Output, "%s %s\n", strings.Repeat("*", level), text)
		return err
	}

	if err := sep(); err != nil {
		return err
	}

	if role == model.RoleCode {
		// Non-translatable verbatim content. A fenced block carrying its native
		// AsciiDoc delimiters re-synthesizes them for a byte-faithful round-trip.
		if fence := block.Properties["asciidoc.fence"]; fence != "" {
			body := text
			if !strings.HasSuffix(body, "\n") {
				body += "\n"
			}
			_, err := fmt.Fprintf(w.Output, "%s\n%s%s\n", fence, body, fence)
			return err
		}
		// Cross-format (no native fence): synthesize a listing block, carrying
		// the source language as a [source,<lang>] attribute when known so the
		// do-not-translate / syntax signal survives the conversion.
		body := text
		if !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		if lang := block.CodeLanguage(); lang != "" {
			_, err := fmt.Fprintf(w.Output, "[source,%s]\n----\n%s----\n", lang, body)
			return err
		}
		_, err := fmt.Fprintf(w.Output, "----\n%s----\n", body)
		return err
	}

	var prefix string
	switch role {
	case model.RoleHeading:
		level := max(block.HeadingLevel(), 1)
		prefix = strings.Repeat("=", level) + " "
	case model.RoleCaption:
		prefix = "."
	}
	_, err := fmt.Fprintf(w.Output, "%s%s\n", prefix, text)
	return err
}

// headingLevel returns a block's level from the structural annotation, falling
// back to the legacy "level" property; 0 when neither is present.
