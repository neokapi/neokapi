package rulesview

import (
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// TermHit is one term of a concept in force at a point.
type TermHit struct {
	ConceptID  string
	Term       string
	Locale     string
	Status     string
	Definition string
	Domain     string
	// Discouraged reports a term the concept says to avoid, Replacement what
	// to say instead, and Advisory a concept whose check fails nothing.
	Discouraged bool
	Replacement string
	Advisory    bool
	// PartOfSpeech is the part of speech of the term, when it has one.
	PartOfSpeech string
	// Validity is the term's own time scoping, when it has any.
	Validity *graph.Validity
}

// TermsInForce projects the concepts bound at a point into hits: the terms
// whose own window covers the instant and that apply to text in locale,
// discouraged ones first, then by wording. Those are the terms a check of the
// text looks up: in the locale and in the language beneath it
// (terms.LookupLocales). An empty locale means every language. It caps the
// list at limit and returns the total in force as well, so a capped list says
// what it is a part of.
//
// The discouraged-first order is the useful one when the list is capped. A
// rule a writer must not break outranks a word it may reuse.
func TermsInForce(concepts []termtypes.Concept, locale model.LocaleID, at time.Time, limit int) ([]TermHit, int) {
	var all []TermHit
	langs := terms.LookupLocales(locale)
	for _, c := range concepts {
		for _, t := range c.Terms {
			if locale != "" && !terms.InLocales(t.Locale, langs) {
				continue
			}
			if !at.IsZero() && !t.Validity.Matches(graph.ScopeAt(at)) {
				continue
			}
			hit := TermHit{
				ConceptID:   c.ID,
				Term:        t.Text,
				Locale:      string(t.Locale),
				Status:      string(t.Status),
				Definition:  c.Definition,
				Domain:      c.Domain,
				Discouraged: t.Status.Discouraged(),
				Validity:    t.Validity,

				PartOfSpeech: t.PartOfSpeech,
			}
			if hit.Discouraged {
				hit.Replacement = terms.Replacement(c, t)
				hit.Advisory = c.Advisory
			}
			all = append(all, hit)
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if ri, rj := termRank(all[i]), termRank(all[j]); ri != rj {
			return ri < rj
		}
		if a, b := strings.ToLower(all[i].Term), strings.ToLower(all[j].Term); a != b {
			return a < b
		}
		return all[i].Locale < all[j].Locale
	})
	total := len(all)
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, total
}

// termRank orders a term: a rule to act on, then a word to reuse, then the
// rest.
func termRank(h TermHit) int {
	switch {
	case h.Discouraged:
		return 0
	case h.Status == string(model.TermPreferred):
		return 1
	default:
		return 2
	}
}

// WordRule is one line of the rules that hold at a point: what to say, what
// not to.
type WordRule struct {
	// Say is the wording to use. Empty for a rule that only bans a word.
	Say string
	// Also are other admitted wordings for the same thing.
	Also []string
	// Not are the wordings to avoid.
	Not []string
	// NotAs has the part of speech of a wording to avoid, where the rule is about
	// that use only and no other use fails a check (check.GuidedPartOfSpeech).
	NotAs map[string]string
	// Note says what the rule is about.
	Note string
	// Locale is the language the rule is stated in, empty for a rule held
	// outside the terms store.
	Locale string
	// From names where the rule is held: terms, workspace, or the pack or
	// voice file whose terms apply.
	From []string
	// Advisory marks a rule whose check fails nothing.
	Advisory bool
}

// FoldWording folds a wording the way two are compared: in lower case, with
// the space around it taken off.
func FoldWording(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// ruleList merges rules into one list, keyed by the wording to use and by
// whether the rule is advisory, so a rule held in two places is one line and
// two rules with one wording to use and different outcomes stay two.
type ruleList struct {
	rules   []WordRule
	bySay   map[sayKey]int
	avoided map[string]bool
	// as has the part of speech that every rule about a wording has, and is empty
	// for a wording that one of them is about in each use.
	as map[string]string
}

// avoid records the part of speech, or none, of a wording that a rule is about.
func (l *ruleList) avoid(word, partOfSpeech string) {
	word = FoldWording(word)
	if held, ok := l.as[word]; ok && held != partOfSpeech {
		partOfSpeech = ""
	}
	l.as[word] = partOfSpeech
}

// withPartsOfSpeech returns the lines with the part of speech of their wordings.
func (l *ruleList) withPartsOfSpeech() []WordRule {
	for i := range l.rules {
		for _, n := range l.rules[i].Not {
			if pos := l.as[FoldWording(n)]; pos != "" {
				if l.rules[i].NotAs == nil {
					l.rules[i].NotAs = map[string]string{}
				}
				l.rules[i].NotAs[n] = pos
			}
		}
	}
	return l.rules
}

// add merges one rule into the list. A rule whose Say is already listed adds
// its avoided wordings and its note to that line; a bare ban already stated
// by another line is dropped.
func (l *ruleList) add(r WordRule, from string) {
	r.Say = strings.TrimSpace(r.Say)
	if r.Say == "" {
		var fresh []string
		for _, n := range r.Not {
			if !l.avoided[FoldWording(n)] {
				fresh = append(fresh, n)
			}
		}
		if len(fresh) == 0 {
			return
		}
		r.Not = fresh
	}
	if r.Say != "" {
		if i, held := l.lineFor(r); held {
			existing := &l.rules[i]
			for _, n := range r.Not {
				if !l.avoided[FoldWording(n)] && FoldWording(n) != FoldWording(existing.Say) {
					existing.Not = append(existing.Not, n)
					l.avoided[FoldWording(n)] = true
				}
			}
			if existing.Note == "" {
				existing.Note = r.Note
			}
			if !slices.Contains(existing.From, from) {
				existing.From = append(existing.From, from)
			}
			return
		}
		l.bySay[sayKeyOf(r)] = len(l.rules)
	}
	for _, n := range r.Not {
		l.avoided[FoldWording(n)] = true
	}
	r.From = []string{from}
	l.rules = append(l.rules, r)
}

// lineFor finds the line r merges into: the line with r's Say and advisory
// marking. A rule that avoids nothing has no outcome of its own, so it merges
// into a line with its Say whatever that line's marking; and a line that
// avoids nothing yet takes the first rule with its Say that does, with that
// rule's marking.
func (l *ruleList) lineFor(r WordRule) (int, bool) {
	if i, held := l.bySay[sayKeyOf(r)]; held {
		return i, true
	}
	other := r
	other.Advisory = !r.Advisory
	i, held := l.bySay[sayKeyOf(other)]
	switch {
	case !held:
		return 0, false
	case len(r.Not) == 0:
		return i, true
	case len(l.rules[i].Not) == 0:
		delete(l.bySay, sayKeyOf(other))
		l.rules[i].Advisory = r.Advisory
		l.bySay[sayKeyOf(r)] = i
		return i, true
	}
	return 0, false
}

// sayKey is the key a rule merges under: its folded Say wording, and whether
// it is advisory.
type sayKey struct {
	say      string
	advisory bool
}

func sayKeyOf(r WordRule) sayKey {
	return sayKey{FoldWording(r.Say), r.Advisory}
}

// SayThisNotThat builds the one list for a point from the terms in force
// there, the rules established across the workspace, and the terms the bound
// voice's file carries, in that order, and caps it at limit. It returns the
// total as well, so a capped list says what it is a part of. grammar reports
// whether the grammar check is on for text in a language, or outside a language for
// "", which determines whether a line has a part of speech. nil is off.
func SayThisNotThat(hits []TermHit, binding []coreprofile.TermRule, voice *coreprofile.VoiceProfile, grammar func(locale string) bool, limit int) ([]WordRule, int) {
	l := &ruleList{bySay: map[sayKey]int{}, avoided: map[string]bool{}, as: map[string]string{}}
	guided := func(advisory bool, partOfSpeech, locale string) string {
		return check.GuidedPartOfSpeech(advisory, partOfSpeech, grammar != nil && grammar(locale))
	}

	// One line per concept and language: its preferred wording, the other
	// admitted ones, and the discouraged ones.
	type conceptKey struct{ id, locale string }
	var order []conceptKey
	grouped := map[conceptKey]*WordRule{}
	// A discouraged term's replacement holds the line's Say, so a word a
	// person kept for it reads as the rule even when the concept prefers
	// another; the preferred term then stands with the admitted ones.
	pinned := map[conceptKey]bool{}
	for _, h := range hits {
		key := conceptKey{h.ConceptID, h.Locale}
		r, held := grouped[key]
		if !held {
			r = &WordRule{Locale: h.Locale, Note: h.Definition}
			grouped[key] = r
			order = append(order, key)
		}
		switch {
		case h.Discouraged:
			r.Not = append(r.Not, h.Term)
			l.avoid(h.Term, guided(h.Advisory, h.PartOfSpeech, h.Locale))
			r.Advisory = h.Advisory
			if !pinned[key] && h.Replacement != "" {
				if r.Say != "" && FoldWording(r.Say) != FoldWording(h.Replacement) {
					r.Also = append(r.Also, r.Say)
				}
				r.Say = h.Replacement
				pinned[key] = true
			}
		case r.Say == "" || FoldWording(r.Say) == FoldWording(h.Term):
			r.Say = h.Term
		case pinned[key]:
			r.Also = append(r.Also, h.Term)
		case h.Status == string(model.TermPreferred) && !slices.Contains(r.Also, r.Say):
			r.Also = append(r.Also, r.Say)
			r.Say = h.Term
		default:
			r.Also = append(r.Also, h.Term)
		}
	}
	for _, key := range order {
		r := grouped[key]
		// The replacement a discouraged hit carries may be one of the
		// admitted wordings already listed; it is the Say, never an Also as
		// well.
		r.Also = without(r.Also, r.Say)
		l.add(*r, "terms")
	}

	for _, rule := range binding {
		l.avoid(rule.Term, guided(rule.Advisory, rule.PartOfSpeech, ""))
		l.add(WordRule{Say: rule.Replacement, Not: wordOrNone(rule.Term), Note: rule.Note, Advisory: rule.Advisory && rule.Term != ""}, "workspace")
	}

	carried := voice.CarriedTerms()
	for _, t := range carried.Rules {
		if t.Replacement == t.Term {
			// A replacement identical to its term is a convention about how
			// to write the word, not a ban on it.
			l.add(WordRule{Say: t.Term, Note: t.Note}, carried.From)
			continue
		}
		l.avoid(t.Term, guided(t.Advisory, t.PartOfSpeech, ""))
		l.add(WordRule{Say: t.Replacement, Not: wordOrNone(t.Term), Note: t.Note, Advisory: t.Advisory && t.Term != ""}, carried.From)
	}

	rules, total := l.withPartsOfSpeech(), len(l.rules)
	if limit > 0 && total > limit {
		return rules[:limit], total
	}
	return rules, total
}

// Avoided lists the wordings to avoid as a reader sees them, each written by show and
// followed by its part of speech, if it has one: `"leverage" as a verb`. Those come
// first, so that the part of speech reads as that of one wording only.
func (r WordRule) Avoided(show func(string) string) []string {
	var some, every []string
	for _, n := range r.Not {
		if pos := r.NotAs[n]; pos != "" {
			some = append(some, check.WithPartOfSpeech(show(n), pos))
		} else {
			every = append(every, show(n))
		}
	}
	return append(some, every...)
}

func wordOrNone(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{s}
}

func without(list []string, s string) []string {
	var out []string
	for _, v := range list {
		if FoldWording(v) != FoldWording(s) {
			out = append(out, v)
		}
	}
	return out
}
