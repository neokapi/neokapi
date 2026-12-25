// Package looktest writes down how the texts of a document look, for the tests of
// the readers that record it.
package looktest

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/model"
)

// Lines gives one line for each block: its text, what it shows as a whole in
// braces, what some of its words show in brackets, and the colours of the empty
// cells before it.
func Lines(blocks []*model.Block) []string {
	var out []string
	for _, b := range blocks {
		var line strings.Builder
		line.WriteString(b.SourceText())
		if whole := look(b.Appearance()); whole != "" {
			line.WriteString(" {" + whole + "}")
		}
		for _, o := range b.Overlays {
			if o.Type != model.OverlayAppearance {
				continue
			}
			for _, s := range o.Spans {
				fmt.Fprintf(&line, " [%s: %s]", model.RunsText(s.Range.ExtractRuns(b.SourceRuns())), look(*s.Value.(*model.AppearanceAnnotation)))
			}
		}
		if at, ok := b.Structure(); ok && at != nil && at.Cell != nil {
			for _, f := range at.Cell.Blanks {
				fmt.Fprintf(&line, " blank %d,%d+%d %s", f.Row, f.Column, max(f.Columns, 1), f.Background.Value)
			}
		}
		out = append(out, line.String())
	}
	return out
}

func look(a model.AppearanceAnnotation) string {
	var out []string
	add := func(name, value string) {
		if value != "" {
			out = append(out, name+value)
		}
	}
	color := func(c model.Color) string {
		if c.Theme != "" {
			return c.Value + "(" + string(c.Theme) + ")"
		}
		return c.Value
	}
	add("", string(a.Align))
	add("", color(a.Color))
	add("on ", color(a.Background))
	add("", string(a.Size))
	add("cell ", color(a.CellBackground))
	return strings.Join(out, " ")
}
