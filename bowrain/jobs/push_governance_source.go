package jobs

import (
	"context"
	"errors"
	"slices"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/review"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A pushed source approval.
//
// A person approves a source on their checkout, and the push states the
// approval twice: as the status of the block's own edition, and as a decision
// record under the source language. The venue asks once per unit whether the
// pusher holds review permission for the source language and whether
// separation of duties passes, and both statements get that answer.
//
// A refused approval is not stored, and the report names no unit for it, so
// the producer keeps its record. A person's refused approval is sent for
// review as a proposal (push_governance_proposals.go).

// sourceVerdict is the venue's answer about one unit's source approval.
type sourceVerdict struct {
	allowed bool
	reason  string
}

// refusedSourceApproval is one source approval the venue did not accept: who
// pushed it, which unit it approves and the revision of the source it blessed.
// It is everything a record of the proposed approval needs.
type refusedSourceApproval struct {
	Pusher   string
	ItemName string
	Unit     string
	// BlockID is the row the venue holds for the unit, empty for a unit this
	// push stores for the first time.
	BlockID string
	// Revision is the revision of the source the approval blessed.
	Revision string
	Reason   string
	// WroteSource reports that the same push wrote the source's wording.
	WroteSource bool
}

// PushReviewReach is what the request that committed a push could review, as
// the request's own access resolution answered it: the member's permissions
// narrowed by everything that narrows a request, an API token's scopes
// included. The commit handler writes it, never the client. The worker asks
// its own authority about the member and accepts a verdict only where both
// agree.
type PushReviewReach struct {
	// Review reports whether the request held review permission at all.
	Review bool `json:"review"`
	// Languages narrows it to these languages. Empty means every language.
	Languages []string `json:"languages,omitempty"`
	// APIToken reports that an API token authenticated the request, of any
	// scope. A push it made carries no approval and no withdrawal: a token
	// does not show who approved, and a person approves with their own
	// sign-in.
	APIToken bool `json:"api_token,omitempty"`
}

// allows reports whether the request could review locale.
func (r PushReviewReach) allows(locale string) bool {
	return r.Review && (len(r.Languages) == 0 || slices.Contains(r.Languages, locale))
}

// requestBound is a review authority narrowed to what the committing request
// could review.
type requestBound struct {
	review.Authority
	reach PushReviewReach
}

// AllowsLanguage answers no for a review question the request could not have
// answered yes to, and asks the authority otherwise.
func (a requestBound) AllowsLanguage(ctx context.Context, q review.Query) (bool, error) {
	if q.Permission == platauth.PermReview && !a.reach.allows(q.Locale) {
		return false, nil
	}
	return a.Authority.AllowsLanguage(ctx, q)
}

// boundAuthority is authority narrowed to reach. A push with no recorded
// reach was committed by a server older than the record, which did not say
// what the request could review; it is judged as a request that could review
// nothing, so its approvals are refused and its content is kept.
func boundAuthority(authority review.Authority, reach *PushReviewReach) review.Authority {
	if authority == nil {
		return nil
	}
	if reach == nil {
		return requestBound{Authority: authority}
	}
	return requestBound{Authority: authority, reach: *reach}
}

// sourceUnit names the unit of a pushed block within its item.
func sourceUnit(itemName string, b *model.Block) unitRef {
	return unitRef{item: itemName, unit: convergence.BlockKey(b)}
}

// claimsSourceApproval reports whether b arrives with an approved source.
func claimsSourceApproval(b *model.Block) bool {
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	return model.SourceStatus(src.Status) == model.SourceStatusEstablished
}

// holdsSourceApproval reports whether the venue already holds the approval b
// carries: its row is established for the same source. Such a block claims
// nothing new, and there is nothing to judge.
func (g *pushGovernor) holdsSourceApproval(blockID string, b *model.Block) bool {
	return blockID != "" &&
		g.priorSourceStatus[blockID] == model.SourceStatusEstablished &&
		g.priorSource[blockID] == venue.SourceRevision(b, g.source)
}

// indexPushedSources records the units whose source wording this push writes:
// a unit the venue does not hold, or one whose source arrives changed. The
// pusher is the author of that wording.
func (g *pushGovernor) indexPushedSources(staged []stagedGroup) {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil {
				continue
			}
			blockID := g.rowFor(group.ItemName, b)
			revision := venue.SourceRevision(b, g.source)
			g.pushedSource[unitRef{item: group.ItemName, unit: convergence.BlockKey(b)}] = revision
			if blockID == "" || g.priorSource[blockID] != revision {
				g.writesSource[sourceUnit(group.ItemName, b)] = true
			}
		}
	}
}

// approvesAnySource reports whether any pushed block carries a source approval
// the venue does not hold already.
func (g *pushGovernor) approvesAnySource(staged []stagedGroup) bool {
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b != nil && claimsSourceApproval(b) && !g.holdsSourceApproval(g.rowFor(group.ItemName, b), b) {
				return true
			}
		}
	}
	return false
}

// isSourceDecision reports whether a decision record is about the source: it
// is filed under the project's source language.
func (g *pushGovernor) isSourceDecision(d venue.UnitDecision) bool {
	return g.source != "" && decisionLocale(d) == string(g.source)
}

// judgeSourceApproval answers, once per unit, whether this push may approve
// the unit's source, and counts a refusal. revision is the revision of the
// source the approval blessed.
func (g *pushGovernor) judgeSourceApproval(blockID string, unit unitRef, revision string) sourceVerdict {
	if v, asked := g.sourceVerdicts[unit]; asked {
		return v
	}
	v := g.askSourceApproval(blockID, unit)
	if !v.allowed && v.reason != venue.RefusedTokenApproval &&
		g.declined[platstore.SourceApprovalKey{ItemName: unit.item, Unit: unit.unit, Revision: revision}] {
		v.reason = venue.RefusedSourceApprovalDeclined
	}
	g.sourceVerdicts[unit] = v
	if v.allowed {
		return v
	}
	locale := string(g.source)
	switch {
	case v.reason == venue.RefusedSourceApprovalDeclined:
		g.counts[refusalRef{locale: locale, kind: venue.VerdictApproval, reason: v.reason}]++
		g.noteUnit(unit.item, unit.unit, locale, v.reason)
		return v
	case g.proposing && v.reason != venue.RefusedTokenApproval:
		g.proposed[locale]++
	default:
		g.counts[refusalRef{locale: locale, kind: venue.VerdictApproval, reason: v.reason}]++
		g.unnamed++
	}
	g.refusedSources = append(g.refusedSources, refusedSourceApproval{
		Pusher: g.actor, ItemName: unit.item, Unit: unit.unit,
		BlockID: blockID, Revision: revision, Reason: v.reason,
		WroteSource: g.writesSource[unit],
	})
	return v
}

// askSourceApproval puts one unit's source approval to the gate.
//
// The permission is review for the source language. Separation of duties
// follows: the pusher is the author of a source this push writes, so the
// policy judges the approval as one of the pusher's own work. For a source the
// push leaves as the venue holds it, the venue keeps no record of who wrote
// it. A workspace whose policy blocks self-approval then accepts no approval
// of it by push, because it cannot tell a second person's approval from the
// author's own.
func (g *pushGovernor) askSourceApproval(blockID string, unit unitRef) sourceVerdict {
	if g.viaToken {
		// A token reviews nothing: a person reviews with their own sign-in.
		return sourceVerdict{reason: venue.RefusedTokenApproval}
	}
	locale := string(g.source)
	key := gateKey(blockID, unit.item, unit.unit)
	wrote := g.writesSource[unit]
	var err error
	if wrote {
		err = g.gate.AllowVariantBy(key, locale, locale, g.actor)
	} else {
		err = g.gate.Allow(key, locale)
	}
	if err != nil {
		reason := venue.RefusedSourceApproval
		if refusal, ok := errors.AsType[review.Refusal](err); ok && refusal.Reason != venue.RefusedNoReviewPermission {
			reason = refusal.Reason
		}
		return sourceVerdict{reason: reason}
	}
	if !wrote && g.gate.Mode() == platauth.SoDBlock {
		return sourceVerdict{reason: venue.RefusedSeparationOfDuties}
	}
	return sourceVerdict{allowed: true}
}

// vetSources judges the source approval each pushed block carries, for a block
// with an item and for one without. An accepted approval stays on the block.
// A refused one comes off: the source lands with the status the venue holds
// for the same wording, or with none.
func (g *pushGovernor) vetSources(staged []stagedGroup) {
	if g.gate == nil {
		return
	}
	for _, group := range staged {
		for _, b := range group.Blocks {
			if b == nil || !claimsSourceApproval(b) {
				continue
			}
			blockID := g.rowFor(group.ItemName, b)
			if g.holdsSourceApproval(blockID, b) {
				continue
			}
			revision := venue.SourceRevision(b, g.source)
			prior := g.priorSourceStatus[blockID]
			unit := sourceUnit(group.ItemName, b)
			if g.judgeSourceApproval(blockID, unit, revision).allowed {
				// Named by the durable unit, as the decision record names
				// it, so the audit trail records the approval once.
				g.noteAccepted(blockID, group.ItemName, unit.unit, string(g.source),
					model.TargetStatus(prior), model.TargetStatus(model.SourceStatusEstablished))
				continue
			}
			landing := model.SourceStatusNew
			if blockID != "" && g.priorSource[blockID] == revision {
				landing = prior
			}
			b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(landing))
		}
	}
}

// vetSourceDecision judges a decision record that approves a source and
// returns the records the push may write for it. An accepted approval is
// attributed to the authenticated pusher. A refused one is kept as its basis,
// unless the ledger holds a verdict of its own for the unit, which stands.
func (g *pushGovernor) vetSourceDecision(out []venue.UnitDecision, prior venue.UnitDecision, inLedger bool, d venue.UnitDecision) []venue.UnitDecision {
	unit := unitRef{item: d.ItemName, unit: d.Unit}
	blockID := g.unitID[unit]
	if !g.judgeSourceApproval(blockID, unit, d.Basis).allowed {
		if inLedger && prior.CarriesVerdict() {
			return out
		}
		return append(out, d.AsBasis(model.TargetStatusTranslated))
	}
	d.DecidedBy = g.actor
	g.noteAccepted(blockID, d.ItemName, d.Unit, string(g.source),
		model.TargetStatus(g.priorSourceStatus[blockID]), model.TargetStatus(d.Status))
	return append(out, d)
}

// SoleReviewer forwards review.SoloSource. The request's reach narrows what
// the pusher may review, never who else in the workspace may.
func (a requestBound) SoleReviewer(ctx context.Context, workspaceID, actor string) bool {
	ss, ok := a.Authority.(review.SoloSource)
	return ok && ss.SoleReviewer(ctx, workspaceID, actor)
}
