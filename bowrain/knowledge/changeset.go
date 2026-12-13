package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/neokapi/neokapi/terms/termtypes"

	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// ---------------------------------------------------------------------------
// Per-op payload structs
//
// Each change-set op carries an op-specific JSON payload (ChangeSetOp.Payload).
// The structs below are the decoded forms; they are self-contained so an op can
// be re-validated and re-applied at merge without external lookups beyond the
// current concept revision.
// ---------------------------------------------------------------------------

// ConceptCreatePayload is the payload for OpConceptCreate: a full concept to
// insert into the workspace graph.
type ConceptCreatePayload struct {
	Concept termtypes.Concept `json:"concept"`
}

// ConceptUpdatePayload is the payload for OpConceptUpdate: a partial edit to a
// concept's ordinary metadata. Nil pointers leave a field unchanged.
type ConceptUpdatePayload struct {
	ConceptID  string            `json:"concept_id"`
	Domain     *string           `json:"domain,omitempty"`
	Definition *string           `json:"definition,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
	// DoNotTranslate sets (true) or clears (false) the concept's do-not-translate
	// flag, and nil leaves it. Setting or clearing it is governed: it changes
	// what the checks hold every target language to.
	DoNotTranslate *bool `json:"do_not_translate,omitempty"`
}

// ConceptDeletePayload is the payload for OpConceptDelete (governed).
type ConceptDeletePayload struct {
	ConceptID string `json:"concept_id"`
	// Revision is the revision of the concept the deletion was proposed
	// against (PinDeleteRevision). The merge deletes the concept only at
	// that revision, so an edit made after the proposal is never deleted
	// unseen: it is a conflict.
	Revision string `json:"revision,omitempty"`
}

// PinDeleteRevision records on a concept.delete op the revision of the
// concept as it stands now, when the op names none: the deletion a reviewer
// approves is of that concept. Any other op, and a store that keeps no
// revisions, is left as it is. A delete of a concept the store does not hold
// is refused.
func PinDeleteRevision(ctx context.Context, concepts any, op *ChangeSetOp) error {
	if op.Op != OpConceptDelete {
		return nil
	}
	w, ok := concepts.(sqlterms.ConceptWriter)
	if !ok {
		return nil
	}
	var p ConceptDeletePayload
	if err := decodePayload(*op, &p); err != nil {
		return err
	}
	if p.Revision != "" {
		return nil
	}
	_, rev, held, err := w.GetConceptAt(ctx, p.ConceptID)
	if err != nil {
		return fmt.Errorf("read concept %q: %w", p.ConceptID, err)
	}
	if !held {
		return fmt.Errorf("%s: concept %q is not in the workspace", op.Op, p.ConceptID)
	}
	p.Revision = rev
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	op.Payload = body
	return nil
}

// TermAddPayload is the payload for OpTermAdd: a new term on an existing concept.
type TermAddPayload struct {
	ConceptID string         `json:"concept_id"`
	Term      termtypes.Term `json:"term"`
}

// TermUpdatePayload is the payload for OpTermUpdate: locale+text identify the
// existing term; Term carries its new field values.
type TermUpdatePayload struct {
	ConceptID string         `json:"concept_id"`
	Locale    model.LocaleID `json:"locale"`
	Text      string         `json:"text"`
	Term      termtypes.Term `json:"term"`
}

// TermRemovePayload is the payload for OpTermRemove: locale+text identify the
// term to remove.
type TermRemovePayload struct {
	ConceptID string         `json:"concept_id"`
	Locale    model.LocaleID `json:"locale"`
	Text      string         `json:"text"`
}

// TermStatusPayload is the payload for OpTermStatus: a term status transition,
// governed when terms.IsGovernedTransition(From, To) is true. Validity
// optionally scopes the new status to a market/time window.
type TermStatusPayload struct {
	ConceptID string           `json:"concept_id"`
	Locale    model.LocaleID   `json:"locale"`
	Text      string           `json:"text"`
	From      model.TermStatus `json:"from"`
	To        model.TermStatus `json:"to"`
	Validity  *graph.Validity  `json:"validity,omitempty"`
}

// RelationAddPayload is the payload for OpRelationAdd: a full relation, governed
// when its RelationType is graph.LabelReplacedBy.
type RelationAddPayload struct {
	Relation termtypes.ConceptRelation `json:"relation"`
}

// RelationRemovePayload is the payload for OpRelationRemove.
type RelationRemovePayload struct {
	RelationID string `json:"relation_id"`
}

// decodePayload unmarshals an op's payload into v, wrapping the op type into
// any error.
func decodePayload(op ChangeSetOp, v any) error {
	if len(op.Payload) == 0 {
		return fmt.Errorf("%s: empty payload", op.Op)
	}
	if err := json.Unmarshal(op.Payload, v); err != nil {
		return fmt.Errorf("%s: decode payload: %w", op.Op, err)
	}
	return nil
}

// requireField returns a "required field" error for an op.
func requireField(op OpType, field string) error {
	return fmt.Errorf("%s: %s is required", op, field)
}

// ---------------------------------------------------------------------------
// Op validation
// ---------------------------------------------------------------------------

// ValidateOp decodes an op's payload according to its OpType and checks that
// the required fields are present and well-formed. An unknown OpType is an
// error. It validates structure only — whether the op is permitted (governed)
// is answered separately by IsGovernedOp.
func ValidateOp(op ChangeSetOp) error {
	switch op.Op {
	case OpConceptCreate:
		var p ConceptCreatePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.Concept.ID == "" {
			return requireField(op.Op, "concept.id")
		}
		for _, t := range p.Concept.Terms {
			if t.Status != "" && !terms.KnownTermStatus(t.Status) {
				return fmt.Errorf("%s: term %q (%s): unknown status %q", op.Op, t.Text, t.Locale, t.Status)
			}
		}
		return nil

	case OpConceptUpdate:
		var p ConceptUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.ConceptID == "" {
			return requireField(op.Op, "concept_id")
		}
		return nil

	case OpConceptDelete:
		var p ConceptDeletePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.ConceptID == "" {
			return requireField(op.Op, "concept_id")
		}
		return nil

	case OpTermAdd:
		var p TermAddPayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.ConceptID == "" {
			return requireField(op.Op, "concept_id")
		}
		if p.Term.Text == "" {
			return requireField(op.Op, "term.text")
		}
		if p.Term.Locale == "" {
			return requireField(op.Op, "term.locale")
		}
		if p.Term.Status != "" && !terms.KnownTermStatus(p.Term.Status) {
			return fmt.Errorf("%s: unknown term status %q", op.Op, p.Term.Status)
		}
		return nil

	case OpTermUpdate:
		var p TermUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.ConceptID == "" {
			return requireField(op.Op, "concept_id")
		}
		if p.Locale == "" {
			return requireField(op.Op, "locale")
		}
		if p.Text == "" {
			return requireField(op.Op, "text")
		}
		if p.Term.Status != "" && !terms.KnownTermStatus(p.Term.Status) {
			return fmt.Errorf("%s: unknown term status %q", op.Op, p.Term.Status)
		}
		return nil

	case OpTermRemove:
		var p TermRemovePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.ConceptID == "" {
			return requireField(op.Op, "concept_id")
		}
		if p.Locale == "" {
			return requireField(op.Op, "locale")
		}
		if p.Text == "" {
			return requireField(op.Op, "text")
		}
		return nil

	case OpTermStatus:
		var p TermStatusPayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.ConceptID == "" {
			return requireField(op.Op, "concept_id")
		}
		if p.Locale == "" {
			return requireField(op.Op, "locale")
		}
		if p.Text == "" {
			return requireField(op.Op, "text")
		}
		if err := terms.ValidateTransition(p.From, p.To); err != nil {
			return fmt.Errorf("%s: %w", op.Op, err)
		}
		return nil

	case OpRelationAdd:
		var p RelationAddPayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if err := terms.ValidateRelation(p.Relation); err != nil {
			return fmt.Errorf("%s: %w", op.Op, err)
		}
		return nil

	case OpRelationRemove:
		var p RelationRemovePayload
		if err := decodePayload(op, &p); err != nil {
			return err
		}
		if p.RelationID == "" {
			return requireField(op.Op, "relation_id")
		}
		return nil

	default:
		return unknownOpError(op.Op)
	}
}

// retiredOps names the op types a change-set no longer takes, each with the
// fix. Word rules are terms, so a word a voice.rule op put on a profile list is
// a term on a concept.
var retiredOps = map[OpType]string{
	"voice.rule.add":    "word rules are terms: add the term with term.add (or concept.create) and a forbidden status",
	"voice.rule.remove": "word rules are terms: remove the term with term.remove",
}

// unknownOpError reports an op type a change-set does not take, naming the fix
// for a retired one.
func unknownOpError(o OpType) error {
	if fix, ok := retiredOps[o]; ok {
		return fmt.Errorf("op type %q is retired: %s", o, fix)
	}
	return fmt.Errorf("unknown op type: %q", o)
}

// ---------------------------------------------------------------------------
// Governed / ordinary classification
// ---------------------------------------------------------------------------

// IsGovernedOp reports whether an op is governed — that is, whether it may only
// reach the live graph through a reviewed change-set (AD-021). Governed ops:
// a term status transition that terms.IsGovernedTransition flags, a
// REPLACED_BY relation, a concept deletion, and a do-not-translate change.
// Every other op is ordinary. An unknown OpType is an error.
func IsGovernedOp(op ChangeSetOp) (bool, error) {
	switch op.Op {
	case OpTermStatus:
		var p TermStatusPayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return terms.IsGovernedTransition(p.From, p.To), nil

	case OpRelationAdd:
		var p RelationAddPayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return p.Relation.RelationType == graph.LabelReplacedBy, nil

	// Setting or clearing do-not-translate changes what the checks hold every
	// target language to, so it is governed on an update and on a concept
	// created with the flag.
	case OpConceptUpdate:
		var p ConceptUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return p.DoNotTranslate != nil, nil

	case OpConceptCreate:
		var p ConceptCreatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return p.Concept.DoNotTranslate, nil

	case OpConceptDelete:
		return true, nil

	case OpTermAdd, OpTermUpdate, OpTermRemove, OpRelationRemove:
		return false, nil

	default:
		return false, unknownOpError(op.Op)
	}
}

// ChangeSetIsGoverned reports whether a change-set contains any governed op. A
// governed change-set requires in_review → approved (with an approval from
// someone other than its author) before merge; an ordinary change-set may merge
// directly from draft by its author.
func ChangeSetIsGoverned(ops []ChangeSetOp) (bool, error) {
	for _, op := range ops {
		governed, err := IsGovernedOp(op)
		if err != nil {
			return false, err
		}
		if governed {
			return true, nil
		}
	}
	return false, nil
}

// ---------------------------------------------------------------------------
// Change-set state machine
// ---------------------------------------------------------------------------

// allowedChangeSetTransitions is the change-set lifecycle, as an adjacency map
// of from → set-of-allowed-to. merged and abandoned are terminal (absent as
// keys). draft → merged is the ordinary fast-path: an ungoverned change-set
// merges straight from draft. The separation-of-duties and governed gates are
// enforced by CanMerge, which a merging service must consult before
// SetMergeResult — this state machine only forbids double-merges and exits from
// terminal states, never the gate itself. Reject re-opens in_review → draft;
// approved → in_review re-opens for more review.
var allowedChangeSetTransitions = map[ChangeSetStatus]map[ChangeSetStatus]struct{}{
	ChangeSetDraft: {
		ChangeSetInReview:   {},
		ChangeSetMerged:     {},
		ChangeSetAbandoned:  {},
		ChangeSetSuperseded: {},
	},
	ChangeSetInReview: {
		ChangeSetApproved:   {},
		ChangeSetDraft:      {},
		ChangeSetAbandoned:  {},
		ChangeSetSuperseded: {},
	},
	ChangeSetApproved: {
		ChangeSetMerged:    {},
		ChangeSetAbandoned: {},
		ChangeSetInReview:  {},
	},
}

// ValidateStatusTransition checks that a change-set may move from one status to
// another. The only allowed edges are draft→in_review, draft→merged,
// draft→abandoned, in_review→approved, in_review→draft, in_review→abandoned,
// approved→merged, approved→abandoned, and approved→in_review. merged and
// abandoned are terminal. Every other pairing — including a no-op same→same and
// unknown statuses — is rejected with a descriptive error. This guards the
// lifecycle shape only; the merge gate (separation of duties, governed approval)
// lives in CanMerge.
func ValidateStatusTransition(from, to ChangeSetStatus) error {
	if !from.IsValid() {
		return fmt.Errorf("invalid change-set status %q", from)
	}
	if !to.IsValid() {
		return fmt.Errorf("invalid change-set status %q", to)
	}
	if from == to {
		return fmt.Errorf("change-set is already in status %q", from)
	}
	if _, ok := allowedChangeSetTransitions[from][to]; ok {
		return nil
	}
	return fmt.Errorf("invalid change-set transition: %s → %s", from, to)
}

// CanMerge reports whether a change-set may be merged given its governed
// classification and its reviews. A governed change-set must be approved and
// carry at least one approve verdict from a reviewer other than its author
// (separation of duties). An ordinary change-set may merge while it is still a
// draft or once approved. A nil return means merge is permitted; otherwise the
// error explains why not.
//
// A self-review satisfies the gate only when its recorded basis admits one —
// today that means "solo_owner", recorded by the server when the author was the
// workspace's owner and no other member held review rights. The gate asks the
// basis rather than testing a flag, so a future governance variant that also
// waives the second pair of eyes joins by naming itself in
// ReviewBasis.AdmitsSelfReview and changes nothing here.
//
// Self-ness is derived (Reviewer == CreatedBy), never read from the row, so the
// stored basis and the identities can never contradict each other. The basis is
// read as stored rather than re-derived because what mattered is who *could*
// have reviewed at the time of the verdict: a workspace that later hires a
// second reviewer has not retroactively made a merged change-set unreviewable,
// and one that later loses everyone has not retroactively excused a
// self-approval that was refused when it was attempted.
func CanMerge(cs ChangeSet, governed bool, reviews []ChangeSetReview) error {
	if governed {
		if cs.Status != ChangeSetApproved {
			return fmt.Errorf("governed change-set must be approved before merge (status %q)", cs.Status)
		}
		for _, r := range reviews {
			if r.Verdict != VerdictApprove {
				continue
			}
			isSelfReview := r.Reviewer == cs.CreatedBy
			if !isSelfReview || r.Basis.AdmitsSelfReview() {
				return nil
			}
		}
		return fmt.Errorf("governed change-set requires an approval from a reviewer other than its author %q (separation of duties)", cs.CreatedBy)
	}
	switch cs.Status {
	case ChangeSetDraft, ChangeSetApproved:
		return nil
	default:
		return fmt.Errorf("ordinary change-set can only merge from draft or approved (status %q)", cs.Status)
	}
}

// ---------------------------------------------------------------------------
// Conflict detection
// ---------------------------------------------------------------------------

// OpConflict describes a stale-draft conflict: an op was authored against a
// concept revision that is no longer current, so applying it would clobber an
// intervening edit. Re-basing is: reopen the op, re-validate, resubmit.
type OpConflict struct {
	Seq       int64  `json:"seq"`
	ConceptID string `json:"concept_id"`
	Reason    string `json:"reason"`
	// Current is the concept as it stands, when the conflict is a deletion
	// of a concept that changed after it was proposed: what the reviewer
	// would delete unseen.
	Current *termtypes.Concept `json:"current,omitempty"`
}

// CheckBaseRev compares an op's BaseRev against the concept's current revision.
// A BaseRev of 0 means the op was not pinned to a revision and never conflicts.
// Otherwise a mismatch yields a non-nil OpConflict (with the concept ID
// extracted from the payload on a best-effort basis); a match yields nil.
func CheckBaseRev(op ChangeSetOp, currentRev int64) *OpConflict {
	if op.BaseRev == 0 || op.BaseRev == currentRev {
		return nil
	}
	return &OpConflict{
		Seq:       op.Seq,
		ConceptID: conceptIDOf(op),
		Reason:    fmt.Sprintf("op authored against revision %d but concept is at revision %d", op.BaseRev, currentRev),
	}
}

// conceptIDOf extracts the concept ID an op targets, best-effort: it decodes
// the payload and returns the concept ID, or "" for ops that do not name a
// concept (relation ops) or whose payload fails to decode.
func conceptIDOf(op ChangeSetOp) string {
	switch op.Op {
	case OpConceptCreate:
		var p ConceptCreatePayload
		if json.Unmarshal(op.Payload, &p) == nil {
			return p.Concept.ID
		}
	case OpConceptUpdate:
		var p ConceptUpdatePayload
		if json.Unmarshal(op.Payload, &p) == nil {
			return p.ConceptID
		}
	case OpConceptDelete:
		var p ConceptDeletePayload
		if json.Unmarshal(op.Payload, &p) == nil {
			return p.ConceptID
		}
	case OpTermAdd:
		var p TermAddPayload
		if json.Unmarshal(op.Payload, &p) == nil {
			return p.ConceptID
		}
	case OpTermUpdate:
		var p TermUpdatePayload
		if json.Unmarshal(op.Payload, &p) == nil {
			return p.ConceptID
		}
	case OpTermRemove:
		var p TermRemovePayload
		if json.Unmarshal(op.Payload, &p) == nil {
			return p.ConceptID
		}
	case OpTermStatus:
		var p TermStatusPayload
		if json.Unmarshal(op.Payload, &p) == nil {
			return p.ConceptID
		}
	}
	return ""
}

// SameOps reports whether two op sequences propose the same edits: same
// length, op types in order, and semantically equal payloads (JSON compared
// through a canonical re-marshal, so key order and whitespace don't count).
// Seq and BaseRev are ignored — they say when an op was authored, not what it
// does.
func SameOps(a, b []*ChangeSetOp) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Op != b[i].Op {
			return false
		}
		if !canonicalJSONEqual(a[i].Payload, b[i].Payload) {
			return false
		}
	}
	return true
}

func canonicalJSONEqual(a, b json.RawMessage) bool {
	var av, bv any
	if err := json.Unmarshal(a, &av); err != nil {
		return bytes.Equal(a, b)
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		return false
	}
	ac, err := json.Marshal(av)
	if err != nil {
		return false
	}
	bc, err := json.Marshal(bv)
	if err != nil {
		return false
	}
	return bytes.Equal(ac, bc)
}
