package jobs

import (
	"context"
	"log/slog"

	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// recheckDrafts are the targets a draft job owes because a recheck of its
// item and language failed (bstore.DraftScope.CheckFailed): a change to the
// terms, the voice or the decisions left them failing the checks at their
// point. The decision ledger owes them nothing, since their source has not
// changed, so they are no content-memory candidates and go to the translator
// as they are.
type recheckDrafts struct {
	on     bool
	checks PointChecks
	// failing are the blocks the recheck alone owes, by id.
	failing map[string]bool
	// failedAgain counts the redrafts of those blocks that fail the checks
	// again, and failedCheck names the check the first of them fails.
	failedAgain int
	failedCheck string
	// blocked counts the targets that fail only because the voice bound at
	// the point does not resolve. A draft cannot change that, so they are
	// not drafted again.
	blocked int
}

// newRecheckDrafts resolves the checks at the job's point when its scope's
// recheck failed. Checks that cannot be resolved fall back to the standard
// set, which the derive also applies.
func newRecheckDrafts(ctx context.Context, deps *WorkerDeps, job *TranslationJob, stream string, locale model.LocaleID, scope bstore.DraftScope) *recheckDrafts {
	r := &recheckDrafts{failing: map[string]bool{}}
	if !scope.CheckFailed || job.RedraftBlock != "" || deps.ContentStore == nil {
		return r
	}
	checks, err := ResolvePointChecks(ctx, workerCheckBinding(deps, job), job.ProjectID, stream, job.ItemName, job.WorkspaceID, locale)
	if err != nil {
		slog.WarnContext(ctx, "resolving the checks at the item's point failed; rechecking with the standard set",
			"job_id", job.ID, "error", err)
		checks = PointChecks{TargetLocale: locale}
	}
	r.on, r.checks = true, checks
	return r
}

// owes reports whether the block's target fails the checks, and remembers it.
// Only a target a model drafted is drafted again: a translation a person, an
// agent or the content memory wrote stays as it is, failing, for a person to
// review.
func (r *recheckDrafts) owes(ctx context.Context, sb *venue.StoredBlock) bool {
	if !r.on || !sb.Block.Translatable || !hasLocaleTarget(sb.Block, r.checks.TargetLocale) {
		return false
	}
	if !modelDrafted(sb.Block, r.checks.TargetLocale) {
		return false
	}
	if !FailsChecks(ctx, sb.Block, r.checks) {
		return false
	}
	if !Redraftable(ctx, sb.Block, r.checks) {
		r.blocked++
		return false
	}
	r.failing[sb.Block.ID] = true
	return true
}

// modelDrafted reports whether the block's target in the locale was written
// by an AI model or a machine translation engine.
func modelDrafted(b *model.Block, locale model.LocaleID) bool {
	e, ok := b.TargetEdition(locale)
	if !ok {
		return false
	}
	switch e.Origin.Kind {
	case model.OriginAI, model.OriginMT:
		return true
	}
	return false
}

// only returns the blocks of stored the recheck alone owes.
func (r *recheckDrafts) only(stored []*venue.StoredBlock) []*venue.StoredBlock {
	var out []*venue.StoredBlock
	for _, sb := range stored {
		if sb != nil && sb.Block != nil && r.failing[sb.Block.ID] {
			out = append(out, sb)
		}
	}
	return out
}

// redraftable is the checks a redraft is held to: every check at the point
// except the unresolved voice binding, which no draft changes (Redraftable).
func (r *recheckDrafts) redraftable() PointChecks {
	c := r.checks
	c.VoiceUnresolved = ""
	return c
}

// stillFailing counts the drafts of rechecked targets that fail the checks
// again, and remembers them: each leaves the item owing work.
func (r *recheckDrafts) stillFailing(ctx context.Context, drafted []*model.Block) int {
	n := 0
	for _, b := range drafted {
		if b == nil || !r.failing[b.ID] {
			continue
		}
		if c := FailingCheck(ctx, b, r.redraftable()); c != "" {
			n++
			if r.failedCheck == "" {
				r.failedCheck = c
			}
		}
	}
	r.failedAgain += n
	return n
}
