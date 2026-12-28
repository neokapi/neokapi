// This file answers one question for the whole engine: which declared terms
// does this passage use, and where exactly.
//
// A term can be declared in two kinds of place. The bound terms store holds the
// concepts a project has decided, which is what `kapi apply` and `kapi context
// keep` write to; rule sets hold word rules from elsewhere: a starter pack's
// terms, a tool's `term_rules:`, the rules established across the workspace.
// Both are the same kind of statement about the same words, so answering them
// separately is how two gates come to disagree about whether a word is in use.
//
// This package answers them together. It matches with check.TermMatcher
// through profile.MatchTermRulesInRuns, so a word is a hit for the whole gate
// or for none of it; it resolves the store's matches to what the concept says
// to say instead; and it hands back occurrences already anchored to the
// block's runs, so no consumer re-derives a position from a byte offset.
//
// What a consumer does with an occurrence is its own business: the word-rule
// gate raises a finding, term-check reports a violation, dnt-check
// asserts the target preserved it, and term-locate writes it onto the block as
// an annotation. Locating is the part they share.
package terms

import (
	"context"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// Source says where a declared term came from.
type OccurrenceSource string

const (
	// SourceRule is a rule the caller held: a starter pack's terms, a tool's
	// `term_rules:`, a rule established across the workspace.
	SourceRule OccurrenceSource = "rule"
	// SourceStore is a concept in the bound terms store.
	SourceStore OccurrenceSource = "store"
)

// An Occurrence is one use of one declared term in a piece of content, anchored
// to the runs it sits in.
type Occurrence struct {
	// Anchor is where the occurrence sits in the block's runs. It is the
	// position every consumer records, so a finding, an annotation and an
	// exported mark all point at the same characters.
	Anchor model.Anchor
	// Text is the surface form as the content spells it, which is not always
	// how the rule spells it: matching is case-insensitive, so a rule for
	// "kapi" hits "Kapi" and the occurrence carries what the content said.
	Text string
	// Spelled is set when a character reference spells the first or last
	// character of the occurrence (profile.SearchText). Text is then the words
	// as the page shows them, the occurrence has no Anchor, and Start and End
	// cover only the words' own text, so no fix is built over the reference.
	Spelled bool
	// Term is the declared term that matched.
	Term string
	// Replacement is what to say instead, empty when the declaration names
	// nothing. A store match resolves it through the concept's preferred term
	// in the same language before falling back to the term's note.
	Replacement string
	// Write is what to write in place of these words: Replacement, or the form
	// of it that fits a declared form (profile.TermRule.ReplacementFor). Empty
	// when the declaration does not give it.
	Write string
	// AsWritten marks words in capitals that get Write in its own letters: the
	// term is an acronym, or Write is a name to keep (check.MetaAsWritten).
	AsWritten bool
	Note      string
	// ConceptID ties the occurrence to the concept in the terms store and the
	// graph. Empty for a rule that names none, which a standalone profile with
	// no backing store is entitled to.
	ConceptID string
	// Fails and Kind come from the rule that matched and are empty for a store
	// match, which carries Status and Competitor instead. Nothing here is a
	// judgement about whether the occurrence is a problem: a term being used
	// is a fact, and which uses are violations is the consuming gate's policy.
	Fails    bool
	Category profile.Dimension
	Kind     profile.VocabKind
	// Status is the concept's standing for a store match: preferred, approved,
	// forbidden, deprecated.
	Status model.TermStatus
	// Competitor marks a store term recorded as a rival's name.
	Competitor bool
	// Advisory marks a store match whose concept is advisory: a use of its
	// terms reports without failing.
	Advisory bool
	// Concept is the store concept the occurrence denotes, for a consumer that
	// needs more of it than the id — its sibling terms in another language,
	// say. Nil for a rule hit, which denotes no concept of its own.
	Concept *termtypes.Concept
	// Score and MatchType record how the store matched: 1.0 and exact for a
	// literal hit, lower for a fuzzy one. Zero for a rule hit, which matches
	// through the shared matcher rather than the store's scoring.
	Score     float64
	MatchType model.MatchStrategy
	// DoNotTranslate marks a term that must survive into every target exactly as
	// it stands.
	DoNotTranslate bool
	Source         OccurrenceSource
	// From names where a rule hit's rule is held (TermRuleSet.From). Empty for
	// a store match.
	From string
	// Suggested marks a hit against a suggested rule: one a project has
	// accumulated and nobody has settled (core/contextop). It never fails, so
	// the consuming gate reports it and nothing else.
	Suggested bool
	// Start and End are byte offsets into the searched text, for a consumer that
	// reports over flat text rather than over runs.
	Start, End int
}

// A LocateRequest is one pass over one piece of content.
type LocateRequest struct {
	// Text is the content searched, and Runs are the runs it flattens from.
	// Offsets reported by the matcher index into Text; the anchor on each
	// occurrence is resolved against Runs. Runs may be nil for a caller
	// matching plain text, and the anchors are then zero.
	Text string
	Runs []model.Run
	// RuleSets are the declared terms the caller holds, whatever their origin.
	// A caller with a starter pack passes profile.CarriedRuleSets(p); a caller
	// with a tool's `term_rules:` passes its own set; a caller with both passes
	// both, and one pass covers them.
	RuleSets []profile.TermRuleSet
	// Store is the bound terms store, consulted when non-nil, every concept in
	// it whatever its source.
	Store Terminology
	// Locale is the language the store is asked in. The lookup matches a locale
	// exactly, so the region is tried and then the language beneath it.
	Locale model.LocaleID
	// Domains, MinScore and Scope are passed through to the store lookup. They
	// narrow WHICH declarations are consulted, which is a different question
	// from which uses of them matter — that stays with the caller.
	Domains  []string
	MinScore float64
	Scope    *graph.Scope
}

// Find returns every occurrence of every declared term in the request's content,
// rule hits first and store matches after, each in the order it was declared.
func Locate(ctx context.Context, req LocateRequest) ([]Occurrence, error) {
	if strings.TrimSpace(req.Text) == "" {
		return nil, nil
	}
	out := ruleOccurrences(req)
	if req.Store == nil {
		return out, nil
	}
	stored, err := storeOccurrences(ctx, req)
	if err != nil {
		return nil, err
	}
	return append(out, stored...), nil
}

// ruleOccurrences matches the caller's declared rules through the one matcher.
func ruleOccurrences(req LocateRequest) []Occurrence {
	hits := profile.MatchTermRulesInRuns(req.RuleSets, req.Text, req.Runs)
	if len(hits) == 0 {
		return nil
	}
	dnt := doNotTranslateTerms(req.RuleSets)
	out := make([]Occurrence, 0, len(hits))
	for _, h := range hits {
		anchor, text := anchorFor(req.Runs, h.Start, h.End), req.Text[h.Start:h.End]
		if h.Spelled != "" {
			anchor, text = model.Anchor{}, h.Spelled
		}
		out = append(out, Occurrence{
			Anchor:         anchor,
			Text:           text,
			Spelled:        h.Spelled != "",
			Term:           h.Term,
			Replacement:    h.Replacement,
			Write:          h.Write,
			AsWritten:      h.AsWritten,
			Note:           h.Note,
			ConceptID:      h.ConceptID,
			Fails:          h.Fails,
			Category:       h.Category,
			Kind:           h.Kind,
			From:           h.From,
			DoNotTranslate: dnt[strings.ToLower(h.Term)],
			Source:         SourceRule,
			Suggested:      h.Suggested,
			Start:          h.Start,
			End:            h.End,
		})
	}
	return out
}

// doNotTranslateTerms indexes which declared terms carry the flag, so an
// occurrence can answer for it without the consumer re-reading the rules.
func doNotTranslateTerms(sets []profile.TermRuleSet) map[string]bool {
	out := map[string]bool{}
	for _, set := range sets {
		for _, rule := range set.Rules {
			if rule.DoNotTranslate {
				out[strings.ToLower(rule.Term)] = true
			}
		}
	}
	return out
}

// storeOccurrences looks the content up in the bound terms store.
//
// Matches are deduped across the candidate languages: a term recorded in both
// en-GB and en is one decision about one word, and reporting it twice would
// penalize the same characters twice.
func storeOccurrences(ctx context.Context, req LocateRequest) ([]Occurrence, error) {
	type hit struct {
		text string
		pos  int
	}
	seen := map[hit]bool{}
	var out []Occurrence
	// An occurrence is where a reader sees a term written, so the store is asked
	// about the text with only its placeholders overwritten
	// (check.PlaceholderText): a placeholder's name is not an occurrence, and a
	// term inside inline code or a quoted command is. Positions are unchanged by
	// the projection. The text searched is profile.SearchText, where a
	// character reference stands for its character, and each position found
	// in it is mapped back to req.Text.
	search := profile.NewSearchText(req.Text, req.Runs)
	text := check.PlaceholderText(search.Text)
	// A concept's rules apply where its text scope says (Concept.TextScope),
	// read off the runs as a rule held beside the store is (profile.ScopedText).
	scoped := profile.NewScopedText(req.Text, req.Runs)
	for _, loc := range LookupLocales(req.Locale) {
		found, err := req.Store.LookupAll(ctx, text, LookupOptions{
			SourceLocale: loc,
			Domains:      req.Domains,
			MinScore:     req.MinScore,
			Scope:        req.Scope,
		})
		if err != nil {
			return nil, err
		}
		for _, m := range found {
			spelled := search.SpelledAtEdge(m.Position.Start, m.Position.End)
			surface := search.Text[m.Position.Start:m.Position.End]
			m.Position.Start, m.Position.End = search.ToText(m.Position.Start), search.ToText(m.Position.End)
			anchor := anchorFor(req.Runs, m.Position.Start, m.Position.End)
			if spelled {
				anchor = model.Anchor{}
			} else {
				surface = req.Text[m.Position.Start:m.Position.End]
			}
			key := hit{text: strings.ToLower(m.Term.Text), pos: m.Position.Start}
			if seen[key] {
				continue
			}
			seen[key] = true
			concept, err := wholeConcept(ctx, req.Store, m.Concept)
			if err != nil {
				return nil, err
			}
			if !scoped.Applies(concept.TextScope(), m.Position.Start) {
				continue
			}
			m.Concept = concept
			replacement, err := PreferredTerm(ctx, req.Store, m, req.Locale)
			if err != nil {
				return nil, err
			}
			rule := profile.TermRule{Term: m.Term.Text, Forms: m.Term.Forms, Replacement: replacement, ReplacementForms: formsOf(concept, replacement, req.Locale)}
			write := rule.ReplacementFor(surface)
			asWritten := false
			if write != "" && check.AllCapitals(surface) {
				asWritten = concept.DoNotTranslate || rule.ListsInCapitals(surface, false)
				if !asWritten {
					if asWritten, err = keptAsWritten(ctx, req, write); err != nil {
						return nil, err
					}
				}
			}
			out = append(out, Occurrence{
				Anchor:         anchor,
				Text:           surface,
				Spelled:        spelled,
				Term:           m.Term.Text,
				Replacement:    replacement,
				Write:          write,
				AsWritten:      asWritten,
				Note:           UsageNote(m.Term.Note),
				ConceptID:      m.Concept.ID,
				Category:       profile.DimensionVocabulary,
				Competitor:     m.Term.CompetitorTerm,
				Advisory:       m.Concept.Advisory,
				Concept:        &concept,
				Score:          m.Score,
				MatchType:      m.MatchType,
				Status:         m.Term.Status,
				DoNotTranslate: m.Concept.DoNotTranslate,
				Source:         SourceStore,
				Start:          m.Position.Start,
				End:            m.Position.End,
			})
		}
	}
	return out, nil
}

// keptAsWritten reports whether the store has text as a do-not-translate term
// in the language of the request: a name that keeps its letters.
func keptAsWritten(ctx context.Context, req LocateRequest, text string) (bool, error) {
	for _, loc := range LookupLocales(req.Locale) {
		found, err := req.Store.LookupAll(ctx, text, LookupOptions{SourceLocale: loc, Domains: req.Domains, Scope: req.Scope})
		if err != nil {
			return false, err
		}
		for _, m := range found {
			if m.Term.Text == text && m.Concept.DoNotTranslate {
				return true, nil
			}
		}
	}
	return false, nil
}

// formsOf are the forms c declares for its term text in locale's language, nil
// when c has no such term.
func formsOf(c termtypes.Concept, text string, locale model.LocaleID) []string {
	langs := LookupLocales(locale)
	for _, t := range c.Terms {
		if strings.EqualFold(t.Text, text) && InLocales(t.Locale, langs) {
			return NormalizeForms(t.Text, t.Forms)
		}
	}
	return nil
}

// wholeConcept is the concept a match denotes with its terms and properties.
// A match concept with no terms is read from the store; one the store no
// longer holds stays as the match has it.
func wholeConcept(ctx context.Context, store Terminology, c termtypes.Concept) (termtypes.Concept, error) {
	if c.ID == "" || len(c.Terms) > 0 {
		return c, nil
	}
	full, found, err := store.GetConcept(ctx, c.ID)
	if err != nil {
		return termtypes.Concept{}, fmt.Errorf("read concept %s: %w", c.ID, err)
	}
	if !found {
		return c, nil
	}
	return full, nil
}

// anchorFor resolves a byte span onto the runs it sits in. A caller matching
// plain text passes no runs, and the occurrence carries no position.
func anchorFor(runs []model.Run, start, end int) model.Anchor {
	if len(runs) == 0 {
		return model.Anchor{}
	}
	return model.RangeAnchorForBytes(runs, start, end)
}

// LookupLocales is the candidate list a terms lookup is tried against: the
// locale as written, then the language beneath it.
//
// A lookup matches the locale exactly, so a project writing en-GB against a
// vocabulary recorded as `en` would be held to nothing at all, and the gate
// would report PASS because it asked the wrong question. An empty locale yields
// no candidate: there is no language to look terms up in, and the empty string
// is a locale like any other in the store.
func LookupLocales(loc model.LocaleID) []model.LocaleID {
	loc = model.NormalizeLocale(loc)
	if loc == "" {
		return nil
	}
	out := []model.LocaleID{loc}
	if i := strings.IndexAny(string(loc), "-_"); i > 0 {
		out = append(out, loc[:i])
	}
	return out
}

// PreferredTerm answers "what should this say instead" for a matched term, as
// Replacement does: the replacement the term's own note names, else the
// preferred term its concept carries in loc, else the one in the term's own
// language, which can be the language beneath loc (LookupLocales).
//
// The match is consulted first and the store second, for a match whose concept
// carries only its ID.
func PreferredTerm(ctx context.Context, store Terminology, m TermMatch, loc model.LocaleID) (string, error) {
	if r := ReplacementFromNote(m.Term.Note); r != "" {
		return r, nil
	}
	if pref := preferredText(m.Concept, loc, m.Term.Locale); pref != "" {
		return pref, nil
	}
	if m.Concept.ID == "" || len(m.Concept.Terms) > 0 {
		// Nothing to look up, or the concept was whole and named none.
		return "", nil
	}
	full, found, err := store.GetConcept(ctx, m.Concept.ID)
	if err != nil {
		return "", fmt.Errorf("read concept %s: %w", m.Concept.ID, err)
	}
	if !found {
		return "", nil
	}
	return preferredText(full, loc, m.Term.Locale), nil
}

// preferredText is the preferred term of c in the first of langs that has one.
func preferredText(c termtypes.Concept, langs ...model.LocaleID) string {
	for _, l := range langs {
		if pref := c.PreferredTerm(l); pref != nil && pref.Text != "" {
			return pref.Text
		}
	}
	return ""
}

// Hit presents the occurrence as a word-rule hit, so a consumer can pass it
// to profile.HitsToFindings and get the message, suggestion and concept
// metadata every vocabulary surface shares rather than wording its own.
func (o Occurrence) Hit() profile.VocabHit {
	return profile.VocabHit{
		Kind:        o.Kind,
		Category:    o.Category,
		Fails:       o.Fails,
		Term:        o.Term,
		Replacement: o.Replacement,
		Write:       o.Write,
		AsWritten:   o.AsWritten,
		Note:        o.Note,
		ConceptID:   o.ConceptID,
		From:        o.From,
		Start:       o.Start,
		End:         o.End,
		Suggested:   o.Suggested,
		Spelled:     spelledText(o),
	}
}

// spelledText is the occurrence's words as the page shows them when a
// character reference spells an edge of them, and empty otherwise.
func spelledText(o Occurrence) string {
	if o.Spelled {
		return o.Text
	}
	return ""
}
