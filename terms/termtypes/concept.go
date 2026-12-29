package termtypes

import (
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
)

// TermSource indicates whether a concept comes from traditional terminology or voice vocabulary.
type TermSource string

const (
	TermSourceTerminology     TermSource = "terminology"
	TermSourceBrandVocabulary TermSource = "brand_vocabulary"
)

// Term represents a single term in a specific locale with lifecycle metadata.
type Term struct {
	Text           string           `json:"text"`                      // the term text
	Locale         model.LocaleID   `json:"locale"`                    // language/locale
	Status         model.TermStatus `json:"status"`                    // lifecycle status
	PartOfSpeech   string           `json:"part_of_speech,omitempty"`  // noun, verb, adjective, etc.
	Gender         string           `json:"gender,omitempty"`          // grammatical gender (if applicable)
	Note           string           `json:"note,omitempty"`            // usage note or context
	CompetitorTerm bool             `json:"competitor_term,omitempty"` // true if this is a competitor brand term
	Validity       *graph.Validity  `json:"validity,omitempty"`        // time/tag scoping; nil = always valid
	// Forms are the other surface shapes this term takes in its own language:
	// the plural, the definite form, a case ending. A Norwegian term "varsel"
	// appears as "varsler" and a German "Liegeplatz" as "Liegeplätze", and
	// neither contains the term's own spelling.
	//
	// They are declared per term, because the shapes a word takes are
	// per-language knowledge, and `kapi terms expand` proposes them for review.
	// A form is a spelling of this term, never a different designation: an
	// alternative word for the concept is a term of its own, with a status.
	Forms []string `json:"forms,omitempty"`
	// Exact marks a complete list of forms: a person has seen the other regular
	// forms that kapi offers for this term and left out the ones that Forms does
	// not have, so none is offered again. A check that requires the translation of
	// an English term also finds the term with its regular endings, and one marked
	// so only by its text and its Forms (check.EnglishInflections). A check that
	// rejects a word finds it by its list either way.
	Exact bool `json:"exact,omitempty"`
}

// Surfaces is the term's text followed by each declared form, trimmed, with
// blanks and repeats removed. Repeats are judged without regard to case,
// because every matcher that reads the list folds case unless told otherwise.
func (t Term) Surfaces() []string {
	out := make([]string, 0, len(t.Forms)+1)
	seen := make(map[string]bool, len(t.Forms)+1)
	for _, s := range append([]string{t.Text}, t.Forms...) {
		s = strings.TrimSpace(s)
		key := strings.ToLower(s)
		if s == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

// TermIdentity keys a term by locale and lowercased text.
func TermIdentity(t Term) TermKey {
	return TermKey{Locale: string(t.Locale), Text: strings.ToLower(t.Text)}
}

// TermKey is the key TermIdentity returns.
type TermKey struct {
	Locale, Text string
}

// Concept is the central unit of a terms store: a language-neutral concept
// with terms in multiple locales, organized following TBX principles.
type Concept struct {
	ID         string     `json:"id"`                   // unique concept identifier
	ProjectID  string     `json:"project_id,omitempty"` // project scope (empty = workspace-scoped)
	Domain     string     `json:"domain,omitempty"`     // subject field (software, medical, legal, etc.)
	Definition string     `json:"definition,omitempty"` // language-neutral definition
	Source     TermSource `json:"source,omitempty"`     // "terminology" or "brand_vocabulary"
	Terms      []Term     `json:"terms,omitempty"`      // terms across locales
	// DoNotTranslate marks a concept whose source term travels into every
	// target unchanged: a product name, a trademark, a format acronym.
	//
	// It is independent of whether a target term exists. A translated term
	// needs an entry per locale; an untranslated one is the same string
	// everywhere, including locales the store has never heard of.
	DoNotTranslate bool `json:"do_not_translate,omitempty"`
	// Advisory makes a use of the concept's forbidden, competitor or retired
	// terms report without failing a check. A concept's rules fail unless it is
	// marked advisory.
	Advisory   bool              `json:"advisory,omitempty"`
	Properties map[string]string `json:"properties,omitempty"` // extensible metadata
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// sameLocale reports whether two locales name the same language in canonical
// form.
func sameLocale(a, b model.LocaleID) bool {
	return model.NormalizeLocale(a) == model.NormalizeLocale(b)
}

// SourceTerm returns the first term matching the given locale. Locales are
// matched in canonical form, so the spelling a caller asks with is not a
// second identity.
func (c *Concept) SourceTerm(locale model.LocaleID) *Term {
	for i := range c.Terms {
		if sameLocale(c.Terms[i].Locale, locale) {
			return &c.Terms[i]
		}
	}
	return nil
}

// TargetTerms returns all terms for the given locale.
func (c *Concept) TargetTerms(locale model.LocaleID) []Term {
	var result []Term
	for _, t := range c.Terms {
		if sameLocale(t.Locale, locale) {
			result = append(result, t)
		}
	}
	return result
}

// UsableForTranslation reports whether the status permits this term in a
// translation. A term with no status remains usable.
func (t Term) UsableForTranslation() bool {
	switch t.Status {
	case model.TermPreferred, model.TermApproved, model.TermAdmitted, "":
		return true
	}
	return false
}

// UsableTerms returns the terms a translation into locale may use, with
// preferred terms first. TargetTerms also includes terms awaiting review.
func (c *Concept) UsableTerms(locale model.LocaleID) []Term {
	var preferred, rest []Term
	for _, t := range c.Terms {
		if !sameLocale(t.Locale, locale) || !t.UsableForTranslation() {
			continue
		}
		if t.Status == model.TermPreferred {
			preferred = append(preferred, t)
		} else {
			rest = append(rest, t)
		}
	}
	return append(preferred, rest...)
}

// PreferredTerm returns the first preferred term in locale, falling back
// to the first usable term. It returns nil when no term is usable.
func (c *Concept) PreferredTerm(locale model.LocaleID) *Term {
	var fallback *Term
	for i := range c.Terms {
		if !sameLocale(c.Terms[i].Locale, locale) {
			continue
		}
		if c.Terms[i].Status == model.TermPreferred {
			return &c.Terms[i]
		}
		if fallback == nil && c.Terms[i].UsableForTranslation() {
			t := c.Terms[i]
			fallback = &t
		}
	}
	return fallback
}

// HeadTerm returns the term a concept is known by in a locale: its preferred
// term, else the first usable one, else the first term of any status. A term
// rule derived from a concept keys on this rather than on SourceTerm, because
// the terms bundle orders a locale's terms by text, so the first of them is as
// likely to be a deprecated synonym ("ship") as the term in use ("vessel").
func (c *Concept) HeadTerm(locale model.LocaleID) *Term {
	if t := c.PreferredTerm(locale); t != nil {
		return t
	}
	return c.SourceTerm(locale)
}

// PropProfile is the concept property naming the profile a concept is scoped
// to: the point a rule's evidence was seen at, or the profile whose voice or
// terms file it was imported from. A concept without it holds across the whole
// project.
const PropProfile = "profile"

// PropCoordinates is the concept property naming the coordinates a concept is
// scoped to, written `axis=value` and joined with commas in axis order, such
// as `channel=docs,product=quickcast`. A rule kept from evidence seen at a
// point holds where those coordinates match; a concept without the property
// answers whatever the coordinates of the point asked about.
const PropCoordinates = "coordinates"

// PropTextScope is the concept property naming where in a text the concept's
// rules apply, as a word rule's scope names it (profile.ScopeProse,
// profile.ScopeCode, profile.ScopeHeading). A concept without it applies
// everywhere, code included.
const PropTextScope = "text_scope"

// Profile is the profile a concept is scoped to, empty for one that holds
// across the whole project.
func (c Concept) Profile() string { return c.Properties[PropProfile] }

// Coordinates are the coordinates a concept is scoped to, nil for one that
// holds at every point of the profile it is scoped to.
func (c Concept) Coordinates() map[string]string {
	return parseCoordinates(c.Properties[PropCoordinates])
}

// ScopeToProfile scopes a concept to a profile. An empty profile leaves it
// holding across the whole project.
func (c *Concept) ScopeToProfile(profile string) {
	if profile == "" {
		return
	}
	if c.Properties == nil {
		c.Properties = map[string]string{}
	}
	c.Properties[PropProfile] = profile
}

// ScopeToPoint scopes a concept to a profile and to the coordinates of a
// point, replacing whatever scope it carried. An empty profile and no
// coordinates leave it holding across the whole project.
func (c *Concept) ScopeToPoint(profile string, coordinates map[string]string) {
	c.Unscope()
	c.ScopeToProfile(profile)
	if text := formatCoordinates(coordinates); text != "" {
		if c.Properties == nil {
			c.Properties = map[string]string{}
		}
		c.Properties[PropCoordinates] = text
	}
}

// Unscope removes the concept's profile and coordinates, so it holds across
// the project.
func (c *Concept) Unscope() {
	delete(c.Properties, PropProfile)
	delete(c.Properties, PropCoordinates)
}

// TextScope is where in a text the concept's rules apply, empty for
// everywhere.
func (c Concept) TextScope() string { return c.Properties[PropTextScope] }

// SetTextScope records where in a text the concept's rules apply. An empty
// scope removes the property, so the rules apply everywhere.
func (c *Concept) SetTextScope(scope string) {
	if scope == "" {
		delete(c.Properties, PropTextScope)
		return
	}
	if c.Properties == nil {
		c.Properties = map[string]string{}
	}
	c.Properties[PropTextScope] = scope
}

// formatCoordinates writes coordinates as the property holds them.
func formatCoordinates(coordinates map[string]string) string {
	parts := make([]string, 0, len(coordinates))
	for axis, value := range coordinates {
		if axis == "" || value == "" {
			continue
		}
		parts = append(parts, axis+"="+value)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// parseCoordinates reads coordinates as the property holds them.
func parseCoordinates(text string) map[string]string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	out := map[string]string{}
	for part := range strings.SplitSeq(text, ",") {
		axis, value, ok := strings.Cut(part, "=")
		if ok && axis != "" && value != "" {
			out[strings.TrimSpace(axis)] = strings.TrimSpace(value)
		}
	}
	return out
}
