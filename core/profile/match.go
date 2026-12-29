package profile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
)

// VocabKind distinguishes the kinds of word-rule violation: a forbidden term
// (a word the project avoids), a competitor term (a rival's name that must not
// appear) and a retired term (a word the project used until a decision
// replaced it).
type VocabKind int

const (
	VocabForbidden VocabKind = iota
	VocabCompetitor
	VocabRetired
)

// String names the kind as the change-set entry spells it: "forbidden",
// "competitor" or "retired".
func (k VocabKind) String() string {
	switch k {
	case VocabCompetitor:
		return "competitor"
	case VocabRetired:
		return "retired"
	}
	return "forbidden"
}

// VocabHit is one word-rule match in a piece of text: which rule matched, at
// what byte range, and whether it fails. It is the shared output of the
// word-rule matcher, consumed both by the voice-vocab check tool (which maps
// the byte range onto run-anchored positions for the streaming pipeline) and by
// the blast-radius evaluator (which only needs the counts).
type VocabHit struct {
	Kind        VocabKind
	Category    Dimension
	Fails       bool
	Term        string
	Replacement string // the form to use, as the rule states it
	// Write is what to write in place of the matched words: the replacement, or
	// the form of it that fits a declared form (TermRule.ReplacementFor). Empty
	// when the rule does not give it, and no edit is built from the hit then.
	Write     string
	Note      string
	ConceptID string // knowledge-graph concept this rule denotes; empty for standalone profiles
	Scope     string // where the rule applies (TermRule.Scope); empty means everywhere
	// From names where the rule is held when that is not the terms store: a
	// starter pack ("pack technical-docs"), a voice file, the workspace.
	From  string
	Start int // byte offset into the searched text (inclusive)
	End   int // byte offset into the searched text (exclusive)
	// PartOfSpeech is the part of speech of the term, as the rule has it
	// (TermRule.PartOfSpeech). The matcher does not use it.
	PartOfSpeech string
	// Suggested marks a hit against a suggested rule, one nobody has settled
	// yet. It never fails, so the hit is reported and settles nothing. A
	// surface shows it as the suggestion it is.
	Suggested bool
	// AsWritten marks words in capitals that get the replacement in its own
	// letters (check.MetaAsWritten).
	AsWritten bool
	// Spelled is the hit as the page shows it, set when a character reference
	// spells its first or last character (MatchTermRulesInRuns,
	// MatchTermRulesInText). No span of the text holds the words as the page
	// shows them, so the hit is reported by Spelled with no position, and no
	// edit is built from it.
	Spelled string
}

// A TermRuleSet is one source of word rules matched together: the rules, what
// kind of violation a hit against them is, where they are held, and whether
// they are settled. A rule marked Competitor is a competitor term whatever the
// set's kind.
//
// Grouping them this way is what lets one match run cover every source a
// caller holds (a tool's `term_rules:`, a starter pack's terms, the established
// and suggested rules a project holds) in a single pass over the text.
type TermRuleSet struct {
	Rules []TermRule
	Kind  VocabKind
	// From names where the rules are held, carried onto every hit.
	From string
	// Category the hits are raised under. Zero means DimensionVocabulary.
	Category Dimension
	// Suggested marks a set of suggested rules: ones a project has accumulated
	// and nobody has settled (core/contextop). Every hit against such a set
	// reports and never fails, whatever the rule says, so a suggestion is
	// reported everywhere a rule would be and can never fail a check. The
	// rule's own Advisory takes effect once it is established.
	Suggested bool
	// OtherWords marks a set whose rules list other words to avoid under
	// Forms, each with the one replacement, rather than the forms of one word.
	// The rules of the context log are stated so (contextop.ObservedRule), and
	// list the forms of their words in TermRule.WordForms.
	OtherWords bool
}

// matchTermRules returns every hit in text under the given rule sets. Matching
// is whole-word and Unicode-aware (check.FindTerm), so "use" never matches
// inside "user". A hit fails unless its rule is advisory or its set is
// suggested; a rule naming no term is skipped, and so is a name to keep
// (TermRule.KeepsName). Case follows TermRule.MatchesCase.
//
// text is the search text (SearchText). A caller reaches this through
// [MatchTermRulesInRuns] or [MatchTermRulesInText], which build it. applies
// answers whether a match at a byte offset of text counts for a rule with a
// given scope (ScopedText.Applies).
func matchTermRules(sets []TermRuleSet, text string, applies func(scope string, pos int) bool) []VocabHit {
	// A placeholder's name and a URL are not a use of a term
	// (check.PlaceholderText). Code stays readable, so a rule that names no
	// scope still finds a name written wrongly in a code sample. The projection
	// keeps every offset, so a hit indexes the caller's text.
	text = check.PlaceholderText(text)

	kept := map[string]bool{}
	for _, set := range sets {
		for _, term := range ProtectedTerms(set.Rules) {
			kept[term] = true
		}
	}

	var hits []VocabHit
	for _, set := range sets {
		category := set.Category
		if category == "" {
			category = DimensionVocabulary
		}
		for _, rule := range set.Rules {
			if strings.TrimSpace(rule.Term) == "" || rule.KeepsName() {
				continue
			}
			kind := set.Kind
			if rule.Competitor {
				kind = VocabCompetitor
			}
			// A suggested rule reports and never fails.
			fails := !rule.Advisory && !set.Suggested
			// Every shape the rule declares, matched exactly. See
			// TermRule.Forms and core/check/forms.go.
			find := check.FindTermForms
			if rule.MatchesCase() {
				find = check.FindTermFormsCased
			}
			wordings := rule.Wordings()
			matches := find(text, wordings)
			// A rule whose preferred replacement contains the term itself, such as
			// "cart" with the replacement "shopping cart", must not fire on the term
			// inside its own replacement phrase. Only such a rule pays for the
			// full-text scan: the containment test runs against the short
			// replacement, and the scan for replacement occurrences happens only
			// when it holds.
			var replacementSpans [][2]int
			if rule.Replacement != "" && len(find(rule.Replacement, wordings)) > 0 {
				replacementSpans = find(text, []string{rule.Replacement})
			}
			for _, h := range matches {
				if !applies(rule.Scope, h[0]) {
					continue
				}
				if spanWithinAny(h, replacementSpans) {
					continue
				}
				write := rule.Replacement
				if matched := text[h[0]:h[1]]; !set.OtherWords {
					write = rule.ReplacementFor(matched)
				} else if form, ok := rule.wordForm(matched); ok {
					write = form.Replacement
				}
				words := text[h[0]:h[1]]
				hits = append(hits, VocabHit{
					AsWritten:    check.AllCapitals(words) && (kept[write] || rule.ListsInCapitals(words, set.OtherWords)),
					Kind:         kind,
					Category:     category,
					Fails:        fails,
					Term:         rule.Term,
					Replacement:  rule.Replacement,
					Write:        write,
					Note:         rule.Note,
					ConceptID:    rule.ConceptID,
					Scope:        rule.Scope,
					From:         set.From,
					PartOfSpeech: rule.PartOfSpeech,
					Start:        h[0],
					End:          h[1],
					Suggested:    set.Suggested,
				})
			}
		}
	}
	return hits
}

// ListsInCapitals reports whether the rule lists words in capitals itself, as
// an acronym: "TM", or a form of the term "TM". otherWords is
// TermRuleSet.OtherWords, where each form is a word of its own.
func (r TermRule) ListsInCapitals(words string, otherWords bool) bool {
	if !otherWords && check.AllCapitals(r.Term) {
		return true
	}
	key := SpellingKey(words)
	return slices.ContainsFunc(r.AllForms(), func(f string) bool { return check.AllCapitals(f) && SpellingKey(f) == key })
}

// CarriedRuleSets is the word rules a profile's voice file carries (a starter
// pack's terms) as a rule set, named for where they come from. A caller
// combining them with rules from elsewhere passes this alongside its own, so
// one match run covers the lot. A profile carrying no rules declares no sets.
func CarriedRuleSets(p *VoiceProfile) []TermRuleSet {
	carried := p.CarriedTerms()
	if len(carried.Rules) == 0 {
		return nil
	}
	return []TermRuleSet{{Rules: carried.Rules, Kind: VocabForbidden, From: carried.From}}
}

// HasDeterministicRules reports whether p declares a rule the voice check
// applies to text: a word rule its file carries, a prohibited or required
// pattern, or a prohibited-pattern constraint in scope. Invalid constraints
// count too, because they report on every block. A profile holding only tone,
// guidance or comment limits declares none.
func HasDeterministicRules(p *VoiceProfile) bool {
	if p == nil {
		return false
	}
	if HasWordRules(p) {
		return true
	}
	patterns := slices.Concat(p.Style.ProhibitedPatterns, p.Style.RequiredPatterns)
	if slices.ContainsFunc(patterns, func(pat Pattern) bool { return strings.TrimSpace(pat.Regex) != "" }) {
		return true
	}
	return constraintError(p) != nil || constraintPatternCount(p) > 0
}

// HasWordRules reports whether the profile's voice file carries a word rule
// that rejects a term.
func HasWordRules(p *VoiceProfile) bool {
	return slices.ContainsFunc(p.CarriedTerms().Rules, func(rule TermRule) bool { return strings.TrimSpace(rule.Term) != "" })
}

// MatchCarriedTerms returns every hit in text under the word rules the
// profile's voice file carries. A nil profile yields no hits.
//
// It is the profile-shaped reading of [MatchTermRulesInText], for a caller
// that holds a whole voice file and text with no runs.
func MatchCarriedTerms(p *VoiceProfile, text string) []VocabHit {
	return MatchTermRulesInText(CarriedRuleSets(p), text)
}

// HitsToFindings maps word-rule hits onto findings: the presentation
// message, the structured replacement and concept_id metadata, the offending
// snippet, and the run-anchored position. text is the searched string the hits
// index into (hit.Start/hit.End are byte offsets into it); runs are the source
// runs those offsets are anchored to, used to compute each finding's Anchor —
// pass nil when matching against plain, run-less text (the position is then left
// zero). It is the single hit→finding mapping shared by the streaming pipeline
// tool, the /check endpoint, and the check_vocabulary MCP tool, so none of them
// diverge on matching semantics, message wording, or concept propagation. A
// word rule reads the same wherever it is held; the "from" metadata names a
// source other than the terms store.
func HitsToFindings(hits []VocabHit, text string, runs []model.Run) []VoiceFinding {
	if len(hits) == 0 {
		return nil
	}
	findings := make([]VoiceFinding, 0, len(hits))
	for _, hit := range hits {
		f := VoiceFinding{
			Category:     string(hit.Category),
			Fails:        hit.Fails,
			OriginalText: text[hit.Start:hit.End],
			Suggested:    hit.Suggested,
		}
		switch {
		case hit.Spelled != "":
			// A character reference spells an edge of the words: they are
			// quoted as the page shows them, carry no position, and are marked
			// so no replacement is built over the reference, by position or by
			// finding the words elsewhere in the block (check.Fix).
			f.OriginalText = hit.Spelled
			f.Metadata = map[string]string{check.MetaSpelled: "true"}
		case len(runs) > 0:
			f.Position = model.RangeAnchorForBytes(runs, hit.Start, hit.End)
		}
		switch {
		case hit.Suggested:
			// A suggestion reads as one. "Forbidden" would say a decision has
			// been made, and nobody has made it yet.
			f.Message = fmt.Sprintf("Suggested rule about %q, not yet established", hit.Term)
			if hit.Note != "" {
				f.Message = fmt.Sprintf("Suggested rule about %q, not yet established: %s", hit.Term, hit.Note)
			}
		case hit.Kind == VocabCompetitor:
			f.Message = fmt.Sprintf("Competitor term %q found", hit.Term)
		case hit.Kind == VocabRetired:
			f.Message = fmt.Sprintf("Retired term %q found", hit.Term)
		default:
			f.Message = fmt.Sprintf("Forbidden term %q found", hit.Term)
			if hit.Note != "" {
				f.Message = fmt.Sprintf("Forbidden term %q found: %s", hit.Term, hit.Note)
			}
		}
		// Name the rule that fired. A host reporting "which rule was this" has
		// only OriginalText otherwise, which is the matched spelling rather than
		// the rule: a hit on "Utilise" or on a declared form like "utilising"
		// both come from the rule for "utilise", and only the rule is a thing a
		// reader can go and change.
		if hit.Term != "" {
			if f.Metadata == nil {
				f.Metadata = make(map[string]string)
			}
			f.Metadata["term"] = hit.Term
		}
		switch {
		case hit.Write != "":
			f.Suggestion = fmt.Sprintf("Use %q instead", hit.Write)
			// Carry what to write as a structured replacement so a host (the
			// desktop Checks panel) can offer a one-click fix alongside the message.
			if f.Metadata == nil {
				f.Metadata = make(map[string]string)
			}
			f.Metadata["replacement"] = hit.Write
			if hit.AsWritten {
				f.Metadata[check.MetaAsWritten] = "true"
			}
		case hit.Replacement != "":
			// The words are a form of the term and the rule lists no form of the
			// replacement for it, so a person or an agent writes the form.
			f.Suggestion = fmt.Sprintf("Use the matching form of %q instead", hit.Replacement)
		}
		// Link the finding to the knowledge-graph concept this rule denotes, so a
		// host can pivot from the violation to the concept story. Empty for
		// standalone profiles, so the key is simply absent there.
		if hit.ConceptID != "" {
			if f.Metadata == nil {
				f.Metadata = make(map[string]string)
			}
			f.Metadata["concept_id"] = hit.ConceptID
		}
		if hit.From != "" {
			if f.Metadata == nil {
				f.Metadata = make(map[string]string)
			}
			f.Metadata["from"] = hit.From
		}
		findings = append(findings, f)
	}
	return findings
}

// spanWithinAny reports whether the hit range [h[0],h[1]) lies wholly inside one
// of the given spans. It backs containment suppression: a term hit that falls
// inside an occurrence of its rule's own replacement phrase is not a violation.
func spanWithinAny(h [2]int, spans [][2]int) bool {
	for _, s := range spans {
		if s[0] <= h[0] && h[1] <= s[1] {
			return true
		}
	}
	return false
}
