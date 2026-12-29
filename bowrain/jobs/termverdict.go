package jobs

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The one terms-aware term-compliance predicate. The server's ship and
// compliant surfaces, its review re-check and the convergence derive, and the
// draft jobs that answer a failed recheck all ask it, so none of them can
// disagree on whether a target respects the terminology that governs it.

// BlockTermVerdict is the terminology verdict of a block's target for tgtLoc
// (the server's blockTermCompliance). For a violation it also returns the rule
// the target breaks first, as a rule tally of one finding: a word its language
// avoids (targetAvoidedWords), a voice profile rule it matches, or a mandated
// term it lacks. Terms that cannot be read are an error beside an unchecked
// verdict.
//
// Only a rule that fails makes a violation, as in `kapi check`. A retired term, a
// word to avoid of an advisory concept and a voice rule that is not marked
// failing only report: the verdict is compliant, and the tally is the first such
// rule with Fails unset. The term an advisory concept requires still fails when
// it is missing.
func BlockTermVerdict(ctx context.Context, block *model.Block, srcLoc, tgtLoc model.LocaleID, tb terms.Terminology, profile *coreprofile.VoiceProfile, declared []coreprofile.TermRule) (store.TermCompliance, store.RuleTally, error) {
	mandated, err := MandatedTermRules(ctx, tb, declared, srcLoc, tgtLoc)
	if err != nil {
		return store.TermComplianceUnchecked, store.RuleTally{}, err
	}
	return BlockTermVerdictUnder(ctx, block, tb, profile, &coretools.TermCheckConfig{TermRules: mandated, SourceLocale: srcLoc, TargetLocale: tgtLoc})
}

// BlockTermVerdictUnder is BlockTermVerdict for a caller that judges many
// translations: it derives the rules a translation must render once
// (MandatedTermRules), and passes the term-check of them with each. mandated
// also sets the languages, and its Indexes keep the check from looking for every
// term in every text.
func BlockTermVerdictUnder(ctx context.Context, block *model.Block, tb terms.Terminology, profile *coreprofile.VoiceProfile, mandated *coretools.TermCheckConfig) (store.TermCompliance, store.RuleTally, error) {
	tgtLoc := mandated.TargetLocale
	if tb == nil && coreprofile.BlockRuleCount(profile) == 0 && len(mandated.TermRules) == 0 {
		return store.TermComplianceNotGoverned, store.RuleTally{}, nil
	}
	if block == nil {
		return store.TermComplianceUnchecked, store.RuleTally{}, nil
	}
	targetText := block.TargetText(tgtLoc)
	if strings.TrimSpace(targetText) == "" {
		return store.TermComplianceUnchecked, store.RuleTally{}, nil
	}
	var broken []store.RuleTally
	// PRESENCE (terms): a word to avoid appears in the target.
	if tb != nil {
		var err error
		if broken, err = targetAvoidedWords(ctx, tb, block, mandated.SourceLocale, tgtLoc); err != nil {
			return store.TermComplianceUnchecked, store.RuleTally{}, err
		}
	}
	// PRESENCE (voice profile): a forbidden/competitor rule or a prohibited style
	// pattern matches the target. core/profile.Findings is the canonical
	// deterministic gate, and reads the target's runs as `kapi check` does.
	if profile != nil {
		for _, f := range coreprofile.Findings(profile, targetText, block.TargetRuns(tgtLoc)) {
			family := "voice"
			if f.Category == string(coreprofile.DimensionVocabulary) {
				family = "terms"
			}
			broken = append(broken, FindingRuleTally(family, f))
		}
	}
	if i := slices.IndexFunc(broken, func(r store.RuleTally) bool { return r.Fails }); i >= 0 {
		return store.TermComplianceViolation, broken[i], nil
	}
	// ABSENCE (terms and the recipe's rules): the source uses a concept or a
	// declared rule whose mandated rendering for the target locale, or whose
	// do-not-translate term, is missing from the target.
	if missed := targetMissedMandatedTerms(mandated, block.SourceRuns(), block.TargetRuns(tgtLoc)); len(missed) > 0 {
		r := missed[0]
		msg := fmt.Sprintf("%q is to be translated as %q", r.Term, r.Replacement)
		if r.DoNotTranslate {
			msg = fmt.Sprintf("%q is to be kept as it is", r.Term)
		}
		return store.TermComplianceViolation, termRuleTally(r.Term, r.ConceptID, msg, true), nil
	}
	if len(broken) > 0 {
		return store.TermComplianceCompliant, broken[0], nil
	}
	return store.TermComplianceCompliant, store.RuleTally{}, nil
}

// BrokenTermRules returns every rule of the terms, and of the recipe, that
// BlockTermVerdictUnder finds a violation in: the words to avoid that the
// translation uses, and the terms that it lacks. A rule that only reports is left
// out, and a block without a translation breaks none.
func BrokenTermRules(ctx context.Context, block *model.Block, tb terms.Terminology, mandated *coretools.TermCheckConfig) (avoided []store.RuleTally, missed []coreprofile.TermRule, err error) {
	tgtLoc := mandated.TargetLocale
	if block == nil || strings.TrimSpace(block.TargetText(tgtLoc)) == "" {
		return nil, nil, nil
	}
	if tb != nil {
		if avoided, err = targetAvoidedWords(ctx, tb, block, mandated.SourceLocale, tgtLoc); err != nil {
			return nil, nil, err
		}
		avoided = slices.DeleteFunc(avoided, func(r store.RuleTally) bool { return !r.Fails })
	}
	return avoided, targetMissedMandatedTerms(mandated, block.SourceRuns(), block.TargetRuns(tgtLoc)), nil
}

// failsForLanguage reports whether a block's translation fails its checks only for
// words that apply in the target region because they apply in a language beneath
// it, and returns the concepts of those words. They are the terms required from
// there (coreprofile.TermRule.FromLanguage) and the words to avoid in the script
// of the region.
func failsForLanguage(ctx context.Context, block *model.Block, checks PointChecks) (concepts []string, ok bool) {
	rest := checks
	rest.Terms, rest.TermRules = nil, nil
	if CheckAtPoint(ctx, block, rest).Failing != "" {
		return nil, false
	}
	mandated, err := MandatedTermRules(ctx, checks.Terms, checks.TermRules, checks.SourceLocale, checks.TargetLocale)
	if err != nil {
		return nil, false
	}
	under := &coretools.TermCheckConfig{TermRules: mandated, SourceLocale: checks.SourceLocale, TargetLocale: checks.TargetLocale}
	for _, r := range targetMissedMandatedTerms(under, block.SourceRuns(), block.TargetRuns(checks.TargetLocale)) {
		if !r.FromLanguage {
			return nil, false
		}
		concepts = append(concepts, r.ConceptID)
	}
	if checks.Terms != nil {
		uses, err := coretools.AvoidedWordsIn(checks.Terms, checks.SourceLocale, checks.TargetLocale).Uses(ctx, block.SourceRuns(), block.TargetRuns(checks.TargetLocale))
		if err != nil {
			return nil, false
		}
		for _, u := range uses {
			if !u.Fails {
				continue
			}
			if !avoidedInScript(u, checks.TargetLocale) {
				return nil, false
			}
			concepts = append(concepts, u.ConceptID)
		}
	}
	return concepts, len(concepts) > 0
}

// avoidedInScript reports whether a word to avoid in loc is recorded for the
// script of loc alone ("zh-Hant" for "zh-TW"), and neither for loc nor for its
// bare language.
func avoidedInScript(u terms.Occurrence, loc model.LocaleID) bool {
	if u.Concept == nil {
		return false
	}
	loc = model.NormalizeLocale(loc)
	base, _, _ := strings.Cut(string(loc), "-")
	return !slices.ContainsFunc(u.Concept.Terms, func(t termtypes.Term) bool {
		in := model.NormalizeLocale(t.Locale)
		return (in == loc || string(in) == base) && strings.EqualFold(t.Text, u.Term)
	})
}

// termRuleTally is the rule tally of one finding of a word rule.
func termRuleTally(term, conceptID, message string, fails bool) store.RuleTally {
	rule := check.RuleID("terms", string(coreprofile.DimensionVocabulary))
	return store.RuleTally{
		Key: store.RuleTallyKey(rule, term), Rule: rule, Subject: term,
		ConceptID: conceptID, Message: message, Fails: fails, Count: 1,
	}
}

// targetAvoidedWords returns the rule tally of each forbidden, competitor and
// retired term of tb that the block's translation into tgtLoc uses, found as
// `kapi check` finds it (coretools.AvoidedWords): in tgtLoc and the language
// beneath it, in each form of a plural, and without the words the original uses
// in a language the two share. A retired term and a term of an advisory concept
// do not fail.
func targetAvoidedWords(ctx context.Context, tb terms.Terminology, block *model.Block, srcLoc, tgtLoc model.LocaleID) ([]store.RuleTally, error) {
	uses, err := coretools.AvoidedWordsIn(tb, srcLoc, tgtLoc).Uses(ctx, block.SourceRuns(), block.TargetRuns(tgtLoc))
	if err != nil {
		return nil, fmt.Errorf("look up the terms in a translation: %w", err)
	}
	out := make([]store.RuleTally, 0, len(uses))
	for _, u := range uses {
		// The next draft reads this, so it has the word to write as well.
		msg := fmt.Sprintf("%q is not to be used in %s", u.Term, tgtLoc)
		if u.Kind == coreprofile.VocabRetired {
			msg = fmt.Sprintf("%q is retired in %s", u.Term, tgtLoc)
		}
		if use := u.Replacement; use != "" && !strings.EqualFold(use, u.Term) {
			msg += fmt.Sprintf("; use %q", use)
		}
		out = append(out, termRuleTally(u.Term, u.ConceptID, msg, u.Fails))
	}
	return out, nil
}

// MandatedTermRules are the rules a translation into tgtLoc must render: those
// the concepts of tb give, joined with the ones the recipe declares for tgtLoc
// as kapi's gate joins them. tb may be nil when the declared ones are all that
// governs the locale.
func MandatedTermRules(ctx context.Context, tb terms.Terminology, declared []coreprofile.TermRule, srcLoc, tgtLoc model.LocaleID) ([]coreprofile.TermRule, error) {
	var rules []coreprofile.TermRule
	if tb != nil {
		concepts, err := tb.Concepts(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the terms a translation must render: %w", err)
		}
		if len(concepts) > 0 {
			rules = terms.RulesFromConcepts(concepts, srcLoc, tgtLoc)
		}
	}
	return coreprofile.WithDeclaredTermRules(rules, declared), nil
}

// targetMissedMandatedTerms returns the rules the target VIOLATES by ABSENCE:
// the source uses a rule's term, and the target holds none of the renderings
// the rule accepts for its language. It determines exactly what the term-check tool
// determines, by asking coretools.TermCheckRunMissed, form by form, so a
// translation the CLI gate passes misses nothing here and one it fails misses a
// rule. That includes an admitted or approved term, a declared form of any
// rendering, an English source term's regular inflections, placeholder names
// read as syntax, and a do-not-translate term, which the target must keep
// verbatim. Redirection through USE_INSTEAD / REPLACED_BY relations is not
// followed, as in term-check.
func targetMissedMandatedTerms(mandated *coretools.TermCheckConfig, sourceRuns, targetRuns []model.Run) []coreprofile.TermRule {
	if len(mandated.TermRules) == 0 || strings.TrimSpace(model.RunsText(sourceRuns)) == "" || strings.TrimSpace(model.RunsText(targetRuns)) == "" {
		return nil
	}
	return coretools.TermCheckRunMissed(mandated, sourceRuns, targetRuns)
}
