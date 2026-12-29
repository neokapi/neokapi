package terms

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
)

// Decision is one decision about a term: the term, its language and standing,
// what to use instead, and which concept it joins.
type Decision struct {
	Text        string
	Locale      model.LocaleID
	Status      model.TermStatus
	Replacement string
	// ReplacementForms are the other surface shapes the replacement takes. They
	// are written on the replacement's term when it has none.
	ReplacementForms []string
	// Replaces names the concept the term joins: a concept id, or the text of a
	// term that concept already declares.
	Replaces string
	// DoNotTranslate sets (true) or clears (false) the do-not-translate flag on
	// the concept the term joins; nil leaves it.
	DoNotTranslate *bool
	// Advisory, for a discouraged term, marks the concept's rules advisory: a
	// use of the term reports without failing a check.
	Advisory bool
	// TextScope, for a discouraged term, names where in a text the concept's
	// rules apply (Concept.TextScope): prose, code or headings. Empty is
	// everywhere.
	TextScope string
	// Competitor records the term as a competitor's name.
	Competitor bool
	// Forms are the other surface shapes the term takes.
	Forms []string
	// Exact marks the term's list of forms complete (Term.Exact). A decision
	// without it leaves the mark of a term that is there.
	Exact bool
	// PartOfSpeech is the part of speech of the term (Term.PartOfSpeech). A
	// decision without one leaves that of a term that is there.
	PartOfSpeech string
}

// UpsertDecision lands a term decision in the concept set.
//
// The term joins the concept that already declares it, else the one
// `replaces` names, else the one that declares the replacement. The
// replacement is kept in the term's note, so "what should this say instead"
// is that word (Replacement) even when the concept prefers another. A
// replacement no concept declares yet becomes that concept's preferred term.
//
// A concept carries one advisory marking and one text scope for its rules
// (sameRuleFlags). A term marked otherwise than the other rules of its concept
// moves to a concept of its own, and left is the index of the concept it
// left, or -1. A term marked otherwise than its replacement's concept opens a
// concept of its own too.
//
// It is idempotent: a decision already recorded returns changed=false. The
// caller writes back target, and left when it is not -1.
func UpsertDecision(concepts []termtypes.Concept, d Decision) (out []termtypes.Concept, target, left int, changed bool) {
	// Canonical before it reaches the store or the concept id, so a decision
	// written as "en_US" joins the concept "en-US" already holds.
	d.Locale = model.NormalizeLocale(d.Locale)
	now := time.Now().UTC()
	noteWant := ReplacementNote(d.Replacement)

	left = -1
	var moving *termtypes.Term
	target = IndexOfTerm(concepts, d.Text, d.Locale)
	if target >= 0 && !sameRuleFlags(concepts[target], d) {
		// The term moves to a concept of its own, which keeps the point, the
		// domain and the do-not-translate flag of the one it leaves.
		c := &concepts[target]
		ti := TermIndex(c, d.Text, d.Locale)
		t := c.Terms[ti]
		moving = &t
		c.Terms = slices.Delete(c.Terms, ti, ti+1)
		c.UpdatedAt = now
		left, target = target, -1
	}
	if target < 0 && moving == nil && d.Replaces != "" {
		target = IndexOfConcept(concepts, d.Replaces, d.Locale)
	}
	if target < 0 && d.Replacement != "" {
		target = IndexOfTerm(concepts, d.Replacement, d.Locale)
		if target >= 0 && !sameRuleFlags(concepts[target], d) {
			target = -1
		}
	}

	if target < 0 {
		fresh := termtypes.Concept{
			ID:        freeConceptID(concepts, d),
			Source:    termtypes.TermSourceTerminology,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if left >= 0 {
			from := concepts[left]
			fresh.ProjectID, fresh.Domain, fresh.Definition = from.ProjectID, from.Domain, from.Definition
			fresh.Source, fresh.DoNotTranslate = from.Source, from.DoNotTranslate
			fresh.Properties = maps.Clone(from.Properties)
		}
		concepts = append(concepts, fresh)
		target = len(concepts) - 1
		changed = true
	}
	if moving != nil {
		concepts[target].Terms = append(concepts[target].Terms, *moving)
	}

	c := &concepts[target]
	if ti := TermIndex(c, d.Text, d.Locale); ti >= 0 {
		t := &c.Terms[ti]
		forms := NormalizeForms(d.Text, d.Forms)
		formsChanged := len(forms) > 0 && !slices.Equal(t.Forms, forms)
		if t.Status != d.Status || t.Text != d.Text || (noteWant != "" && t.Note != noteWant) || t.CompetitorTerm != d.Competitor || formsChanged || d.Exact && !t.Exact || d.PartOfSpeech != "" && d.PartOfSpeech != t.PartOfSpeech {
			t.Status = d.Status
			t.Text = d.Text
			t.CompetitorTerm = d.Competitor
			t.Exact = t.Exact || d.Exact
			t.PartOfSpeech = cmp.Or(d.PartOfSpeech, t.PartOfSpeech)
			if formsChanged {
				t.Forms = forms
			}
			if noteWant != "" {
				t.Note = noteWant
			}
			changed = true
		}
	} else {
		c.Terms = append(c.Terms, termtypes.Term{
			Text:           d.Text,
			Locale:         d.Locale,
			Status:         d.Status,
			Note:           noteWant,
			CompetitorTerm: d.Competitor,
			Forms:          NormalizeForms(d.Text, d.Forms),
			Exact:          d.Exact,
			PartOfSpeech:   d.PartOfSpeech,
		})
		changed = true
	}
	if d.Status.Discouraged() && c.Advisory != d.Advisory {
		c.Advisory = d.Advisory
		changed = true
	}
	if d.Status.Discouraged() && c.TextScope() != d.TextScope {
		c.SetTextScope(d.TextScope)
		changed = true
	}

	// The replacement becomes the concept's preferred term when the graph does
	// not have it yet — including under another concept, which would otherwise
	// end up declaring the same word twice. A term the entry itself declares
	// preferred is not retired in favour of anything, so its replacement, if it
	// named one, stays in the note rather than contradicting it.
	if d.Replacement != "" && d.Status.Discouraged() && IndexOfTerm(concepts, d.Replacement, d.Locale) < 0 {
		c.Terms = append(c.Terms, termtypes.Term{
			Text:   d.Replacement,
			Locale: d.Locale,
			Status: model.TermPreferred,
		})
		changed = true
	}
	// The forms of the replacement go on its term, unless the term has forms
	// already: those are the decided ones.
	if forms := NormalizeForms(d.Replacement, d.ReplacementForms); len(forms) > 0 {
		if ti := TermIndex(c, d.Replacement, d.Locale); ti >= 0 && len(c.Terms[ti].Forms) == 0 {
			c.Terms[ti].Forms = forms
			changed = true
		}
	}

	if d.DoNotTranslate != nil && c.DoNotTranslate != *d.DoNotTranslate {
		c.DoNotTranslate = *d.DoNotTranslate
		changed = true
	}

	if changed {
		c.UpdatedAt = now
	}
	return concepts, target, left, changed
}

// freeConceptID is the id of the concept a decision opens: the stable id of
// its term (DecisionConceptID), or, when a concept already carries that id,
// that id with the term's marking appended.
func freeConceptID(concepts []termtypes.Concept, d Decision) string {
	id := DecisionConceptID(d.Text, d.Locale)
	if !slices.ContainsFunc(concepts, func(c termtypes.Concept) bool { return c.ID == id }) {
		return id
	}
	mark := "fails"
	if d.Advisory {
		mark = "advisory"
	}
	if d.TextScope != "" {
		mark += "-" + d.TextScope
	}
	return id + ":" + mark
}

// CheckReplaces reports a decision whose Replaces cannot be carried out. The
// concepts have to hold what it names, the term may not be in another concept
// already, where it stays, and joining may not change a marking that the terms
// of the concept share: whether its rules fail a check (sameRuleFlags), or
// whether it is translated.
func CheckReplaces(concepts []termtypes.Concept, d Decision) error {
	if d.Replaces == "" {
		return nil
	}
	d.Locale = model.NormalizeLocale(d.Locale)
	named := IndexOfConcept(concepts, d.Replaces, d.Locale)
	if named < 0 {
		return fmt.Errorf("term %q: replaces names %q, and the project's terms contain no such term. "+
			"To avoid a word, give it the status forbidden, with replacement for the word to write", d.Text, d.Replaces)
	}
	held := IndexOfTerm(concepts, d.Text, d.Locale)
	switch {
	case held == named:
		return nil
	case held >= 0:
		return fmt.Errorf("term %q: it is already in the project's terms, apart from %q, and replaces does not move it", d.Text, d.Replaces)
	case !sameRuleFlags(concepts[named], d):
		return fmt.Errorf("term %q: joining the concept of %q would change whether its other terms fail a check. "+
			"Leave out replaces, and name the word to write in replacement", d.Text, d.Replaces)
	case d.DoNotTranslate != nil && *d.DoNotTranslate != concepts[named].DoNotTranslate:
		return fmt.Errorf("term %q: joining the concept of %q would change whether its other terms are translated. "+
			"Leave out replaces or do_not_translate", d.Text, d.Replaces)
	}
	return nil
}

// sameRuleFlags reports whether a discouraged term decided by d can join c by
// sharing its replacement. A concept carries one advisory marking and one text
// scope for all of its rules. A term marked otherwise than the rules c holds in
// d's language would change theirs: an advisory "leverage → use" joined to
// "utilize → use" would stop utilize from failing. Such a term opens a concept
// of its own and names the replacement in its note (ReplacementNote), where
// PreferredTerm reads it. A concept holding no rule in that language takes the
// term's marking, and a term that is not discouraged carries none.
func sameRuleFlags(c termtypes.Concept, d Decision) bool {
	if !d.Status.Discouraged() {
		return true
	}
	holdsRule := slices.ContainsFunc(c.Terms, func(t termtypes.Term) bool {
		return t.Locale == d.Locale && (t.Status.Discouraged() || t.CompetitorTerm) && !strings.EqualFold(t.Text, d.Text)
	})
	return !holdsRule || (c.Advisory == d.Advisory && c.TextScope() == d.TextScope)
}

// AddForms adds forms to the term text in locale, beside the ones it has, and
// marks its list complete when exact is set (Term.Exact). It returns the index of
// the term's concept, and whether that changed: a form that is there, and one
// that is a term of its own in the same language, is left out. A name to keep
// gets no form.
func AddForms(concepts []termtypes.Concept, text string, locale model.LocaleID, forms []string, exact bool) (at int, changed bool) {
	locale = model.NormalizeLocale(locale)
	at = IndexOfTerm(concepts, text, locale)
	if at < 0 {
		return at, false
	}
	t := &concepts[at].Terms[TermIndex(&concepts[at], text, locale)]
	if isKeptName(concepts[at], *t) {
		forms = nil
	}
	add := slices.DeleteFunc(slices.Clone(forms), func(form string) bool { return IndexOfTerm(concepts, form, locale) >= 0 })
	all := NormalizeForms(t.Text, slices.Concat(t.Forms, add))
	if !slices.Equal(all, NormalizeForms(t.Text, t.Forms)) {
		t.Forms, changed = all, true
	}
	if exact && !t.Exact {
		t.Exact, changed = true, true
	}
	if !changed {
		return at, false
	}
	concepts[at].UpdatedAt = time.Now().UTC()
	return at, true
}

// IndexOfTerm returns the index of the concept declaring text in locale, or -1.
func IndexOfTerm(concepts []termtypes.Concept, text string, locale model.LocaleID) int {
	for ci := range concepts {
		if TermIndex(&concepts[ci], text, locale) >= 0 {
			return ci
		}
	}
	return -1
}

// IndexOfConcept resolves a join key — a concept id, or the text of a term the
// concept declares in locale — to a concept index, or -1.
func IndexOfConcept(concepts []termtypes.Concept, key string, locale model.LocaleID) int {
	for ci := range concepts {
		if concepts[ci].ID == key {
			return ci
		}
	}
	return IndexOfTerm(concepts, key, locale)
}

// TermIndex returns the index of the concept's term with this text in this
// locale, or -1.
func TermIndex(c *termtypes.Concept, text string, locale model.LocaleID) int {
	for ti := range c.Terms {
		if c.Terms[ti].Locale == locale && strings.EqualFold(c.Terms[ti].Text, text) {
			return ti
		}
	}
	return -1
}

// DecisionConceptID derives a stable, filesystem-safe concept id from the term text and
// locale so re-applying the same term re-seeds the same concept. The locale is
// embedded in canonical form: the id is persisted, and two spellings of one
// locale must mint one concept.
func DecisionConceptID(text string, locale model.LocaleID) string {
	return "term:" + string(model.NormalizeLocale(locale)) + ":" + slug(text)
}

var slugPattern = regexp.MustCompile(`[^a-z0-9]+`)

// slug converts text to a stable, filename-safe id part.
func slug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugPattern.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}
