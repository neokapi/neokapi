package openxml

import (
	"archive/zip"
	"cmp"
	"context"
	"io"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// sharedTexts are the texts of a workbook's shared string table (ECMA-376-1
// §18.4.9). The table holds each text once, and the cells that show it name it by
// its index, so the table has no reading order of its own. The reader reads it
// ahead of the sheets and sends each text at the first cell that shows it.
type sharedTexts struct {
	part string
	// text is the words of each, by index.
	text []string
	// block is what is still to send, by index: nil for a text with nothing to
	// translate and for one a cell has shown.
	block []*model.Block
	// translated is set when the texts are sent as blocks of their own.
	translated bool
	// blank marks the texts with nothing in them, which no cell shows. It is
	// worked out once: any number of cells can name one text.
	blank []bool
	// cells is how many cells show each, as the scan counted them.
	cells []int
}

// longestSharedIndex is the most bytes a cell's index is read from. The largest
// index a table can have is far shorter, so a longer value names no text.
const longestSharedIndex = 20

// add takes the next text of the table. b is nil where nothing in it is
// translated.
func (t *sharedTexts) add(text string, b *model.Block) {
	t.text, t.block, t.blank = append(t.text, text), append(t.block, b), append(t.blank, strings.TrimSpace(text) == "")
}

// index is the text a cell's value names, and false for none.
func (t *sharedTexts) index(value string) (int, bool) {
	if len(value) > longestSharedIndex {
		return 0, false
	}
	i, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || i < 0 || i >= len(t.text) || t.blank[i] {
		return 0, false
	}
	return i, true
}

// others is how many cells show text i beside the one it is sent at. The scan
// counts by the <v> of a cell, and a malformed cell can hold its index elsewhere,
// so a text can be sent that the scan counted nowhere.
func (t *sharedTexts) others(i int) int {
	if i >= len(t.cells) {
		return 0
	}
	return max(t.cells[i]-1, 0)
}

// count notes a cell of a sheet that names a text, by one more (1) or one fewer
// (-1) that shows it.
func (t *sharedTexts) count(cellRef, value string, by int) {
	if _, _, ok := parseCellRefA1(cellRef); !ok {
		return
	}
	if i, ok := t.index(value); ok {
		if t.cells == nil {
			t.cells = make([]int, len(t.text))
		}
		t.cells[i] += by
	}
}

// take is the block of text i, once.
func (t *sharedTexts) take(i int) *model.Block {
	b := t.block[i]
	t.block[i] = nil
	return b
}

// rest is the blocks no cell has shown. Spreadsheets leave such texts behind
// when a cell is changed.
func (t *sharedTexts) rest() []*model.Block {
	var out []*model.Block
	for i := range t.block {
		if b := t.take(i); b != nil {
			out = append(out, b)
		}
	}
	return out
}

// sharedTextName is the name of the block of text i. The index is the format's
// own key, and a better name than any count.
func sharedTextName(part string, i int) string {
	return model.StructuralPath(append(strings.Split(part, "/"), "si["+strconv.Itoa(i)+"]")...)
}

// sheetScan is what one pass over a worksheet finds that the parse needs before
// it comes to it: the merged ranges (<mergeCells> follows <sheetData>), and how
// many columns wide the grid is.
type sheetScan struct {
	merges mergedRanges
	width  int
}

// finish puts the ranges in order. A sheet without a cell needs none.
func (s *sheetScan) finish() {
	if s.width == 0 {
		s.merges = nil
	}
	s.merges.sort()
}

// zipOpener opens a part of the package as often as it is called.
func zipOpener(f *zip.File) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return safeio.DefaultZipLimits.OpenXML(f) }
}

// scanSheet scans the worksheet open opens. The merged ranges come after the
// cells, so a sheet that has them and shows shared texts is read a second time,
// for the cells to leave out of the count.
func (p *smlParser) scanSheet(ctx context.Context, open func() (io.ReadCloser, error)) (*sheetScan, error) {
	scan := &sheetScan{}
	pass := func(into *sheetScan, cell func(ref, value string)) error {
		rc, err := open()
		if err != nil {
			return err
		}
		return cmp.Or(p.scanWorksheet(ctx, rc, into, cell), rc.Close())
	}
	var texts int
	var count func(ref, value string)
	if p.shared != nil {
		count = func(ref, value string) { texts++; p.shared.count(ref, value, 1) }
	}
	if err := pass(scan, count); err != nil {
		return nil, err
	}
	if texts == 0 || len(scan.merges) == 0 {
		return scan, nil
	}
	sweep := scan.merges.sweep(scan.width)
	return scan, pass(nil, func(ref, value string) {
		if sweep.covers(ref) {
			p.shared.count(ref, value, -1)
		}
	})
}

// emitSharedCell sends the cell of a worksheet that shows a shared text. value is
// the cell's <v>, the text's index. The first cell to show a text is where the
// text itself is sent, with its place in the grid. Any later one is sent as a
// block nobody translates, which names the text it repeats.
func (p *smlParser) emitSharedCell(value, cellRef, partPath string, merges mergedRanges, emitBlock func(*model.Block)) {
	i, ok := p.shared.index(value)
	if !ok {
		return
	}
	col, row, placed := parseCellRefA1(cellRef)
	if placed {
		if b := p.shared.take(i); b != nil {
			if g := cellGeometry(cellRef, partPath, merges); g != nil {
				b.SetGeometry(g)
			}
			b.SetSemanticRole(model.RoleTableCell, 0)
			p.grid.Place(b, row+1, col+1)
			if s, _ := b.Structure(); s != nil && s.Cell != nil {
				s.Cell.Others = p.shared.others(i)
			}
			emitBlock(b)
			return
		}
	}
	b := newCellBlock(p.shared.text[i], cellRef, partPath)
	b.Properties["siIndex"] = strconv.Itoa(i)
	p.placeCell(b, cellRef, partPath, merges)
	if s, _ := b.Structure(); placed && p.shared.translated && s != nil && s.Cell != nil {
		s.Cell.Repeats = sharedTextName(p.shared.part, i)
	}
	emitBlock(b)
}

// newCellBlock is a cell nobody translates: a value, or one that repeats a
// shared text. The writer never sees it, because the skeleton does not refer to
// it. It is there so that a preview, a document view and an export have the whole
// grid. The cell reference is its address; nothing computed beats it.
func newCellBlock(text, cellRef, partPath string) *model.Block {
	sheetTag := strings.TrimSuffix(strings.TrimPrefix(partPath, "xl/worksheets/"), ".xml")
	b := &model.Block{
		ID:         "cell-" + sheetTag + "-" + cellRef,
		Name:       model.StructuralPath(append(strings.Split(partPath, "/"), cellRef)...),
		Type:       "cell",
		Properties: map[string]string{"partPath": partPath, "cell": cellRef},
	}
	b.SetSourceRuns([]model.Run{{Text: &model.TextRun{Text: text}}})
	return b
}

// placeCell gives a cell its id and its place in the sheet.
func (p *smlParser) placeCell(b *model.Block, cellRef, partPath string, merges mergedRanges) {
	p.ids.Assign(b)
	if g := cellGeometry(cellRef, partPath, merges); g != nil {
		b.SetGeometry(g)
	}
	p.markGridCell(b, cellRef)
}
