package jobs

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
)

// The corpus follows decisions (backlog 017, decision 2026-08-03): the content
// memory has ONE door in — wording a human (or their agent) approved. Transport
// and machine output stopped writing to it; this file is the door. An approval
// promotes its (source, target) pair, a rejection evicts it, and both are
// idempotent — the entry ID is content-derived, so re-promoting the same
// wording upserts the same row and re-evicting a gone row is a no-op.
//
// Shared by the two places a decision enters a server: the sync-push ingest
// (worker) and the editor's review endpoint (server). One implementation, so
// the two entry points cannot disagree about what an approval admits.

// PromotionMemory is the content memory as decision promotion writes it. The
// promotion is one writer among several (a person's edit, an import, a merge),
// so it changes nothing it did not put there: it creates an entry only when
// the memory holds none for the pair, adds its origin to an entry that holds
// the pair, and on a rejection removes its own origin, which removes the entry
// only when no other origin is left.
type PromotionMemory interface {
	GetEntry(ctx context.Context, id string) (memory.Entry, bool, error)
	AddIfAbsent(ctx context.Context, entry memory.Entry) (bool, error)
	AddOrigin(ctx context.Context, id string, origin memory.Origin, properties map[string]string) (bool, error)
	RemoveOrigin(ctx context.Context, id string, origin memory.Origin) (bool, error)
	// RecordDecision appends a verdict to the pair's review history, which
	// stays when a rejection evicts the entry.
	RecordDecision(ctx context.Context, id string, d memory.Decision) (bool, error)
	// Decisions is the review history kept under an entry's ID.
	Decisions(ctx context.Context, id string) ([]memory.Decision, error)
}

// promotionOrigin is the origin source an approval records on the entry that
// holds the pair it approved; the origin's key is the decision's unit.
const promotionOrigin = "approval"

// PromoteDecisionsToMemory applies the decisions' verdicts to the workspace
// content memory: approved pairs are promoted, rejected pairs are
// evicted. A decision is applied only when its unit resolves to a stored block
// whose current translation the decision still blesses (Revision) — a stale
// decision moves no wording, in either direction. An approval also needs the
// block's current source as its basis. Returns how many entries
// were promoted and evicted.
//
// An approval of a pair the memory already holds adds its origin and leaves
// the text alone. An entry under the pair's id whose text a person has since
// changed is that person's, and the approval leaves it as it is. A rejection
// removes the project's own approval; an entry another origin still holds,
// another project's approval or a person's edit among them, stays.
func PromoteDecisionsToMemory(
	ctx context.Context,
	cs store.ContentStore,
	tm PromotionMemory,
	projectID, stream string,
	sourceLocale model.LocaleID,
	decisions []venue.UnitDecision,
	opts ...PromoteOption,
) (promoted, evicted int) {
	var cfg promoteConfig
	for _, o := range opts {
		o(&cfg)
	}
	if tm == nil || cs == nil || sourceLocale.IsEmpty() || len(decisions) == 0 {
		return 0, 0
	}

	// One block load per item, not per decision.
	byItem := map[string][]venue.UnitDecision{}
	for _, d := range decisions {
		if d.ItemName == "" || d.Unit == "" || d.Variant == "" {
			continue
		}
		switch d.ReviewState {
		case "approved", "rejected":
		default:
			continue // parking, assignment, un-review: not a corpus verdict
		}
		byItem[d.ItemName] = append(byItem[d.ItemName], d)
	}

	now := time.Now()
	for itemName, ds := range byItem {
		rows, err := cs.GetBlocks(ctx, store.BlockQuery{
			ProjectID: projectID, Stream: stream, ItemName: itemName,
		})
		if err != nil {
			slog.WarnContext(ctx, "memory promotion: item load failed",
				"project", projectID, "item", itemName, "error", err)
			continue
		}
		// Where this item's content sits, rendered as the translate step asks
		// from (GoverningContext.Place), so the step that drafts the block's
		// next version reads this answer from the same place. An answer whose
		// place cannot be read is not promoted: at the project's default point
		// it would steer content that sits elsewhere.
		col, err := TranslateBinding{
			Store: cs, ProjectID: projectID, Stream: stream, ItemName: itemName,
		}.Collection(ctx)
		if err != nil {
			slog.WarnContext(ctx, "memory promotion: the item's place was not read, so its answers are not promoted",
				"project", projectID, "item", itemName, "error", err)
			continue
		}
		point := CollectionPoint(col)
		bySource := map[string]*venue.StoredBlock{}
		for _, sb := range rows {
			if sb.SourceID != "" {
				bySource[sb.SourceID] = sb
			}
		}

		for _, d := range ds {
			sb := bySource[d.Unit]
			if sb == nil || sb.Block == nil || !sb.Block.Translatable {
				continue
			}
			var variant model.EditionKey
			if err := variant.UnmarshalText([]byte(d.Variant)); err != nil || variant.Locale == "" {
				continue
			}
			// The decision judges the edition it names and no other: a
			// verdict on one edition of a language says nothing about
			// another.
			if variant == sb.Block.Authoritative(model.AuthorityPolicy{}) {
				continue
			}
			edition, held := sb.Block.Edition(variant)
			targetRuns := edition.Runs
			if !held || len(targetRuns) == 0 {
				continue
			}
			targetText := model.RunsText(targetRuns)
			if strings.TrimSpace(targetText) == "" {
				continue
			}
			// The decision blesses (or condemns) a SPECIFIC translation. If the
			// stored target has moved on, the verdict is about text that is no
			// longer there — promoting would admit unapproved wording, evicting
			// would remove wording nobody rejected.
			if d.Revision != store.VariantRevision(d.Variant, targetRuns) {
				continue
			}
			// An approval is about the source it was given for. One given
			// for an earlier source, or naming none, admits nothing: the
			// translation may no longer say what the source says.
			if d.ReviewState == venue.ReviewStateApproved && !approvesCurrentSource(sb, sourceLocale, d.Basis) {
				continue
			}
			// A memory pair runs from the edition every translation is made
			// from to the translation.
			src, _ := sb.Block.Edition(sb.Block.Authoritative(model.AuthorityPolicy{}))
			sourceRuns := src.Runs
			if len(sourceRuns) == 0 || model.RunsText(sourceRuns) == "" {
				continue
			}

			entryID, err := promotedEntryID(ctx, tm, sourceLocale, variant.Locale, sourceRuns, targetRuns)
			if err != nil {
				slog.WarnContext(ctx, "memory promotion: entry read failed",
					"project", projectID, "unit", d.Unit, "error", err)
				continue
			}
			if cfg.recordsHistory(d) {
				recordDecision(ctx, tm, entryID, memory.PairHash(sourceLocale, variant.Locale, sourceRuns, targetRuns),
					projectID, itemName, variant.Locale, d, now)
			}
			if d.ReviewState == "rejected" {
				// The approval may sit under either ID of the pair, or, given
				// before linkedEntryID was used, on the entry of another text
				// with the same words.
				removed := false
				for _, id := range slices.Compact([]string{
					memoryEntryID(sourceLocale, variant.Locale, sourceRuns, targetRuns),
					linkedEntryID(sourceLocale, variant.Locale, sourceRuns, targetRuns),
				}) {
					gone, err := withdrawApproval(ctx, tm, id, projectID, d.Unit, variant)
					if err != nil {
						slog.WarnContext(ctx, "memory eviction failed",
							"project", projectID, "unit", d.Unit, "error", err)
					}
					removed = removed || gone
				}
				if removed {
					evicted++
				}
				continue
			}
			entry := memory.Entry{
				ID: entryID,
				Variants: map[model.LocaleID][]model.Run{
					sourceLocale:   model.CloneRuns(sourceRuns),
					variant.Locale: model.CloneRuns(targetRuns),
				},
				HintSrcLang: sourceLocale,
				ProjectID:   projectID,
				// The block's chain, so the answer approved now is the prior
				// version its next source edit is translated against. The key
				// is the one the translate step reads with (Block.ChainKey),
				// as kapi's absorber writes it; on the server a stored block's
				// key is its source id, which is the decision's unit.
				Unit:  sb.Block.ChainKey(),
				Point: point,
				Origins: []memory.Origin{{
					Source: promotionOrigin,
					Key:    approvalOriginKeys(d.Unit, variant)[0],
					// When the venue recorded the verdict: the time a
					// decider claims never reaches the memory.
					Reference: verdictTime(d, now).Format(time.RFC3339Nano),
					AddedAt:   now,
					AddedBy:   d.DecidedBy,
					// The context the approval was made under, so the corpus
					// carries for a promoted answer what the local absorber
					// carries for an absorbed one.
					ContextFingerprint: d.GoverningFingerprint,
					// How the approved target was made and the file its block
					// sat in, so both outlive the block.
					TargetKind: sb.Block.TargetOriginKind(variant.Locale),
					ItemPath:   itemName,
					// The entry is one per pair, so projects that approve the
					// same pair share it, and so do two texts of one project.
					// The origin says whose approval this is, of which text and
					// where the project holds it.
					Locale:    variant.Locale,
					ProjectID: projectID,
					Point:     point,
					Unit:      sb.Block.ChainKey(),
				}},
				CreatedAt: now,
				UpdatedAt: now,
			}
			ok, err := promote(ctx, tm, entry)
			if err != nil {
				slog.WarnContext(ctx, "memory promotion failed",
					"project", projectID, "unit", d.Unit, "error", err)
				continue
			}
			if ok {
				promoted++
			}
		}
	}
	return promoted, evicted
}

// promotedEntryID is the ID the memory holds or will hold a pair under. Two
// texts with the same words and other links are two pairs (linkedEntryID). An
// entry written before that keeps the ID of its words, and stands for the pair
// whose links it holds. So does the history of one a rejection evicted.
func promotedEntryID(ctx context.Context, tm PromotionMemory, source, target model.LocaleID, sourceRuns, targetRuns []model.Run) (string, error) {
	words, linked := memoryEntryID(source, target, sourceRuns, targetRuns), linkedEntryID(source, target, sourceRuns, targetRuns)
	if words == linked {
		return words, nil
	}
	entry, held, err := tm.GetEntry(ctx, words)
	if err != nil {
		return "", err
	}
	if held {
		if edit.CodesKey(entry.Variant(source)) == edit.CodesKey(sourceRuns) && edit.CodesKey(entry.Variant(target)) == edit.CodesKey(targetRuns) {
			return words, nil
		}
		return linked, nil
	}
	history, err := tm.Decisions(ctx, words)
	if err != nil {
		return "", err
	}
	pair := memory.PairHash(source, target, sourceRuns, targetRuns)
	if slices.ContainsFunc(history, func(d memory.Decision) bool { return d.PairHash == pair }) {
		return words, nil
	}
	return linked, nil
}

// approvesCurrentSource reports whether an approval's basis is the source the
// stored block holds now, under any key a reader takes it under.
func approvesCurrentSource(sb *venue.StoredBlock, sourceLocale model.LocaleID, basis string) bool {
	if basis == "" {
		return false
	}
	if basis == sb.SourceRevision {
		return true
	}
	return venue.Basis(sb.Block, sourceLocale, basis) == venue.SourceRevision(sb.Block, sourceLocale)
}

// approvalOriginKeys are the keys of the approval origin a decision on unit's
// edition records, the one a promotion writes first. Two editions of one
// language with the same wording share a memory entry, and each holds its own
// origin on it, so rejecting one edition leaves the other's approval in
// place. An origin keyed by the unit alone was written for the language's own
// edition, and a rejection of that edition removes it too.
func approvalOriginKeys(unit string, edition model.EditionKey) []string {
	keys := []string{partjoin.Join('|', '\\', unit, variantText(edition))}
	if isLanguageEdition(edition) {
		keys = append(keys, unit)
	}
	return keys
}

// withdrawApproval removes the approvals project gave unit's edition from the
// entry id holds, and reports whether the entry went with them. The approval of
// another project, or on another text, is its own and keeps the entry.
//
// Before origins named their project, the entry held one for a unit, whoever
// gave it. So one that names none stands for every project that approved the pair
// under that unit, and goes when no other project still does.
func withdrawApproval(ctx context.Context, tm PromotionMemory, id, project, unit string, edition model.EditionKey) (bool, error) {
	entry, held, err := tm.GetEntry(ctx, id)
	if err != nil || !held {
		return false, err
	}
	keys := approvalOriginKeys(unit, edition)
	removed := false
	for _, o := range entry.Origins {
		if o.Source != promotionOrigin || !slices.Contains(keys, o.Key) {
			continue
		}
		if o.ProjectID != project && (o.ProjectID != "" || entry.ApprovedElsewhere(project, unit, edition.Locale)) {
			continue
		}
		gone, err := tm.RemoveOrigin(ctx, id, o)
		if err != nil {
			return removed, err
		}
		removed = removed || gone
	}
	return removed, nil
}

// PromoteOption adjusts PromoteDecisionsToMemory.
type PromoteOption func(*promoteConfig)

type promoteConfig struct {
	history func(venue.UnitDecision) bool
}

// recordsHistory reports whether d goes into the review history of the pair
// it judged. Every decision does unless RecordHistoryFor says otherwise.
func (c promoteConfig) recordsHistory(d venue.UnitDecision) bool {
	return c.history == nil || c.history(d)
}

// RecordHistoryFor records in the review history only the decisions keep
// reports. A push passes the verdicts it gave: one it re-sent is the ledger's
// record of an earlier decision, already in the history when it was given.
// The verdicts still promote and evict.
func RecordHistoryFor(keep func(venue.UnitDecision) bool) PromoteOption {
	return func(c *promoteConfig) { c.history = keep }
}

// verdictTime is when the venue recorded d's verdict (VerdictAt), or now for
// a record it holds no time for. A decider's own claim of the time
// (DecidedAt) is never stored in the memory.
func verdictTime(d venue.UnitDecision, now time.Time) time.Time {
	if at, err := time.Parse(time.RFC3339Nano, d.VerdictAt); err == nil && d.VerdictAt != "" {
		return at.UTC()
	}
	return now.UTC()
}

// recordDecision appends d to the review history of the pair entryID names.
// The history is the record of the verdict, so a failure to write it is
// logged and does not hold back the promotion or the eviction.
func recordDecision(ctx context.Context, tm PromotionMemory, entryID, pairHash, projectID, itemName string, locale model.LocaleID, d venue.UnitDecision, now time.Time) {
	at := verdictTime(d, now)
	action := memory.DecisionApproved
	if d.ReviewState == venue.ReviewStateRejected {
		action = memory.DecisionRejected
	}
	if _, err := tm.RecordDecision(ctx, entryID, memory.Decision{
		Locale:    locale,
		Action:    action,
		DecidedBy: d.DecidedBy,
		DecidedAt: at,
		Note:      d.Note,
		Reasons:   d.Reasons,
		Unit:      d.Unit,
		ItemPath:  itemName,
		ProjectID: projectID,
		PairHash:  pairHash,
		// Who submitted the verdict, as the request authenticated them;
		// DecidedBy is what the decision says.
		RecordedBy: memory.RecorderFrom(ctx),
	}); err != nil {
		slog.WarnContext(ctx, "memory decision history write failed",
			"project", projectID, "unit", d.Unit, "error", err)
	}
}

// promote stores entry, or adds its origin to the entry the memory already
// holds under its id when that entry still holds the same pair. It reports
// whether the memory now records the approval.
func promote(ctx context.Context, tm PromotionMemory, entry memory.Entry) (bool, error) {
	created, err := tm.AddIfAbsent(ctx, entry)
	if err != nil || created {
		return created, err
	}
	existing, ok, err := tm.GetEntry(ctx, entry.ID)
	if err != nil || !ok {
		return false, err
	}
	for loc, runs := range entry.Variants {
		if existing.VariantText(loc) != model.RunsText(runs) {
			// A person changed the text after the pair was promoted; the
			// entry is theirs now.
			return false, nil
		}
	}
	return tm.AddOrigin(ctx, entry.ID, entry.Origins[0], nil)
}
