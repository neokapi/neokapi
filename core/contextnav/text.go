package contextnav

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

// The text renderings are summaries for a person at a terminal: each shelf
// shows its count and a few items. The JSON rendering of the same answer is
// complete.

// textItems is how many items of a shelf the text rendering shows.
const textItems = 5

// FormatText renders the answer as a summary.
func (a *NeighboursAnswer) FormatText(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "%s\n", itemLine(a.Subject))
	for _, s := range a.Shelves {
		writeShelf(b, s)
	}
	writeNotes(b, a.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

// FormatText renders the answer as a summary.
func (a *SimilarAnswer) FormatText(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "%s\n", itemLine(a.Subject))
	writeShelf(b, a.Shelf)
	writeNotes(b, a.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

// FormatText renders the map as a summary: the largest tiles first.
func (m *MapSummary) FormatText(w io.Writer) error {
	b := &strings.Builder{}
	switch {
	case !m.Zoom:
		fmt.Fprintf(b, "%d blocks on %d points\n", m.Blocks, len(m.Tiles))
	default:
		fmt.Fprintf(b, "%s: %d blocks by %s\n", pointItem(m.Point).Ref.Label, m.Blocks, m.By)
	}
	shown := m.Tiles[:min(len(m.Tiles), 2*textItems)]
	for _, t := range shown {
		label := t.Ref.Label
		if label == "" {
			label = t.Ref.ID
		}
		line := fmt.Sprintf("  %-32s %6d blocks", label, t.Blocks)
		if t.Health.Stale != nil {
			line += fmt.Sprintf("  %d stale", *t.Health.Stale)
		}
		if t.Health.AwaitingReview != nil {
			line += fmt.Sprintf("  %d awaiting review", *t.Health.AwaitingReview)
		}
		if t.Voice != "" {
			line += "  voice " + t.Voice
		}
		fmt.Fprintln(b, line)
	}
	if rest := len(m.Tiles) - len(shown); rest > 0 {
		fmt.Fprintf(b, "  and %d more (--json lists every tile)\n", rest)
	}
	for _, u := range m.Unavailable {
		fmt.Fprintf(b, "Not shown: %s\n", u)
	}
	writeNotes(b, m.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

func writeShelf(b *strings.Builder, s Shelf) {
	total := strconv.Itoa(s.Total)
	if s.Floor {
		total = "at least " + total
	}
	fmt.Fprintf(b, "\n%s (%s)\n", relationTitle(s.Relation), total)
	for _, it := range s.Items[:min(len(s.Items), textItems)] {
		fmt.Fprintf(b, "  %s\n", itemLine(it))
	}
	if rest := s.Total - s.Offset - min(len(s.Items), textItems); rest > 0 {
		fmt.Fprintf(b, "  and %d more\n", rest)
	}
	if s.Note != "" {
		fmt.Fprintf(b, "  %s\n", s.Note)
	}
}

func writeNotes(b *strings.Builder, notes []string) {
	if len(notes) == 0 {
		return
	}
	b.WriteString("\n")
	for _, n := range notes {
		fmt.Fprintf(b, "%s\n", n)
	}
}

// itemLine is one item on one line: its reference, then what identifies it.
func itemLine(it Item) string {
	parts := []string{it.Ref.String()}
	if it.Ref.Label != "" && it.Ref.Label != it.Ref.ID {
		parts = append(parts, "("+it.Ref.Label+")")
	}
	if it.Text != "" {
		parts = append(parts, fmt.Sprintf("%q", it.Text))
	}
	if it.Document != "" && it.Ref.Kind != KindDocument {
		parts = append(parts, "in "+it.Document)
	}
	if it.Status != "" {
		parts = append(parts, it.Status)
	}
	if it.Weight > 0 {
		parts = append(parts, fmt.Sprintf("×%d", it.Weight))
	}
	return strings.Join(parts, " ")
}

var relationTitles = map[string]string{
	"uses_term":       "Terms used",
	"used_in":         "Used in",
	"used_with":       "Often used with",
	"in_collection":   "Collection",
	"sits_at":         "Points",
	"holds":           "Holds",
	"governs":         "Governs",
	"binds":           "Voice",
	"blessed_by":      "Decisions",
	"blesses":         "Decided block",
	"decided_by":      "Decided by",
	"decided":         "Decisions made",
	"same_document":   "Neighbours in the file",
	"same_point_kind": "Same point and kind",
	"similar_wording": "Similar wording",
	"same_terms":      "Same terms",
}

func relationTitle(r string) string {
	if t, ok := relationTitles[r]; ok {
		return t
	}
	return r
}
