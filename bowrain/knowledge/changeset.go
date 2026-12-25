package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termsinput"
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

// LogReleasePayload is the payload for OpLogRelease (governed): the waiting
// operations of one project's context log, what they change of the governed
// rules in force when the change-set was proposed, and a digest of that
// change. The merge puts the operations in force only while they change
// exactly that.
type LogReleasePayload struct {
	ProjectID string             `json:"project_id"`
	Ops       []string           `json:"ops"`
	Changes   []LogReleaseChange `json:"changes"`
	Digest    string             `json:"digest"`
	// Terms reports that Changes and Digest hold the terms that the approval of
	// a rule writes. A change from before an approval wrote them does not say so.
	Terms bool `json:"terms,omitempty"`
}

// changeReplacedBy is the kind of a change to a relation that names a
// concept's successor, whose id is the relation's. The other kinds are of a
// concept, or of a rule a project's ledger holds.
const changeReplacedBy = "replaced_by"

// LogReleaseChange is one governed rule a release changes; Before or After
// is empty when the rule is added or removed.
type LogReleaseChange struct {
	Kind   string `json:"kind"`
	ID     string `json:"id,omitempty"`
	Locale string `json:"locale,omitempty"`
	Text   string `json:"text,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Stated reports a term that a ledger rule among the same changes states in
	// full. A page may leave it out, and lists every other change.
	Stated bool `json:"stated,omitempty"`
}

// LogReleases returns the log releases among ops, decoded.
func LogReleases(ops []ChangeSetOp) ([]LogReleasePayload, error) {
	var out []LogReleasePayload
	for _, op := range ops {
		if op.Op != OpLogRelease {
			continue
		}
		var p LogReleasePayload
		if err := decodePayload(op, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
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
		return refusal.Newf("%s: concept %q is not in the workspace", op.Op, p.ConceptID)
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
// existing term. Term carries its new fields with the same status.
type TermUpdatePayload struct {
	ConceptID string         `json:"concept_id"`
	Locale    model.LocaleID `json:"locale"`
	Text      string         `json:"text"`
	Term      termtypes.Term `json:"term"`
}

// TermRemovePayload is the payload for OpTermRemove: locale+text identify the
// term to remove. From records the status the author saw. An empty or
// missing value matches only a term with no status.
type TermRemovePayload struct {
	ConceptID string           `json:"concept_id"`
	Locale    model.LocaleID   `json:"locale"`
	Text      string           `json:"text"`
	From      model.TermStatus `json:"from"`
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
	// Replaces is the relation stored under the same id as the author read it,
	// when the op changes a relation the workspace holds. The merge stores the
	// change only while the workspace still holds that content. An op without
	// it adds a relation, and never replaces one.
	Replaces *termtypes.ConceptRelation `json:"replaces,omitempty"`
}

// RelationRemovePayload is the payload for OpRelationRemove.
type RelationRemovePayload struct {
	RelationID string `json:"relation_id"`
	// Relation is the relation as the author read it, so whoever reviews the
	// op sees what it removes. The merge removes the relation only while the
	// workspace still holds that content. An op without it removes whatever is
	// stored under the id.
	Relation *termtypes.ConceptRelation `json:"relation,omitempty"`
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

// errLogReleaseReserved refuses a log release from a client.
var errLogReleaseReserved = errors.New("log.release: only the server proposes a release of waiting operations")

// ValidateOp decodes the payload for a known operation and checks its fields.
// IsGovernedOp determines whether a valid edit needs review.
func ValidateOp(op ChangeSetOp) error {
	if err := validateShape(op); err != nil {
		return err
	}
	// Every payload spells what it names the same way.
	var named struct {
		ConceptID  string                    `json:"concept_id"`
		RelationID string                    `json:"relation_id"`
		Concept    termtypes.Concept         `json:"concept"`
		Term       termtypes.Term            `json:"term"`
		Relation   termtypes.ConceptRelation `json:"relation"`
		Validity   *graph.Validity           `json:"validity"`
	}
	if err := decodePayload(op, &named); err != nil {
		return err
	}
	if err := errors.Join(
		termsinput.IDs(named.ConceptID, named.RelationID),
		termsinput.Concept(named.Concept), termsinput.Relation(named.Relation),
		termsinput.Validity(named.Term.Validity), termsinput.Validity(named.Validity),
	); err != nil {
		return fmt.Errorf("%s: %w", op.Op, err)
	}
	return nil
}

// validateShape checks that an op's payload holds the fields its type needs.
func validateShape(op ChangeSetOp) error {
	switch op.Op {
	case OpLogRelease:
		return errLogReleaseReserved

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
		if p.From != "" && !terms.KnownTermStatus(p.From) {
			return fmt.Errorf("%s: unknown term status %q", op.Op, p.From)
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
		if p.Replaces != nil && p.Replaces.ID != p.Relation.ID {
			return fmt.Errorf("%s: replaces names relation %q, and the op changes %q", op.Op, p.Replaces.ID, p.Relation.ID)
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
		if p.Relation != nil && p.Relation.ID != p.RelationID {
			return fmt.Errorf("%s: relation names %q, and the op removes %q", op.Op, p.Relation.ID, p.RelationID)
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

// IsGovernedOp reports whether an op needs review before merge (AD-021).
// A new preferred or forbidden term, or a rival's name, needs review whether it
// arrives with a concept or on its own, and so does a change to where or when a
// term applies. An op whose payload cannot say whether it changes such a rule
// needs review too. It returns an error for unknown operations or a payload it
// cannot decode for classification.
func IsGovernedOp(op ChangeSetOp) (bool, error) {
	switch op.Op {
	case OpTermAdd:
		var p TermAddPayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return terms.GovernedEdit(termtypes.Concept{}, termtypes.Concept{Terms: []termtypes.Term{p.Term}}) != "", nil

	case OpTermStatus:
		var p TermStatusPayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return terms.IsGovernedTransition(p.From, p.To) || p.Validity != nil, nil

	case OpRelationAdd:
		var p RelationAddPayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return p.Relation.RelationType == graph.LabelReplacedBy ||
			(p.Replaces != nil && p.Replaces.RelationType == graph.LabelReplacedBy), nil

	// Setting or clearing do-not-translate changes what the checks hold every
	// target language to, so it is governed on an update and on a concept
	// created with the flag. The properties say where the concept's terms apply,
	// and an update replaces them all.
	case OpConceptUpdate:
		var p ConceptUpdatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return p.DoNotTranslate != nil || p.Properties != nil, nil

	case OpConceptCreate:
		var p ConceptCreatePayload
		if err := decodePayload(op, &p); err != nil {
			return false, err
		}
		return p.Concept.DoNotTranslate || terms.GovernedCreate(p.Concept.Terms), nil

	case OpConceptDelete, OpLogRelease:
		return true, nil

	// The payload does not hold the term or the relation as it was. An update
	// can clear a validity or a competitor mark, and a removal can take out a
	// rival's name or a REPLACED_BY relation.
	case OpTermUpdate, OpTermRemove, OpRelationRemove:
		return true, nil

	default:
		return false, unknownOpError(op.Op)
	}
}

// ChangeSetIsGoverned reports whether any op requires approval under CanMerge.
// An ordinary change-set may merge directly from draft.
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

// allowedChangeSetTransitions maps each active status to its possible next
// states. Merged, abandoned and superseded change-sets are terminal. A draft
// can merge directly only when CanMerge permits it.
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

// ValidateStatusTransition checks that a change-set can move to the
// requested status. It rejects unknown statuses and no-op changes. Before
// recording a merge, callers must also check approval with CanMerge.
func ValidateStatusTransition(from, to ChangeSetStatus) error {
	if !from.IsValid() {
		return refusal.Newf("invalid change-set status %q", from)
	}
	if !to.IsValid() {
		return refusal.Newf("invalid change-set status %q", to)
	}
	if from == to {
		return refusal.Newf("change-set is already in status %q", from)
	}
	if _, ok := allowedChangeSetTransitions[from][to]; ok {
		return nil
	}
	return refusal.Newf("invalid change-set transition: %s → %s", from, to)
}

// CanMerge permits an ordinary change-set to merge from draft or approved.
// A governed change-set must be approved and carry an approving review.
// The reviewer must be someone who opened neither the change-set nor any of
// its ops, unless the recorded review basis admits self-review.
//
// The server records the solo_owner basis when the author owns the workspace
// and no other member can review. A later membership change leaves the
// original decision intact. Compare the reviewer and author identities to
// determine whether the review was a self-review.
//
// also names authors the change-set's rows do not (AuthoredBy).
func CanMerge(cs ChangeSet, ops []ChangeSetOp, governed bool, reviews []ChangeSetReview, also ...string) error {
	if governed {
		if cs.Status != ChangeSetApproved {
			return fmt.Errorf("governed change-set must be approved before merge (status %q)", cs.Status)
		}
		for _, r := range reviews {
			if r.Verdict != VerdictApprove {
				continue
			}
			isSelfReview := AuthoredBy(cs, ops, r.Reviewer, also...)
			if !isSelfReview || r.Basis.AdmitsSelfReview() {
				return nil
			}
		}
		return fmt.Errorf("governed change-set requires an approval from a reviewer who wrote none of it (separation of duties; opened by %q)", cs.CreatedBy)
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

// SameOps compares operations in order by type and decoded JSON payload.
// Whitespace, key order, sequence numbers and base revisions do not affect
// which changes the operations propose.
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
