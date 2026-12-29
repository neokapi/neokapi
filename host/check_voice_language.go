package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/termtext"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// hasSpanPatterns reports whether a block has words in another language that the
// voice sets patterns for.
func hasSpanPatterns(voice *profile.VoiceProfile, blocks []*model.Block, source model.LocaleID) bool {
	return slices.ContainsFunc(blocks, func(b *model.Block) bool { return profile.HasSpanPatterns(voice, b, source) })
}

// hasLocalePatterns reports whether the voice sets patterns for any language.
func hasLocalePatterns(voice *profile.VoiceProfile) bool {
	for loc := range voice.Locales {
		if len(voice.LocalePatterns(loc)) > 0 {
			return true
		}
	}
	return false
}

// translationPatternFindings holds the translation of b into loc to the patterns
// the voice sets for that language (profile.TranslationPatternFindings). `kapi
// check`, the voice gate, the loop checks and Review call it. It reports nothing
// for a block nobody translates, and its findings have no position, as those of
// avoidedWordFindings have none.
func translationPatternFindings(voice *profile.VoiceProfile, b *model.Block, loc model.LocaleID) []check.Finding {
	if b == nil || !b.Translatable {
		return nil
	}
	found := profile.TranslationPatternFindings(voice, b.TargetRuns(loc), loc)
	for i := range found {
		found[i].Position = model.Anchor{}
	}
	return found
}

// probeTranslationPatterns runs the canaries of the patterns the voice sets for
// loc.
func probeTranslationPatterns(voice *profile.VoiceProfile, loc model.LocaleID) (check.CanaryOutcome, error) {
	canaries, uncheckable := coretools.TranslationPatternCanaries(voice, loc)
	return check.Probe(canaries, uncheckable, func(b *model.Block) ([]check.Finding, error) {
		return profile.TranslationPatternFindings(voice, b.SourceRuns(), loc), nil
	})
}

// unitVoice is the voice at the point of a unit's source, or nil when it sets no
// pattern for the unit's language. A voice that is bound and not in the store
// sets none here: the voice gate reports it.
func (a *App) unitVoice(ctx context.Context, voices *checkVoice, root string, u VerifyUnit) (*profile.VoiceProfile, error) {
	p, _, err := voices.at(ctx, a.unitGovernancePoint(root, u))
	if errors.Is(err, ErrVoiceProfileNotFound) {
		return nil, nil
	}
	if err != nil || len(p.LocalePatterns(model.LocaleID(u.Locale))) == 0 {
		return nil, err
	}
	return p, nil
}

// loopVoices resolves the voices of proj for the loop checks.
func (a *App) loopVoices(ctx context.Context, cmd Command, proj *project.KapiProject, root string) (*checkVoice, error) {
	return a.checkVoiceAt(ctx, cmd, nil, filepath.Join(root, project.RecipeFileName), proj, func(root string) (profile.Store, func(), error) {
		return a.ProjectVoiceStore(ctx, root)
	})
}

// verifyTranslationVoice holds each translation in scope to the patterns the
// voice at its source's point sets for its language.
func (a *App) verifyTranslationVoice(cmd Command, proj *project.KapiProject, root string, args []string, voices *checkVoice, execution *checkExecution, unread *UnreadSet) ([]verifyFinding, error) {
	locale, _ := cmd.Flags().GetString("locale")
	units, err := a.resolveVerifyUnits(cmd, proj, root, args, locale)
	if err != nil {
		return nil, err
	}
	ctx := CmdContext(cmd)
	var out []verifyFinding
	for _, u := range targetVerifyUnits(units) {
		loc := model.LocaleID(u.Locale)
		voice, err := a.unitVoice(ctx, voices, root, u)
		if err != nil {
			return nil, err
		}
		if voice == nil {
			continue
		}
		blocks, missing, err := a.bilingualBlocks(ctx, u)
		switch {
		case errors.Is(err, errTargetUnreadable):
			execution.notChecked("voice.target", u.DisplayPath, "its target could not be read, so its wording was not checked")
			continue
		case err != nil && unread.skipUnit(nil, err, root, u), missing:
			continue
		case err != nil:
			return nil, err
		}
		start, before := time.Now(), len(out)
		for _, b := range blocks {
			for _, f := range translationPatternFindings(voice, b, loc) {
				finding := voiceFindingToVerify(u.DisplayPath, blockKey(b), f)
				finding.Locale = u.Locale
				out = append(out, finding)
			}
		}
		canary, err := probeTranslationPatterns(voice, loc)
		if err != nil {
			return nil, fmt.Errorf("voice: %s (%s): %w", termtext.Path(u.DisplayPath), u.Locale, err)
		}
		execution.completed("voice.target", u.DisplayPath, len(out)-before, start, canary, false)
	}
	return out, nil
}
