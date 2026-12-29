package output

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/termtext"
)

// TermsRejectedForm is a proposed form a filter dropped, with the reason.
type TermsRejectedForm struct {
	Form   string `json:"form"`
	Reason string `json:"reason"`
}

// TermsExpandEntry is what `kapi terms expand` proposed for one term.
type TermsExpandEntry struct {
	ConceptID string              `json:"concept_id"`
	Locale    string              `json:"locale"`
	Term      string              `json:"term"`
	Forms     []string            `json:"forms"`
	Rejected  []TermsRejectedForm `json:"rejected,omitempty"`
}

// TermsExpandOutput is the result of `kapi terms expand`.
type TermsExpandOutput struct {
	Target  string             `json:"target"`
	DryRun  bool               `json:"dry_run"`
	Terms   []TermsExpandEntry `json:"terms"`
	Changed int                `json:"changed"`
	Written bool               `json:"written"`
	// Irregular are the English terms with a plural that their spelling does not
	// give, when no model was asked.
	Irregular []string `json:"irregular,omitempty"`
}

// expandEnglish is the command that gives English terms their regular forms.
const expandEnglish = "kapi terms expand --locale en"

// UnlistedFormsLine is the line that an import ends with when English terms in the
// store have regular forms that they do not list. It is empty for none.
func UnlistedFormsLine(n int) string {
	if n == 0 {
		return ""
	}
	return unlistedForms(n) + ". See them with " + expandEnglish + " --dry-run."
}

func unlistedForms(n int) string {
	if n == 1 {
		return "1 English term has other forms that a check does not find"
	}
	return fmt.Sprintf("%d English terms have other forms that a check does not find", n)
}

// firstWords is the start of a list on one line: "client, folder, order and 9
// more".
func firstWords(words []string) string {
	const shown = 3
	if len(words) <= shown {
		return strings.Join(words, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(words[:shown], ", "), len(words)-shown)
}

// FormatText lists each term with the forms proposed for it and what the
// filters dropped, so a short list reads as a decision rather than as a thin
// answer.
func (o TermsExpandOutput) FormatText(w io.Writer) error {
	if len(o.Terms) == 0 {
		if len(o.Irregular) == 0 {
			fmt.Fprintln(w, "No terms to expand. Terms that already declare forms are skipped; --overwrite includes them.")
			return nil
		}
		fmt.Fprintln(w, "No terms to expand by their spelling.")
		o.writeIrregular(w)
		return nil
	}
	for _, e := range o.Terms {
		forms := "no forms"
		if len(e.Forms) > 0 {
			forms = "+ " + strings.Join(e.Forms, ", ")
		}
		fmt.Fprintf(w, "  %-8s %-28s %s%s\n", e.Locale, e.Term, forms, rejectedSuffix(e.Rejected))
	}
	switch {
	case o.Changed == 0:
		fmt.Fprintln(w, "\nNothing to write.")
	case o.DryRun:
		fmt.Fprintf(w, "\n%d term(s) would gain forms in %s. Re-run without --dry-run to write them.\n", o.Changed, o.Target)
	case o.Written:
		fmt.Fprintf(w, "\n%d term(s) expanded in %s. Review the diff before committing.\n", o.Changed, o.Target)
	default:
		fmt.Fprintf(w, "\n%s already has these forms.\n", o.Target)
	}
	o.writeIrregular(w)
	return nil
}

func (o TermsExpandOutput) writeIrregular(w io.Writer) {
	if len(o.Irregular) > 0 {
		fmt.Fprintf(w, "The spelling does not give the plural of %s. A model can: %s --provider <provider>\n", termtext.Shown(firstWords(o.Irregular)), expandEnglish)
	}
}

func rejectedSuffix(rejected []TermsRejectedForm) string {
	if len(rejected) == 0 {
		return ""
	}
	parts := make([]string, 0, len(rejected))
	for _, r := range rejected {
		parts = append(parts, fmt.Sprintf("%s (%s)", r.Form, r.Reason))
	}
	return "   dropped: " + strings.Join(parts, ", ")
}

// TermsProblem is one finding of `kapi terms validate`.
type TermsProblem struct {
	ConceptID string `json:"concept_id,omitempty"`
	Locale    string `json:"locale,omitempty"`
	Term      string `json:"term,omitempty"`
	Message   string `json:"message"`
	Warning   bool   `json:"warning,omitempty"`
	// Forms are the regular forms that an English term does not list.
	Forms []string `json:"forms,omitempty"`
}

// TermsValidateOutput is the result of `kapi terms validate`.
type TermsValidateOutput struct {
	Valid    bool           `json:"valid"`
	Source   string         `json:"source"`
	Concepts int            `json:"concepts"`
	Problems []TermsProblem `json:"problems"`

	// limit shortens the text form; zero lists every warning.
	limit int
}

// WithTextLimit returns the output with the limit of its text form (TextLimit).
// Zero gives each warning a line of its own. With a limit, one line covers all the
// English terms with unlisted forms. The structured forms are the same.
func (o TermsValidateOutput) WithTextLimit(n int) TermsValidateOutput {
	o.limit = n
	return o
}

// FormatText renders the verdict, the errors behind it, then the warnings.
func (o TermsValidateOutput) FormatText(w io.Writer) error {
	var errs, warns []TermsProblem
	var unlisted []string
	count := 0
	for _, p := range o.Problems {
		switch {
		case !p.Warning:
			errs = append(errs, p)
		case len(p.Forms) > 0 && o.limit > 0:
			count++
			if !slices.Contains(unlisted, p.Term) {
				unlisted = append(unlisted, p.Term)
			}
		default:
			warns = append(warns, p)
		}
	}
	if len(errs) > 0 {
		fmt.Fprintf(w, "INVALID  %s: %d problem(s):\n", o.Source, len(errs))
		for _, p := range errs {
			writeTermsProblem(w, p)
		}
	} else {
		fmt.Fprintf(w, "VALID  %s (%d concepts)\n", o.Source, o.Concepts)
	}
	if len(warns) > 0 {
		fmt.Fprintf(w, "%d warning(s):\n", len(warns))
		for _, p := range warns {
			writeTermsProblem(w, p)
		}
	}
	if count > 0 {
		fmt.Fprintf(w, "%s: %s. Add them with: %s\n", unlistedForms(count), termtext.Shown(firstWords(unlisted)), expandEnglish)
	}
	return nil
}

func writeTermsProblem(w io.Writer, p TermsProblem) {
	var where []string
	if p.ConceptID != "" {
		where = append(where, p.ConceptID)
	}
	if p.Locale != "" {
		where = append(where, p.Locale)
	}
	if strings.TrimSpace(p.Term) != "" {
		where = append(where, fmt.Sprintf("%q", p.Term))
	}
	if len(where) == 0 {
		fmt.Fprintf(w, "  - %s\n", p.Message)
		return
	}
	fmt.Fprintf(w, "  - %s: %s\n", strings.Join(where, " "), p.Message)
}
