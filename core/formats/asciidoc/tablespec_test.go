package asciidoc_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// cellsOf draws the cells with a text row by row, each after its alignment, and
// how many columns and rows it covers where it is merged.
func cellsOf(t *testing.T, doc string) []string {
	t.Helper()
	require.Equal(t, doc, skelRoundtrip(t, doc, ""), "the file is written back as it was")
	var rows []string
	for _, b := range readBlocks(t, doc) {
		if b.Type != "table-cell" {
			continue
		}
		look := b.Appearance()
		cell := map[model.Align]string{"": "", model.AlignCenter: "center ", model.AlignEnd: "end "}[look.Align] + b.SourceText()
		look.Align = ""
		assert.Zero(t, look)
		at := b.TablePlace()
		if at.Columns > 1 {
			cell += "<" + strings.Repeat("|", at.Columns-1)
		}
		for len(rows) < at.Row {
			rows = append(rows, "")
		}
		if rows[at.Row-1] != "" {
			cell = ", " + cell
		}
		rows[at.Row-1] += cell
	}
	return rows
}

// What Asciidoctor 2.0 makes of the same tables is in the comments of the cases
// where the source does not say it at once.
func TestTable_Alignment(t *testing.T) {
	for _, tc := range []struct {
		name, attrs, rows string
		want              []string
	}{
		{"none", "[cols=3]", "|a |b |c", []string{"a, b, c"}},
		{"of the columns", `[cols="<,^,>"]`, "|a |b |c", []string{"a, center b, end c"}},
		{"with a width and a style", `[cols="1,^2a,>.^~s"]`, "|a |b |c", []string{"a, center b, end c"}},
		{"of several columns at once", `[cols="1,2*>,^.>1"]`, "|a |b |c |d", []string{"a, end b, end c, center d"}},
		{"down the cell only", `[cols=".^1,.>1"]`, "|a |b", []string{"a, b"}},
		{"with semicolons and spaces", `[cols="^ ; >"]`, "|a |b", []string{"center a, end b"}},
		{"of a column that states nothing", `[cols="2,,>"]`, "|a |b |c", []string{"a, b, end c"}},
		{"of an entry that is no column", `[cols="1,^1,foo,>"]`, "|a |b |c", []string{"a, center b, end c"}},
		{"of the heading too", `[%header,cols="^,>"]`, "|a |b\n|c |d", []string{"center a, end b", "center c, end d"}},
		{"of a cell", "[cols=3]", "^|a >|b\n<|c", []string{"center a, end b, c"}},
		{"of a cell that overrides its column", `[cols="3*^"]`, "|a >|b <|c", []string{"center a, end b, c"}},
		{"of a merged cell", `[cols="^,1,>"]`, "2+|a |b\n|c 2.1+>.^e|d", []string{"center a<|, end b", "center c, end d<|"}},
		{"down a cell only", `[cols="2*^"]`, "|a .>|b", []string{"center a, center b"}},
		{"of a style alone", "[cols=2]", "|a s|b", []string{"a, b"}},
		{"of text from right to left", `[cols="<,^,>"]`, "|مرحبا |مرحبا |مرحبا", []string{"end مرحبا, center مرحبا, مرحبا"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, cellsOf(t, tc.attrs+"\n|===\n"+tc.rows+"\n|===\n"))
		})
	}
}

// Only what stands right before a `|`, after white space, is about the next cell.
func TestTable_SpecifierOrText(t *testing.T) {
	for _, tc := range []struct{ name, row, first, second string }{
		{"a sign that is part of a word", "|C++|x", "C++", "x"},
		{"a sign on its own", "|a +|x", "a +", "x"},
		{"a specifier with white space after it", "|1 + 2+ |x", "1 + 2+", "x"},
		{"a letter with white space after it", "|vitamin a |x", "vitamin a", "x"},
		{"a letter before the pipe", "|vitamin a|x", "vitamin", "x"},
		{"a cell that is one letter", "|a|x", "a", "x"},
		{"a capital letter", "|plan B|x", "plan B", "x"},
		{"a word", "|to be|x", "to be", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := "[cols=2]\n|===\n" + tc.row + "\n|===\n"
			assert.Equal(t, []string{tc.first + ", " + tc.second}, cellsOf(t, doc))
		})
	}
}

// A repeated cell stands in several columns. Its text is one text, and the cells
// after it keep their places.
func TestTable_RepeatedCell(t *testing.T) {
	assert.Equal(t, []string{"center x, y", "a, b, c"}, cellsOf(t, "[cols=3]\n|===\n2*^|x |y\n|a |b |c\n|===\n"))
	assert.Equal(t, []string{"x", "a, b"}, cellsOf(t, "|===\n2*|x\n|a |b\n|===\n"))
	assert.Equal(t, []string{"x", "a, b"}, cellsOf(t, "[cols=2]\n|===\n99999999999999999999*|x\n|a |b\n|===\n"))
}

// The attribute line of a table can have a title, a comment, a blank line or
// another attribute line under it, and is about the next block only.
func TestTable_AttributesAbove(t *testing.T) {
	const table = "|===\n|a |b |c\n|===\n"
	for _, between := range []string{"", ".A title\n", "// a comment\n", "\n", "[%header]\n", "[[prices]]\n.A title\n"} {
		assert.Equal(t, []string{"a, b, end c"}, cellsOf(t, `[cols="1,1,>"]`+"\n"+between+table), between)
	}
	assert.Equal(t, []string{"a, b, c"}, cellsOf(t, `[cols="1,1,>"]`+"\nA paragraph.\n\n"+table))
	assert.Equal(t, []string{"a, b, end c", "a, b, c"},
		strings.Split(strings.Join(cellsOf(t, `[cols="1,1,>"]`+"\n"+table)[:1], "")+"\n"+strings.Join(cellsOf(t, table), ""), "\n"))
}

// A translation can end in a word that a `|` right after it would make a
// specifier.
func TestTable_TranslationEndsLikeASpecifier(t *testing.T) {
	translate := func(file, text string) (string, []string) {
		parts := readParts(t, file)
		for _, p := range parts {
			if b, ok := p.Resource.(*model.Block); ok && b.SourceText() == "one" {
				b.SetTargetText("nb", text)
			}
		}
		out := writeOriginalParts(t, file, parts, "nb")
		return out, cellsOf(t, out)
	}
	for _, text := range []string{"vitamin a", "1 av 2+", "opp ^"} {
		for file, want := range map[string]string{
			"[cols=2]\n|===\n|one|two\n|===\n":    "[cols=2]\n|===\n|" + text + " |two\n|===\n",
			"[cols=2]\n|===\n| one|two\n|===\n":   "[cols=2]\n|===\n| " + text + " |two\n|===\n",
			"[cols=2]\n|===\n| one | two\n|===\n": "[cols=2]\n|===\n| " + text + " | two\n|===\n",
			"[cols=2]\n|===\n|one\n|two\n|===\n":  "[cols=2]\n|===\n|" + text + "\n|two\n|===\n",
		} {
			out, cells := translate(file, text)
			assert.Equal(t, want, out)
			assert.Equal(t, []string{text + ", two"}, cells)
		}
	}
	out, cells := translate("[cols=2]\n|===\n| one|two\n|===\n", "a")
	assert.Equal(t, "[cols=2]\n|===\n| a |two\n|===\n", out)
	assert.Equal(t, []string{"a, two"}, cells)
	for _, text := range []string{"a", "en", "vitamin A"} {
		out, cells := translate("[cols=2]\n|===\n|one|two\n|===\n", text)
		assert.Equal(t, "[cols=2]\n|===\n|"+text+"|two\n|===\n", out)
		assert.Equal(t, []string{text + ", two"}, cells)
	}
}
