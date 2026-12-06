package contextnav

import (
	"fmt"
	"io"
	"strings"
)

// FormatText renders the explanation as a summary: per aspect, the binding
// that won and the layers checked. The JSON rendering is complete.
func (a *ExplainAnswer) FormatText(w io.Writer) error {
	b := &strings.Builder{}
	subject := a.Document
	if a.Subject.Ref.Kind == KindBlock {
		subject = itemLine(a.Subject)
	}
	fmt.Fprintf(b, "%s\n", subject)
	fmt.Fprintf(b, "Point: %s (resolved through the %s)\n", pointLabel(a.Point), a.ResolvesThrough)
	if a.Fallback != "" {
		fmt.Fprintf(b, "Fallback: %s\n", a.Fallback)
	}
	for _, as := range a.Aspects {
		fmt.Fprintf(b, "\n%s: ", aspectTitle(as.Aspect))
		if as.Status != AspectResolved {
			fmt.Fprintln(b, strings.ReplaceAll(as.Status, "_", " "))
		} else {
			line := firstNonEmpty(as.Binding, "nothing bound")
			if as.BindingField != "" {
				line += " (" + as.BindingField + ")"
			}
			if as.Window != nil {
				line += " " + windowText(as.Window)
			}
			fmt.Fprintln(b, line)
			for _, l := range as.Layers {
				fmt.Fprintf(b, "  %-13s %-28s %s\n", l.State, l.Field, pointLabel(l.Point))
			}
		}
		if as.Note != "" {
			fmt.Fprintf(b, "  %s\n", as.Note)
		}
	}
	writeNotes(b, a.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

// FormatText renders the decision context as a summary: the check, the
// context then and now, and the first changes. The JSON rendering is
// complete.
func (d *DecisionContextAnswer) FormatText(w io.Writer) error {
	b := &strings.Builder{}
	fmt.Fprintf(b, "%s\n", itemLine(d.Subject))
	fmt.Fprintf(b, "Recorded %s", d.Decision.At.UTC().Format("2006-01-02 15:04:05Z"))
	if d.Decision.Actor != "" {
		fmt.Fprintf(b, " by %s", d.Decision.Actor)
	}
	fmt.Fprintf(b, "\nReconstruction: %s\n", d.Check)
	for _, g := range []struct {
		label string
		ctx   *GoverningContext
	}{{"Then", d.Then}, {"Now", d.Now}} {
		if g.ctx != nil {
			fmt.Fprintf(b, "  %-4s %s, %s, %d term rules\n", g.label, pointLabel(g.ctx.Point), voiceText(g.ctx.Voice), g.ctx.Terms)
		}
	}
	switch {
	case d.ChangesTotal > 0:
		fmt.Fprintf(b, "\nChanged since (%d)\n", d.ChangesTotal)
		shown := min(len(d.Changes), textItems)
		for _, c := range d.Changes[:shown] {
			fmt.Fprintf(b, "  %s\n", changeLine(c))
		}
		if rest := d.ChangesTotal - shown; rest > 0 {
			fmt.Fprintf(b, "  and %d more (--json lists them)\n", rest)
		}
	case d.Then != nil:
		fmt.Fprintln(b, "\nNothing in the governing context has changed since.")
	}
	if d.SinceTotal > 0 {
		fmt.Fprintf(b, "\nContext operations since (%d)\n", d.SinceTotal)
		for _, op := range d.Since[:min(len(d.Since), textItems)] {
			fmt.Fprintf(b, "  %s %s %s\n", op.At.UTC().Format("2006-01-02"), op.Kind, op.Subject)
		}
	}
	writeNotes(b, d.Notes)
	_, err := io.WriteString(w, b.String())
	return err
}

func voiceText(v *VoiceState) string {
	if v == nil {
		return "no voice"
	}
	out := "voice " + firstNonEmpty(v.Name, v.ID)
	if v.Revision > 0 {
		out += fmt.Sprintf(" revision %d", v.Revision)
	}
	return out
}

func changeLine(c ContextChange) string {
	parts := []string{c.Aspect}
	if c.Subject != "" {
		parts = append(parts, c.Subject+":")
	}
	switch {
	case c.From == "":
		parts = append(parts, "added, "+c.To)
	case c.To == "":
		parts = append(parts, "removed, was "+c.From)
	default:
		parts = append(parts, c.From, "->", c.To)
	}
	return strings.Join(parts, " ")
}

func aspectTitle(a string) string {
	if a == AspectSpanRules {
		return "Span rules"
	}
	return capitalize(a)
}

func windowText(w *Window) string {
	switch {
	case w.From != "" && w.To != "":
		return "from " + w.From + " until " + w.To
	case w.From != "":
		return "from " + w.From
	}
	return "until " + w.To
}
