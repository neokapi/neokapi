package profile

import (
	"slices"
	"strings"
)

// AutonomyConfig controls how far the correction loop acts on its own. It
// starts fully manual (zero value).
type AutonomyConfig struct {
	// AutoPromoteAtCount proposes a candidate rule for review once the
	// number of corrections behind it reaches this threshold. The proposed
	// rule is a suggestion and fails no check until a person keeps it. 0
	// (the default) proposes nothing.
	AutoPromoteAtCount int `json:"auto_promote_at_count,omitempty" yaml:"auto_promote_at_count,omitempty"`
}

// ShouldAutoPromote reports whether a candidate rule has enough corrections
// behind it to be proposed for review under the profile's autonomy settings.
func (p *VoiceProfile) ShouldAutoPromote(r SuggestedRule) bool {
	if p == nil || p.Autonomy.AutoPromoteAtCount <= 0 {
		return false
	}
	return r.CorrectionCount >= p.Autonomy.AutoPromoteAtCount
}

// MergeCandidates joins correction-derived suggestions with the recorded
// decisions for a profile, producing the candidate list the review UI and MCP
// tools consume. A suggestion with no decision is RuleDecisionPending. When
// includeResolved is false, candidates already rejected or promoted are dropped
// (the default review view — only what still needs a human); pass true to show
// the full history. Decisions are matched to suggestions case-insensitively by
// term, mirroring how the vocabulary matcher and ApplySuggestedRule compare terms.
func MergeCandidates(suggestions []*SuggestedRule, decisions []*RuleDecision, includeResolved bool) []CandidateRule {
	byTerm := make(map[string]*RuleDecision, len(decisions))
	for _, d := range decisions {
		byTerm[strings.ToLower(strings.TrimSpace(d.Term))] = d
	}
	out := make([]CandidateRule, 0, len(suggestions))
	for _, s := range suggestions {
		if s == nil {
			continue
		}
		c := CandidateRule{SuggestedRule: *s, Status: RuleDecisionPending}
		if d := byTerm[strings.ToLower(strings.TrimSpace(s.Term))]; d != nil {
			c.Status = d.Status
			c.PromotedVersion = d.PromotedVersion
			c.Auto = d.Auto
			c.DecidedBy = d.DecidedBy
			at := d.DecidedAt
			c.DecidedAt = &at
		}
		if !includeResolved && (c.Status == RuleDecisionRejected || c.Status == RuleDecisionPromoted) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// SplitMembers splits a comma-joined list of member ids into its ids, sorted
// and each once, leaving out empty ones.
func SplitMembers(joined string) []string {
	var out []string
	for m := range strings.SplitSeq(joined, ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
