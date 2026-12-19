package jobs

import (
	"context"
	"fmt"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A push states verdicts the producer recorded against the venue's record as
// the producer last read it. The venue records verdicts of its own in the
// meantime: a reviewer rejects a translation in the editor, or another
// checkout pushes. A pushed record names the venue's verdict time it last read
// (venue.UnitDecision.VerdictAt), and the venue takes a changed verdict only
// while its own is still that one. Otherwise the venue keeps its verdict,
// refuses the pushed one as RefusedNewerVerdict and sends its record back on
// the refusal, so the producer can take it.
//
// A record that names no time comes from a producer older than the field. It
// is refused only where it takes the rejection the venue holds off the same
// wording: an approval, or the basis such a producer keeps after the venue
// refused its approval. A block states a status and no time, and its approval
// is judged the same way, unless the push carries the unit's record with the
// time the venue holds.

// keepNewerVerdicts takes out each pushed record that would replace a verdict
// the venue recorded after the producer read it, and lowers each pushed
// approval of a wording the venue holds a rejection of that no current record
// in the push answers for. held is the ledger the push judges by, or nil when
// the push carries no records. It returns the records that stand.
func (g *pushGovernor) keepNewerVerdicts(ctx context.Context, tx platstore.PushApplier, projectID, stream string,
	staged []stagedGroup, decisions, held []venue.UnitDecision,
) ([]venue.UnitDecision, error) {
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}

	current := map[unitVariantRef]bool{} // records whose time is the venue's
	out := make([]venue.UnitDecision, 0, len(decisions))
	for _, d := range decisions {
		ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		prior, inLedger := ledger[ref]
		if inLedger && d.VerdictAt != "" && sameVerdictTime(d.VerdictAt, prior.VerdictAt) {
			current[ref] = true
		}
		if !inLedger || !platstore.VerdictChanged(prior, d) || !staleVerdict(prior, d) {
			out = append(out, d)
			continue
		}
		kind := venue.VerdictDemotion
		if d.CarriesVerdict() {
			kind = venue.VerdictApproval
		}
		g.refuseStale(ref, refusalLocale(decisionLocale(d), d.Variant), kind, prior)
	}

	if !approvesAnyTarget(staged) {
		return out, nil
	}
	rejected := held
	if held == nil {
		var err error
		if rejected, err = tx.RejectedDecisions(ctx, projectID, stream); err != nil {
			return nil, fmt.Errorf("read the rejections the venue holds: %w", err)
		}
	}
	rejections := map[unitVariantRef]venue.UnitDecision{}
	for _, d := range rejected {
		if d.ReviewState == venue.ReviewStateRejected {
			rejections[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
		}
	}
	if len(rejections) == 0 {
		return out, nil
	}
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			unit := convergence.BlockKey(b)
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key == auth || model.TargetStatus(target.Status).Rank() <= model.TargetStatusTranslated.Rank() {
					continue
				}
				ref := unitVariantRef{item: group.ItemName, unit: unit, variant: variantText(key)}
				rejection, ok := rejections[ref]
				if !ok || current[ref] {
					continue
				}
				claim := venue.UnitDecision{
					Status:   string(target.Status),
					Revision: model.RunsRevision(key, target.Runs),
					Basis:    venue.SourceRevision(b, g.source),
				}
				if !platstore.SameWording(rejection, claim) {
					continue // a new translation, which the rejection does not judge
				}
				g.refuseStale(ref, string(key.Locale), venue.VerdictApproval, rejection)
				target.Status = model.Status(refusedRung(target.Runs, ""))
				b.SetEdition(key, target)
			}
		}
	}
	return out, nil
}

// staleVerdict reports whether a pushed record's verdict is older than the one
// the venue holds for its unit, prior.
func staleVerdict(prior, d venue.UnitDecision) bool {
	if d.VerdictAt != "" {
		return !sameVerdictTime(d.VerdictAt, prior.VerdictAt)
	}
	return d.ReviewState != venue.ReviewStateRejected && prior.ReviewState == venue.ReviewStateRejected &&
		platstore.SameWording(prior, d)
}

// sameVerdictTime reports whether two verdict times name one instant. The
// venue writes every time in one form (store.FormatVerdictAt), and a producer
// sends back what it read; a producer that rewrote the time, in another zone or
// with fewer digits, still names the same instant. An empty time names none.
func sameVerdictTime(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	if errA != nil || errB != nil {
		return a == b
	}
	return ta.Equal(tb)
}

// approvesAnyTarget reports whether a pushed block states a translation at a
// rung above translated.
func approvesAnyTarget(staged []stagedGroup) bool {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			auth := b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				if key != auth && model.TargetStatus(target.Status).Rank() > model.TargetStatusTranslated.Rank() {
					return true
				}
			}
		}
	}
	return false
}

// refuseStale counts one verdict refused for a newer one, once for its unit
// whether the push stated it on the block, in the record or in both, and names
// the unit with the record the venue kept.
func (g *pushGovernor) refuseStale(ref unitVariantRef, locale, kind string, kept venue.UnitDecision) {
	if g.staleRefused[ref] {
		return
	}
	g.staleRefused[ref] = true
	g.counts[refusalRef{locale: locale, kind: kind, reason: venue.RefusedNewerVerdict}]++
	if idx := g.noteUnit(ref.item, ref.unit, ref.variant, venue.RefusedNewerVerdict); idx >= 0 {
		g.units[idx].Held = &kept
	}
}
