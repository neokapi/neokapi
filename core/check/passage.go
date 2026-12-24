package check

import (
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// The check families whose findings are marks of a kind of their own.
const (
	familyTerms = "terms"
	familyVoice = "voice"
)

// PassageMarks are the findings on one edition of a block as the marks of a
// passage. at names the block and the edition whose wording was checked, and
// each finding's anchor is over the runs of that edition. A finding of the
// terms family is a term to avoid, one of the voice family a voice mark, and
// any other a finding. A mark carries the finding's fix.
func PassageMarks(at change.Ref, findings []Diagnostic) []passage.Mark {
	out := make([]passage.Mark, 0, len(findings))
	for _, d := range findings {
		m := passage.Mark{
			Kind: passage.MarkFinding, ID: d.Rule, Ref: passage.Address{Ref: at}, Span: d.Location.Anchor,
			Fails: d.Fails, Suggested: d.Suggested, Title: d.Message, Suggestion: d.Suggestion, Fix: d.Fix,
		}
		switch d.Check {
		case familyTerms:
			m.Kind, m.State = passage.MarkTerm, string(passage.TermAvoid)
			if id := d.Metadata["concept_id"]; id != "" {
				m.ID = id
			}
		case familyVoice:
			m.Kind = passage.MarkVoice
		}
		out = append(out, m)
	}
	return out
}

// TranslationMarks are the findings on a translation of a block as the marks
// of a passage. A finding's anchor is over the document's own runs
// (Finding.Position), so a finding with one sits on those words, and a finding
// with none sits on the whole translation.
func TranslationMarks(block string, edition model.EditionKey, findings []Diagnostic) []passage.Mark {
	out := make([]passage.Mark, 0, len(findings))
	for _, d := range findings {
		at := change.Ref{Block: block}
		if d.Location.Anchor == nil {
			at.Edition = edition
		}
		out = append(out, PassageMarks(at, []Diagnostic{d})...)
	}
	return out
}

// PassageAddress is the place of a finding on one edition of a block: the
// block, and the words it is about where the finding names some. runs are the
// edition's runs as the check read them.
func PassageAddress(at change.Ref, runs []model.Run, d Diagnostic) passage.Address {
	a := passage.Address{Ref: at}
	if d.Location.Anchor != nil {
		if words, n, ok := passage.WordsAt(runs, *d.Location.Anchor); ok {
			a.Words, a.Occurrence = words, n
		}
	}
	return a
}
