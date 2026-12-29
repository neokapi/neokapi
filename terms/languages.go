package terms

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
)

// Terms recorded for a language apply in its regions. The lists here are the
// languages whose terms apply to a text, the nearest first: LookupLocales for a
// word that is looked up in the text, and renderingLocales for a word that a
// translation is required to use.

// LookupLocales is the candidate list a terms lookup is tried against: the
// locale as written, the language with the script it is written in where the
// language has several (locale.WithScript), and the bare language. For "fr-CA"
// the list is "fr-CA" and "fr", for "zh-TW" it is "zh-TW", "zh-Hant" and "zh".
//
// A lookup matches a locale exactly. Without the list, no term recorded as `en`
// would apply to a project in en-GB, and its gate would pass. An empty locale yields
// no candidate: there is no language to look terms up in, and the empty string
// is a locale like any other in the store.
func LookupLocales(loc model.LocaleID) []model.LocaleID {
	return languagesOf(loc).lookup
}

// renderingLocales is LookupLocales without the languages written in another
// script: a word of "zh" is no wording for "zh-TW", and the same characters can
// mean something else there.
func renderingLocales(loc model.LocaleID) []model.LocaleID {
	return languagesOf(loc).rendering
}

// languages are the languages whose terms apply to a text in one locale.
type languages struct{ lookup, rendering []model.LocaleID }

// languagesOf memoizes languagesFor, which a set of rules needs once for each
// concept. The cap limits what a caller that feeds it arbitrary strings can
// store. Past the cap, every call computes.
func languagesOf(loc model.LocaleID) languages {
	if v, ok := knownLanguages.Load(loc); ok {
		return v.(languages)
	}
	l := languagesFor(model.NormalizeLocale(loc))
	if knownLanguagesCount.Load() < knownLanguagesCap {
		if _, loaded := knownLanguages.LoadOrStore(loc, l); !loaded {
			knownLanguagesCount.Add(1)
		}
	}
	return l
}

var (
	knownLanguages      sync.Map
	knownLanguagesCount atomic.Int64
)

const knownLanguagesCap = 4096

// languagesFor computes the languages of a locale in canonical form.
func languagesFor(loc model.LocaleID) languages {
	if loc == "" {
		return languages{}
	}
	lookup := []model.LocaleID{loc}
	if base, _, beneath := strings.Cut(string(loc), "-"); beneath {
		bare := model.LocaleID(base)
		if script := locale.WithScript(loc); script != "" && script != loc {
			lookup = append(lookup, script)
		}
		lookup = append(lookup, bare)
	}
	rendering := slices.DeleteFunc(slices.Clone(lookup), func(l model.LocaleID) bool {
		return !locale.SameScript(l, loc)
	})
	// Clipped, so a caller that appends to a list writes to a copy.
	return languages{lookup: slices.Clip(lookup), rendering: slices.Clip(rendering)}
}

// LookupApplying finds the terms that apply to a text in opts.SourceLocale: the
// ones Terminology.LookupAll finds in it and in the languages beneath it
// (LookupLocales), in the order of the text. A word that a nearer language has a
// term for is not found again beneath it.
//
// A lookup finds one concept for each use of a word. With opts.TargetLocale it is
// the concept that applies to a translation into that language, where several
// concepts have the word (RulesFromConcepts).
func LookupApplying(ctx context.Context, store Terminology, text string, opts LookupOptions) ([]TermMatch, error) {
	type use struct {
		word  string
		start int
	}
	pair := pairOf(opts.SourceLocale, opts.TargetLocale)
	seen := map[use]bool{}
	var out []TermMatch
	for _, l := range LookupLocales(opts.SourceLocale) {
		in := opts
		in.SourceLocale = l
		found, err := store.LookupAll(ctx, text, in)
		if err != nil {
			return nil, err
		}
		nearer := len(out)
		for _, m := range found {
			u := use{strings.ToLower(m.Term.Text), m.Position.Start}
			if seen[u] {
				continue
			}
			seen[u] = true
			if m, err = pair.applying(ctx, store, m, opts); err != nil {
				return nil, err
			}
			out = append(out, m)
		}
		if nearer > 0 && len(out) > nearer {
			slices.SortStableFunc(out, func(a, b TermMatch) int { return cmp.Compare(a.Position.Start, b.Position.Start) })
		}
	}
	return out, nil
}

// applying is m with the concept whose word applies to the translation. When m's
// concept has its word from a language beneath the target, another concept for
// the same source word can have a nearer one.
func (p languagePair) applying(ctx context.Context, store Terminology, m TermMatch, opts LookupOptions) (TermMatch, error) {
	_, best, ok := p.rule(m.Concept, p.avoidedIn(m.Concept))
	if !ok || best.target == 0 {
		return m, nil
	}
	opts.MatchModes = []model.MatchStrategy{model.MatchStrategyExact}
	at := m.Position
	for _, l := range p.sources {
		opts.SourceLocale = l
		others, err := store.Lookup(ctx, m.Term.Text, opts)
		if err != nil {
			return TermMatch{}, err
		}
		for _, other := range others {
			if _, d, ok := p.rule(other.Concept, p.avoidedIn(other.Concept)); ok && d.nearerThan(best) {
				m, best = other, d
			}
		}
	}
	m.Position = at
	return m, nil
}
