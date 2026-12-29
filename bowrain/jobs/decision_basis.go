package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// Target bases.
//
// A translation records the source revision it was made from on its edition
// (model.Edition.Derived), and a decision records the revision it blessed
// (unit_decisions.basis). Either is stale when it names another revision than
// the block holds (store.BasisStale). A target with neither record is left
// alone, and a draft never replaces a decision's basis.
//
// The row also carries the revision the latest draft was made against
// (store.DraftBasis), so a stale decided unit is drafted once per source
// change and then waits on a reviewer. A rejection clears that mark
// (server.reviewLedger.clearDraftBasis), which buys exactly one more draft.

// decisionUnitKey is the ledger's own key, rendered for an in-memory index: the
// item whose identity namespace the unit lives in, the unit, and the variant in
// its text form.
type decisionUnitKey struct {
	item    string
	unit    string
	variant string
}

// ledgerRecord is one unit's ledger row as the producers read it: the wire
// record, and the platform's own mark of the source it last drafted the unit
// against. The mark is empty for a unit the platform has never drafted.
type ledgerRecord struct {
	venue.UnitDecision
	draftBasis string
	// rejections counts the drafts of one source the unit has had turned
	// down. At the stop the unit is a person's to write.
	rejections store.RejectionTally
}

// decisionLedger indexes stream decisions by unit and variant. A nil ledger
// indicates unavailable decision data: a target is then graded by the
// derivation its edition records alone.
type decisionLedger map[decisionUnitKey]ledgerRecord

// loadItemLedger reads the decisions a translation job needs: those of the
// items its blocks belong to, in the job's language. A job never reads the
// stream's whole ledger, because a worker runs many jobs at once and the ledger
// of a large project takes tens of megabytes for each of them.
//
// A store without the ledger capability, or a read that fails, yields a nil
// ledger rather than an error: the basis makes a producer bolder (it re-drafts
// what it can prove is stale), so losing it costs freshness, never correctness.
func loadItemLedger(ctx context.Context, cs store.ContentStore, projectID, stream string, blocks []*venue.StoredBlock, locale model.LocaleID) decisionLedger {
	ds, ok := cs.(store.DecisionStore)
	if !ok {
		return nil
	}
	index := decisionLedger{}
	read := map[string]bool{}
	for _, sb := range blocks {
		if sb == nil || sb.ItemName == "" || read[sb.ItemName] {
			continue
		}
		read[sb.ItemName] = true
		rows, err := ds.ListItemLedger(ctx, projectID, stream, sb.ItemName, locale)
		if err != nil {
			slog.WarnContext(ctx, "read the item's decisions; this job treats every target as one it has no record of",
				"project", projectID, "stream", stream, "item", sb.ItemName, "error", err)
			return nil
		}
		for _, r := range rows {
			index[decisionUnitKey{item: r.ItemName, unit: r.Unit, variant: r.Variant}] = ledgerRecord{
				UnitDecision: r.UnitDecision, draftBasis: r.DraftBasis, rejections: r.Rejections,
			}
		}
	}
	if len(index) == 0 {
		return nil
	}
	return index
}

// readDecisionLedger reads every recorded decision of the stream into the same
// index. The estimate reads it once for all of the project's languages. It
// treats a missing capability and a failed read as loadItemLedger does: with an
// error, it returns what a pass goes on with.
func readDecisionLedger(ctx context.Context, cs store.ContentStore, projectID, stream string) (decisionLedger, error) {
	ds, ok := cs.(store.DecisionStore)
	if !ok {
		return nil, nil
	}
	records, err := ds.ListUnitDecisions(ctx, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("read the decision ledger, so every target counts as one with no record: %w", err)
	}
	if len(records) == 0 {
		return nil, nil
	}
	index := make(decisionLedger, len(records))
	for _, d := range records {
		index[decisionUnitKey{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = ledgerRecord{UnitDecision: d}
	}
	// The draft marks sit on the same rows. A read that fails leaves every
	// record unmarked, which reads as "no draft yet": the pass re-drafts what
	// it might already have drafted, and pays for it, rather than skipping
	// work it cannot prove was done.
	drafts, err := ds.ListDraftBases(ctx, projectID, stream)
	if err != nil {
		return index, fmt.Errorf("read the draft bases, so every stale translation counts as one not drafted: %w", err)
	}
	for _, d := range drafts {
		key := decisionUnitKey{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		rec, ok := index[key]
		if !ok {
			continue
		}
		rec.draftBasis = d.Basis
		index[key] = rec
	}
	// The tallies sit on the same rows too. A store without them, or a read
	// that fails, leaves every unit below the stop: the pass drafts a unit it
	// might have left for a person, which costs a draft and loses no work.
	rl, ok := cs.(store.RejectionLedger)
	if !ok {
		return index, nil
	}
	tallies, err := rl.ListRejectionTallies(ctx, projectID, stream)
	if err != nil {
		return index, fmt.Errorf("read the rejection tallies, so every rejected unit counts as one to draft: %w", err)
	}
	for _, t := range tallies {
		key := decisionUnitKey{item: t.ItemName, unit: t.Unit, variant: t.Variant}
		if rec, ok := index[key]; ok {
			rec.rejections = t
			index[key] = rec
		}
	}
	return index, nil
}

// record returns the ledger's record for a block's variant.
func (l decisionLedger) record(sb *venue.StoredBlock, key model.EditionKey) (ledgerRecord, bool) {
	if len(l) == 0 || sb == nil || sb.SourceID == "" || sb.ItemName == "" {
		return ledgerRecord{}, false
	}
	d, ok := l[decisionUnitKey{item: sb.ItemName, unit: sb.SourceID, variant: variantText(key)}]
	return d, ok
}

// needsDraft reports whether a locale still has work on this block. A unit is
// owed a draft when it carries no target for the locale, when its target's
// recorded basis names another source revision than the block holds, or when
// a reviewer turned the translation down. A unit already drafted against the
// current source waits on a person, whatever the row's verdict says. So does a
// translation that a person or an agent wrote (store.WrittenByHand): when only
// its source has changed, no draft replaces their words.
//
// The verdict is read beside the basis because a rejection of a translation of
// the current source moves neither revision (#2564).
//
// The recycle pass partitions on this predicate and the estimate prices from
// it. The server's derive counts the same units from the ledger's grouped
// tally (store.DecisionBasisTally.Owed plus RejectedOwed), so a locale is
// pending exactly when a job for it would produce.
func (l decisionLedger) needsDraft(sb *venue.StoredBlock, locale model.LocaleID) bool {
	if sb == nil || sb.Block == nil {
		return false
	}
	if !hasLocaleTarget(sb.Block, locale) {
		return true
	}
	current := sb.SourceRevision
	auth := sb.Block.Authoritative(model.AuthorityPolicy{})
	for key, t := range sb.Block.EachEdition {
		if key.Locale != locale || key == auth {
			continue
		}
		if !model.RunsHaveContent(t.Runs) {
			continue
		}
		d, ok := l.record(sb, key)
		if !ok {
			// No decision: the basis is the one the write that left the
			// translation recorded on it. A target with none is one nothing
			// says the source of, and re-drafting it on a silence would
			// discard somebody's work on a guess.
			if b, ok := derivedBasis(t, auth); ok && store.BasisStale(b, current) && !store.WrittenByHand(t) {
				return true
			}
			continue
		}
		if store.BasisCurrent(d.draftBasis, current) {
			// Already drafted against the source the block holds now. Whatever
			// the row carries, the unit is a reviewer's to move; another pass
			// would change nothing but the bill. A rejection clears this mark,
			// which is what buys the rejected unit exactly one more draft.
			continue
		}
		if d.rejections.Holds(current) {
			// tool.MaxRejections drafts of this source turned down: the
			// loop drafts it no more, and a person writes its translation.
			continue
		}
		if d.ReviewState == venue.ReviewStateRejected {
			return true
		}
		if !store.BasisStale(d.Basis, current) {
			// A basis naming the source the block still holds, or none (a
			// translation written outside kapi). Unknown is not stale, and
			// reading it as stale would re-draft a translation on a silence.
			continue
		}
		if store.WrittenByHand(t) {
			continue
		}
		return true
	}
	return false
}

// outdated reports whether a person's or an agent's translation of the block in
// the locale waits for a review because its source has changed: needsDraft leaves
// it to the reviewer.
func (l decisionLedger) outdated(sb *venue.StoredBlock, locale model.LocaleID) bool {
	auth := sb.Block.Authoritative(model.AuthorityPolicy{})
	for key, t := range sb.Block.EachEdition {
		if key.Locale != locale || key == auth || !store.WrittenByHand(t) {
			continue
		}
		basis, _ := derivedBasis(t, auth)
		if d, ok := l.record(sb, key); ok {
			basis = d.Basis
		}
		if store.BasisStale(basis, sb.SourceRevision) {
			return true
		}
	}
	return false
}

// variantText renders an EditionKey the way the ledger stores it ("fr",
// "fr;tone=…").
func variantText(k model.EditionKey) string {
	b, err := k.MarshalText()
	if err != nil {
		return string(k.Locale)
	}
	return string(b)
}

// derivedBasis returns the revision of the source a translation records it
// was made from, when its derivation names the edition the block is written
// in (auth) or the bare language of one.
//
// A block read back from the store names no source language, so its auth is
// the zero key, while the change service stamps the language it knew
// (core/change). For such a block any bare language is the source, as the
// SQL tally reads it (pgDerivedStale), so the derive and the job agree on
// which targets are owed (#4399).
func derivedBasis(t model.Edition, auth model.EditionKey) (string, bool) {
	d := t.Derived
	if d == nil || d.Rev == "" {
		return "", false
	}
	if d.From == auth || d.From.IsZero() {
		return d.Rev, true
	}
	if d.From.Tone != "" || d.From.Channel != "" {
		return "", false
	}
	if auth.Locale != "" && d.From.Locale != auth.Locale {
		return "", false
	}
	return d.Rev, true
}

// recordDraftMarks stamps, for every unit the ledger holds a row for and
// this pass wrote a target of, the source the draft was made against
// (store.DraftBasis). The basis of the draft itself needs no record here: the
// stream home stamped it on the edition the change set wrote. The mark is
// what keeps the next pass from drafting a stale decided unit again while
// the decision waits on a reviewer. A unit with no row gets none: a row
// carrying only a mark would read as a decision with an unknown basis.
//
// Best-effort. A failure here costs the next pass its view of this one's output,
// never this pass's output, so it is logged and the run continues.
func recordDraftMarks(
	ctx context.Context,
	cs store.ContentStore,
	projectID, stream string,
	ledger decisionLedger,
	byBlockID map[string]*venue.StoredBlock,
	blocks []*model.Block,
	locale model.LocaleID,
) {
	ds, ok := cs.(store.DecisionStore)
	if !ok || len(blocks) == 0 || len(ledger) == 0 {
		return
	}
	variant := variantText(model.Variant(locale))

	var drafts []store.DraftBasis
	for _, b := range blocks {
		if b == nil {
			continue
		}
		sb := byBlockID[b.ID]
		if sb == nil || sb.SourceID == "" || sb.ItemName == "" {
			continue
		}
		if strings.TrimSpace(model.RunsText(localeTargetRuns(b, locale))) == "" {
			continue // nothing was produced
		}
		key := decisionUnitKey{item: sb.ItemName, unit: sb.SourceID, variant: variant}
		prev, had := ledger[key]
		basis := sb.SourceRevision
		if !had || prev.draftBasis == basis {
			continue
		}
		drafts = append(drafts, store.DraftBasis{
			ItemName: sb.ItemName, Unit: sb.SourceID, Variant: variant, Basis: basis,
		})
		// The chunks that follow in this job read the ledger they were
		// handed, so it has to say what the store now says.
		prev.draftBasis = basis
		ledger[key] = prev
	}
	if len(drafts) > 0 {
		if err := ds.RecordDraftBases(ctx, projectID, stream, drafts); err != nil {
			slog.WarnContext(ctx, "record the source this pass drafted against; the next pass may draft the same translations again",
				"project", projectID, "stream", stream, "locale", string(locale), "records", len(drafts), "error", err)
		}
	}
}
