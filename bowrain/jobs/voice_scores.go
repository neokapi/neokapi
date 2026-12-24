package jobs

import (
	"cmp"
	"context"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// VoiceScorer scores translations into one language against the voice in force
// where they sit: the word rules of the workspace terms in that language, the
// ones the profile's file carries, and the profile's patterns. It is
// deterministic, uses no AI and reads nothing, so whoever holds a translation
// can score its present words. The ship gate, approve-passing, the review
// surfaces and the drafting job score with it.
type VoiceScorer struct {
	profile *coreprofile.VoiceProfile
	sets    []coreprofile.TermRuleSet
}

// NewVoiceScorer returns the scorer for a voice and the word rules that apply
// beside it, or nil when no voice is in force.
func NewVoiceScorer(profile *coreprofile.VoiceProfile, words []coreprofile.TermRule) *VoiceScorer {
	if profile == nil {
		return nil
	}
	return &VoiceScorer{
		profile: profile,
		sets:    append(voicescope.WordRuleSets(words), coreprofile.CarriedRuleSets(profile)...),
	}
}

// Score scores the block's translation into locale. It reports false for a
// translation with no text, which no rule can judge.
func (v *VoiceScorer) Score(block *model.Block, locale model.LocaleID) (coreprofile.ComplianceScore, bool) {
	if v == nil || block == nil {
		return coreprofile.ComplianceScore{}, false
	}
	text := block.TargetText(locale)
	if text == "" {
		return coreprofile.ComplianceScore{}, false
	}
	return coreprofile.CalculateScore(v.findings(text, block.TargetRuns(locale))), true
}

// findings is what the voice raises on a translation: the word rules found
// through its runs, as `kapi check` finds them, then the profile's patterns,
// each anchored to the runs. A translation held as text alone is anchored to
// one text run over it.
func (v *VoiceScorer) findings(text string, runs []model.Run) []coreprofile.VoiceFinding {
	if len(runs) == 0 {
		runs = []model.Run{{Text: &model.TextRun{Text: text}}}
	}
	findings := coreprofile.HitsToFindings(coreprofile.MatchTermRulesInRuns(v.sets, text, runs), text, runs)
	return append(findings, coreprofile.PatternFindings(v.profile, text, runs)...)
}

// persistDraftVoiceScores scores the drafts a job has just written and stores
// each score on the job's stream, where the voice's averages and trends read
// them. No surface decides about a translation by a stored score.
//
// A failure is logged and never fails the job. A store that refuses one score
// ends the batch.
func persistDraftVoiceScores(ctx context.Context, deps *WorkerDeps, job *TranslationJob, profile *coreprofile.VoiceProfile, blocks []*model.Block, locale model.LocaleID) {
	if deps == nil || deps.VoiceStore == nil || profile == nil || job == nil {
		return
	}
	words, err := voicescope.WordRules(ctx, resolveJobTerms(deps, job), locale)
	if err != nil {
		slog.WarnContext(ctx, "reading the word rules failed; the drafts are not scored",
			"job_id", job.ID, "error", err)
		return
	}
	scorer := NewVoiceScorer(profile, words)
	stored := 0
	for _, b := range blocks {
		if b == nil || !b.Translatable {
			continue
		}
		score, ok := scorer.Score(b, locale)
		if !ok {
			continue
		}
		err := deps.VoiceStore.StoreScore(ctx, &coreprofile.StoredScore{
			ProjectID:      job.ProjectID,
			Stream:         cmp.Or(job.Stream, "main"),
			BlockID:        b.ID,
			ProfileID:      profile.ID,
			ProfileVersion: profile.Version,
			Locale:         locale,
			Score:          score.Overall,
			Dimensions:     score.Dimensions,
			Findings:       score.Findings,
		})
		if err != nil {
			slog.WarnContext(ctx, "storing a draft's voice score failed; the rest of the batch is not stored",
				"job_id", job.ID, "block_id", b.ID, "error", err)
			return
		}
		stored++
	}
	if stored > 0 {
		slog.DebugContext(ctx, "persisted draft voice scores",
			"job_id", job.ID, "locale", string(locale), "blocks", stored)
	}
}
