package contextnav

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/tool"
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
	case m.By == MapByAxis:
		fmt.Fprintf(b, "%d blocks in %d files by %s", m.Blocks, m.Files, m.GroupBy)
		if len(m.Where) > 0 {
			where := make([]string, len(m.Where))
			for i, f := range m.Where {
				value := f.Value
				if f.Unset() {
					value = "(not set)"
				}
				where[i] = f.Axis + ": " + value
			}
			fmt.Fprintf(b, ", within %s", strings.Join(where, " › "))
		}
		b.WriteString("\n")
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
		if m.By == MapByAxis && t.Value == "" {
			label = "(not set)"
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
	if m.By == MapByAxis && len(m.Axes) > 0 {
		next := make([]string, 0, len(m.Axes))
		for _, a := range m.Axes {
			if a.Name != m.GroupBy && a.Values > 1 {
				next = append(next, fmt.Sprintf("%s (%d)", a.Name, a.Values))
			}
		}
		if len(next) > 0 {
			fmt.Fprintf(b, "Group by next: %s\n", strings.Join(next, ", "))
		}
	}
	for _, u := range m.Unavailable {
		fmt.Fprintf(b, "Not shown: %s\n", u)
	}
	writeNotes(b, slices.Concat(m.Measures, m.Notes))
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
	"holds":           "Contains",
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
	"rules":           "Rules",
	"findings":        "Findings",
	"revisions":       "Revisions",
	"suggestions":     "Suggestions",
}

func relationTitle(r string) string {
	if t, ok := relationTitles[r]; ok {
		return t
	}
	return r
}

// FormatText renders the impact as a summary: the collections the change
// re-governs, with what would go stale in each language, then the totals.
func (a *ImpactAnswer) FormatText(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "%s\n", a.Change.Describe())
	if !a.Evaluated {
		fmt.Fprintf(b, "Not evaluated: %s\n", a.Unsupported)
		_, err := io.WriteString(w, b.String())
		return err
	}
	changed := 0
	for _, sc := range a.Scopes {
		if !sc.Changed {
			continue
		}
		changed++
		if changed > 2*textItems {
			continue
		}
		line := fmt.Sprintf("  %-24s %s", sc.Collection, governanceLine(sc.Before))
		if sc.After != sc.Before {
			line += " → " + governanceLine(sc.After)
		}
		fmt.Fprintf(b, "%s  %d blocks\n", line, sc.Blocks)
		for _, li := range sc.Locales {
			if !li.Changed && li.WouldStale == 0 {
				continue
			}
			l := fmt.Sprintf("    %-8s %d approvals would go stale", li.Locale, li.WouldStale)
			if li.Drafts != nil && *li.Drafts > 0 {
				l += fmt.Sprintf(", %d drafts", *li.Drafts)
			}
			if li.TokenEstimate > 0 {
				l += fmt.Sprintf(", ≈%d tokens to re-draft", tool.RoundEstimate(li.TokenEstimate))
			}
			fmt.Fprintln(b, l)
		}
	}
	if rest := changed - 2*textItems; rest > 0 {
		fmt.Fprintf(b, "  and %d more collections (--json lists every one)\n", rest)
	}
	t := a.Totals
	fmt.Fprintf(b, "%d of %d collections change governance; %d approvals would go stale",
		t.Collections, len(a.Scopes), t.WouldStale)
	if t.Drafts != nil {
		fmt.Fprintf(b, ", %d drafts", *t.Drafts)
	}
	fmt.Fprintf(b, "; ≈%d tokens to re-draft\n", tool.RoundEstimate(t.TokenEstimate))
	if t.AlreadyStale > 0 {
		fmt.Fprintf(b, "%d approvals are stale already\n", t.AlreadyStale)
	}
	if t.Unstamped > 0 {
		fmt.Fprintf(b, "%d approvals have no governing basis: the gate reports them and never fails them\n", t.Unstamped)
	}
	for _, u := range a.Unavailable {
		fmt.Fprintf(b, "Not shown: %s\n", u)
	}
	writeNotes(b, a.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

// governanceLine names a collection's point and voice.
func governanceLine(g ScopeGovernance) string {
	point := g.Point
	if point == "" {
		point = "project default"
	}
	if g.Voice != "" {
		return point + " (voice " + g.Voice + ")"
	}
	return point
}
