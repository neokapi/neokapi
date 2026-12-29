package termcandidate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// ProposerIdentity is the identity proposed target-language terms are filed
// under. It carries the tool prefix, so the person who keeps a proposal
// reviews a tool's work, and a reserved tool name, so no token can carry it.
const ProposerIdentity = platauth.ToolIdentityPrefix + platauth.ProposalToolName

// NeedsTranslation reports whether a concept is waiting for a proposed term
// in target: a translation may use a term of it (takesTranslation), and it has
// none for target (terms.Renderings). A concept with a word in French is not
// waiting for one in Canadian French, where the French word applies. What the
// server has proposed for it is kept apart (termproposal.Store).
func NeedsTranslation(cp termtypes.Concept, source, target model.LocaleID) bool {
	return takesTranslation(cp, source, target) && len(terms.Renderings(cp, source, target)) == 0
}

// LacksOwnTerm reports whether a person may still keep a term in target for a
// concept: a translation may use a term of it, and it has none in target
// itself. The concept can have one that applies in target, from the language
// beneath it.
func LacksOwnTerm(cp termtypes.Concept, source, target model.LocaleID) bool {
	return takesTranslation(cp, source, target) && !Translated(cp, source, target)
}

// takesTranslation reports whether a term in target can apply to a concept: it
// is a term of the project (not a candidate) that may be translated, with a term
// for texts in source (terms.SourceTerm).
func takesTranslation(cp termtypes.Concept, source, target model.LocaleID) bool {
	return !cp.DoNotTranslate && !sameLanguage(source, target) && !IsCandidate(cp, source) && terms.SourceTerm(cp, source) != nil
}

// Translated reports whether a concept that may be translated has a term in
// target itself that a translation uses.
func Translated(cp termtypes.Concept, source, target model.LocaleID) bool {
	return !cp.DoNotTranslate && terms.SourceTerm(cp, source) != nil && len(cp.UsableTerms(target)) > 0
}

// InLanguages is the concept with its terms in the languages of source and
// target alone, which is what a proposed term in target is about.
func InLanguages(cp termtypes.Concept, source, target model.LocaleID) termtypes.Concept {
	cp.Terms = slices.DeleteFunc(slices.Clone(cp.Terms), func(t termtypes.Term) bool {
		return !sameLanguage(t.Locale, source) && !sameLanguage(t.Locale, target)
	})
	return cp
}

// TranslationRevision names the state of a concept that a proposed term in
// target is about: all of it except its terms in further languages
// (InLanguages). Keeping a term in one language leaves the proposals in the
// others as they were shown.
func TranslationRevision(cp termtypes.Concept, source, target model.LocaleID) (string, error) {
	cp = InLanguages(cp, source, target)
	cp.CreatedAt, cp.UpdatedAt = time.Time{}, time.Time{}
	b, err := json.Marshal(cp)
	if err != nil {
		return "", fmt.Errorf("read the state of a concept: %w", err)
	}
	sum := sha256.Sum256(b)
	return "t" + hex.EncodeToString(sum[:8]), nil
}

// KeepTranslation makes text, with its other forms, the preferred term of the
// concept in target. text is the proposal or a reviewer's own wording. A term
// already in target with the same text (case-insensitively) becomes preferred
// rather than added twice, and any other preferred term in target becomes
// admitted, so the locale keeps one preferred term. The terms of another region,
// or of the language target is a region of, stay as they are.
func KeepTranslation(cp *termtypes.Concept, target model.LocaleID, text string, forms []string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	cp.Terms = slices.Clone(cp.Terms)
	found := false
	for i, t := range cp.Terms {
		if model.NormalizeLocale(t.Locale) != model.NormalizeLocale(target) {
			continue
		}
		switch {
		case strings.EqualFold(strings.TrimSpace(t.Text), text):
			cp.Terms[i].Status = model.TermPreferred
			if len(forms) > 0 {
				cp.Terms[i].Forms = terms.NormalizeForms(t.Text, forms)
			}
			found = true
		case t.Status == model.TermPreferred:
			cp.Terms[i].Status = model.TermAdmitted
		}
	}
	if !found {
		cp.Terms = append(cp.Terms, termtypes.Term{
			Text: text, Locale: target, Status: model.TermPreferred, Forms: terms.NormalizeForms(text, forms),
		})
	}
}

// Examples gathers, for each source term, up to a few source texts that use
// it, matched as the Counter matches. A store can feed it only the blocks
// holding one of the terms (platstore.BlockQuery.TextAny) and stop reading
// once Full reports true.
type Examples struct {
	english bool
	max     int
	terms   []string
	got     [][]string
	full    int
}

// NewExamples collects up to max texts per term of the source language.
// Blank terms and case-insensitive repeats are dropped.
func NewExamples(source model.LocaleID, sourceTerms []string, max int) *Examples {
	e := &Examples{english: terms.BaseLanguage(source) == "en", max: max}
	seen := map[string]bool{}
	for _, t := range sourceTerms {
		t = strings.TrimSpace(t)
		key := strings.ToLower(t)
		if t == "" || seen[key] {
			continue
		}
		seen[key] = true
		e.terms = append(e.terms, t)
		e.got = append(e.got, nil)
	}
	return e
}

// Terms are the terms collected for.
func (e *Examples) Terms() []string { return slices.Clone(e.terms) }

// Full reports whether every term has its examples.
func (e *Examples) Full() bool { return e.max <= 0 || e.full == len(e.terms) }

// Add offers one source text.
func (e *Examples) Add(sourceText string) {
	text := strings.TrimSpace(sourceText)
	if text == "" || e.Full() {
		return
	}
	var p *check.PreparedText
	for i, t := range e.terms {
		if len(e.got[i]) >= e.max || slices.Contains(e.got[i], text) {
			continue
		}
		if p == nil {
			p = check.PrepareText(check.TermText(text))
		}
		if !uses(p, t, e.english) {
			continue
		}
		e.got[i] = append(e.got[i], text)
		if len(e.got[i]) == e.max {
			e.full++
		}
	}
}

// For is the texts collected for term, which compares case-insensitively.
func (e *Examples) For(term string) []string {
	key := strings.ToLower(strings.TrimSpace(term))
	for i, t := range e.terms {
		if strings.ToLower(t) == key {
			return slices.Clone(e.got[i])
		}
	}
	return nil
}
