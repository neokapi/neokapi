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
//
// All of the texts are kept until the sheets have been read, so each is kept as
// its words and little more, and its block is made when it is sent.
type sharedTexts struct {
	part string
	// translated is set when the texts are sent as blocks of their own.
	translated bool
	texts      []sharedText
}

type sharedText struct {
	// text is the words, and "" for a text with nothing in it, which no cell shows.
	text string
	// content is the source of the item (<si>), where the words are not all of it.
	content string
	// number is the number of the block, 0 where nothing is left to send.
	number int
	// cells is how many cells name the text, as the scan counted them, and shown
	// how many of them the workbook does not hide.
	cells, shown int
	// font is the font all of the text is in, nil for the one of the cell. It is
	// known when the block has been sent.
	font *smlFont
}

// longestSharedIndex is the most bytes a cell's index is read from. The largest
// index a table can have is far shorter, so a longer value names no text.
const longestSharedIndex = 20

// add takes the next text of the table: the number of its block, 0 where nothing
// in it is translated, and what the item holds.
func (t *sharedTexts) add(number int, runs []textRun, phonetic, content string) {
	s := sharedText{text: rstText(runs), number: number}
	if strings.TrimSpace(s.text) == "" {
		s.text = ""
	}
	if number > 0 && (len(runs) != 1 || len(runs[0].props.smlRPr) > 0 || phonetic != "" || smlSourceForm(content, rstModelRuns(runs), "") != "") {
		s.content = content
	}
	t.texts = append(t.texts, s)
}

// index is the text a cell's value names, and false for none.
func (t *sharedTexts) index(value string) (int, bool) {
	if len(value) > longestSharedIndex {
		return 0, false
	}
	i, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || i < 0 || i >= len(t.texts) || t.texts[i].text == "" {
		return 0, false
	}
	return i, true
}

// others is how many cells show text i beside the one it is sent at. The scan
// counts by the <v> of a cell, and a malformed cell can hold its index elsewhere,
// so a text can be sent that the scan counted nowhere.
func (t *sharedTexts) others(i int) int { return max(t.texts[i].cells-1, 0) }

// count notes a cell of a sheet that names a text, by one more (1) or one fewer
// (-1). hidden is set for a cell the workbook hides.
func (t *sharedTexts) count(cellRef, value string, hidden bool, by int) {
	if _, _, ok := parseCellRefA1(cellRef); !ok {
		return
	}
	if i, ok := t.index(value); ok {
		t.texts[i].cells += by
		if !hidden {
			t.texts[i].shown += by
		}
	}
}

// takeShared is the block of text i and the fonts of its parts, once, and nil
// after that.
func (p *smlParser) takeShared(i int) (*model.Block, []smlStretch) {
	s := &p.shared.texts[i]
	if s.number == 0 {
		return nil, nil
	}
	runs, phonetic := []textRun{{text: s.text}}, ""
	if s.content != "" {
		runs, phonetic = p.parseRst(s.content)
	}
	b := sharedTextBlock(s.number, runs, p.shared.part, i, phonetic, s.content)
	stretches := smlStretches(runs)
	s.number, s.content, s.font = 0, "", commonFont(stretches)
	return b, stretches
}

// emitUnshown sends the texts no cell has shown, as texts on no page. Spreadsheets
// leave such texts behind when a cell is changed.
func (p *smlParser) emitUnshown(emitBlock func(*model.Block)) {
	for i := range p.shared.texts {
		if b, _ := p.takeShared(i); b != nil {
			b.SetLayoutLayer(model.LayerMetadata)
			emitBlock(b)
		}
	}
}

// numberedID is the id of the block numbered n.
func numberedID(n int) string { return "tu" + strconv.Itoa(n) }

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
	// across is the width when the ranges begin. They are charged with it, and a
	// cell that comes after them, which no spreadsheet writes, does not make it
	// larger.
	across int
}

func (s *sheetScan) addMerged(ref string, merged *int) {
	if s.across == 0 {
		s.across = s.width
	}
	s.merges.add(ref, s.across, merged)
}

// sweep begins a pass over the cells of the sheet.
func (s *sheetScan) sweep() *mergedSweep { return s.merges.sweep(s.across) }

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
	pass := func(into *sheetScan, cell func(ref, value string, hidden bool)) error {
		rc, err := open()
		if err != nil {
			return err
		}
		return cmp.Or(p.scanWorksheet(ctx, rc, into, cell), rc.Close())
	}
	var texts int
	var count func(ref, value string, hidden bool)
	if p.shared != nil {
		count = func(ref, value string, hidden bool) { texts++; p.shared.count(ref, value, hidden, 1) }
	}
	if err := pass(scan, count); err != nil {
		return nil, err
	}
	if texts == 0 || len(scan.merges) == 0 {
		return scan, nil
	}
	sweep := scan.sweep()
	return scan, pass(nil, func(ref, value string, hidden bool) {
		if sweep.covers(ref) {
			p.shared.count(ref, value, hidden, -1)
		}
	})
}

// emitSharedCell sends the cell of a worksheet that shows a shared text. value is
// the cell's <v>, the text's index. The first cell a reader of the workbook sees a
// text in is where the text itself is sent, with its place in the grid, and the
// first of all where the workbook hides each of them. Any other cell is sent as a
// block nobody translates, which names the text it repeats. Each looks as its own
// cell does, and what looks different in the text is recorded where it stands.
func (p *smlParser) emitSharedCell(value, cellRef, style, partPath string, hidden bool, merges mergedRanges, emitBlock func(*model.Block)) {
	i, ok := p.shared.index(value)
	if !ok {
		return
	}
	col, row, placed := parseCellRefA1(cellRef)
	if placed && (!hidden || p.shared.texts[i].shown == 0) {
		if b, stretches := p.takeShared(i); b != nil {
			if g := cellGeometry(cellRef, partPath, merges); g != nil {
				b.SetGeometry(g)
			}
			b.SetSemanticRole(model.RoleTableCell, 0)
			p.grid.Place(b, row+1, col+1)
			if s, _ := b.Structure(); s != nil && s.Cell != nil {
				s.Cell.Others = p.shared.others(i)
			}
			p.styles.mark(b, style, p.shared.texts[i].text, stretches)
			emitBlock(b)
			return
		}
	}
	b := newCellBlock(p.shared.texts[i].text, cellRef, partPath)
	b.Properties["siIndex"] = strconv.Itoa(i)
	p.placeCell(b, cellRef, partPath, merges)
	if s, _ := b.Structure(); placed && p.shared.translated && s != nil && s.Cell != nil {
		s.Cell.Repeats = sharedTextName(p.shared.part, i)
	}
	p.styles.markWhole(b, style, p.shared.texts[i].text, p.shared.texts[i].font)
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
