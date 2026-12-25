package contextnav

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
)

// FormatText renders a lens as a summary: the largest tiles, with what shades
// each. The time strip lists every period in order.
func (l *LensSummary) FormatText(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "%s: %d, sized by %s, in %d files", l.Lens, l.Total, l.Size, l.Files)
	if len(l.Where) > 0 {
		where := make([]string, len(l.Where))
		for i, f := range l.Where {
			where[i] = f.Axis + ": " + f.Value
		}
		fmt.Fprintf(b, ", within %s", strings.Join(where, " › "))
	}
	b.WriteString("\n")
	for _, g := range l.Groups {
		fmt.Fprintf(b, "  %-20s %4d tiles %8d %s\n", g.Value, g.Tiles, g.Size, l.Size)
	}
	shown := l.Tiles
	if l.Lens != LensTime {
		shown = l.Tiles[:min(len(l.Tiles), 2*textItems)]
	}
	for _, t := range shown {
		label := t.Ref.Label
		if label == "" {
			label = t.Ref.ID
		}
		if label == "" && t.Ref.Kind == KindPerson {
			label = "the person at the keyboard"
		}
		line := fmt.Sprintf("  %-32s %6d", label, t.Size)
		if t.Group != "" && l.GroupBy != "" {
			line += "  " + t.Group
		}
		line += shadeText(t)
		fmt.Fprintln(b, strings.TrimRight(line, " "))
	}
	if rest := len(l.Tiles) - len(shown); rest > 0 {
		fmt.Fprintf(b, "  and %d more (--json lists every tile)\n", rest)
	}
	for _, u := range l.Unavailable {
		fmt.Fprintf(b, "Not shown: %s\n", u)
	}
	writeNotes(b, slices.Concat(l.Measures, l.Notes))
	_, err := io.WriteString(w, b.String())
	return err
}

func shadeText(t LensTile) string {
	var parts []string
	add := func(n *int, what string) {
		if n != nil && *n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", *n, what))
		}
	}
	add(t.Shade.Breaks, "break it")
	add(t.Shade.Findings, "findings")
	add(t.Shade.FailingTone, "failing tone rules")
	add(t.Shade.Waiting, "waiting")
	add(t.Shade.Suggestions, "suggestions")
	if len(t.Kinds) > 0 {
		kinds := make([]string, 0, len(t.Kinds))
		for k := range t.Kinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		for _, k := range kinds {
			parts = append(parts, fmt.Sprintf("%d %s", t.Kinds[k], k))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "  " + strings.Join(parts, ", ")
}
