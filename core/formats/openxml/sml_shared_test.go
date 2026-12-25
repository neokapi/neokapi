package openxml

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

const smlMain = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"`

// workbookOf is a workbook with the shared texts texts, each an <si>'s content,
// and the sheets, each the content of its <worksheet>. tabs are the sheets as the
// workbook lists them, by number, and hidden the ones it hides.
func workbookOf(t *testing.T, texts, sheets []string, tabs []int, hidden ...int) []byte {
	t.Helper()
	var types strings.Builder
	types.WriteString(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>`)
	var rels, list, sst strings.Builder
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	entries := make([]fidelityEntry, 0, len(sheets)+5)
	for i, s := range sheets {
		part := fmt.Sprintf("worksheets/sheet%d.xml", i+1)
		types.WriteString(`<Override PartName="/xl/` + part + `" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="%s/worksheet" Target="%s"/>`, i+1, rel, part)
		entries = append(entries, fidelityEntry{"xl/" + part, `<worksheet ` + smlMain + `>` + s + `</worksheet>`})
	}
	for _, n := range tabs {
		state := ""
		for _, h := range hidden {
			if h == n {
				state = ` state="hidden"`
			}
		}
		fmt.Fprintf(&list, `<sheet name="Tab %d" sheetId="%d"%s r:id="rId%d"/>`, n, n, state, n)
	}
	for _, text := range texts {
		sst.WriteString("<si>" + text + "</si>")
	}
	return buildFidelityPackage(t, append(entries,
		fidelityEntry{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` + types.String() + `</Types>`},
		fidelityEntry{"_rels/.rels", fidelityRootRels},
		fidelityEntry{"xl/workbook.xml", `<workbook ` + smlMain + ` xmlns:r="` + rel + `"><sheets>` + list.String() + `</sheets></workbook>`},
		fidelityEntry{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + rels.String() + `<Relationship Id="rId99" Type="` + rel + `/sharedStrings" Target="sharedStrings.xml"/></Relationships>`},
		fidelityEntry{"xl/sharedStrings.xml", `<sst ` + smlMain + `>` + sst.String() + `</sst>`},
	))
}

// rowOf is a row of cells, each showing the shared text of its index, and -1 for
// an empty one.
func rowOf(n int, texts ...int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<row r="%d">`, n)
	for i, text := range texts {
		if text >= 0 {
			fmt.Fprintf(&b, `<c r="%c%d" t="s"><v>%d</v></c>`, 'A'+i, n, text)
		}
	}
	return b.String() + `</row>`
}

// where writes each block of a workbook as its text and what the reader says of
// its place.
func where(blocks []*model.Block) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		line := b.SourceText()
		if at := b.TablePlace(); at.Row > 0 {
			g, _ := b.Geometry()
			line = fmt.Sprintf("%d%c%d %s", g.Page, 'A'+at.Column-1, at.Row, line)
			s, _ := b.Structure()
			if s.Cell.Others > 0 {
				line += fmt.Sprintf(" +%d", s.Cell.Others)
			}
			if s.Cell.Repeats != "" {
				line += " = " + s.Cell.Repeats
			}
		}
		if b.Visibility() != "" {
			line += " " + b.Visibility()
		}
		if b.LayoutLayer() != "" {
			line += " " + b.LayoutLayer()
		}
		if !b.Translatable {
			line = "(" + line + ")"
		}
		out = append(out, line)
	}
	return out
}

// A text stands where a reader of the workbook finds it: at the first cell that is
// not hidden, whatever hides the ones before. It is hidden only where each of its
// cells is.
func TestSharedTexts_StandWhereTheyAreShown(t *testing.T) {
	const done, crane, secret = 0, 1, 2
	texts := []string{`<t>Done</t>`, `<t>Crane</t>`, `<t>Secret</t>`}
	data := func(sheets ...string) string { return `<sheetData>` + strings.Join(sheets, "") + `</sheetData>` }
	hiddenRow := func(n int, texts ...int) string {
		return strings.Replace(rowOf(n, texts...), "<row ", `<row hidden="1" `, 1)
	}
	const columnB = `<cols><col min="2" max="2" hidden="1"/></cols>`
	for name, c := range map[string]struct {
		sheets []string
		hidden []int
		want   []string
	}{
		"a hidden first sheet": {
			sheets: []string{data(rowOf(1, done, secret), rowOf(2, secret)), data(rowOf(1, crane), rowOf(2, crane, done))}, hidden: []int{1},
			want: []string{
				"(Tab 1 hidden)", "(1A1 Done = 0 hidden)", "1B1 Secret +1 hidden", "(1A2 Secret = 2 hidden)",
				"(Tab 2)", "2A1 Crane +1", "(2A2 Crane = 1)", "2B2 Done +1",
			},
		},
		"a hidden column before": {
			sheets: []string{columnB + data(rowOf(1, crane, done, done), rowOf(2, done, secret))},
			want: []string{
				"(Tab 1)", "1A1 Crane", "(1B1 Done = 0 hidden)", "1C1 Done +2", "(1A2 Done = 0)", "1B2 Secret hidden",
			},
		},
		"a hidden row above": {
			sheets: []string{data(hiddenRow(1, done, secret), rowOf(2, crane, done), hiddenRow(3, crane))},
			want: []string{
				"(Tab 1)", "(1A1 Done = 0 hidden)", "1B1 Secret hidden", "1A2 Crane +1", "1B2 Done +1", "(1A3 Crane = 1 hidden)",
			},
		},
		"hidden cells only": {
			sheets: []string{columnB + data(hiddenRow(1, done, crane), rowOf(2, -1, crane)), data(rowOf(1, done, secret))}, hidden: []int{2},
			want: []string{
				"(Tab 1)", "1A1 Done +1 hidden", "1B1 Crane +1 hidden", "(1B2 Crane = 1 hidden)",
				"(Tab 2 hidden)", "(2A1 Done = 0 hidden)", "2B1 Secret hidden",
			},
		},
		// The sheet has no cell for a value under a merged range.
		"a merged cell over the one that is not hidden": {
			sheets: []string{data(hiddenRow(1, done), rowOf(2, crane, done)) + `<mergeCells><mergeCell ref="A2:B2"/></mergeCells>`},
			want:   []string{"(Tab 1)", "1A1 Done hidden", "1A2 Crane"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			tabs := []int{1, 2}[:len(c.sheets)]
			var got []string
			for _, line := range where(readXLSXBytes(t, workbookOf(t, texts, c.sheets, tabs, c.hidden...))) {
				if !strings.HasSuffix(line, " metadata") {
					got = append(got, strings.NewReplacer("xl/sharedStrings.xml/si[", "", "]", "").Replace(line))
				}
			}
			assert.Equal(t, c.want, got)
		})
	}
}

func TestSharedTexts_StandAtTheirFirstCell(t *testing.T) {
	texts := []string{`<t>Done</t>`, `<t>Harbour</t>`, `<t>Left behind</t>`, `<t> </t>`, `<t>Crane</t>`, `<t>Secret</t>`}
	data := workbookOf(t, texts, []string{
		`<sheetData>` + rowOf(1, 1, 3, 0) + rowOf(2, 4, 0) + `</sheetData><mergeCells><mergeCell ref="A1:B1"/></mergeCells>`,
		`<sheetData>` + rowOf(1, 0, 4) + `</sheetData>`,
		`<cols><col min="2" max="2" hidden="1"/></cols><sheetData>` + rowOf(1, 0, 5) + rowOf(3, 99) + `</sheetData>`,
	}, []int{3, 1, 2}, 2)

	assert.Equal(t, []string{
		"(Tab 3)",
		"3A1 Done +3",
		"3B1 Secret hidden",
		"(Tab 1)",
		"1A1 Harbour",
		"(1C1 Done = xl/sharedStrings.xml/si[0])",
		"1A2 Crane +1",
		"(1B2 Done = xl/sharedStrings.xml/si[0])",
		"(Tab 2 hidden)",
		"(2A1 Done = xl/sharedStrings.xml/si[0] hidden)",
		"(2B1 Crane = xl/sharedStrings.xml/si[4] hidden)",
		"Left behind metadata",
	}, where(readXLSXBytes(t, data)))
}

// The place of a text is no part of what it is: a cell more or less, or the
// sheets in another order, leaves its hashes, its key's seed and the revision of
// its source as they are.
func TestSharedTexts_ThePlaceIsNotTheText(t *testing.T) {
	texts := []string{`<t>Done</t>`, `<t>Harbour</t>`}
	one := readXLSXBytes(t, workbookOf(t, texts, []string{`<sheetData>` + rowOf(1, 0, 1) + `</sheetData>`, `<sheetData>` + rowOf(1, 1) + `</sheetData>`}, []int{1, 2}))
	two := readXLSXBytes(t, workbookOf(t, texts, []string{`<sheetData>` + rowOf(1, 0, 1, 0) + `</sheetData>`, `<sheetData>` + rowOf(1, 1) + `</sheetData>`}, []int{2, 1}))
	for i, name := range []string{"Done", "Harbour"} {
		a, b := blockByText(one, name), blockByText(two, name)
		require.NotNil(t, a)
		require.NotNil(t, b)
		assert.Equal(t, model.ComputeIdentity(a), model.ComputeIdentity(b), name)
		assert.Equal(t, a.ID, b.ID, name)
		assert.Equal(t, fmt.Sprintf("xl/sharedStrings.xml/si[%d]", i), a.Name)
		assert.Equal(t, a.Properties, b.Properties, name)
		assert.Equal(t, model.EditionRevision(a, model.EditionKey{}), model.EditionRevision(b, model.EditionKey{}), name)
		assert.NotEqual(t, model.ComputeLayoutHash(a), model.ComputeLayoutHash(b), "%s: its place is sent again", name)
	}
}

// Without the cells, a workbook is its texts in the order of their table.
func TestSharedTexts_WithoutTheCells(t *testing.T) {
	data := workbookOf(t, []string{`<t>Done</t>`, `<t>Harbour</t>`},
		[]string{`<sheetData>` + rowOf(1, 1, 0) + `</sheetData>`}, []int{1})
	r := NewReader()
	r.cfg.SetExtractNonTranslatableContent(false)
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromReader(bytes.NewReader(data), "book.xlsx", model.LocaleEnglish)))
	defer r.Close()
	assert.Equal(t, []string{"Done", "Harbour"}, where(testutil.FilterBlocks(testutil.CollectParts(t, r.Read(t.Context())))))
}

// The reader keeps every text until a cell shows it, and as little of it as it can:
// the source of an item only where the words do not say all of it. The block made
// from that is the one a reader makes of the item itself.
func TestSharedTexts_KeptAsTheirWords(t *testing.T) {
	const phonetic = `<rPh sb="0" eb="2"><t>とうきょう</t></rPh><phoneticPr fontId="1"/>`
	words := []string{`<t>One</t>`, `<t>Salt &amp; pepper</t>`, `<t xml:space="preserve"> One </t>`, `<t>two  words</t>`, `<t></t>`, ``, `<t> </t>`}
	source := []string{
		`<t xml:space="preserve">One</t>`, `<t>It&#8217;s</t>`, "<t>One\r\nTwo</t>", "\n  <t>One</t>\n",
		`<r><t>One</t></r>`, `<r><t xml:space="preserve">One </t></r><r><t>two</t></r>`,
		`<r><t xml:space="preserve">One </t></r><r><rPr><b/><color rgb="FFFF0000"/><sz val="20"/></rPr><t>two</t></r>`,
		`<t>東京</t>` + phonetic, `<r><rPr><i val="false"/></rPr><t>東京</t></r>` + phonetic,
	}
	items := slices.Concat(words, source)
	n := 0
	p := &smlParser{blockCounter: &n, shared: &sharedTexts{translated: true}}
	require.NoError(t, p.parseSharedStringsPart([]byte(`<sst `+smlMain+`><si>`+strings.Join(items, `</si><si>`)+`</si></sst>`), "xl/sharedStrings.xml", nil))
	require.Len(t, p.shared.texts, len(items))
	for i, s := range p.shared.texts {
		assert.Equal(t, i >= len(words), s.content != "", items[i])
	}

	row := make([]int, len(items))
	for i := range row {
		row[i] = i
	}
	data := workbookOf(t, items, []string{`<sheetData>` + rowOf(1, row...) + `</sheetData>`}, []int{1})
	r := NewReader()
	r.cfg.SetExtractNonTranslatableContent(false)
	require.NoError(t, r.Open(t.Context(), testutil.RawDocFromReader(bytes.NewReader(data), "book.xlsx", model.LocaleEnglish)))
	defer r.Close()
	atOnce := testutil.FilterBlocks(testutil.CollectParts(t, r.Read(t.Context())))
	var kept []*model.Block
	for _, b := range readXLSXBytes(t, data) {
		if b.Translatable {
			kept = append(kept, b)
		}
	}
	require.Len(t, kept, len(atOnce))
	require.Len(t, kept, len(items)-3)
	for i, b := range kept {
		assert.Equal(t, atOnce[i].ID, b.ID)
		assert.Equal(t, atOnce[i].Name, b.Name)
		assert.Equal(t, atOnce[i].Properties, b.Properties, b.Name)
		assert.Equal(t, atOnce[i].SourceRuns(), b.SourceRuns(), b.Name)
	}
}

// The index of a cell is read whole however it is written, and one longer than an
// index can be names no text. The text it stands for is then sent after the
// sheets, as one no cell shows.
func TestSharedTexts_TheIndexOfACell(t *testing.T) {
	read := func(cells string) []string {
		sheet := `<sheetData><row r="1">` + cells + `</row></sheetData>`
		return where(readXLSXBytes(t, workbookOf(t, []string{`<t>One</t>`, `<t>Two</t>`}, []string{sheet}, []int{1})))
	}
	plain := read(`<c r="A1" t="s"><v>1</v></c><c r="B1" t="s"><v>1</v></c>`)
	for name, cells := range map[string]string{
		"in pieces":        `<c r="A1" t="s"><v><!-- a -->0<![CDATA[0]]><?b c?><![CDATA[1]]></v></c><c r="B1" t="s"><v>1</v></c>`,
		"among whitespace": `<c r="A1" t="s"><v> 1 </v></c><c r="B1" t="s"><v>1</v></c>`,
	} {
		assert.Equal(t, plain, read(cells), name)
	}
	unread := read(`<c r="B1" t="s"><v>1</v></c>`)
	for name, cells := range map[string]string{
		"longer than an index": `<c r="A1" t="s"><v>` + strings.Repeat("0", longestSharedIndex) + `1</v></c><c r="B1" t="s"><v>1</v></c>`,
		"no number":            `<c r="A1" t="s"><v>one</v></c><c r="B1" t="s"><v>1</v></c>`,
		"past the last text":   `<c r="A1" t="s"><v>2</v></c><c r="B1" t="s"><v>1</v></c>`,
	} {
		assert.Equal(t, unread, read(cells), name)
	}
	// The scan does not find the index of such a cell, and the parse does.
	for _, b := range readXLSXBytes(t, workbookOf(t, []string{`<t>One</t>`},
		[]string{`<sheetData><row r="1"><c r="A1" t="s"><is><t>0</t></is></c></row></sheetData>`}, []int{1})) {
		if s, _ := b.Structure(); s != nil && s.Cell != nil {
			assert.GreaterOrEqual(t, s.Cell.Others, 0, b.SourceText())
		}
	}
}

// A cell whose index comes in many pieces costs its length, not the square of it.
func TestSharedTexts_AnIndexInManyPieces(t *testing.T) {
	allocated := func(pieces int) float64 {
		// The comments differ, so that the sheet is no zip bomb.
		var sheet strings.Builder
		sheet.WriteString(`<sheetData><row r="1"><c r="A1" t="s"><v>`)
		for i := range pieces {
			fmt.Fprintf(&sheet, "1<!--%x-->", uint32(i)*2654435761)
		}
		sheet.WriteString(`</v></c></row></sheetData>`)
		book := workbookOf(t, []string{`<t>One</t>`}, []string{sheet.String()}, []int{1})
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		require.NotEmpty(t, readXLSXBytes(t, book))
		runtime.ReadMemStats(&after)
		return float64(after.TotalAlloc - before.TotalAlloc)
	}
	allocated(10) // the first read fills caches
	few, many := allocated(10_000), allocated(20_000)
	t.Logf("%.1f MB for 10,000 pieces, %.1f MB for 20,000", few/1e6, many/1e6)
	assert.Less(t, many/few, 2.6, "twice the pieces take about twice the memory")
}

// A cancelled read ends in the middle of a sheet.
func TestScanWorksheet_EndsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	read := 0
	sheet := io.MultiReader(strings.NewReader(`<worksheet><sheetData>`), readerFunc(func(p []byte) (int, error) {
		if read++; read == 3 {
			cancel()
		}
		return copy(p, `<row r="1"><c r="A1"/></row>`), nil
	}))
	err := new(smlParser).scanWorksheet(ctx, sheet, &sheetScan{}, nil)
	require.ErrorIs(t, err, context.Canceled)
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// Where a text is sent says nothing of where it is written: a translation goes to
// its entry in the table of texts, and the cells and the sheets stay as they are.
func TestSharedTexts_WrittenFiles(t *testing.T) {
	texts := []string{
		`<t>Done</t>`,
		`<r><t>Do</t></r><r><rPr><b/></rPr><t>ne</t></r>`,
		`<t>Only on a hidden sheet</t>`,
		`<t>Left behind</t>`,
		`<t>Under a merged cell</t>`,
	}
	data := workbookOf(t, texts, []string{
		`<sheetData>` + rowOf(1, 1, 0) + rowOf(2, 0, 1) + `</sheetData>`,
		`<sheetData>` + rowOf(1, 2, 4) + `</sheetData><mergeCells><mergeCell ref="A1:B1"/></mergeCells>`,
	}, []int{1, 2}, 2)
	stands := func(done, hidden, left, under string) []string {
		return []string{
			"(Tab 1)", "1A1 " + done + " +1", "1B1 " + done + " +1",
			"(1A2 " + done + " = xl/sharedStrings.xml/si[0])", "(1B2 " + done + " = xl/sharedStrings.xml/si[1])",
			"(Tab 2 hidden)", "2A1 " + hidden + " hidden",
			left + " metadata", under + " metadata",
		}
	}
	assert.Equal(t, stands("Done", "Only on a hidden sheet", "Left behind", "Under a merged cell"), where(readXLSXBytes(t, data)))

	out := skeletonWriteBackRuns(t, data, "qps", func(runs []model.Run) []model.Run {
		loud := model.CloneRuns(runs)
		for _, r := range loud {
			if r.Text != nil {
				r.Text.Text = strings.ToUpper(r.Text.Text)
			}
		}
		return loud
	})
	for _, part := range []string{"xl/workbook.xml", "xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"} {
		assert.Equal(t, string(zipPart(t, data, part)), string(zipPart(t, out, part)), part)
	}
	want := string(zipPart(t, data, "xl/sharedStrings.xml"))
	for _, words := range []string{"Done", "Only on a hidden sheet", "Left behind", "Under a merged cell"} {
		want = strings.Replace(want, words, strings.ToUpper(words), 1)
	}
	want = strings.NewReplacer("<t>Do</t>", "<t>DO</t>", "<t>ne</t>", "<t>NE</t>").Replace(want)
	assert.Equal(t, want, string(zipPart(t, out, "xl/sharedStrings.xml")))
	assert.Equal(t, stands("DONE", "ONLY ON A HIDDEN SHEET", "LEFT BEHIND", "UNDER A MERGED CELL"), where(readXLSXBytes(t, out)))
}

// A text stands once in merged cells, whatever the cells under the first one
// hold, and once in the header of an Excel table. The name of the table's column
// is a text of the file's own and in no cell. A value the sheet does not show is
// hidden.
func TestSharedTexts_StandOnceInMergedCellsAndInATableHeader(t *testing.T) {
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	base := workbookOf(t, []string{`<t>Boat</t>`, `<t>Berth</t>`, `<t>Stella</t>`}, []string{
		`<sheetData>` + rowOf(1, 0, 1) + rowOf(2, 2, 2, 2) + `<row r="3"><c r="A3" t="s"><v>2</v></c><c r="B3"><v>7</v></c></row></sheetData>` +
			`<mergeCells><mergeCell ref="A2:B3"/></mergeCells>` +
			`<tableParts count="1"><tablePart xmlns:r="` + rel + `" r:id="rId1"/></tableParts>`,
	}, []int{1})
	zr, err := zip.NewReader(bytes.NewReader(base), int64(len(base)))
	require.NoError(t, err)
	var entries []fidelityEntry
	for _, f := range zr.File {
		entries = append(entries, fidelityEntry{f.Name, string(zipPart(t, base, f.Name))})
	}
	data := buildFidelityPackage(t, append(entries,
		fidelityEntry{"xl/worksheets/_rels/sheet1.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="` + rel + `/table" Target="../tables/table1.xml"/></Relationships>`},
		fidelityEntry{"xl/tables/table1.xml", `<table ` + smlMain + ` id="1" name="Boats" displayName="Boats" ref="A1:B3"><tableColumns count="2"><tableColumn id="1" name="Boat"/><tableColumn id="2" name="Berth"/></tableColumns></table>`},
	))
	assert.Equal(t, []string{
		"(Tab 1)", "1A1 Boat", "1B1 Berth", "1A2 Stella +1", "(1C2 Stella = xl/sharedStrings.xml/si[2])", "(1B3 7 hidden)",
		"Boat metadata", "Berth metadata",
	}, where(readXLSXBytes(t, data)))
}
