package source

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
)

// The producer's side of the venue's review governance.
//
// A venue may decline an approval a push carries (no review permission, or
// separation of duties) and store the translation without it, or decline to
// lower an established unit and send back the record it kept.
//
// The project's record follows, or every later push resends the refused
// claims. A refused verdict is withdrawn and the rest of the record stays; a
// refused withdrawal takes the venue's record. A decision refused for its
// note or a reason stays for the person to record again. Each is recorded
// with the venue as its origin.

// retireRefusedVerdicts brings the project's committed record into line with
// what the venue accepted, and reports how many records it changed.
//
// The venue reports refusals in these ways:
//
//   - No review permission is about the language. Every verdict this push
//     carried for it was refused, whether or not the bounded unit list names it.
//   - A refused withdrawal of an approval carries the record the venue kept,
//     which is written back as it is.
//   - A refused rejection, of a translation the venue has replaced or by a
//     person who may not review, takes the venue's record, or keeps the basis
//     without the rejection when the venue holds none.
//   - A verdict refused for a newer one takes the venue's record and its
//     verdict time.
//   - A decision made on another text with the same words takes the venue's
//     record, or is dropped here too when the venue holds none.
//   - A declined source approval drops the project's approval record, so the
//     source is unapproved here too and the approval is not sent again.
//   - A verdict on an edition the venue does not have keeps the project's
//     record: the checkout has the translation, and the push that carries it
//     sends the verdict again.
//   - Every other refusal applies to the units the venue named.
func (c *Connector) retireRefusedVerdicts(ctx context.Context, report *venue.PushGovernance) (int, error) {
	if report == nil || report.Empty() {
		return 0, nil
	}
	blockedLocales := map[string]bool{}
	for _, r := range report.Refusals {
		if r.Reason == venue.RefusedNoReviewPermission {
			blockedLocales[r.Locale] = true
		}
	}
	units := map[unitKey]bool{}
	held := map[unitKey]venue.UnitDecision{}
	kept := map[unitKey]venue.UnitDecision{}
	refusedRejections := map[unitKey]bool{}
	declined := map[unitKey]bool{}
	copies := map[unitKey]bool{}
	venueTimes := map[state.VenueUnit]string{}
	for _, u := range report.Units {
		unit := u.Unit
		if local, ok := c.venueUnits[[2]string{u.ItemName, u.Unit}]; ok {
			if len(local) != 1 {
				// More than one record went out under this key, so the
				// report cannot say which one it is about. Each record is
				// kept, as a refusal that names no unit keeps it.
				continue
			}
			unit = local[0] // the report names the unit by the key the push sent
		}
		key := unitKey{item: u.ItemName, unit: unit, variant: u.Variant}
		if u.Reason == venue.RefusedEstablishedWithdrawal {
			// A withdrawal the venue refused without saying what it holds
			// leaves nothing to write: the local record cannot invent the
			// approval's decider, and a pull settles it.
			if u.Held != nil {
				held[key] = *u.Held
			}
			continue
		}
		if u.Reason == venue.RefusedUnheldEdition {
			// The venue has no such translation, so the verdict judged
			// nothing there. The project's record stays as the person made
			// it, and lands once a push carries the translation.
			continue
		}
		if u.Reason == venue.RefusedNoteTooLong || u.Reason == venue.RefusedUnknownReason {
			// The decision stays as the person made it; they record it
			// again within the bounds. Retiring it to a basis would drop
			// the verdict without anyone deciding that.
			continue
		}
		if u.Reason == venue.RefusedSourceApprovalDeclined {
			declined[key] = true
			continue
		}
		if u.Reason == venue.RefusedNewerVerdict || u.Reason == venue.RefusedRepeatedVerdict && u.Held != nil {
			// The venue recorded a verdict after this checkout last read the
			// unit, or holds one of the text's own, and sent it back: it becomes the project's record, whole,
			// with the venue's time for it. Without the record there is
			// nothing to write, and the next pull brings it.
			if u.Held != nil {
				kept[key] = *u.Held
				venueTimes[state.VenueUnit{Item: u.ItemName, Unit: u.Unit, Variant: u.Variant}] = u.Held.VerdictAt
			}
			continue
		}
		if u.Reason == venue.RefusedStaleRejection || u.Reason == venue.RefusedRejection ||
			u.Reason == venue.RefusedRejectionWithdrawal {
			if u.Held != nil {
				kept[key] = *u.Held
			} else {
				refusedRejections[key] = true
			}
			continue
		}
		if u.Reason == venue.RefusedRepeatedVerdict {
			copies[key] = true
			continue
		}
		units[key] = true
	}

	st, err := c.workingStore(ctx)
	if err != nil {
		return 0, fmt.Errorf("open project state: %w", err)
	}
	if err := st.RecordVerdictTimes(ctx, c.verdictVenue(), venueTimes); err != nil {
		return 0, err
	}
	// Each record's item as the push named it (projectDecisions), which is
	// how the venue's report names it back.
	docPaths := c.itemPaths(ctx, st)
	// The push sent every decision this checkout holds, so the venue's report
	// covers all of them.
	all, err := st.All(ctx)
	if err != nil {
		return 0, fmt.Errorf("read project state: %w", err)
	}

	retired := 0
	scopes := map[string]string{}
	for _, u := range all {
		item := u.Scope
		if p, ok := docPaths[u.Scope]; ok && p != "" {
			item = p
		}
		scopes[item] = u.Scope
		variant := variantText(u.Variant)
		key := unitKey{item: item, unit: u.Unit, variant: variant}
		if h, ok := held[key]; ok {
			delete(held, key)
			if err := recordVenueAnswer(ctx, st, u, withHeld(u, h), h.DecidedBy); err != nil {
				return retired, fmt.Errorf("restore block state %s/%s: %w", u.Unit, variant, err)
			}
			retired++
			continue
		}
		if h, ok := kept[key]; ok {
			if err := recordVenueAnswer(ctx, st, u, asVenueRecord(u, h), h.DecidedBy); err != nil {
				return retired, fmt.Errorf("take the venue's record for %s/%s: %w", u.Unit, variant, err)
			}
			retired++
			continue
		}
		if copies[key] {
			// Another checkout can have the decision under this key on the text
			// it was made on, so it is left out here and revoked nowhere.
			if err := st.LeaveOut(ctx, u.Key()); err != nil {
				return retired, fmt.Errorf("leave out the decision made on another text %s/%s: %w", u.Unit, variant, err)
			}
			retired++
			continue
		}
		if declined[key] && u.SourceStatus == model.SourceStatusEstablished {
			if err := st.Delete(ctx, u.Key()); err != nil {
				return retired, fmt.Errorf("drop the declined source approval %s/%s: %w", u.Unit, variant, err)
			}
			retired++
			continue
		}
		if refusedRejections[key] && u.Decision.ReviewState == venue.ReviewStateRejected {
			if err := recordVenueAnswer(ctx, st, u, withoutVerdict(u), ""); err != nil {
				return retired, fmt.Errorf("retire block state %s/%s: %w", u.Unit, variant, err)
			}
			retired++
			continue
		}
		if !carriesVerdict(u) {
			continue
		}
		if !blockedLocales[string(u.Variant.Locale)] && !units[key] {
			continue
		}
		if err := recordVenueAnswer(ctx, st, u, withoutVerdict(u), ""); err != nil {
			return retired, fmt.Errorf("retire block state %s/%s: %w", u.Unit, variant, err)
		}
		retired++
	}
	// An approval the project withdrew holds no record here (the ledger keeps
	// decisions only, and a withdrawal leaves the unit with none), so the
	// approval the venue kept is recorded back from what the venue sent.
	for key, h := range held {
		var variant model.EditionKey
		if err := variant.UnmarshalText([]byte(h.Variant)); err != nil || variant.Locale == "" {
			continue
		}
		scope := key.item
		if s, ok := scopes[key.item]; ok {
			scope = s
		} else {
			for s, p := range docPaths {
				if p == key.item {
					scope = s
					break
				}
			}
		}
		u := withHeld(state.UnitState{Scope: scope, Unit: h.Unit, Variant: variant,
			Revision: h.Revision, Basis: h.Basis}, h)
		if !u.Decides() {
			continue
		}
		if err := st.RecordEntry(ctx, u, h.DecidedBy, state.OriginVenue); err != nil {
			return retired, fmt.Errorf("restore block state %s/%s: %w", h.Unit, h.Variant, err)
		}
		retired++
	}
	if retired == 0 {
		return 0, nil
	}
	if err := st.PersistRecords(ctx); err != nil {
		return retired, fmt.Errorf("write the project's committed record: %w", err)
	}
	return retired, nil
}

// recordVenueAnswer records next, the venue's answer about the local record
// was, with the venue as its origin. An answer that decides nothing (the
// basis a refused verdict leaves) withdraws was instead: the ledger holds
// decisions only, and the unit is left with none, as the venue leaves it.
func recordVenueAnswer(ctx context.Context, st *state.WorkStore, was, next state.UnitState, by string) error {
	if next.Decides() {
		return st.RecordEntry(ctx, next, by, state.OriginVenue)
	}
	return st.Delete(ctx, was.Key())
}

// unitKey is the venue's name for one record: the item that scopes the unit's
// identity, the unit, and the variant.
type unitKey struct{ item, unit, variant string }

// carriesVerdict reports whether a unit's state claims something only a
// reviewer may claim: a review state, or a rung above translated.
func carriesVerdict(u state.UnitState) bool {
	if u.Decision.ReviewState == venue.ReviewStateApproved {
		return true
	}
	return u.Status.Rank() > model.TargetStatusTranslated.Rank()
}

// withoutVerdict is the record the venue kept: the basis, without the verdict.
// It mirrors venue.UnitDecision.AsBasis exactly, so the project's record and
// the venue's ledger fold to the same component and the next push has nothing
// to send.
func withoutVerdict(u state.UnitState) state.UnitState {
	u.Status = model.TargetStatusTranslated
	u.Decision.ReviewState = ""
	u.Decision.By = ""
	u.Decision.At = ""
	u.GoverningFingerprint = ""
	return u
}

// withHeld is the record the venue kept when it refused to take back an
// approval: the local record with the venue's verdict on it again, and the
// venue's record time, since the record is now the venue's. The pairing stays
// the local record's own; a withdrawal is refused only over the pairing the
// approval blessed, so the two already agree.
func withHeld(u state.UnitState, h venue.UnitDecision) state.UnitState {
	h = venue.SplitNote(h)
	u.Status = model.TargetStatus(h.Status)
	u.Decision.ReviewState = h.ReviewState
	u.Decision.By = h.DecidedBy
	u.Decision.At = h.DecidedAt
	u.Decision.Note = h.Note
	u.Decision.AgentHost = h.AgentHost
	u.Decision.Parked = h.Parked
	u.Decision.Assignee = h.Assignee
	u.GoverningFingerprint = h.GoverningFingerprint
	if h.Updated != "" {
		u.Updated = h.Updated
	}
	return u
}

// asVenueRecord is the record the venue kept when it refused a rejection of a
// translation it has since replaced: the venue's record whole, its pairing
// included, because the local record names a translation the venue no longer
// holds.
func asVenueRecord(u state.UnitState, h venue.UnitDecision) state.UnitState {
	u = withHeld(u, h)
	u.Revision = h.Revision
	u.Basis = h.Basis
	return u
}
