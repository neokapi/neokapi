package tools

import (
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// AvoidedWords checks a translation for the words its own language avoids: the
// forbidden, competitor and retired terms the terms store records in that
// language. It is the counterpart of term-check, which checks that a
// translation contains the rendering a rule requires. A rendering is matched by
// containment, so "panier" is found in "panier d'achat", and only this check
// reports the longer term.
//
// A word to avoid in the original is reported once, on the original, by
// VoiceVocabCheckTool. The lookup here is in the translation's language, so such
// a word reaches it only where the two languages share their terms, as English
// and British English do. It is then left out.
type AvoidedWords struct {
	store    terms.Terminology
	locale   model.LocaleID
	canaries []check.Canary
	// source is the language of the original when a term can apply in both
	// languages, and empty otherwise.
	source model.LocaleID
}

// NewAvoidedWords returns the check for translations from source into locale, or
// nil when store records no word to avoid in that language. A nil AvoidedWords
// finds nothing.
func NewAvoidedWords(ctx context.Context, store terms.Terminology, source, locale model.LocaleID) (*AvoidedWords, error) {
	if store == nil || locale == "" {
		return nil, nil
	}
	canaries, _, err := NewVoiceVocabCheckTool(nil, store).InSourceLocale(locale).Canaries(ctx)
	if err != nil || len(canaries) == 0 {
		return nil, err
	}
	w := AvoidedWordsIn(store, source, locale)
	w.canaries = canaries
	return w, nil
}

// AvoidedWordsIn is NewAvoidedWords without the canaries, for a caller that
// reports no proof of the check. It reads nothing from store before a
// translation is checked, and returns a check also when store records no word to
// avoid in the language.
func AvoidedWordsIn(store terms.Terminology, source, locale model.LocaleID) *AvoidedWords {
	if store == nil || locale == "" {
		return nil
	}
	w := &AvoidedWords{store: store, locale: locale}
	shared := terms.LookupLocales(locale)
	if slices.ContainsFunc(terms.LookupLocales(source), func(l model.LocaleID) bool { return slices.Contains(shared, l) }) {
		w.source = source
	}
	return w
}

// Findings reports each word to avoid in target, the translation of source. It
// reads every form of a plural or select (model.FormReadings), and the message
// of a finding inside a form contains the form. The language is in the message
// and in the metadata ("language"), and the position is over target.
func (w *AvoidedWords) Findings(ctx context.Context, source, target []model.Run) ([]check.Finding, error) {
	uses, err := w.uses(ctx, source, target)
	if err != nil {
		return nil, err
	}
	var out []check.Finding
	for _, u := range uses {
		f := findingsFor([]terms.Occurrence{u.Occurrence}, u.in.Text, nil)[0]
		if !u.Spelled {
			f.Position = u.in.Anchor(u.Start, u.End)
		}
		if f.Metadata == nil {
			f.Metadata = map[string]string{}
		}
		f.Metadata["language"] = string(w.locale)
		f.Message = fmt.Sprintf("%s (%s)", f.Message, w.locale)
		if in := u.in.ChoicesIn(u.Start, u.End); len(in) > 0 {
			f.Message = fmt.Sprintf("%s (in the %s form)", f.Message, in[0].Key)
		}
		out = append(out, f)
	}
	return out, nil
}

// Uses are the words Findings reports, as the terms store records them.
func (w *AvoidedWords) Uses(ctx context.Context, source, target []model.Run) ([]terms.Occurrence, error) {
	uses, err := w.uses(ctx, source, target)
	if err != nil {
		return nil, err
	}
	out := make([]terms.Occurrence, 0, len(uses))
	for _, u := range uses {
		out = append(out, u.Occurrence)
	}
	return out, nil
}

// avoidedUse is one word to avoid and the reading it is in.
type avoidedUse struct {
	terms.Occurrence
	in model.FormReading
}

// uses finds the words to avoid in every form of target that are no finding on
// the original.
func (w *AvoidedWords) uses(ctx context.Context, source, target []model.Run) ([]avoidedUse, error) {
	if w == nil {
		return nil, nil
	}
	var out []avoidedUse
	for _, r := range model.FormReadings(target) {
		found, err := w.locate(ctx, r, w.locale)
		if err != nil {
			return nil, err
		}
		// A reading that varies one form repeats the text around it, which is
		// already read in the default reading.
		if r.Varied != nil {
			found = slices.DeleteFunc(found, func(o terms.Occurrence) bool {
				return !slices.ContainsFunc(r.ChoicesIn(o.Start, o.End), func(c model.FormChoice) bool { return c.Run == r.Varied.Run })
			})
		}
		for _, o := range found {
			out = append(out, avoidedUse{o, r})
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	inSource, err := w.inSource(ctx, source)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(out, func(u avoidedUse) bool { return inSource[declaredTerm{u.ConceptID, u.Term}] }), nil
}

// declaredTerm is a term as a concept declares it.
type declaredTerm struct{ concept, term string }

// inSource are the words to avoid that the original uses, which are findings on
// the original. It is empty where no term applies in both languages.
func (w *AvoidedWords) inSource(ctx context.Context, source []model.Run) (map[declaredTerm]bool, error) {
	if w.source == "" {
		return nil, nil
	}
	out := map[declaredTerm]bool{}
	for _, r := range model.FormReadings(source) {
		found, err := w.locate(ctx, r, w.source)
		if err != nil {
			return nil, err
		}
		for _, o := range found {
			out[declaredTerm{o.ConceptID, o.Term}] = true
		}
	}
	return out, nil
}

// locate finds the words to avoid in locale in one reading.
func (w *AvoidedWords) locate(ctx context.Context, r model.FormReading, locale model.LocaleID) ([]terms.Occurrence, error) {
	found, err := terms.Locate(ctx, terms.LocateRequest{Text: r.Text, Runs: r.Runs(), Store: w.store, Locale: locale})
	return violations(found), err
}

// Canaries are the known-bad inputs Findings must report: words to avoid, each
// as the source text of a block.
func (w *AvoidedWords) Canaries() []check.Canary {
	if w == nil {
		return nil
	}
	return w.canaries
}
