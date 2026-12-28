package host

import (
	"context"
	"maps"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// avoidedWordFindings reports the words to avoid in the translation of b into
// words' language. `kapi check` over translations, the terms gate, the loop
// checks and Review all call it, so a translation has the same findings on
// each. It reports nothing for a block nobody translates, for one with no
// translation, and for nil words, which is a store with no such word.
//
// Finding.Position is over a block's source runs, and these words are in the
// translation. The findings therefore have no position. OriginalText is the
// text found. A surface that marks the words calls words.Findings.
func avoidedWordFindings(ctx context.Context, words *coretools.AvoidedWords, b *model.Block, loc model.LocaleID) ([]check.Finding, error) {
	if words == nil || b == nil || !b.Translatable {
		return nil, nil
	}
	found, err := words.Findings(ctx, b.SourceRuns(), b.TargetRuns(loc))
	for i := range found {
		found[i].Position = model.Anchor{}
	}
	return found, err
}

// requiredTermFindings reports the terms that the translation of b has to
// render and does not, with tc, a term-check for the translation's language. It
// reports nothing for a nil tc, which is a language with no term rules. The
// block's properties, where term-check records its results, are afterwards as
// they were read.
func requiredTermFindings(ctx context.Context, tc BlockProcessor, b *model.Block) ([]check.Finding, error) {
	if tc == nil || b == nil {
		return nil, nil
	}
	read := maps.Clone(b.Properties)
	defer func() { b.Properties = read }()
	if err := RunCheckTool(ctx, tc, b); err != nil {
		return nil, err
	}
	return termCheckFindings(b), nil
}

// probeTranslationTerms gives the two halves of the terms check on a translation
// their canaries: tc, term-check configured with cfg, and words. A half with
// nothing to check has no canary and leaves the outcome of the other as it is.
func probeTranslationTerms(ctx context.Context, tc BlockProcessor, cfg *coretools.TermCheckConfig, words *coretools.AvoidedWords) (check.CanaryOutcome, error) {
	canaries, uncheckable := coretools.TermCheckCanaries(cfg)
	required, err := check.Probe(canaries, uncheckable, func(b *model.Block) ([]check.Finding, error) {
		if err := RunCheckTool(ctx, tc, b); err != nil {
			return nil, err
		}
		return termCheckFindings(b), nil
	})
	if err != nil {
		return check.CanaryOutcome{}, err
	}
	avoided, err := check.Probe(words.Canaries(), "no word to avoid is recorded in the language of the translation", func(b *model.Block) ([]check.Finding, error) {
		return words.Findings(ctx, nil, b.SourceRuns())
	})
	if err != nil {
		return check.CanaryOutcome{}, err
	}
	return required.Merge(avoided), nil
}
