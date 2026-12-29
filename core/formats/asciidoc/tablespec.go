// What a document says about the columns and the cells of a table: the cols
// attribute of the block and the specifier in front of a cell's `|`. The patterns
// are Asciidoctor's.

package asciidoc

import (
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

var (
	// reColumnSpec matches what a cols attribute says about one column: how many
	// columns it is about (`3*`), the alignment across and down (`^`, `>.^`), the
	// width and the letter of the style.
	reColumnSpec = regexp.MustCompile(`^(?:(\d+)\*)?([<^>](?:\.[<^>]?)?|(?:[<^>]?\.)?[<^>])?(?:\d+%?|~)?[a-z]?$`)

	// reCellSpec matches the specifier of a cell: how many columns and rows it
	// covers (`2.3+`) or how often it is repeated (`3*`), its alignment, and the
	// letter of its style.
	reCellSpec = regexp.MustCompile(`^(?:(\d*)(?:\.(\d*))?([*+]))?([<^>](?:\.[<^>]?)?|(?:[<^>]?\.)?[<^>])?[a-z]?$`)

	// reColsAttr captures the value of a table `cols=` attribute, quoted or bare
	// (e.g. cols=3, cols="1,1,1", cols="3*"). reHeaderOpt matches the header
	// option in either the `%header` shorthand or `options="header"` long form.
	reColsAttr  = regexp.MustCompile(`cols\s*=\s*(?:"([^"]*)"|([^,\s\]]+))`)
	reHeaderOpt = regexp.MustCompile(`%header\b|options\s*=\s*"?[^"\]]*\bheader\b`)
)

// tableAttrs is what the attribute lines above a table or a list say about it.
type tableAttrs struct {
	cols   columnSpecs
	header bool
	list   listAttrs
}

// with adds what a further attribute line says.
func (a tableAttrs) with(line string) tableAttrs {
	if m := reColsAttr.FindStringSubmatch(line); m != nil {
		if cols := parseColumnSpecs(m[1] + m[2]); len(cols) > 0 {
			a.cols = cols
		}
	}
	a.header = a.header || reHeaderOpt.MatchString(line)
	a.list = a.list.with(line)
	return a
}

// side is the mark of a horizontal alignment: '<', '^' or '>', and 0 for none.
type side byte

// sideOf reads the horizontal alignment of a specifier, where a mark after a dot
// is a vertical one.
func sideOf(spec string) side {
	if spec == "" || spec[0] == '.' {
		return 0
	}
	return side(spec[0])
}

// align names the alignment for a text that stands on the side s.
func (s side) align(text string) model.Align {
	switch s {
	case '^':
		return model.AlignCenter
	case '<', '>':
		return model.AlignAt(s == '>', text)
	}
	return ""
}

// columnSpec is one entry of a cols attribute. It is about the columns from the
// end of the entry before it up to end.
type columnSpec struct {
	end  int
	side side
}

// columnSpecs is what a cols attribute says about the columns of a table, and
// empty where the table has none.
type columnSpecs []columnSpec

// count is how many columns the attribute names.
func (c columnSpecs) count() int {
	if len(c) == 0 {
		return 0
	}
	return c[len(c)-1].end
}

// side is where the texts of a column stand, counted from 0.
func (c columnSpecs) side(column int) side {
	if i := sort.Search(len(c), func(i int) bool { return c[i].end > column }); i < len(c) {
		return c[i].side
	}
	return 0
}

// parseColumnSpecs reads the value of a cols attribute: a number of columns, or
// an entry for each column or group of columns. An entry that says nothing about
// a column is not one.
func parseColumnSpecs(value string) columnSpecs {
	value = strings.ReplaceAll(value, " ", "")
	if value == "" {
		return nil
	}
	if n, err := strconv.Atoi(value); err == nil {
		if n <= 0 {
			return nil
		}
		return columnSpecs{{end: min(n, model.MaxTableColumns)}}
	}
	sep := ","
	if !strings.Contains(value, sep) {
		sep = ";"
	}
	var out columnSpecs
	for entry := range strings.SplitSeq(value, sep) {
		m := reColumnSpec.FindStringSubmatch(entry)
		if m == nil {
			continue
		}
		n := 1
		if m[1] != "" {
			n = readCount(m[1], model.MaxTableColumns)
		}
		if n == 0 {
			continue
		}
		end := min(out.count()+n, model.MaxTableColumns)
		out = append(out, columnSpec{end: end, side: sideOf(m[2])})
		if end == model.MaxTableColumns {
			break
		}
	}
	return out
}

// cellSpec is what stands in front of a cell's `|`. A number it does not state is
// 0, and so is every field where there is no specifier.
type cellSpec struct {
	colspan, rowspan int
	// repeat is how often the cell stands in the table, one after the other.
	repeat int
	side   side
}

// parseCellSpec parses a cell specifier (e.g. "2+", ".3+", "3*", "2.3+^.>s"). ok is
// false when s is none.
func parseCellSpec(s string) (spec cellSpec, ok bool) {
	m := reCellSpec.FindStringSubmatch(s)
	if m == nil || s == "" {
		return cellSpec{}, false
	}
	if m[3] != "" && m[1] == "" && m[2] == "" {
		return cellSpec{}, false // a sign with no number is text
	}
	switch m[3] {
	case "+":
		spec.colspan, spec.rowspan = 1, 1
		if m[1] != "" {
			spec.colspan = readCount(m[1], model.MaxTableColumns)
		}
		if m[2] != "" {
			spec.rowspan = readCount(m[2], model.MaxTableRows)
		}
	case "*":
		if m[1] != "" {
			spec.repeat = readCount(m[1], model.MaxTableColumns)
		}
	}
	spec.side = sideOf(m[4])
	return spec, true
}

// readCount reads a number of digits. One too long to read is the largest there
// is.
func readCount(digits string, most int) int {
	n, err := strconv.Atoi(digits)
	if err != nil {
		return most
	}
	return min(n, most)
}

// trailingCellSpec finds the specifier of the next cell at the end of text, the
// text between two `|` characters. White space separates it from the text of the
// cell before, and none stands between it and the `|`. at is where that white
// space ends, and -1 where there is no specifier.
func trailingCellSpec(text string) (at int, spec cellSpec) {
	start := strings.LastIndexAny(text, " \t") + 1
	if start == 0 {
		return -1, cellSpec{}
	}
	spec, ok := parseCellSpec(text[start:])
	if !ok {
		return -1, cellSpec{}
	}
	return start, spec
}

// cellWriter writes a space between a cell and the `|` after it where the `|`
// would take the last word of the cell for a specifier: "vitamin a|" is the text
// "vitamin" and a style. The white space at the end of a cell is not its text.
type cellWriter struct {
	out io.Writer
	// cell is set for the write of a cell's text.
	cell bool
	// open is set after a text that a `|` would cut, and last is the last byte.
	open bool
	last byte
}

func (w *cellWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if w.open && p[0] == '|' {
		if _, err := w.out.Write([]byte{' '}); err != nil {
			return 0, err
		}
	}
	w.open = false
	if w.cell {
		at, _ := trailingCellSpec(string(w.last) + string(p))
		w.cell, w.open = false, at >= 0
	}
	w.last = p[len(p)-1]
	return w.out.Write(p)
}
