package check

import (
	"github.com/neokapi/neokapi/core/change"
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
// any other a finding.
func PassageMarks(at change.Ref, findings []Diagnostic) []passage.Mark {
	out := make([]passage.Mark, 0, len(findings))
	for _, d := range findings {
		m := passage.Mark{
			Kind: passage.MarkFinding, ID: d.Rule, Ref: passage.Address{Ref: at}, Span: d.Location.Anchor,
			Fails: d.Fails, Suggested: d.Suggested, Title: d.Message, Suggestion: d.Suggestion,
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
