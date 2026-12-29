package venue

import "github.com/neokapi/neokapi/core/model"

// The shape of what a venue's review governance did with a push, in transit.
//
// A push moves content. The venue answers whether a rung above translated, a
// verdict or the withdrawal of an established unit may be written, because it
// holds the permissions and the policy. What it declines travels back to the
// producer, for the person reading the push and so the project's record can
// follow the venue instead of sending the same refused claim again.

// Review states a decision record can carry.
const (
	ReviewStateApproved = "approved"
	ReviewStateRejected = "rejected"
)

// Refusal reasons, as a venue reports them.
const (
	// RefusedNoReviewPermission: the pusher does not hold review permission for
	// that language in that project.
	RefusedNoReviewPermission = "no review permission"
	// RefusedSeparationOfDuties: the workspace policy refuses a verdict on work
	// the decider wrote themselves.
	RefusedSeparationOfDuties = "separation of duties"
	// RefusedMovedOwnWork: the workspace policy refuses an approval by a
	// person who wrote the same wording by hand in another file of the
	// project, before a push brought it to this one. Everyone recorded
	// writing that revision of the translation counts as its author, the
	// pusher who brought it included, so somebody else approves it.
	RefusedMovedOwnWork = "you wrote this wording in another file of the project: someone else approves it here"
	// RefusedSelfReview: the decider directed the work (an agent or a tool
	// wrote it for them), and in a team under a warn or block policy their
	// approval is recorded as a self-review. Another member's approval
	// decides it.
	RefusedSelfReview = "recorded as your self-review: another member approves it"
	// RefusedSourceApproval: the push approves a source, and the pusher does
	// not hold review permission for the source language. The source is stored
	// without the approval. The venue counts the refusal and names no unit for
	// it, and the reason is its own, so a producer keeps its approval record:
	// a later push by someone who holds the permission carries it. A refused
	// source approval under the separation-of-duties policy is counted the
	// same way, with no unit named. A venue that records proposed approvals
	// counts such an approval under PushGovernance.Proposed instead.
	RefusedSourceApproval = "approving the source needs review permission for the source language"
	// RefusedTokenApproval: an API token made the push, and a push made with
	// one carries no approval, of a source or of a translation, whatever the
	// token's scopes. A token does not show who approved. The content is
	// stored unapproved. The venue counts each approval once and names no unit
	// for it, so a producer keeps its approval records untouched, and they
	// reach the venue when a person pushes with their own sign-in or approves
	// there.
	RefusedTokenApproval = "an API token cannot record approvals: a person approves with their own sign-in"
	// RefusedSourceApprovalDeclined: the push approves a source at a revision
	// a reviewer already declined as a proposed approval. The source is stored
	// without the approval, and the venue names the unit, so a producer drops
	// its approval record and does not send the approval again.
	RefusedSourceApprovalDeclined = "a reviewer declined this source approval"
	// RefusedEstablishedWithdrawal: the push lowers a target the venue holds
	// at established, keeping the translation and the source the decision
	// blessed, and the pusher does not hold review permission for that
	// language. The venue keeps the translation established; withdrawing that
	// is a review-level action.
	RefusedEstablishedWithdrawal = "withdrawing an established translation needs review permission"
	// RefusedRejection: the push rejects a translation, and the pusher does not
	// hold review permission for that language. A rejection ends the wait for
	// a reviewer, as an approval does. The venue stores the translation as an
	// undecided one, or keeps the decision it held and sends it back.
	RefusedRejection = "rejecting a translation needs review permission"
	// RefusedRejectionWithdrawal: the push takes back the rejection the venue
	// holds of this wording, by a record that states no decision, and the
	// pusher does not hold review permission for that language. The venue
	// keeps the rejection and sends it back.
	RefusedRejectionWithdrawal = "withdrawing a rejection needs review permission"
	// RefusedStaleRejection: the push carries a rejection of a translation the
	// venue has since replaced. A rejection judges one translation, so it
	// changes nothing about the one the venue holds now; the venue keeps its
	// own record and sends it back when it holds one.
	RefusedStaleRejection = "the rejection refers to a translation the platform no longer has"
	// RefusedNewerVerdict: the push carries a verdict that would replace one
	// the venue recorded after the producer last read the unit's record. The
	// record names the venue's verdict it was based on (UnitDecision.VerdictAt),
	// and that is no longer the venue's verdict; a record that names none is
	// refused only when it approves the wording the venue holds a rejection of.
	// The venue keeps its verdict and sends it back on the next pull.
	RefusedNewerVerdict = "the platform recorded a newer verdict on this translation: pull, then decide again"
	// RefusedRepeatedVerdict: the push files a decision the venue already
	// holds under another unit with the same words and translation. A producer
	// that does not know the document the decision was made in, such as a fresh
	// clone, can do that where equal texts were added or removed. The venue
	// takes a decision on as many units as had it, and never in place of
	// another verdict. It names each unit, with the verdict it holds there, and
	// the producer's record follows.
	RefusedRepeatedVerdict = "the decision was made on another text with the same words: decide this one on its own"
	// RefusedNoteTooLong: the decision states a note longer than
	// MaxDecisionNote characters. The rest of the push lands; this decision
	// does not, and the venue keeps the record it held.
	RefusedNoteTooLong = "the note is longer than 2000 characters: shorten it and record the decision again"
	// RefusedUnknownReason: the decision states a reason that is not a
	// reason code. The rest of the push lands; this decision does not.
	RefusedUnknownReason = "a reason is not one of wrong_term, meaning, tone, placeholder, grammar: choose from those and record the decision again"
	// RefusedUnheldEdition: the decision judges an edition of a unit that
	// neither the venue nor the push holds, and that the venue holds no
	// record for. It judges nothing, so the venue records nothing; the rest of
	// the push lands.
	RefusedUnheldEdition = "the decision names an edition this translation does not have: pull, then decide again"
)

// ReasonLabel is the wording a person reads for a refusal reason. The reasons
// above are wire values a producer compares against, so they keep their
// spelling; a surface that prints one passes it through here, which uses
// "approved" for a translation a person approved and "block" for the unit.
func ReasonLabel(reason string) string {
	switch reason {
	case RefusedEstablishedWithdrawal:
		return "withdrawing an approved translation needs review permission"
	case RefusedRepeatedVerdict:
		return "the decision was made on another block with the same words: decide this one on its own"
	}
	return reason
}

// Kinds of claim a refusal counts.
const (
	VerdictApproval = "approval"
	// VerdictDemotion is a pushed rung below the one the venue holds: an
	// un-review or a rejection, as the review surfaces call them.
	VerdictDemotion = "demotion"
)

// DecisionRefusal counts one language's refused claims of one kind, for one
// reason. Counts rather than a list, because the line a person reads is
// "2 approvals not accepted for fr-FR: no review permission" however many units
// are behind it.
type DecisionRefusal struct {
	Locale string `json:"locale"`
	Kind   string `json:"kind"`   // approval | demotion
	Reason string `json:"reason"` // one of the Refused* reasons
	Count  int    `json:"count"`
}

// RefusedUnit names one unit whose claim a venue did not accept. It is what
// lets the producer bring its own record into line with the venue's, unit by
// unit, rather than guessing from the counts.
type RefusedUnit struct {
	ItemName string `json:"item"`
	Unit     string `json:"unit"`
	Variant  string `json:"variant"`
	Reason   string `json:"reason"`
	// Held is the record the venue kept when the refusal left a standing
	// verdict in place rather than withholding a pushed one: an established
	// unit the push tried to withdraw. The producer writes it into its own record, so
	// the two agree without a pull. Nil for a refusal that withheld a verdict,
	// where the producer computes the basis itself.
	Held *UnitDecision `json:"held,omitempty"`
}

// PushGovernance is a venue's answer about the verdicts a push carried: what it
// refused, why, and which units. Empty when a push carried no verdict, or when
// every verdict it carried was accepted.
type PushGovernance struct {
	Refusals []DecisionRefusal `json:"refusals,omitempty"`
	// Units names the refused units so the producer can retire exactly those
	// records. Bounded: a push that refuses more units than the bound names the
	// first RefusedUnitLimit of them and says so, and the counts above stay
	// exact either way.
	Units          []RefusedUnit `json:"units,omitempty"`
	UnitsTruncated bool          `json:"units_truncated,omitempty"`
	// Proposed counts, per language, the approvals the venue did not accept
	// from the pusher and recorded as proposals for a reviewer to accept or
	// decline. A producer keeps its approval record for each: the reviewer's
	// answer reaches it in the report of a later push.
	Proposed []ProposedApprovals `json:"proposed,omitempty"`
	// Repeated counts, per document and variant, the rejections the venue took
	// on one more text with the same words than they were made on
	// (RefusedRepeatedVerdict takes no approval that way). Each such text waits
	// like a rejected one.
	Repeated []RepeatedRejections `json:"repeated_rejections,omitempty"`
	// Verdicts is the verdict time of each record the push wrote, as the
	// venue holds it after the push (UnitDecision.VerdictAt). The producer
	// keeps it and names it beside the record in its next push. Bounded by
	// VerdictTimeLimit; when the push wrote more, VerdictsTruncated is set and
	// the producer names no time for the records it sent until it pulls.
	Verdicts          []VerdictTime `json:"verdicts,omitempty"`
	VerdictsTruncated bool          `json:"verdicts_truncated,omitempty"`
}

// VerdictTime is the time a venue holds for one record's verdict.
type VerdictTime struct {
	ItemName  string `json:"item"`
	Unit      string `json:"unit"`
	Variant   string `json:"variant"`
	VerdictAt string `json:"verdict_at"`
}

// VerdictTimeLimit bounds PushGovernance.Verdicts, so a push that writes a
// corpus of records does not write every time into the job record.
const VerdictTimeLimit = 20000

// RepeatedRejections counts the texts of one document and variant that a push
// put a rejection on beside the text it was made on.
type RepeatedRejections struct {
	ItemName string `json:"item"`
	Variant  string `json:"variant"`
	Count    int    `json:"count"`
}

// ProposedApprovals counts one language's approvals a push sent for review.
type ProposedApprovals struct {
	Locale string `json:"locale"`
	Count  int    `json:"count"`
}

// RefusedUnitLimit bounds the per-unit list a venue sends back. The report is
// read by a person and applied by a producer; neither needs an unbounded list,
// and an unbounded one is a push refusing a corpus writing that corpus into the
// job record.
const RefusedUnitLimit = 5000

// Empty reports whether the venue refused no verdict, sent none for review and
// repeated none on another text. A report can be empty and still carry verdict times.
func (g PushGovernance) Empty() bool {
	return len(g.Refusals) == 0 && len(g.Proposed) == 0 && len(g.Repeated) == 0
}

// AsBasis returns the record a venue keeps when it refuses the verdict the
// record carried: the basis, without the verdict.
//
// A basis is not a decision. It says which source a translation was written
// for, which is true whoever wrote it and whether or not anybody has approved
// it. It is exactly what a producer records for every unit nobody has decided.
// So a refused approval is kept as the record it would have been had nobody
// approved it, at the rung the content actually landed on. Both ends compute
// it, which is what lets the producer's record and the venue's ledger agree
// again without another round trip.
func (d UnitDecision) AsBasis(status model.TargetStatus) UnitDecision {
	d.Status = string(status)
	d.ReviewState = ""
	d.DecidedBy = ""
	d.DecidedAt = ""
	// The fingerprint records the context the refused verdict was made under,
	// so it leaves with the verdict.
	d.GoverningFingerprint = ""
	return d
}

// CarriesVerdict reports whether a decision record claims something only a
// reviewer may claim: a review state above a plain basis, or a rung above
// translated.
//
// Both halves matter. The rung is what a ship gate counts, and a record can
// carry one with no review state at all (a producer writes the unit's rung
// beside its basis), so a gate reading only ReviewState would let
// "established" through on a record that claims to be nobody's decision.
func (d UnitDecision) CarriesVerdict() bool {
	if d.ReviewState == ReviewStateApproved {
		return true
	}
	return model.TargetStatus(d.Status).Rank() > model.TargetStatusTranslated.Rank()
}

// IsDecision reports whether a record decides something about its unit: a
// review state, a rung at reviewed or above, a parked unit, an assignee or a
// note. A record that says only what was produced (its target, the source it
// was written for and a rung below reviewed) is a basis, which a producer
// writes for every unit it drafts.
func (d UnitDecision) IsDecision() bool {
	return d.ReviewState != "" || d.CarriesVerdict() || d.Parked || d.Assignee != "" || d.Note != ""
}

// CarriesDecision reports whether any record decides something.
func CarriesDecision(decisions []UnitDecision) bool {
	for _, d := range decisions {
		if d.IsDecision() {
			return true
		}
	}
	return false
}
