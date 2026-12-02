package host

import (
	"context"
	"reflect"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/encoding"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms"
)

// hygieneTool builds the always-on hygiene checker. It is a variable so a test
// can put an inert checker in its place and show that the canary invalidates the
// run.
var hygieneTool = func() BlockProcessor { return check.NewContentLintTool() }

// probeTool gives canaries to a block tool that records its findings on the
// unified findings annotation: the same tool instance the content went through.
func probeTool(ctx context.Context, t BlockProcessor, canaries []check.Canary, uncheckable string) (check.CanaryOutcome, error) {
	return check.Probe(canaries, uncheckable, func(b *model.Block) ([]check.Finding, error) {
		if err := RunCheckTool(ctx, t, b); err != nil {
			return nil, err
		}
		return FindingsFromBlock(b, false), nil
	})
}

// ProbeBlockTool gives canaries to a block tool that records its findings on
// the unified findings annotation. An embedded surface that runs a checker
// itself calls it with that same tool instance, so its result carries the same
// proof a kapi check analyzer does.
func ProbeBlockTool(ctx context.Context, t BlockProcessor, canaries []check.Canary, uncheckable string) (check.CanaryOutcome, error) {
	return probeTool(ctx, t, canaries, uncheckable)
}

// ProbeVoiceRules gives a voice vocabulary checker, and the profile's
// document-scope rules, their canaries. See probeVoiceRules.
func ProbeVoiceRules(ctx context.Context, vocab *coretools.VoiceVocabCheckTool, p *profile.VoiceProfile) (check.CanaryOutcome, error) {
	return probeVoiceRules(ctx, vocab, p)
}

// probeVoiceRules gives the vocabulary checker its canaries, and the profile's
// document-scope matcher its required-pattern canary. Both are the voice.rules
// analyzer, so a miss in either invalidates it, and a catch in either shows it
// can fail.
func probeVoiceRules(ctx context.Context, vocab *coretools.VoiceVocabCheckTool, p *profile.VoiceProfile) (check.CanaryOutcome, error) {
	canaries, uncheckable, err := vocab.Canaries(ctx)
	if err != nil {
		return check.CanaryOutcome{}, err
	}
	blockScope, err := check.Probe(canaries, uncheckable, func(b *model.Block) ([]check.Finding, error) {
		if err := RunCheckTool(ctx, vocab, b); err != nil {
			return nil, err
		}
		if ann, ok := model.AnnoAs[*profile.VoiceAnnotation](b, model.AnnoVoice); ok {
			return ann.Findings, nil
		}
		return nil, nil
	})
	if err != nil {
		return check.CanaryOutcome{}, err
	}
	docCanaries, docUncheckable := coretools.RequiredPatternCanaries(p)
	documentScope, err := check.Probe(docCanaries, docUncheckable, func(b *model.Block) ([]check.Finding, error) {
		return profile.DocumentFindings(p, documentText([]*model.Block{b})), nil
	})
	if err != nil {
		return check.CanaryOutcome{}, err
	}
	return blockScope.Merge(documentScope), nil
}

// probeReaderValidation gives the validation pass bytes that are not valid
// UTF-8, which its encoding diagnostics must flag under the same declared
// encoding and mode. A reader's own structure diagnostics depend on its format,
// and this canary does not exercise them.
func (a *App) probeReaderValidation(mode format.ValidationMode) (check.CanaryOutcome, error) {
	canary := check.Canary{Name: "invalid UTF-8", Block: check.CanaryBlock("canary \xff\xfe")}
	return check.Probe([]check.Canary{canary}, "", func(b *model.Block) ([]check.Finding, error) {
		var out []check.Finding
		for _, d := range encoding.Diagnose([]byte(b.SourceText()), a.InputEncoding(), mode) {
			out = append(out, check.Finding{Category: d.Category, Message: d.Message})
		}
		return out, nil
	})
}

// voiceCanaryKey is what a voice vocabulary checker's canary outcome depends
// on: the profile, the terms store and the language the terms are looked up in.
type voiceCanaryKey struct {
	profile *profile.VoiceProfile
	terms   terms.Terminology
	locale  model.LocaleID
}

// voiceCanary is probeVoiceRules for a checker built from p and tb in locale,
// probed once per run for each such combination and shared by every file
// checked under it. A terms store whose identity cannot key the record is
// probed each time.
func (t *checkTerms) voiceCanary(ctx context.Context, vocab *coretools.VoiceVocabCheckTool, p *profile.VoiceProfile, tb terms.Terminology, locale model.LocaleID) (check.CanaryOutcome, error) {
	if t == nil || (tb != nil && !reflect.TypeOf(tb).Comparable()) {
		return probeVoiceRules(ctx, vocab, p)
	}
	key := voiceCanaryKey{profile: p, terms: tb, locale: locale}
	t.mu.Lock()
	out, ok := t.canaries[key]
	t.mu.Unlock()
	if ok {
		return out, nil
	}
	// The probe runs outside the lock, so files checked concurrently under
	// one combination may each probe it once before the first records it.
	out, err := probeVoiceRules(ctx, vocab, p)
	if err != nil {
		return check.CanaryOutcome{}, err
	}
	t.mu.Lock()
	if t.canaries == nil {
		t.canaries = map[voiceCanaryKey]check.CanaryOutcome{}
	}
	t.canaries[key] = out
	t.mu.Unlock()
	return out, nil
}
