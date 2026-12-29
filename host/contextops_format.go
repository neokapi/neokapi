package host

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/host/output"
)

// FormatText renders one operation as the line a person reads.
func (o ContextOperation) FormatText(w io.Writer) error {
	if _, err := fmt.Fprintln(w, o.line()); err != nil {
		return err
	}
	if rule, ok := o.Subject.Rule(); ok && len(rule.WordForms) > 0 {
		if _, err := fmt.Fprintf(w, "  Also: %s\n", termtext.Shown(rulesview.FormList(rule.WordForms))); err != nil {
			return err
		}
	}
	if line := o.askedLine(); line != "" {
		if _, err := fmt.Fprintf(w, "  %s\n", line); err != nil {
			return err
		}
	}
	if o.Landed != "" {
		if _, err := fmt.Fprintf(w, "  written to %s\n", o.Landed); err != nil {
			return err
		}
	}
	return nil
}

// askedLine states the other forms that the person who decides is asked about.
func (o ContextOperation) askedLine() string {
	if len(o.AlsoAsked) == 0 {
		return ""
	}
	who := "The person is"
	if o.Actor.Kind == optypes.ActorPerson {
		who = "You are"
	}
	return who + " also asked about: " + termtext.Shown(rulesview.FormList(o.AlsoAsked)) + "."
}

// line is one operation on one line: its id, when it happened, who did it, what
// they did, what it was about and where it stands. The operation's kind is
// named once: a term rule reads `observe term "Quickcast", not "Quick cast"`,
// and a note reads `observe "the docs address the reader as you"`.
func (o ContextOperation) line() string {
	parts := []string{
		"#" + contextop.ShortID(o.ID),
		o.At.Format(time.RFC3339),
		o.Actor.String(),
	}
	if o.Kind == contextop.KindCheck && o.Check != nil {
		return strings.Join(append(parts, describeCheckRun(*o.Check, o.Caught)), "  ")
	}
	parts = append(parts, string(o.Kind))
	switch o.Subject.Kind {
	case optypes.SubjectNone:
	case optypes.SubjectNote:
		parts = append(parts, o.Subject.Phrase())
	default:
		parts = append(parts, o.Subject.Describe())
	}
	if o.Correction != nil {
		parts = append(parts, fmt.Sprintf("%q became %q", o.Correction.From, o.Correction.To))
	}
	if o.Target != "" {
		parts = append(parts, "of #"+contextop.ShortID(o.Target))
	}
	if o.Attest != nil {
		if whose := describeUnpeered(o.Attest.Basis); whose != "" {
			parts = append(parts, "["+whose+"]")
		}
	}
	if o.Before != "" {
		parts = append(parts, "back to before #"+contextop.ShortID(o.Before))
	}
	if o.Demoted && !o.Kind.Bears() {
		// Admission kept it as a suggestion: its actor may not decide it.
		parts = append(parts, "[suggested: a person decides]")
	}
	if o.Kind.Bears() && !o.Arrival() {
		status := string(o.Status)
		if len(o.ContestedBy) > 0 {
			others := make([]string, len(o.ContestedBy))
			for i, id := range o.ContestedBy {
				others[i] = "#" + contextop.ShortID(id)
			}
			status += " by " + strings.Join(others, ", ")
		}
		parts = append(parts, "["+status+"]")
		if standing := o.Standing.Describe(); standing != "" {
			parts = append(parts, standing)
		}
	}
	if len(o.Because) > 0 {
		parts = append(parts, "on #"+strings.Join(contextop.ShortIDs(o.Because), ", #"))
	}
	if o.Signal != nil {
		parts = append(parts, describeSignal(*o.Signal))
	}
	return strings.Join(parts, "  ")
}

// describeUnpeered says why a keep is no other person's review: the person kept
// their own item, or one with no recorded author, or nobody else could review it.
// It is empty for a peer's review.
func describeUnpeered(b contextop.ReviewBasis) string {
	switch b {
	case contextop.BasisSoloOwner:
		return "the only reviewer"
	case contextop.BasisSelfWarned:
		return "their own item"
	case contextop.BasisUnknownAuthor:
		return "no recorded author"
	}
	return ""
}

// FormatText renders a context history.
func (l ContextOperationList) FormatText(w io.Writer) error {
	if len(l.Operations) == 0 {
		_, err := fmt.Fprintln(w, "No context operations are recorded here yet.")
		return err
	}
	ops := l.Operations
	if output.Summarized(l.limit, len(ops)) {
		ops = ops[:l.limit]
		defer func() {
			fmt.Fprintln(w)
			output.WriteNotShown(w, len(l.Operations)-len(ops), "operation", "operations")
		}()
	}
	for _, op := range ops {
		if _, err := fmt.Fprintln(w, op.line()); err != nil {
			return err
		}
		for _, e := range op.Evidence {
			if _, err := fmt.Fprintln(w, "  seen in "+describeEvidence(e)); err != nil {
				return err
			}
		}
		if op.Check != nil && op.Check.Edited && len(op.Check.Files) > 0 {
			if _, err := fmt.Fprintln(w, "  after editing "+strings.Join(op.Check.Files, ", ")); err != nil {
				return err
			}
		}
		note, agentHost := op.Said()
		if note != "" {
			if _, err := fmt.Fprintln(w, "  "+note); err != nil {
				return err
			}
		}
		if agentHost != "" {
			if _, err := fmt.Fprintln(w, "  recorded by a person in a "+agentHost+" shell"); err != nil {
				return err
			}
		}
	}
	return nil
}

// describeEvidence renders one piece of evidence: where it was seen and what it
// said there.
func describeEvidence(e optypes.Evidence) string {
	where := e.Path
	if e.Unit != "" {
		if where != "" {
			where += " "
		}
		where += e.Unit
	}
	if where == "" {
		where = "an unnamed place"
	}
	if e.Quote != "" {
		return fmt.Sprintf("%s: %q", where, e.Quote)
	}
	return where
}

// FormatText renders what a keep did: one line per rule kept, where it was
// written, and each suggestion left for a person to choose about.
func (r ContextKeepResult) FormatText(w io.Writer) error {
	if len(r.Kept) == 0 && len(r.Skipped) == 0 {
		_, err := fmt.Fprintln(w, "Nothing was waiting to be kept.")
		return err
	}
	for _, op := range r.Kept {
		if err := op.FormatText(w); err != nil {
			return err
		}
	}
	for _, skip := range r.Skipped {
		if _, err := fmt.Fprintf(w, "Left #%s: %s. Choose between them before keeping it.\n", contextop.ShortID(skip.ID), skip.Reason); err != nil {
			return err
		}
	}
	return nil
}

// describeSignal renders the evidence a signal operation carries.
func describeSignal(s contextop.Signal) string {
	switch s.Source {
	case contextop.SignalMerge:
		out := "merged"
		if s.PR > 0 {
			out += fmt.Sprintf(" in #%d", s.PR)
		}
		if s.Commit != "" {
			out += " at " + shortCommit(s.Commit)
		}
		if s.Merger != "" {
			out += " by " + s.Merger
		}
		return fmt.Sprintf("%s: %d added, %d removed", out, s.Preferred, s.Rejected)
	case contextop.SignalUsage:
		out := fmt.Sprintf("%d of %d uses", s.Preferred, s.Preferred+s.Rejected)
		if s.Within != "" {
			out += " in " + s.Within
		}
		return out
	}
	return string(s.Source)
}

// shortCommit abbreviates a commit to seven characters.
func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}
