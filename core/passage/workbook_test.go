package passage_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// works is a workbook of two sheets: the state "Done" stands in three cells, a
// price has a number format and the date one the reader does not know, one row is
// hidden, and nothing shows "Left behind".
func works(t *testing.T, texts ...string) string {
	t.Helper()
	return string(testutil.BuildXLSX(t, testutil.XLSX{
		SharedStrings: texts, CellXfs: []int{0, 4, 27},
		Sheets: []testutil.XLSXSheet{
			{Name: "Works", SheetData: `<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" s="1"><v>1250.5</v></c></row>` +
				`<row r="2" hidden="1"><c r="A2" t="s"><v>2</v></c><c r="B2" t="s"><v>1</v></c><c r="C2" s="2"><v>46000</v></c></row>`},
			{Name: "Later", SheetData: `<row r="3"><c r="B3" t="s"><v>1</v></c></row>`},
		},
	}))
}

// grid is an answer's units as a reader meets them: the place, the words shown,
// and what the answer says of the unit.
func grid(p *passage.Passage) []string {
	out := make([]string, 0, len(p.Units))
	for _, u := range p.Units {
		runs := u.Source.Runs
		if u.Edition != nil && len(u.Edition.Runs) > 0 {
			runs = u.Edition.Runs
		}
		line := []string{text(runs)}
		say := func(words string, on bool) {
			if on {
				line = append(line, words)
			}
		}
		if c := u.Cell; c != nil {
			line = slices.Insert(line, 0, c.Name)
			say(fmt.Sprintf("+%d", c.Others), c.Others > 0)
		}
		say("fixed", u.Fixed && u.Repeats == nil)
		say("repeats", u.Repeats != nil)
		say("outside", u.Outside)
		say("hidden", u.Hidden)
		out = append(out, strings.Join(line, " "))
	}
	return out
}

func TestReadWorkbook(t *testing.T) {
	r := checkout(t, map[string]string{
		"works.xlsx":    works(t, "Harbour", "Done", "Crane", "Left behind"),
		"nb/works.xlsx": works(t, "Havn", "Ferdig", "Kran", "Glemt"),
	})
	nb := model.Variant("nb")
	whole, err := r.Read(t.Context(), passage.Request{Ref: passage.At("works.xlsx", "", nb), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"Works fixed",
		"A1 Havn", "B1 Ferdig +2", "C1 1,250.50 fixed",
		"A2 Kran hidden", "B2 Ferdig repeats hidden", "C2 46000 fixed hidden",
		"Later fixed",
		"B3 Ferdig repeats",
		"Glemt outside",
	}, grid(whole))

	done := whole.Units[2]
	for _, i := range []int{5, 8} {
		u := whole.Units[i]
		assert.Equal(t, &change.Ref{Doc: "works.xlsx", Block: done.Ref.Block}, u.Repeats)
		assert.Equal(t, "Done", text(u.Source.Runs))
		assert.True(t, u.Fixed)
		assert.NotEqual(t, done.Ref.Block, u.Ref.Block)
		assert.False(t, u.Edition.Waiting, "only the text itself waits for anybody")
	}

	t.Run("words in a repeated cell are found in the edition shown", func(t *testing.T) {
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.Address{
			Ref: change.Ref{Doc: "works.xlsx", Block: whole.Units[8].Ref.Block, Edition: nb}, Words: "Ferdig"}})
		require.NoError(t, err)
		require.NotNil(t, p.Words)
		assert.True(t, p.Words.Found)
	})
	t.Run("a sheet is a section, and ends where the sheets do", func(t *testing.T) {
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("works.xlsx", whole.Units[8].Ref.Block, nb)})
		require.NoError(t, err)
		assert.Equal(t, passage.ContainerSection, p.Container.Kind)
		assert.Equal(t, "Later", p.Container.Title)
		assert.Equal(t, []string{"Later fixed", "B3 Ferdig repeats"}, grid(p))
	})
	t.Run("a text no cell shows is read on its own", func(t *testing.T) {
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("works.xlsx", whole.Units[9].Ref.Block, nb)})
		require.NoError(t, err)
		assert.Equal(t, []string{"Glemt outside"}, grid(p))
		assert.True(t, p.Container.MoreBefore)
	})
}

// A hidden cell can come before the text it repeats. It has the words of the text
// however little of the document is read.
func TestReadWorkbook_AHiddenCellBeforeItsText(t *testing.T) {
	book := func(texts ...string) string {
		row := func(n int, attrs string) string {
			return fmt.Sprintf(`<row r="%d"%s><c r="A%d" t="s"><v>%d</v></c><c r="B%d" t="s"><v>0</v></c></row>`, n, attrs, n, n, n)
		}
		return string(testutil.BuildXLSX(t, testutil.XLSX{SharedStrings: texts, Sheets: []testutil.XLSXSheet{
			{Name: "Works", SheetData: row(1, ` hidden="1"`) + row(2, ` hidden="1"`) + row(3, "") + row(4, "")}}}))
	}
	r := checkout(t, map[string]string{
		"works.xlsx":    book("Done", "Harbour", "Crane", "Pier", "Lamps"),
		"nb/works.xlsx": book("Ferdig", "Havn", "Kran", "Brygge", "Lamper"),
	})
	all := []string{"Works fixed",
		"A1 Havn hidden", "B1 Ferdig repeats hidden", "A2 Kran hidden", "B2 Ferdig repeats hidden",
		"A3 Brygge", "B3 Ferdig +3", "A4 Lamper", "B4 Ferdig repeats"}
	at := passage.At("works.xlsx", "", model.Variant("nb"))
	whole, err := r.Read(t.Context(), passage.Request{Ref: at, Extent: passage.ExtentDocument})
	require.NoError(t, err)
	assert.Equal(t, all, grid(whole))

	page, err := r.Read(t.Context(), passage.Request{Ref: at, Extent: passage.ExtentDocument, Limit: 3})
	require.NoError(t, err)
	assert.Equal(t, all[:3], grid(page))
	assert.Equal(t, whole.Units[2].Repeats, page.Units[2].Repeats)
	assert.NotEmpty(t, page.After)

	// The part read ends before the text.
	st, err := r.Source.Stretch(t.Context(), passage.Query{Doc: "works.xlsx", Edition: model.Variant("nb"), After: 3})
	require.NoError(t, err)
	require.Len(t, st.Blocks, 3)
	require.NotNil(t, st.Blocks[2].Shows)
	assert.Equal(t, "Ferdig", st.Blocks[2].Shows.TargetText("nb"))
	assert.True(t, st.MoreAfter)

	at.Block = whole.Units[4].Ref.Block
	near, err := r.Read(t.Context(), passage.Request{Ref: at, Extent: passage.ExtentDocument, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, all[4:5], grid(near))
}

// A name a file makes up leads nowhere, and the cell says its own words.
func TestReadWorkbook_ANameThatLeadsNowhere(t *testing.T) {
	cell := &model.Block{ID: "c", Name: "sheet/B2", Type: "cell"}
	cell.SetSourceRuns([]model.Run{{Text: &model.TextRun{Text: "Done"}}})
	cell.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell,
		Cell: &model.CellPosition{Table: "sheet/A1", Row: 2, Column: 2, Repeats: "another/document"}})
	cell.SetGeometry(&model.GeometryAnnotation{Origin: model.OriginCellGrid, BBox: model.Rect{X: 1, Y: 1, W: 1, H: 1}})
	assert.Equal(t, "another/document", cell.RepeatedText())

	r := &passage.Reader{Source: given{cell}}
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("a.xlsx", "", model.Variant("nb")), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	assert.Equal(t, []string{"B2 Done fixed"}, grid(p))

	cell.Translatable = true
	assert.Empty(t, cell.RepeatedText(), "a text of its own repeats nothing")
}
