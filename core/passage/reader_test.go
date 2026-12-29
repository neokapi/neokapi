package passage_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/registry"
)

// beside is a directory whose translations are files of their own, at
// <language>/<name>.
type beside struct{ filehome.DirLayout }

func (l beside) Locate(ctx context.Context, doc string) (filehome.Doc, error) {
	source := doc
	var own *model.EditionKey
	if head, rest, ok := strings.Cut(doc, "/"); ok && head == "nb" {
		k := model.Variant("nb")
		source, own = rest, &k
	}
	d, err := l.DirLayout.Locate(ctx, source)
	if err != nil {
		return d, err
	}
	d.Edition = own
	d.EditionFile = func(k model.EditionKey) (filehome.EditionFile, bool) {
		rel := string(k.Locale) + "/" + path.Base(d.Ref)
		return filehome.EditionFile{Ref: rel, Path: filepath.Join(l.Root, filepath.FromSlash(rel))}, true
	}
	return d, nil
}

// checkout is a directory of files as a passage reads them: English, written
// in Norwegian and German too.
func checkout(t *testing.T, files map[string]string) *passage.Reader {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	home := filehome.New(beside{filehome.DirLayout{Root: dir, Formats: reg, SourceLocale: "en"}}, filehome.Options{})
	return &passage.Reader{
		Source: &passage.Documents{
			Service: change.NewService(filehome.Formats{Registry: reg}, change.OneHome(home)),
			Describe: func(_ context.Context, doc string) (passage.Document, []model.EditionKey, error) {
				return passage.Document{Language: "en"}, []model.EditionKey{model.Variant("nb"), model.Variant("de")}, nil
			},
		},
		Keyed: func(format string) bool { return reg.NamesBlocksByKey(registry.FormatID(format)) },
	}
}

// text is runs as a reader sees them, with each code by what it stands for.
func text(runs []model.Run) string { return model.RunsDisplayText(runs) }

// lines is an answer's units, each as "role: text".
func lines(p *passage.Passage) []string {
	out := []string{}
	for _, u := range p.Units {
		runs := u.Source.Runs
		if u.Edition != nil {
			runs = u.Edition.Runs
		}
		role := string(u.Role)
		if u.Level > 0 {
			role = fmt.Sprint(role, u.Level)
		}
		out = append(out, role+": "+text(runs))
	}
	return out
}

// keyOf is the key of the unit of doc whose own text is want.
func keyOf(t *testing.T, r *passage.Reader, doc, want string) string {
	t.Helper()
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At(doc, "", model.EditionKey{}), Extent: passage.ExtentDocument, Limit: passage.MaxLimit})
	require.NoError(t, err)
	for _, u := range p.Units {
		if text(u.Source.Runs) == want {
			return u.Ref.Block
		}
	}
	require.Failf(t, "no such unit", "%s holds no %q: %v", doc, want, lines(p))
	return ""
}

const guide = `# Guide

Welcome.

## Alerts

An alert opens a **case**.

- Close it
- Snooze it

### Details

More about alerts.

## Billing

You pay monthly.
`

const guideNB = `# Veiledning

Velkommen.

## Varsler

Et varsel åpner en **sak**.

- Lukk det
- Utsett det

### Detaljer

Mer om varsler.

## Fakturering

Du betaler månedlig.
`

// page starts and ends with a heading that has nothing under it.
const page = `# About us

# Our mission

We help people write.

# Contact
`

func TestReadContainer(t *testing.T) {
	bundle := func() string {
		type props struct {
			File      string `json:"file"`
			Component string `json:"component"`
			JSXPath   string `json:"jsxPath"`
		}
		var blocks []map[string]any
		for _, s := range [][3]string{
			{"Header", "h1", "Projects"}, {"Dialog", "h2", "Delete project"}, {"Dialog", "p", "This cannot be undone."},
			{"Dialog", "button", "Delete"}, {"Footer", "a", "Help"},
		} {
			blocks = append(blocks, map[string]any{
				"id": "b" + strconv.Itoa(len(blocks)), "hash": "h" + strconv.Itoa(len(blocks)), "translatable": true, "type": "jsx:element",
				"source": []any{map[string]any{"text": s[2]}}, "targets": map[string]any{}, "placeholders": []any{},
				"properties": props{File: "src/Projects.tsx", Component: s[0], JSXPath: s[0] + ">" + s[1]},
			})
		}
		b, err := json.Marshal(map[string]any{
			"schemaVersion": "1.0", "kind": "kapi-bundle",
			"generator": map[string]any{"id": "test", "version": "1"},
			"project":   map[string]any{"id": "p", "sourceLocale": "en"},
			"documents": []any{map[string]any{"id": "d", "documentType": "jsx", "path": "src/Projects.tsx", "blocks": blocks}},
		})
		require.NoError(t, err)
		return string(b)
	}

	for _, tt := range []struct {
		name  string
		files map[string]string
		doc   string
		// at is the text of the block asked about.
		at      string
		edition string
		kind    passage.ContainerKind
		title   string
		want    []string
		rung    passage.Rung
	}{
		{
			name: "a paragraph is read in its section", files: map[string]string{"guide.md": guide}, doc: "guide.md", at: "An alert opens a case.",
			kind: passage.ContainerSection, title: "Alerts", rung: passage.RungLaidOut,
			want: []string{"heading2: Alerts", "paragraph: An alert opens a case.", "list_item: Close it", "list_item: Snooze it", "heading3: Details", "paragraph: More about alerts."},
		},
		{
			name: "a subsection ends at the next heading above it", files: map[string]string{"guide.md": guide}, doc: "guide.md", at: "More about alerts.",
			kind: passage.ContainerSection, title: "Details", rung: passage.RungLaidOut,
			want: []string{"heading3: Details", "paragraph: More about alerts."},
		},
		{
			name: "a heading is read with what it heads", files: map[string]string{"guide.md": guide}, doc: "guide.md", at: "Billing",
			kind: passage.ContainerSection, title: "Billing", rung: passage.RungLaidOut,
			want: []string{"heading2: Billing", "paragraph: You pay monthly."},
		},
		{
			name: "a heading with nothing under it comes with the text after it", files: map[string]string{"page.md": page}, doc: "page.md", at: "About us",
			kind: passage.ContainerSection, title: "About us", rung: passage.RungLaidOut,
			want: []string{"heading1: About us", "heading1: Our mission"},
		},
		{
			name: "at the end of the document, with the text before it", files: map[string]string{"page.md": page}, doc: "page.md", at: "Contact",
			kind: passage.ContainerSection, title: "Contact", rung: passage.RungLaidOut,
			want: []string{"paragraph: We help people write.", "heading1: Contact"},
		},
		{
			name: "a document that says one thing", files: map[string]string{"one.md": "# Hello\n"}, doc: "one.md", at: "Hello",
			kind: passage.ContainerSection, title: "Hello", rung: passage.RungLaidOut,
			want: []string{"heading1: Hello"},
		},
		{
			name: "a translation in a file of its own", files: map[string]string{"guide.md": guide, "nb/guide.md": guideNB}, doc: "guide.md", at: "More about alerts.", edition: "nb",
			kind: passage.ContainerSection, title: "Details", rung: passage.RungLaidOut,
			want: []string{"heading3: Detaljer", "paragraph: Mer om varsler."},
		},
		{
			name:  "a keyed file with nothing that heads its strings",
			files: map[string]string{"en.json": `{"title": "Welcome", "nav": {"home": "Home", "help": "Help"}, "bye": "Goodbye"}`}, doc: "en.json", at: "Home",
			kind: passage.ContainerWindow, title: "en.json", rung: passage.RungNeighbours,
			want: []string{"text: Welcome", "text: Home", "text: Help", "text: Goodbye"},
		},
		{
			name: "a page with no heading", files: map[string]string{"note.md": "Close the lid.\n\nRestart it.\n"}, doc: "note.md", at: "Restart it.",
			kind: passage.ContainerWindow, title: "note.md", rung: passage.RungNeighbours,
			want: []string{"paragraph: Close the lid.", "paragraph: Restart it."},
		},
		{
			name: "an office document", files: map[string]string{"plan.docx": docx(t, "Heading1:Plan", ":Start here.", "Heading1:Costs", ":It costs little.", "Heading1:Dates", ":In May.")}, doc: "plan.docx", at: "It costs little.",
			kind: passage.ContainerSection, title: "Costs", rung: passage.RungLaidOut,
			want: []string{"heading1: Costs", "paragraph: It costs little."},
		},
		{
			name: "a string of an interface component", files: map[string]string{"app.kbf.json": bundle()}, doc: "app.kbf.json", at: "Delete",
			kind: passage.ContainerComponent, title: "Dialog", rung: passage.RungLaidOut,
			want: []string{"heading2: Delete project", "paragraph: This cannot be undone.", "button: Delete"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := checkout(t, tt.files)
			at := passage.At(tt.doc, keyOf(t, r, tt.doc, tt.at), model.EditionKey{})
			if tt.edition != "" {
				at.Edition = model.Variant(model.LocaleID(tt.edition))
			}
			p, err := r.Read(t.Context(), passage.Request{Ref: at})
			require.NoError(t, err)
			assert.Equal(t, tt.want, lines(p))
			assert.Equal(t, tt.kind, p.Container.Kind)
			assert.Equal(t, tt.title, p.Container.Title)
			assert.Equal(t, tt.rung, p.Rung)
			assert.Equal(t, at, p.Ref)
			assert.Len(t, p.Ladder, len(passage.Rungs()))
			assert.Empty(t, p.Marks)
			assert.Len(t, p.Unread, len(passage.MarkKinds()), "no marker reads any kind, and the answer says so")
		})
	}
}

// A unit has the number of its list item, and a text that is too long to be one
// is left out.
func TestReadKeepsTheNumbersOfAList(t *testing.T) {
	item := func(id, marker string) passage.Block {
		b := model.NewBlock(id, "Step "+id)
		b.SetListMarker(marker)
		return passage.Block{Block: b}
	}
	text := model.NewBlock("d", "No item")
	text.SetStructure(&model.StructureAnnotation{Role: model.RoleParagraph, Marker: "4."})
	r := &passage.Reader{Source: oneStretch{
		Document: passage.Document{Doc: "steps.md", Format: "markdown", Language: "en"},
		Blocks:   []passage.Block{item("a", "3."), item("b", ""), item("c", strings.Repeat("1.", 21)), {Block: text}}, At: -1,
	}}
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("steps.md", "", model.EditionKey{}), Extent: passage.ExtentDocument, Marks: []passage.MarkKind{}})
	require.NoError(t, err)
	var markers []string
	for _, u := range p.Units {
		markers = append(markers, u.Marker)
	}
	assert.Equal(t, []string{"3.", "", "", ""}, markers)
}

// oneStretch is a source that answers every query with the same blocks.
type oneStretch passage.Stretch

func (s oneStretch) Stretch(context.Context, passage.Query) (*passage.Stretch, error) {
	st := passage.Stretch(s)
	return &st, nil
}

// What a reader recorded about a string of a keyed file is its role. Only a
// string it recorded nothing about is a text.
func TestReadKeepsTheRecordedRoleOfAKeyedFile(t *testing.T) {
	heading, button, plain := model.NewBlock("title", "Welcome"), model.NewBlock("save", "Save"), model.NewBlock("body", "Every change is kept.")
	heading.SetStructure(&model.StructureAnnotation{Role: model.RoleHeading, Level: 1})
	button.Type = "button"
	r := &passage.Reader{
		Source: oneStretch{Document: passage.Document{Doc: "en.json", Format: "json", Language: "en"},
			Blocks: []passage.Block{{Block: heading}, {Block: button}, {Block: plain}}, At: -1},
		Keyed: func(format string) bool { return format == "json" },
	}
	q := passage.Request{Ref: passage.At("en.json", "", model.EditionKey{}), Extent: passage.ExtentDocument, Marks: []passage.MarkKind{}}
	p, err := r.Read(t.Context(), q)
	require.NoError(t, err)
	assert.Equal(t, []string{"heading1: Welcome", "button: Save", "text: Every change is kept."}, lines(p))

	r.Keyed = nil
	p, err = r.Read(t.Context(), q)
	require.NoError(t, err)
	assert.Equal(t, []string{"heading1: Welcome", "button: Save", "paragraph: Every change is kept."}, lines(p))
}

// A cell says where it sits in its table, whatever part of the table is read,
// and its table leads to the row that heads the columns.
func TestReadCells(t *testing.T) {
	var big strings.Builder
	big.WriteString("Before.\n\n| Name | Price |\n|---|---|\n")
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&big, "| Item %d | %d kr |\n", i, i)
	}
	big.WriteString("\n| | Other |\n|---|---|\n| | alone |\n")
	r := checkout(t, map[string]string{"prices.md": big.String(), "prices.csv": "Name,Price\nItem 1,1 kr\nItem 2,\nItem 3,3 kr\n"})
	cells := func(p *passage.Passage) map[string]passage.Cell {
		out := map[string]passage.Cell{}
		for _, u := range p.Units {
			if u.Cell != nil {
				out[text(u.Source.Runs)] = *u.Cell
			}
		}
		return out
	}

	// A window in the middle of the table counts from the table's first row.
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("prices.md", keyOf(t, r, "prices.md", "Item 40"), model.EditionKey{})})
	require.NoError(t, err)
	got := cells(p)
	assert.NotContains(t, got, "Name")
	at := got["Item 40"]
	assert.Equal(t, 41, at.Row)
	assert.Equal(t, 1, at.Column)
	assert.Equal(t, 2, got["40 kr"].Column)

	// The table's own key reaches its first row.
	p, err = r.Read(t.Context(), passage.Request{Ref: passage.At("prices.md", at.Table, model.EditionKey{}), Extent: passage.ExtentDocument, Limit: 5})
	require.NoError(t, err)
	got = cells(p)
	assert.Equal(t, passage.Cell{Table: at.Table, Row: 1, Column: 2, Columns: 2, Header: true}, got["Price"])

	// The next table is another one, and an empty cell holds its column.
	p, err = r.Read(t.Context(), passage.Request{Ref: passage.At("prices.md", keyOf(t, r, "prices.md", "alone"), model.EditionKey{})})
	require.NoError(t, err)
	got = cells(p)
	assert.Equal(t, 2, got["alone"].Column)
	assert.Equal(t, 2, got["alone"].Row)
	assert.Equal(t, got["Other"].Table, got["alone"].Table)
	assert.NotEqual(t, at.Table, got["alone"].Table)

	// A delimited file keeps the row its header takes, and an empty value
	// leaves a gap.
	p, err = r.Read(t.Context(), passage.Request{Ref: passage.At("prices.csv", "", model.EditionKey{}), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	got = cells(p)
	assert.Equal(t, 2, got["Item 1"].Row)
	assert.Equal(t, 4, got["Item 3"].Row)
	assert.Equal(t, 4, got["3 kr"].Row)
	assert.Equal(t, 2, got["3 kr"].Column)
}

// given is a Source that answers with the blocks a test gives it.
type given []*model.Block

func (g given) Stretch(context.Context, passage.Query) (*passage.Stretch, error) {
	st := &passage.Stretch{Document: passage.Document{Doc: "table.x", Language: "en"}, At: -1}
	for _, b := range g {
		st.Blocks = append(st.Blocks, passage.Block{Block: b, ID: b.ID})
	}
	return st, nil
}

// A file can claim that a cell covers a billion columns, or that it sits in a
// row no table has. An answer never passes such a number on.
// The answer carries units and no groups, so its units say what is empty in the
// tables around them.
func TestReadCells_TheEmptyOnes(t *testing.T) {
	r := checkout(t, map[string]string{"form.adoc": "Before.\n\n|===\n| | |\n|===\n\n" +
		"|===\n| | |\n\n| Name | |\n\n| | |\n| | |\n|===\n\nBetween.\n\n[cols=2]\n|===\n| | \n| | \n|===\n\nAfter.\n"})
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("form.adoc", "", model.EditionKey{}), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	units := map[string]passage.Unit{}
	for _, u := range p.Units {
		units[text(u.Source.Runs)] = u
	}
	require.Len(t, units, 4)
	assert.Equal(t, []passage.TableSize{{Rows: 1, Columns: 3}}, units["Before."].TablesAfter)
	name := units["Name"].Cell
	require.NotNil(t, name)
	assert.Equal(t, passage.Cell{Table: name.Table, Row: 2, Column: 1, Columns: 3, Rows: 4, First: true, Header: name.Header}, *name)
	assert.Equal(t, []passage.TableSize{{Rows: 2, Columns: 2}}, units["Between."].TablesAfter)
	assert.Empty(t, units["After."].TablesBefore)
	assert.Empty(t, units["After."].TablesAfter)
	assert.Equal(t, passage.RungLaidOut, p.Rung)
}

// A unit carries how its text looks in the document, and what is no colour is
// left out of the answer.
func TestReadTheLookOfAText(t *testing.T) {
	navy, yellow := model.Color{Value: "#1f3864", Theme: model.ThemeAccent1}, model.Color{Value: "#ffff00"}
	crafted := model.Color{Value: "red;background:url(https://example.com/x)", Theme: "none"}
	read := func(set func(*model.Block)) passage.Unit {
		b := model.NewBlock("c", "one two three")
		b.Name = "c"
		set(b)
		r := &passage.Reader{Source: given{b}}
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("table.x", "", model.EditionKey{}), Extent: passage.ExtentDocument})
		require.NoError(t, err)
		require.Len(t, p.Units, 1)
		return p.Units[0]
	}

	u := read(func(b *model.Block) {
		b.SetStructure(&model.StructureAnnotation{Role: model.RoleTableCell,
			Cell: &model.CellPosition{Table: "c", Row: 1, Column: 1, Columns: 3, Rows: 2,
				Blanks: []model.BlankFill{{Row: 1, Column: 2, Background: navy}, {Row: 2, Column: 1, Background: crafted}}},
			TablesAfter: []model.TableSize{{Rows: 1, Columns: 2, Blanks: []model.BlankFill{{Row: 1, Column: 1, Columns: 2, Background: yellow}}}}})
		b.MarkAppearance(model.AppearanceAnnotation{Align: model.AlignCenter, CellBackground: navy},
			[]model.Look{{End: 4}, {End: 7, Background: yellow}, {End: 13}})
	})
	assert.Equal(t, &passage.Appearance{Align: model.AlignCenter}, u.Appearance)
	runs := u.Source.Runs
	assert.Equal(t, []model.TextLook{{Span: model.RangeAnchor(runs, 4, 7), Background: yellow}}, u.Looks)
	assert.Equal(t, navy, u.Cell.Background)
	assert.Equal(t, []model.BlankFill{{Row: 1, Column: 2, Background: navy}}, u.Cell.Blanks)
	assert.Equal(t, []passage.TableSize{{Rows: 1, Columns: 2, Blanks: []model.BlankFill{{Row: 1, Column: 1, Columns: 2, Background: yellow}}}}, u.TablesAfter)

	u = read(func(b *model.Block) {
		b.SetAnno(model.AnnoAppearance, &model.AppearanceAnnotation{Align: "left", Color: crafted, Background: crafted, Size: "72pt", CellBackground: crafted})
	})
	assert.Nil(t, u.Appearance)
	assert.Nil(t, u.Looks)

	data, err := json.Marshal(read(func(*model.Block) {}))
	require.NoError(t, err)
	for _, name := range []string{"appearance", "looks", "background", "blanks"} {
		assert.NotContains(t, string(data), name, "a text without a look of its own costs nothing")
	}
}

func TestReadCells_ASizeNoTableHas(t *testing.T) {
	read := func(size model.TableSize, columns, rows int) passage.Unit {
		b := model.NewBlock("c", "c")
		b.Name = "c"
		b.SetStructure(&model.StructureAnnotation{
			Role: model.RoleTableCell, TablesBefore: []model.TableSize{size, {Rows: 1, Columns: 1}}, TablesAfter: []model.TableSize{size}, ColSpan: 3, RowSpan: 3,
			Cell: &model.CellPosition{Table: "c", Row: 2, Column: 2, Columns: columns, Rows: rows},
		})
		r := &passage.Reader{Source: given{b}}
		p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("table.x", "", model.EditionKey{}), Extent: passage.ExtentDocument})
		require.NoError(t, err)
		require.Len(t, p.Units, 1)
		return p.Units[0]
	}
	one := passage.TableSize{Rows: 1, Columns: 1}
	u := read(model.TableSize{Rows: model.MaxTableRows, Columns: model.MaxTableColumns}, 3, 9)
	largest := passage.TableSize{Rows: model.MaxTableRows, Columns: model.MaxTableColumns}
	assert.Equal(t, []passage.TableSize{largest, one}, u.TablesBefore)
	assert.Equal(t, []passage.TableSize{largest}, u.TablesAfter)
	assert.Equal(t, passage.Cell{Table: "c", Row: 2, Column: 2, Columns: 3, Rows: 9, ColumnSpan: 2, RowSpan: 3, First: true}, *u.Cell,
		"a cell can cover empty rows and columns of its table")

	for _, size := range []model.TableSize{{Rows: 0, Columns: 1}, {Rows: 1, Columns: -1}, {Rows: model.MaxTableRows + 1, Columns: 1}, {Rows: 1, Columns: model.MaxTableColumns + 1}} {
		u := read(size, size.Columns, size.Rows)
		assert.Equal(t, []passage.TableSize{one}, u.TablesBefore, "%v", size)
		assert.Empty(t, u.TablesAfter, "%v", size)
		assert.Equal(t, passage.Cell{Table: "c", Row: 2, Column: 2, First: true}, *u.Cell, "%v: narrower than its own cell, or larger than a table can be", size)
	}
}

func TestReadCells_ABoundOnWhatAFileClaims(t *testing.T) {
	const absurd = 1_000_000_000
	cell := func(id string, row, column int, set func(*model.Block, *model.StructureAnnotation)) *model.Block {
		b := model.NewBlock(id, id)
		b.Name = id
		s := &model.StructureAnnotation{Role: model.RoleTableCell, Cell: &model.CellPosition{Table: "t", Row: row, Column: column}}
		if set != nil {
			set(b, s)
		}
		b.SetStructure(s)
		return b
	}
	spans := func(rows, columns int) func(*model.Block, *model.StructureAnnotation) {
		return func(_ *model.Block, s *model.StructureAnnotation) { s.RowSpan, s.ColSpan = rows, columns }
	}
	merged := func(rows, columns float64) func(*model.Block, *model.StructureAnnotation) {
		return func(b *model.Block, _ *model.StructureAnnotation) {
			b.SetGeometry(&model.GeometryAnnotation{Origin: model.OriginCellGrid, BBox: model.Rect{W: columns, H: rows}})
		}
	}
	at := func(row, column, rowSpan, columnSpan int) *passage.Cell {
		return &passage.Cell{Table: "t", Row: row, Column: column, RowSpan: rowSpan, ColumnSpan: columnSpan}
	}
	named := func(name string, c *passage.Cell) *passage.Cell { c.Name = name; return c }
	// The table's last cell sits in row 3, column 4.
	last := cell("last", 3, 4, nil)
	for _, tt := range []struct {
		name  string
		block *model.Block
		want  *passage.Cell
	}{
		{"a span the table holds", cell("c", 1, 2, spans(2, 3)), at(1, 2, 2, 3)},
		{"a span of a billion", cell("c", 1, 2, spans(absurd, absurd)), at(1, 2, 3, 3)},
		{"a merged range of a worksheet", cell("c", 2, 1, merged(1e300, 1e300)), named("A2", at(2, 1, 2, 4))},
		{"a merged range that is no number", cell("c", 2, 1, merged(math.NaN(), math.Inf(-1))), named("A2", at(2, 1, 0, 0))},
		{"a span below one", cell("c", 1, 1, spans(-absurd, 0)), at(1, 1, 0, 0)},
		{"a span in the last cell", cell("c", 3, 4, spans(2, 2)), at(3, 4, 0, 0)},
		{"a row past every table", cell("c", absurd, 1, nil), nil},
		{"a column past every table", cell("c", 1, absurd, nil), nil},
		{"a row before the first", cell("c", 0, 1, nil), nil},
		{"a column before the first", cell("c", 1, -1, nil), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := &passage.Reader{Source: given{tt.block, last}}
			p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("table.x", "", model.EditionKey{}), Extent: passage.ExtentDocument})
			require.NoError(t, err)
			require.Len(t, p.Units, 2)
			assert.Equal(t, tt.want, p.Units[0].Cell)
			assert.Equal(t, at(3, 4, 0, 0), p.Units[1].Cell)
			assert.Equal(t, passage.RungLaidOut, p.Rung, "a table is something to lay out")
		})
	}
}

// The source says why a document is not rendered, and the answer carries it.
func TestReadWhyNotRendered(t *testing.T) {
	r := checkout(t, map[string]string{"guide.md": guide})
	at := passage.At("guide.md", keyOf(t, r, "guide.md", "You pay monthly."), model.EditionKey{})
	for _, why := range []passage.Why{passage.WhyNoRendering, passage.WhyNoCopy, passage.WhyNoTable} {
		r.Rendering = func(_ context.Context, _ passage.Document, _ model.EditionKey, blocks []passage.Block) (string, passage.Why) {
			assert.Len(t, blocks, 2, "it is asked about the blocks of the answer")
			return "", why
		}
		p, err := r.Read(t.Context(), passage.Request{Ref: at})
		require.NoError(t, err)
		assert.Equal(t, passage.RungLaidOut, p.Rung)
		assert.Equal(t, passage.Step{Rung: passage.RungRendered, Why: why}, p.Ladder[1])
	}
}

// Every form of a plural and every placeholder of a string reaches the
// answer.
func TestReadKeepsPluralsAndPlaceholders(t *testing.T) {
	r := checkout(t, map[string]string{
		"app.arb":    `{"@@locale": "en", "files": "{count, plural, one{{count} file} other{{count} files}} in {folder}", "@files": {"placeholders": {"count": {}, "folder": {}}}}`,
		"nb/app.arb": `{"@@locale": "nb", "files": "{count, plural, one{{count} fil} other{{count} filer}} i {folder}"}`,
	})
	doc, err := r.Read(t.Context(), passage.Request{Ref: passage.At("app.arb", "", model.Variant("nb")), Extent: passage.ExtentDocument})
	require.NoError(t, err)
	require.Len(t, doc.Units, 1)
	u := doc.Units[0]
	require.NotNil(t, u.Edition)
	for _, got := range []struct {
		runs []model.Run
		want map[string]string
	}{
		{u.Source.Runs, map[string]string{"one": " file", "other": " files"}},
		{u.Edition.Runs, map[string]string{"one": " fil", "other": " filer"}},
	} {
		forms := map[string]string{}
		for _, f := range model.FormReadings(got.runs) {
			forms[f.Form()] = f.Text
		}
		for form, says := range got.want {
			assert.Contains(t, forms[form], says, "form %s of %v", form, forms)
		}
	}
	b, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"plural"`)
	assert.Contains(t, string(b), "folder", "the placeholder travels with the runs")

	// Words inside one form of the plural name that form.
	at := u.Ref
	at.Edition = model.Variant("nb")
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.Address{Ref: at, Words: "filer"}})
	require.NoError(t, err)
	require.NotNil(t, p.Words)
	assert.True(t, p.Words.Found)
	assert.Equal(t, 1, p.Words.Count)
	require.NotNil(t, p.Words.Span)
	assert.Equal(t, "filer", p.Words.Span.TextIn(u.Edition.Runs))
	assert.NotEmpty(t, p.Words.Span.Path)
}

// A document read in pages from the middle, both ways, is the document.
func TestReadDocumentInPages(t *testing.T) {
	var md strings.Builder
	var want []string
	for i := range 23 {
		fmt.Fprintf(&md, "Paragraph %d.\n\n", i)
		want = append(want, fmt.Sprintf("paragraph: Paragraph %d.", i))
	}
	r := checkout(t, map[string]string{"long.md": md.String()})
	at := passage.At("long.md", keyOf(t, r, "long.md", "Paragraph 11."), model.EditionKey{})
	read := func(q passage.Request) *passage.Passage {
		q.Ref, q.Extent, q.Limit = at, passage.ExtentDocument, 5
		p, err := r.Read(t.Context(), q)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(p.Units), 5)
		assert.Equal(t, passage.ContainerDocument, p.Container.Kind)
		return p
	}
	first := read(passage.Request{})
	got := lines(first)
	assert.Contains(t, got, "paragraph: Paragraph 11.")
	for c := first.Before; c != ""; {
		p := read(passage.Request{Cursor: c})
		got, c = append(lines(p), got...), p.Before
	}
	for c := first.After; c != ""; {
		p := read(passage.Request{Cursor: c})
		got, c = append(got, lines(p)...), p.After
	}
	assert.Equal(t, want, got)
}

// Reading on from a section that came with a neighbour meets every text once.
func TestContainerOfOneBlockReadsOn(t *testing.T) {
	r := checkout(t, map[string]string{"page.md": page})
	want := []string{"heading1: About us", "heading1: Our mission", "paragraph: We help people write.", "heading1: Contact"}
	for _, start := range []string{"About us", "Contact"} {
		at := passage.At("page.md", keyOf(t, r, "page.md", start), model.EditionKey{})
		p, err := r.Read(t.Context(), passage.Request{Ref: at})
		require.NoError(t, err)
		assert.Len(t, p.Units, 2)
		assert.False(t, p.Container.MoreBefore)
		assert.False(t, p.Container.MoreAfter, "the section ends, whatever came with it")
		got := lines(p)
		read := func(cursor string) *passage.Passage {
			more, err := r.Read(t.Context(), passage.Request{Ref: at, Cursor: cursor, Limit: 1})
			require.NoError(t, err)
			return more
		}
		for c := p.Before; c != ""; {
			more := read(c)
			got, c = append(lines(more), got...), more.Before
		}
		for c := p.After; c != ""; {
			more := read(c)
			got, c = append(got, lines(more)...), more.After
		}
		assert.Equal(t, want, got, start)
	}
}

// A container is read no further than its reach, and says that it goes on.
func TestContainerReach(t *testing.T) {
	md := "# All\n\n" + strings.Repeat("Words here.\n\n", 200)
	r := checkout(t, map[string]string{"long.md": md})
	doc, err := r.Read(t.Context(), passage.Request{Ref: passage.At("long.md", "", model.EditionKey{}), Extent: passage.ExtentDocument, Limit: 200})
	require.NoError(t, err)
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.Address{Ref: doc.Units[3].Ref}})
	require.NoError(t, err)
	assert.Equal(t, passage.ContainerSection, p.Container.Kind)
	assert.Len(t, p.Units, 3+1+passage.Reach)
	assert.False(t, p.Container.MoreBefore)
	assert.True(t, p.Container.MoreAfter)
	assert.Empty(t, p.Before)
	assert.NotEmpty(t, p.After, "a surface can read on from a container")
}

func TestReadRefuses(t *testing.T) {
	r := checkout(t, map[string]string{"guide.md": guide})
	block := keyOf(t, r, "guide.md", "Billing")
	for _, tt := range []struct {
		name  string
		q     passage.Request
		code  change.Code
		field string
	}{
		{"no document", passage.Request{Ref: passage.At("gone.md", "u-1", model.EditionKey{})}, change.CodeNotFound, "doc"},
		{"no block", passage.Request{Ref: passage.At("guide.md", "u-gone", model.EditionKey{})}, change.CodeNotFound, "block"},
		{"a language nobody writes", passage.Request{Ref: passage.At("guide.md", block, model.Variant("fr"))}, change.CodeNotFound, "edition"},
		{"a container of nothing", passage.Request{Ref: passage.At("guide.md", "", model.EditionKey{})}, change.CodeInvalid, "ref/block"},
		{"an extent nobody knows", passage.Request{Ref: passage.At("guide.md", block, model.EditionKey{}), Extent: "page"}, change.CodeInvalid, "extent"},
		{"a mark nobody knows", passage.Request{Ref: passage.At("guide.md", block, model.EditionKey{}), Marks: []passage.MarkKind{"smell"}}, change.CodeInvalid, "marks"},
		{"a cursor from elsewhere", passage.Request{Ref: passage.At("guide.md", "", model.EditionKey{}), Extent: passage.ExtentDocument, Cursor: "abc"}, change.CodeInvalid, "cursor"},
		{"a cursor whose block has gone", passage.Request{Ref: passage.At("guide.md", "", model.EditionKey{}), Extent: passage.ExtentDocument, Cursor: "p1a:dS1nb25l"}, change.CodeStale, "cursor"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := r.Read(t.Context(), tt.q)
			e, ok := errors.AsType[*change.Error](err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, tt.code, e.Code)
			assert.Equal(t, tt.field, e.Field)
			if tt.field == "edition" {
				assert.Equal(t, []change.Candidate{{Key: "nb"}, {Key: "de"}}, e.Candidates)
			}
		})
	}
}

// An edition nobody has written yet, and words an edition no longer says, are
// answers.
func TestReadWhatIsNotWritten(t *testing.T) {
	r := checkout(t, map[string]string{"guide.md": guide, "nb/guide.md": guideNB})
	block := keyOf(t, r, "guide.md", "You pay monthly.")
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("guide.md", block, model.Variant("de"))})
	require.NoError(t, err)
	for _, u := range p.Units {
		require.NotNil(t, u.Edition)
		assert.Equal(t, model.AbsentRevision, u.Edition.Rev)
		assert.Empty(t, u.Edition.Runs)
		assert.NotNil(t, u.Edition.Runs)
		assert.False(t, u.Edition.Waiting)
	}

	at := passage.At("guide.md", block, model.Variant("nb"))
	at.Words = "ukentlig"
	p, err = r.Read(t.Context(), passage.Request{Ref: at})
	require.NoError(t, err)
	assert.Equal(t, &passage.Words{}, p.Words)

	// The document's own language is its own edition, not a translation.
	p, err = r.Read(t.Context(), passage.Request{Ref: passage.At("guide.md", block, model.Variant("en"))})
	require.NoError(t, err)
	assert.True(t, p.Ref.Edition.IsZero())
	assert.Nil(t, p.Units[0].Edition)
}

// A person who names the Norwegian file is answered about the English page,
// in Norwegian.
func TestReadAnEditionByItsOwnFile(t *testing.T) {
	r := checkout(t, map[string]string{"guide.md": guide, "nb/guide.md": guideNB})
	block := keyOf(t, r, "guide.md", "You pay monthly.")
	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("nb/guide.md", block, model.EditionKey{})})
	require.NoError(t, err)
	assert.Equal(t, passage.At("guide.md", block, model.Variant("nb")), p.Ref)
	assert.Equal(t, []string{"heading2: Fakturering", "paragraph: Du betaler månedlig."}, lines(p))
}

// marker is a Marker that answers with what a test gives it.
type marker struct {
	kinds []passage.MarkKind
	marks func(q passage.MarkQuery) ([]passage.Mark, error)
}

func (m marker) Kinds() []passage.MarkKind { return m.kinds }
func (m marker) Marks(_ context.Context, q passage.MarkQuery) ([]passage.Mark, error) {
	return m.marks(q)
}

func TestReadMarks(t *testing.T) {
	r := checkout(t, map[string]string{"guide.md": guide, "nb/guide.md": guideNB})
	block := keyOf(t, r, "guide.md", "An alert opens a case.")
	nb := model.Variant("nb")
	var asked int
	r.Markers = []passage.Marker{
		marker{[]passage.MarkKind{passage.MarkTerm, passage.MarkNote}, func(q passage.MarkQuery) ([]passage.Mark, error) {
			asked = len(q.Blocks)
			var out []passage.Mark
			for _, b := range q.Blocks {
				key := change.BlockKey(b.Block)
				ed, _ := b.Edition(nb)
				if w := passage.FindWords(ed.Runs, "sak", 1); w.Found {
					out = append(out, passage.Mark{Kind: passage.MarkTerm, ID: "c1", Ref: passage.At("", key, nb), Span: w.Span, Title: "case: sak"})
				}
				if key == block {
					out = append(out, passage.Mark{Kind: passage.MarkNote, ID: "n1", Ref: passage.At("", key, nb), Title: "Check this"},
						passage.Mark{Kind: passage.MarkNote, ID: "n2", Ref: passage.At("", key, model.Variant("en")), Title: "Ask legal"})
				}
			}
			// One on a block outside the answer, and one of another kind.
			return append(out, passage.Mark{Kind: passage.MarkNote, Ref: passage.At("", "u-elsewhere", nb)},
				passage.Mark{Kind: passage.MarkChange, Ref: passage.At("", block, nb)}), nil
		}},
		marker{[]passage.MarkKind{passage.MarkFinding}, func(passage.MarkQuery) ([]passage.Mark, error) { return nil, errors.New("down") }},
	}
	var failed []passage.MarkKind
	r.Failed = func(_ context.Context, kinds []passage.MarkKind, err error) { failed = kinds }

	p, err := r.Read(t.Context(), passage.Request{Ref: passage.At("guide.md", block, nb)})
	require.NoError(t, err)
	assert.Len(t, p.Units, asked, "a marker is asked about the units of the answer")
	var got []string
	for _, m := range p.Marks {
		got = append(got, m.ID+" "+m.Ref.EditionText()+" "+m.Ref.Words)
		assert.Equal(t, "guide.md", m.Ref.Doc)
		assert.Equal(t, block, m.Ref.Block)
	}
	assert.Equal(t, []string{"n2  ", "n1 nb ", "c1 nb sak"}, got)
	assert.Equal(t, []passage.MarkKind{passage.MarkFinding}, failed)
	assert.Contains(t, p.Unread, passage.Unread{Kind: passage.MarkFinding, Why: passage.UnreadFailed})
	assert.Contains(t, p.Unread, passage.Unread{Kind: passage.MarkVoice, Why: passage.UnreadNotKept})

	// A mark's address opens the same words.
	p, err = r.Read(t.Context(), passage.Request{Ref: p.Marks[2].Ref, Marks: []passage.MarkKind{}})
	require.NoError(t, err)
	assert.True(t, p.Words.Found)
	assert.Empty(t, p.Marks)
	assert.Empty(t, p.Unread, "nothing was asked for")
}

// docx is a Word document of paragraphs, each "style:text".
func docx(t *testing.T, paragraphs ...string) string {
	t.Helper()
	const w = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`
	var body, styles strings.Builder
	for _, p := range paragraphs {
		style, says, _ := strings.Cut(p, ":")
		body.WriteString("<w:p>")
		if style != "" {
			body.WriteString(`<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`)
		}
		body.WriteString("<w:r><w:t>" + says + "</w:t></w:r></w:p>")
	}
	styles.WriteString(`<w:styles ` + w + `><w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style></w:styles>`)
	const decl = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range [][2]string{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`},
		{"word/_rels/document.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`},
		{"word/styles.xml", styles.String()},
		{"word/document.xml", `<w:document ` + w + `><w:body>` + body.String() + `</w:body></w:document>`},
	} {
		fw, err := zw.Create(f[0])
		require.NoError(t, err)
		_, err = fw.Write([]byte(decl + f[1]))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return out.String()
}
