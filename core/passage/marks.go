package passage

import (
	"cmp"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// TermMarks are the term overlays of one block as marks: one for each place
// its own edition uses a term, and one for each place the edition shown
// renders it. block is the block's key, edition the edition the overlays were
// drawn over, and written whether anybody has written it: a term is wanted, and
// not missed, in a wording that does not exist.
//
// The overlays are the ones term-check draws. Each span carries the rule and
// the verdict in its props, so a mark says what the check decided.
func TermMarks(block string, edition model.EditionKey, written bool, overlays []model.Overlay) []Mark {
	var out []Mark
	for _, o := range overlays {
		if o.Type != model.OverlayTerm {
			continue
		}
		at := change.Ref{Block: block}
		if !o.Edition.IsZero() {
			at.Edition = edition
		}
		for _, s := range o.Spans {
			term, want := s.Props["term"], s.Props["replacement"]
			if s.Props["do_not_translate"] == "true" {
				want = term
			}
			m := Mark{
				Kind: MarkTerm, ID: cmp.Or(s.Props["concept_id"], term), Ref: Address{Ref: at}, Span: &s.Range,
				State: string(TermUsed), Title: term,
			}
			if want != "" && want != term {
				m.Title = term + ": " + want
			}
			// A span on the edition is a place that renders the term. Another
			// form of the wording may still miss it, which the mark on the term
			// itself says.
			switch {
			case !o.Edition.IsZero() || s.Props["satisfied"] != "false":
			case !written:
				m.State, m.Suggestion = string(TermWanted), want
			default:
				m.State, m.Suggestion = string(TermMissed), want
				// Where the translation has a word to avoid in the term's place,
				// that word is the finding (coretools.TermCheckOverlaysBeside).
				m.Fails = s.Props["advisory"] != "true" && s.Props["avoided"] != "true"
				if forms := s.Props["missing_forms"]; forms != "" {
					m.Title += " (" + strings.ReplaceAll(forms, ",", ", ") + ")"
				}
			}
			out = append(out, m)
		}
	}
	return out
}
