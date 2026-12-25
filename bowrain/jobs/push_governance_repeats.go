package jobs

import (
	"cmp"
	"slices"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A checkout files each decision under the text it belongs to. Where a document
// has equal texts and the checkout does not know the document they were decided
// in, as a fresh clone does not, it can file one under a text nobody decided.
// The venue knows which units hold a decision, and a decision that comes back
// for another unit is no new one: it carries the time it was made. So the venue
// takes it on as many units as had it, and never in place of another verdict.

// refuseRepeats takes out each pushed approval that would leave a decision the
// venue holds standing on more texts than before, and each pushed copy of such a
// decision that would replace another verdict on the same wording. It counts
// and names each one (venue.RefusedRepeatedVerdict), and settles the block the
// push states it on. A copy on a text that has the same verdict from a decision
// of its own says nothing new: the venue's record stands in its place. A copied
// rejection on a text without a verdict stands, and is counted: that text waits
// for a person, or is drafted again. declared is the document the push leaves
// the venue with, and held the ledger the push judges by. It returns the
// records that stand.
func (g *pushGovernor) refuseRepeats(staged []stagedGroup, declared venue.Tree, decisions, held []venue.UnitDecision) []venue.UnitDecision {
	if g.viaToken || len(held) == 0 {
		return decisions // a token's verdicts are all refused, each as a token's
	}
	ledger := make(map[unitVariantRef]venue.UnitDecision, len(held))
	holders := map[venue.MadeDecision][]venue.UnitDecision{}
	for _, d := range held {
		ledger[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
		if made, decides := d.Made(); decides {
			holders[made] = append(holders[made], d)
		}
	}
	after := g.unitsAfter(declared)

	refused, own := map[int]bool{}, map[int]venue.UnitDecision{}
	refuse := func(i int) {
		refused[i] = true
		var kept *venue.UnitDecision
		if prior := ledger[refOf(decisions[i])]; isVerdict(prior) {
			kept = &prior
		}
		g.refuseRepeat(decisions[i], kept)
	}
	copies, variants := map[venue.MadeDecision][]int{}, map[string]bool{}
	for i, d := range decisions {
		made, _ := d.Made()
		if len(holders[made]) == 0 {
			continue
		}
		prior := ledger[refOf(d)]
		was, decided := prior.Made()
		switch {
		case was == made:
			// The venue holds it on this unit.
		case !decided || !mayJudgeSame(prior, d):
			copies[made] = append(copies[made], i)
			variants[d.Variant] = true
		case was.Verdict() == made.Verdict():
			prior.VerdictAt = d.VerdictAt // as the producer read it
			own[i] = prior
		default:
			refuse(i)
		}
	}
	against := g.verdictsGone(ledger, after, variants)
	for made, at := range copies {
		stood, stands, gone := 0, 0, 0
		for _, d := range holders[made] {
			if g.standsNow(d) {
				stood++
			}
			if _, live := after[unitRef{item: d.ItemName, unit: d.Unit}]; !live {
				gone++
			} else if g.standsAfter(d) {
				stands++
			}
		}
		free := stood - stands
		if stood == 0 {
			free = gone // an earlier push took its texts out of the document
		}
		if against.differ(decisions[at[0]]) {
			free = 0
		}
		slices.SortStableFunc(at, func(a, b int) int {
			return cmp.Compare(after[unitRef{item: made.Item(), unit: decisions[a].Unit}], after[unitRef{item: made.Item(), unit: decisions[b].Unit}])
		})
		for _, i := range at[min(max(free, 0), len(at)):] {
			if made.Verdict() == venue.ReviewStateRejected {
				g.repeatTaken[repeatRef{item: made.Item(), variant: decisions[i].Variant}]++
				continue
			}
			refuse(i)
		}
	}
	if len(refused) == 0 && len(own) == 0 {
		return decisions
	}
	g.settleRepeats(staged)
	out := make([]venue.UnitDecision, 0, len(decisions))
	for i, d := range decisions {
		if prior, ok := own[i]; ok {
			d = prior
		}
		if !refused[i] {
			out = append(out, d)
		}
	}
	return out
}

func refOf(d venue.UnitDecision) unitVariantRef {
	return unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
}

func isVerdict(d venue.UnitDecision) bool {
	_, decides := d.Made()
	return decides
}

// mayJudgeSame reports whether two decisions on one text judge one wording, or
// may: a record that names no revision can judge any. As elsewhere in the push,
// a rejection judges the translation whatever source it names
// (withdrawsInRecord), and an approval the pair (liftsRejection).
func mayJudgeSame(held, d venue.UnitDecision) bool {
	return held.Revision == "" || d.Revision == "" || platstore.SameWording(held, d) ||
		held.Revision == d.Revision && d.ReviewState == venue.ReviewStateRejected
}

// repeatRef names a document and a variant of it.
type repeatRef struct{ item, variant string }

// repeatedReport is the report's count of repeated rejections, in a stable order.
func (g *pushGovernor) repeatedReport() []venue.RepeatedRejections {
	var out []venue.RepeatedRejections
	for ref, n := range g.repeatTaken {
		out = append(out, venue.RepeatedRejections{ItemName: ref.item, Variant: ref.variant, Count: n})
	}
	slices.SortFunc(out, func(a, b venue.RepeatedRejections) int {
		return cmp.Or(cmp.Compare(a.ItemName, b.ItemName), cmp.Compare(a.Variant, b.Variant))
	})
	return out
}

// pair is a source and its translation in one document, by revision. A field is
// empty where a record does not name it.
type pair struct{ item, variant, basis, revision string }

// goneVerdicts holds the verdicts of the texts a document lost, by pair, with
// "" for a text without one.
type goneVerdicts map[pair]map[string]bool

func (v goneVerdicts) add(p pair, verdict string) {
	if v[p] == nil {
		v[p] = map[string]bool{}
	}
	v[p][verdict] = true
}

// differ reports whether the texts gone that d may judge had different
// verdicts. Nothing says which of them a copy of d belongs to, so none counts as
// one (reconcile.Result.Unsettled).
func (v goneVerdicts) differ(d venue.UnitDecision) bool {
	made, _ := d.Made()
	for _, basis := range []string{d.Basis, ""} {
		for _, revision := range []string{d.Revision, ""} {
			for verdict := range v[pair{item: d.ItemName, variant: d.Variant, basis: basis, revision: revision}] {
				if verdict != made.Verdict() && (verdict != "" || basis == d.Basis && revision == d.Revision) {
					return true
				}
			}
		}
	}
	return false
}

// verdictsGone collects the verdicts of the texts that are in no document once
// the push has landed, in the variants given.
func (g *pushGovernor) verdictsGone(ledger map[unitVariantRef]venue.UnitDecision, after map[unitRef]int, variants map[string]bool) goneVerdicts {
	out := goneVerdicts{}
	if len(variants) == 0 {
		return out
	}
	for ref, d := range ledger {
		if _, live := after[unitRef{item: ref.item, unit: ref.unit}]; live || !variants[ref.variant] {
			continue
		}
		if made, decides := d.Made(); decides {
			out.add(pair{item: ref.item, variant: ref.variant, basis: d.Basis, revision: d.Revision}, made.Verdict())
		}
	}
	for ref, blockID := range g.unitID {
		if _, live := after[ref]; live || g.left[ref] {
			continue
		}
		for variant := range variants {
			if !isVerdict(ledger[unitVariantRef{item: ref.item, unit: ref.unit, variant: variant}]) {
				out.add(pair{item: ref.item, variant: variant, basis: g.priorSource[blockID],
					revision: g.held[targetRef{blockID: blockID, variant: variant}].revision}, "")
			}
		}
	}
	return out
}

// refuseRepeat counts one refused copy of a decision and names its unit, with
// the verdict the venue holds there, if any.
func (g *pushGovernor) refuseRepeat(d venue.UnitDecision, kept *venue.UnitDecision) {
	ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
	g.repeatRefused[ref] = kept
	kind := venue.VerdictApproval
	if !d.CarriesVerdict() {
		kind = venue.VerdictDemotion
	}
	g.counts[refusalRef{locale: refusalLocale(decisionLocale(d), d.Variant), kind: kind, reason: venue.RefusedRepeatedVerdict}]++
	if idx := g.noteUnit(d.ItemName, d.Unit, d.Variant, venue.RefusedRepeatedVerdict); idx >= 0 {
		g.units[idx].Held = kept
	}
	if g.isSourceDecision(d) {
		g.sourceVerdicts[unitRef{item: d.ItemName, unit: d.Unit}] = sourceVerdict{reason: venue.RefusedRepeatedVerdict}
	}
}

// settleRepeats takes the refused copies off the blocks the push states them
// on: each keeps the rung of the verdict the venue holds, or lands without one.
// A source approval is taken off by vetSources, which asks sourceVerdicts.
func (g *pushGovernor) settleRepeats(staged []stagedGroup) {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			unit, auth := convergence.BlockKey(b), b.Authoritative(model.AuthorityPolicy{})
			for key, target := range b.EachEdition {
				kept, refused := g.repeatRefused[unitVariantRef{item: group.ItemName, unit: unit, variant: variantText(key)}]
				if key == auth || !refused {
					continue
				}
				var rung model.TargetStatus
				if kept != nil && kept.Revision == model.RunsRevision(key, target.Runs) {
					rung = model.TargetStatus(kept.Status)
				}
				target.Status = model.Status(refusedRung(target.Runs, rung))
				b.SetEdition(key, target)
			}
		}
	}
}

// unitsAfter gives each unit the documents hold once the push has landed its
// place there. An item the push does not declare keeps its units.
func (g *pushGovernor) unitsAfter(declared venue.Tree) map[unitRef]int {
	out := map[unitRef]int{}
	for item, doc := range declared {
		for i, unit := range doc.Keys {
			out[unitRef{item: item, unit: unit}] = i
		}
	}
	for ref := range g.unitID {
		if _, says := declared[ref.item]; !says && !g.left[ref] {
			out[ref] = 0
		}
	}
	for ref := range g.pushedUnits {
		if _, says := declared[ref.item]; !says {
			out[ref] = 0
		}
	}
	return out
}

// standsNow reports whether the pairing d judges is the one its unit holds
// before the push. A decision that names no source or no translation counts as
// one on what the unit holds.
func (g *pushGovernor) standsNow(d venue.UnitDecision) bool {
	unit := unitRef{item: d.ItemName, unit: d.Unit}
	blockID := g.unitID[unit]
	return blockID != "" && !g.left[unit] && (d.Basis == "" || g.priorSource[blockID] == d.Basis) &&
		(d.Revision == "" || g.isSourceDecision(d) || g.held[targetRef{blockID: blockID, variant: d.Variant}].revision == d.Revision)
}

// standsAfter reports whether the pairing d judges is the one its unit holds
// once the push has landed, in the way of standsNow.
func (g *pushGovernor) standsAfter(d venue.UnitDecision) bool {
	blockID := g.unitID[unitRef{item: d.ItemName, unit: d.Unit}]
	if d.Basis != "" && g.currentSourceRevision(d.ItemName, d.Unit, blockID) != d.Basis {
		return false
	}
	if d.Revision == "" || g.isSourceDecision(d) {
		return true
	}
	revision, pushed := g.pushedUnitRevision[refOf(d)]
	if !pushed {
		revision = g.held[targetRef{blockID: blockID, variant: d.Variant}].revision
	}
	return revision == d.Revision
}
