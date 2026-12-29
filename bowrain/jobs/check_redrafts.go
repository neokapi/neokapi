package jobs

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
)

// checkRedrafts are the targets a draft job owes because they fail the checks
// at their point. A translation a model drafted that fails is drafted once
// more for each revision of its source, and the draft is told what failed
// (store.CheckRedraftLedger). A redraft that fails again is left for review:
// the loop drafts that translation no more until its source changes, and the
// rest of the item is drafted as before.
//
// The decision ledger owes these targets nothing, since their source has not
// changed, so they are no content-memory candidates and go to the translator
// as they are.
type checkRedrafts struct {
	on      bool
	checks  PointChecks
	ledger  store.CheckRedraftLedger
	project string
	stream  string
	variant string
	// done are the item's translations in the job's language that have had
	// their redraft, and asked the ones whose redraft is asked for, by unit and
	// source revision.
	done, asked map[[2]string]bool
	// failing are the blocks owed a redraft, by id, with what failed.
	failing map[string]store.CheckRedraft
	// failedAgain counts the redrafts that fail the checks again, and
	// failedCheck names the check the first of them fails.
	failedAgain int
	failedCheck string
	// blocked counts the targets that fail only because the voice bound at
	// the point does not resolve. A draft cannot change that, so they are
	// not drafted again.
	blocked int
}

// newCheckRedrafts resolves the checks at the job's point and reads the
// item's redrafts. Checks that cannot be resolved fall back to the standard
// set, which the derive also applies. A re-draft a person asked for, or a
// store that keeps no redrafts, owes none.
func newCheckRedrafts(ctx context.Context, deps *WorkerDeps, job *TranslationJob, stream string, locale model.LocaleID) *checkRedrafts {
	r := &checkRedrafts{failing: map[string]store.CheckRedraft{}, done: map[[2]string]bool{}, asked: map[[2]string]bool{}}
	if job.RedraftBlock != "" || deps.ContentStore == nil {
		return r
	}
	ledger, ok := deps.ContentStore.(store.CheckRedraftLedger)
	if !ok {
		return r
	}
	rows, err := ledger.ListCheckRedrafts(ctx, job.ProjectID, stream, job.ItemName)
	if err != nil {
		slog.WarnContext(ctx, "reading the check redrafts failed; drafting no translation again for a failed check",
			"job_id", job.ID, "error", err)
		return r
	}
	r.variant = CheckRedraftVariant(locale)
	for _, row := range rows {
		if row.ItemName == job.ItemName && row.Variant == r.variant {
			at := [2]string{row.Unit, row.Basis}
			if row.State == store.CheckRedraftAsked {
				r.asked[at] = true
			} else {
				r.done[at] = true
			}
		}
	}
	checks, err := ResolvePointChecks(ctx, workerCheckBinding(deps, job), job.ProjectID, stream, job.ItemName, job.WorkspaceID, locale)
	if err != nil {
		slog.WarnContext(ctx, "resolving the checks at the item's point failed; checking with the standard set",
			"job_id", job.ID, "error", err)
		checks = PointChecks{TargetLocale: locale}
	}
	r.on, r.checks, r.ledger = true, checks, ledger
	r.project, r.stream = job.ProjectID, stream
	return r
}

// CheckRedraftUnit is the unit a check redraft of a stored block is recorded
// under: the unit the decision ledger names it by, or its block id when it has
// none.
func CheckRedraftUnit(sb *venue.StoredBlock) string {
	if sb.SourceID != "" {
		return sb.SourceID
	}
	return sb.Block.ID
}

// CheckRedraftOwed reports whether a block's target in checks.TargetLocale is
// owed a redraft for a failed check: a draft a model or a machine translation
// engine wrote that fails a check at its point a new draft could change
// (Redraftable). The verdict says what failed. A translation a person, an
// agent or the content memory wrote is left as it is, failing, for a person to
// review, and so is one whose check could not run. blocked reports a model's
// draft that fails only on the voice binding.
//
// A draft into a region that fails only for words of the language beneath
// (failsForLanguage) is owed a redraft when asked reports that one is asked for:
// the words of a language can begin to apply in the region after the draft was
// made. asked gets the concepts of the words, and a nil asked asks for none. A
// translation that a person approved without those words stays as it is.
func CheckRedraftOwed(ctx context.Context, b *model.Block, checks PointChecks, asked func(concepts []string) bool) (v PointVerdict, owed, blocked bool) {
	if b == nil || !b.Translatable || !hasLocaleTarget(b, checks.TargetLocale) || !modelDrafted(b, checks.TargetLocale) {
		return PointVerdict{}, false, false
	}
	v = CheckAtPoint(ctx, b, redraftable(checks))
	if v.Failing != "" {
		if concepts, ok := failsForLanguage(ctx, b, redraftable(checks)); ok {
			e, _ := b.TargetEdition(checks.TargetLocale)
			approved := model.TargetStatus(e.Status) == model.TargetStatusEstablished
			return v, !approved && asked != nil && asked(concepts), false
		}
		return v, !v.NotRun, false
	}
	return v, false, checks.VoiceUnresolved != "" && FailsChecks(ctx, b, checks)
}

// owes reports whether the block's target is owed its redraft for a failed
// check, and remembers it. A translation that had its redraft against the
// source it holds now waits for review instead.
func (r *checkRedrafts) owes(ctx context.Context, sb *venue.StoredBlock) bool {
	if !r.on {
		return false
	}
	at := [2]string{CheckRedraftUnit(sb), sb.SourceRevision}
	v, owed, blocked := CheckRedraftOwed(ctx, sb.Block, r.checks, func([]string) bool { return r.asked[at] })
	if blocked {
		r.blocked++
	}
	if !owed || r.done[at] {
		return false
	}
	r.failing[sb.Block.ID] = store.CheckRedraft{
		ItemName: sb.ItemName, Unit: CheckRedraftUnit(sb), Variant: r.variant, Basis: sb.SourceRevision,
		State: store.CheckRedraftDrafted, Check: v.Failing, Message: v.Message,
	}
	return true
}

// record writes each owed redraft to the ledger before it is drafted, so a
// translation has one redraft per source revision however the job ends.
func (r *checkRedrafts) record(ctx context.Context) {
	if len(r.failing) == 0 {
		return
	}
	rows := make([]store.CheckRedraft, 0, len(r.failing))
	for _, row := range r.failing {
		rows = append(rows, row)
	}
	if err := r.ledger.RecordCheckRedrafts(ctx, r.project, r.stream, rows); err != nil {
		slog.WarnContext(ctx, "recording the check redrafts failed; a later job may draft them again",
			"project", r.project, "stream", r.stream, "error", err)
	}
}

// feedback adds to grant what each owed redraft is told: the draft that
// failed and the check it failed, as a rejection of that draft.
func (r *checkRedrafts) feedback(grant *tool.ReviewFeedbackGrant, byBlockID map[string]*venue.StoredBlock) {
	for id, row := range r.failing {
		sb := byBlockID[id]
		if sb == nil {
			continue
		}
		found := "it fails " + row.Check
		if row.Message != "" {
			found = fmt.Sprintf("it fails %s: %s", row.Check, row.Message)
		}
		key := tool.FeedbackUnitKey("", sb.Block.UnitKey())
		if grant.Units == nil {
			grant.Units = tool.ReviewFeedback{}
		}
		fb := grant.Units[key]
		fb.Rejections = append(fb.Rejections, tool.ReviewRejection{
			Text:  model.RunsText(localeTargetRuns(sb.Block, r.checks.TargetLocale)),
			Check: found,
		})
		grant.Units[key] = fb
	}
}

// stillFailing records each redraft in drafted that fails the checks again as
// held for review, and counts them.
func (r *checkRedrafts) stillFailing(ctx context.Context, drafted []*model.Block) int {
	var held []store.CheckRedraft
	checks := r.checks
	checks.VoiceUnresolved = ""
	for _, b := range drafted {
		if b == nil {
			continue
		}
		row, ok := r.failing[b.ID]
		if !ok {
			continue
		}
		v := CheckAtPoint(ctx, b, checks)
		if v.Failing == "" {
			continue
		}
		row.State, row.Check, row.Message = store.CheckRedraftHeld, v.Failing, v.Message
		held = append(held, row)
		if r.failedCheck == "" {
			r.failedCheck = v.Failing
		}
	}
	if len(held) > 0 {
		if err := r.ledger.RecordCheckRedrafts(ctx, r.project, r.stream, held); err != nil {
			slog.WarnContext(ctx, "recording the redrafts that failed again failed",
				"project", r.project, "stream", r.stream, "error", err)
		}
	}
	r.failedAgain += len(held)
	return len(held)
}

// draftedAgain records, for the decision that made it fail, that each redraft in
// drafted was written.
func (r *checkRedrafts) draftedAgain(ctx context.Context, work DraftWorkStore, drafted []*model.Block) {
	if work == nil {
		return
	}
	var ids []string
	for _, b := range drafted {
		if b != nil {
			if _, ok := r.failing[b.ID]; ok {
				ids = append(ids, b.ID)
			}
		}
	}
	if err := work.RecordDraftedAgain(ctx, r.project, r.stream, string(r.checks.TargetLocale), ids); err != nil {
		slog.WarnContext(ctx, "recording the translations drafted again for a decision failed",
			"project", r.project, "stream", r.stream, "error", err)
	}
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

// CheckRedraftVariant is the variant a check redraft in the locale is
// recorded under.
func CheckRedraftVariant(locale model.LocaleID) string {
	return variantText(model.Variant(locale))
}
