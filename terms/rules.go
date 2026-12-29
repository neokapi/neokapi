package terms

import (
	"slices"
	"strings"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
)

// RulesFromConcepts derives the term rules a set of concepts imposes on content
// written in source and translated into target, in concept order. It is the one
// derivation every surface uses, so the CLI gate, the platform's jobs and the
// evaluation hold content to the same renderings.
//
// Each rule is the one RuleForConcept derives, with these additions:
//
//   - A concept whose word in the source language itself is one to avoid has a
//     rule for that word too: a text that uses it is still translated with the
//     concept's term.
//   - Where several concepts have the same source term, those with a word in the
//     nearest language apply, the target's language first and then the source's.
//     With "panier" in fr on one concept and "chariot" in fr-CA on another, a
//     translation into fr-CA would otherwise be required to use both.
//   - A word to avoid in a region, on any of the concepts, is not required there.
func RulesFromConcepts(concepts []termtypes.Concept, source, target model.LocaleID) []profile.TermRule {
	p := pairOf(source, target)
	avoided := p.avoidedIn(concepts...)
	type derived struct {
		rule profile.TermRule
		term string
		from distance
	}
	var all []derived
	nearest := map[string]distance{}
	add := func(rule profile.TermRule, from distance) {
		term := strings.ToLower(strings.TrimSpace(rule.Term))
		if best, seen := nearest[term]; !seen || from.nearerThan(best) {
			nearest[term] = from
		}
		all = append(all, derived{rule, term, from})
	}
	for _, c := range concepts {
		rule, from, ok := p.rule(c, avoided)
		if !ok {
			continue
		}
		if own, ok := p.unusableSource(c, from); ok {
			add(own, distance{})
		}
		add(rule, from)
	}
	var rules []profile.TermRule
	for _, d := range all {
		if d.from == nearest[d.term] {
			rules = append(rules, d.rule)
		}
	}
	return rules
}

// RuleForConcept derives one concept's term rule, and reports false when the
// concept imposes nothing on this language pair.
//
// The rule is keyed on the concept's term in the source language (SourceTerm)
// and carries that term's forms. A do-not-translate concept yields a rule marked
// so, with no replacement: its claim is that the source term is the same string
// in every locale. Any other concept needs a term that a translation into the
// target language may use (Renderings). Its preferred term becomes Replacement,
// the wording a translation is asked to use. Every other one becomes an accepted
// rendering, because a reviewer who chose an admitted term chose a term the
// concept allows. Proposed, deprecated and forbidden terms are never renderings.
func RuleForConcept(c termtypes.Concept, source, target model.LocaleID) (profile.TermRule, bool) {
	p := pairOf(source, target)
	rule, _, ok := p.rule(c, p.avoidedIn(c))
	return rule, ok
}

// SourceTerm is the term to look for in a text in source: c's head term
// (termtypes.Concept.HeadTerm) in source or, when it has no usable term there,
// in the nearest language beneath it that has one. It is nil when c has no term
// for such a text.
func SourceTerm(c termtypes.Concept, source model.LocaleID) *termtypes.Term {
	term, _ := headTerm(c, renderingLocales(source))
	return term
}

// Renderings are the terms of c that a translation from source into target may
// use, preferred terms first. They are the usable terms in target or, when c has
// none there, those in the nearest language beneath it that has one: a region
// takes the words of its language until it has a word of its own.
//
// A word that c marks to avoid in a region is no rendering there. A translation
// between two varieties of one language takes its words from target alone,
// because the words beneath it are those of the original.
func Renderings(c termtypes.Concept, source, target model.LocaleID) []termtypes.Term {
	p := pairOf(source, target)
	terms, _ := p.renderings(c, p.avoidedIn(c))
	slices.SortStableFunc(terms, func(a, b termtypes.Term) int { return preferredFirst(a) - preferredFirst(b) })
	return terms
}

func preferredFirst(t termtypes.Term) int {
	if t.Status == model.TermPreferred {
		return 0
	}
	return 1
}

// languagePair is a source and a target language, each with the languages it
// takes its terms from, the nearest first.
type languagePair struct{ sources, targets []model.LocaleID }

func pairOf(source, target model.LocaleID) languagePair {
	p := languagePair{sources: renderingLocales(source), targets: renderingLocales(target)}
	if len(p.sources) == 0 || len(p.targets) == 0 {
		return p
	}
	// Between two varieties of one language, a word of the language that both
	// are varieties of is a word of the original, and a word of the target's own
	// language is no source term.
	own := p.targets[0]
	p.targets = without(p.targets, p.sources)
	p.sources = without(p.sources, []model.LocaleID{own})
	return p
}

// without is langs with those of leave removed, except the first, which is the
// language of the text itself.
func without(langs, leave []model.LocaleID) []model.LocaleID {
	kept := langs[:1:1]
	for _, l := range langs[1:] {
		if !slices.Contains(leave, l) {
			kept = append(kept, l)
		}
	}
	return kept
}

// distance is how far beneath the languages of a translation the words of a rule
// are: 0 for a word in the language itself.
type distance struct{ target, source int }

func (d distance) nearerThan(o distance) bool {
	if d.target != o.target {
		return d.target < o.target
	}
	return d.source < o.source
}

// rule derives the rule of one concept, with the distance of its words. avoided
// are the words to avoid of the concepts in force (avoidedIn).
func (p languagePair) rule(c termtypes.Concept, avoided map[string]int) (profile.TermRule, distance, bool) {
	src, from := headTerm(c, p.sources)
	return p.ruleFor(c, src, from, avoided)
}

// unusableSource is the rule for c's own word in the source language when that
// word is one to avoid, and the rule at from takes a usable one from the
// language beneath.
func (p languagePair) unusableSource(c termtypes.Concept, from distance) (profile.TermRule, bool) {
	if from.source == 0 {
		return profile.TermRule{}, false
	}
	rule, at, ok := p.ruleFor(c, c.SourceTerm(p.sources[0]), 0, nil)
	return rule, ok && at == distance{}
}

// ruleFor is the rule of c for its source term src, which is a term of
// p.sources[from].
func (p languagePair) ruleFor(c termtypes.Concept, src *termtypes.Term, from int, avoided map[string]int) (profile.TermRule, distance, bool) {
	if src == nil || strings.TrimSpace(src.Text) == "" {
		return profile.TermRule{}, distance{}, false
	}
	at := distance{source: from}
	rule := profile.TermRule{
		Term:         src.Text,
		Forms:        NormalizeForms(src.Text, src.Forms),
		Exact:        src.Exact,
		ConceptID:    c.ID,
		FromLanguage: from > 0,
	}
	if c.DoNotTranslate {
		rule.DoNotTranslate = true
		return rule, at, true
	}

	usable, to := p.renderings(c, avoided)
	if len(usable) == 0 {
		return profile.TermRule{}, distance{}, false
	}
	at.target = to
	rule.FromLanguage = at != distance{}
	use := usable[max(0, slices.IndexFunc(usable, func(t termtypes.Term) bool { return t.Status == model.TermPreferred }))]
	rule.Replacement = use.Text
	rule.ReplacementForms = NormalizeForms(use.Text, use.Forms)
	for _, t := range usable {
		if !strings.EqualFold(t.Text, use.Text) {
			rule.Accepted = append(rule.Accepted, profile.Rendering{Text: t.Text, Forms: NormalizeForms(t.Text, t.Forms)})
		}
	}
	return rule, at, true
}

// renderings are the terms of c that a translation may use, in the order c has
// them, all in the nearest language that has one. It returns that language's
// place in p.targets.
func (p languagePair) renderings(c termtypes.Concept, avoided map[string]int) ([]termtypes.Term, int) {
	for i, l := range p.targets {
		var usable []termtypes.Term
		for _, t := range c.Terms {
			if !t.UsableForTranslation() || strings.TrimSpace(t.Text) == "" || !sameLocale(t.Locale, l) {
				continue
			}
			// A competitor's name is a word to avoid in the regions too.
			if nearer, avoid := avoided[strings.ToLower(t.Text)]; i > 0 && (t.CompetitorTerm || avoid && nearer < i) {
				continue
			}
			usable = append(usable, t)
		}
		if len(usable) > 0 {
			return usable, i
		}
	}
	return nil, 0
}

// avoidedIn are the words that the concepts mark to avoid in the languages of
// p.targets, in lower case, each with the place of the nearest such language. The word is
// not required in a language beneath that one.
func (p languagePair) avoidedIn(concepts ...termtypes.Concept) map[string]int {
	if len(p.targets) < 2 {
		return nil
	}
	var out map[string]int
	for _, c := range concepts {
		for _, t := range c.Terms {
			if !t.CompetitorTerm && !t.Status.Discouraged() {
				continue
			}
			i := slices.IndexFunc(p.targets, func(l model.LocaleID) bool { return sameLocale(t.Locale, l) })
			if i < 0 {
				continue
			}
			word := strings.ToLower(t.Text)
			if was, seen := out[word]; seen && was <= i {
				continue
			}
			if out == nil {
				out = map[string]int{}
			}
			out[word] = i
		}
	}
	return out
}

// headTerm is c's preferred term in the nearest of langs that has a usable
// one, else its first term of any status in the nearest of them. It returns the
// language's place in langs.
func headTerm(c termtypes.Concept, langs []model.LocaleID) (*termtypes.Term, int) {
	for i, l := range langs {
		if t := c.PreferredTerm(l); t != nil {
			return t, i
		}
	}
	for i, l := range langs {
		if t := c.SourceTerm(l); t != nil {
			return t, i
		}
	}
	return nil, 0
}
