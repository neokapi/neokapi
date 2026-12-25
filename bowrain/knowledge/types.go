// Package knowledge implements the governance and collaboration layer of the
// brand knowledge graph (AD-021): markets, observations, comments, concept
// revisions, change-sets with reviews and pilots, and the change-set state
// machine. The framework (Apache) owns the concept/term/relation model and the
// status-transition policy; this package (AGPL) owns the workspace-scoped
// governance that wraps it. It is server-side and PostgreSQL-backed; the
// change-set state machine, op validation, governed/ordinary classification,
// the separation-of-duties merge gate, and conflict detection are pure
// functions in changeset.go, unit-tested without a database.
package knowledge

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/neokapi/neokapi/core/model"
)

// ObservationKind classifies the external evidence an observation records.
type ObservationKind string

const (
	ObservationCompetitor ObservationKind = "competitor"  // a competitor's phrasing
	ObservationCustomer   ObservationKind = "customer"    // customer language (support, reviews)
	ObservationStyleGuide ObservationKind = "style_guide" // a style-guide citation
	ObservationRegulatory ObservationKind = "regulatory"  // a regulatory requirement
	ObservationWeb        ObservationKind = "web"         // a public-web usage
	ObservationInternal   ObservationKind = "internal"    // an internal note or decision
)

// IsValid reports whether k is one of the known observation kinds.
func (k ObservationKind) IsValid() bool {
	switch k {
	case ObservationCompetitor, ObservationCustomer, ObservationStyleGuide,
		ObservationRegulatory, ObservationWeb, ObservationInternal:
		return true
	default:
		return false
	}
}

// ReviewVerdict is the outcome a reviewer records on a change-set.
type ReviewVerdict string

const (
	VerdictApprove ReviewVerdict = "approve"
	VerdictReject  ReviewVerdict = "reject"
)

// IsValid reports whether v is one of the known review verdicts.
func (v ReviewVerdict) IsValid() bool {
	return v == VerdictApprove || v == VerdictReject
}

// ReviewBasis names the governance rule under which a verdict was admitted.
//
// It is a vocabulary rather than a flag because the interesting question about
// a review is not "was this one particular circumstance true" but "on what
// authority did this count". Every governance variant that answers that
// differently — a quorum threshold, a delegated approver, a break-glass
// override — is a new value here, not a new column; the alternative is a row
// that accumulates one boolean per exception ever granted, where the reader has
// to know the precedence between them.
type ReviewBasis string

const (
	// BasisPeer is the ordinary rule: someone other than the author reviewed.
	// It is the default, and the only basis a self-review can never carry.
	BasisPeer ReviewBasis = "peer"

	// BasisSoloOwner admits a verdict the author recorded on their own
	// change-set because they were the workspace's owner and no other member
	// held review rights at that moment.
	BasisSoloOwner ReviewBasis = "solo_owner"
)

// IsValid reports whether b is one of the known bases. The empty string is not
// valid: a review whose basis nothing set is a review whose authority nobody
// recorded, and the merge gate must not have to guess which rule it meant.
func (b ReviewBasis) IsValid() bool {
	switch b {
	case BasisPeer, BasisSoloOwner:
		return true
	default:
		return false
	}
}

// AdmitsSelfReview reports whether this basis is one under which a change-set's
// own author may be its reviewer.
//
// The merge gate asks this rather than testing a flag, so a future basis that
// also waives the second pair of eyes is added in one place. Self-ness itself
// is never stored — it is derived from Reviewer == CreatedBy at the moment it
// is asked — so the two can never disagree.
func (b ReviewBasis) AdmitsSelfReview() bool {
	return b == BasisSoloOwner
}

// ChangeSetStatus is the lifecycle state of a change-set. merged and abandoned
// are terminal. See ValidateStatusTransition for the allowed edges.
type ChangeSetStatus string

const (
	ChangeSetDraft     ChangeSetStatus = "draft"
	ChangeSetInReview  ChangeSetStatus = "in_review"
	ChangeSetApproved  ChangeSetStatus = "approved"
	ChangeSetMerged    ChangeSetStatus = "merged"
	ChangeSetAbandoned ChangeSetStatus = "abandoned"
	// ChangeSetSuperseded is terminal: a newer change-set from the same origin
	// replaced this one before it was decided.
	ChangeSetSuperseded ChangeSetStatus = "superseded"
)

// Open reports whether a change-set of the status can still take effect.
func (s ChangeSetStatus) Open() bool { return len(allowedChangeSetTransitions[s]) > 0 }

// IsValid reports whether s is one of the known change-set statuses.
func (s ChangeSetStatus) IsValid() bool {
	switch s {
	case ChangeSetDraft, ChangeSetInReview, ChangeSetApproved,
		ChangeSetMerged, ChangeSetAbandoned, ChangeSetSuperseded:
		return true
	default:
		return false
	}
}

// OpType identifies one of the nine change-set operations (AD-021). Each op
// is self-contained: it carries an op-specific JSON payload and is re-validated
// at merge against the concept's current revision.
type OpType string

const (
	OpConceptCreate  OpType = "concept.create"
	OpConceptUpdate  OpType = "concept.update"
	OpConceptDelete  OpType = "concept.delete"
	OpTermAdd        OpType = "term.add"
	OpTermUpdate     OpType = "term.update"
	OpTermRemove     OpType = "term.remove"
	OpTermStatus     OpType = "term.status"
	OpRelationAdd    OpType = "relation.add"
	OpRelationRemove OpType = "relation.remove"
	// OpLogRelease puts in force the operations of a project's context log
	// that wait for review (LogReleasePayload). Only the server writes one:
	// ValidateOp refuses it, so no client can name operations to release.
	OpLogRelease OpType = "log.release"
)

// IsValid reports whether o is one of the nine known op types.
func (o OpType) IsValid() bool {
	switch o {
	case OpConceptCreate, OpConceptUpdate, OpConceptDelete,
		OpTermAdd, OpTermUpdate, OpTermRemove, OpTermStatus,
		OpRelationAdd, OpRelationRemove:
		return true
	default:
		return false
	}
}

// Market is a workspace-defined scope — a name plus the locales it covers (for
// example "dach" covering de-DE, de-AT, de-CH). Markets give the free validity
// tags on terms and relations a stable vocabulary.
// ErrMarketNotFound is a market id with no market in the workspace.
var ErrMarketNotFound = errors.New("market not found")

type Market struct {
	ID          string           `json:"id"`
	WorkspaceID string           `json:"workspace_id"`
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Locales     []model.LocaleID `json:"locales"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
	// Revision is replaced on every write. An update names the revision it
	// was based on, and the store refuses it when the market has changed.
	Revision string `json:"revision"`
}

// Observation attaches external evidence to a concept: a competitor's phrasing,
// customer language, a style-guide citation, a regulatory requirement. It is
// evidence, not a rule — it informs proposals and appears in the concept story
// but enforces nothing.
type Observation struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	ConceptID   string          `json:"concept_id"`
	Kind        ObservationKind `json:"kind"`
	Quote       string          `json:"quote"`
	Source      string          `json:"source"`
	URL         string          `json:"url,omitempty"`
	Locale      model.LocaleID  `json:"locale,omitempty"`
	Market      string          `json:"market,omitempty"`
	Note        string          `json:"note,omitempty"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
}

// Comment is a threaded discussion entry attached to a concept or, when
// ChangesetID is set, to a change-set under review. Resolved threads remain
// part of the concept story.
type Comment struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	ConceptID   string    `json:"concept_id"`
	ParentID    string    `json:"parent_id,omitempty"`    // threaded; empty = top-level
	ChangesetID string    `json:"changeset_id,omitempty"` // set when the thread belongs to a change-set
	Body        string    `json:"body"`
	Author      string    `json:"author"`
	CreatedAt   time.Time `json:"created_at"`
	Resolved    bool      `json:"resolved"`
}

// ConceptRevision is an immutable snapshot produced every time a concept is
// edited. Revisions form the spine of the concept story and the base against
// which a change-set op's BaseRev is validated at merge.
type ConceptRevision struct {
	WorkspaceID string          `json:"workspace_id"`
	ConceptID   string          `json:"concept_id"`
	Rev         int64           `json:"rev"`
	Snapshot    json.RawMessage `json:"snapshot"` // termtypes.Concept + relations delta
	Summary     string          `json:"summary,omitempty"`
	Actor       string          `json:"actor"`
	ChangesetID string          `json:"changeset_id,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// ChangeSet is a named, reviewable draft of edits to the concept graph. Ops accumulate in the draft; nothing touches the live
// graph until merge. It moves through draft → in_review → approved → merged,
// or is abandoned.
type ChangeSet struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Status      ChangeSetStatus `json:"status"`
	// Origin identifies the automated producer that proposes this change-set.
	// An author has one open change-set per origin: submitting a new one
	// supersedes their open one, and identical ops are idempotent. Empty for
	// change-sets a person drafts by hand. The server sets the origins it
	// reserves (ReservedOrigin); CheckOrigin refuses one from a client.
	Origin string `json:"origin,omitempty"`
	// serverOrigin records that the server set a reserved Origin.
	serverOrigin bool
	// SupersededBy is the id of the change-set that replaced this one; set
	// exactly when Status is superseded.
	SupersededBy string     `json:"superseded_by,omitempty"`
	CreatedBy    string     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	SubmittedAt  *time.Time `json:"submitted_at,omitempty"`
	MergedAt     *time.Time `json:"merged_at,omitempty"`
	MergedBy     string     `json:"merged_by,omitempty"`
	// Impact is the blast-radius summary computed when the change-set was
	// submitted. Nil while a draft, and nil when the submit-time walk did not
	// finish — readers then fall back to a live scan.
	Impact *ImpactSummary `json:"impact_summary,omitempty"`
}

// ChangeSetSummary is a change-set header with the number of ops it carries, so
// a list view reports "N changes" without reading each change-set's ops.
type ChangeSetSummary struct {
	*ChangeSet
	OpsCount int `json:"ops_count"`
}

// OpenChange is a change-set nobody has merged, rejected or abandoned, with
// everyone who wrote a part of it.
type OpenChange struct {
	*ChangeSet
	OpsCount int
	// Authors are who opened it and who wrote its operations.
	Authors []string
	// Releases reports that it releases operations of a context log. Who sent
	// those is an author too, and only the log names them.
	Releases bool
}

// ChangeSetOp is a single ordered operation within a change-set. Seq orders ops
// within a change-set; Payload carries the op-specific JSON (see the payload
// structs in changeset.go); BaseRev records the concept revision the op was
// authored against, for stale-draft conflict detection at merge.
type ChangeSetOp struct {
	WorkspaceID string          `json:"workspace_id"`
	ChangesetID string          `json:"changeset_id"`
	Seq         int64           `json:"seq"`
	Op          OpType          `json:"op"`
	Payload     json.RawMessage `json:"payload"`
	BaseRev     int64           `json:"base_rev"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`

	// from is the project whose push proposed the operation, empty when it
	// came another way (pushedFrom).
	from string
}

// ChangeSetReview records a reviewer's verdict on a change-set. The merge gate
// requires at least one approve from a reviewer other than the author
// (separation of duties) for governed change-sets.
type ChangeSetReview struct {
	WorkspaceID string        `json:"workspace_id"`
	ChangesetID string        `json:"changeset_id"`
	Reviewer    string        `json:"reviewer"`
	Verdict     ReviewVerdict `json:"verdict"`
	Comment     string        `json:"comment,omitempty"`
	// Basis is the rule under which this verdict was admitted — "peer" for an
	// ordinary review by someone else, "solo_owner" for one the author recorded
	// because they were the workspace's only eligible reviewer.
	//
	// It is written down rather than inferred because it records a circumstance
	// that no longer exists by the time anyone reads it: who *could* have
	// reviewed at that moment. A reader of the review thread, the audit trail
	// or the merge gate can tell an independently reviewed change from an
	// unreviewed one without reconstructing the membership list of that day.
	//
	// The server sets it; it is never accepted from a request body, or no
	// caller would ever choose "peer".
	Basis     ReviewBasis `json:"basis"`
	CreatedAt time.Time   `json:"created_at"`
}

// Pilot binds a change-set to a content stream so real content and real checks
// resolve through the draft (a stream-scoped shadow over the workspace graph)
// before it merges. Merging or abandoning the change-set retires the shadow.
type Pilot struct {
	WorkspaceID string    `json:"workspace_id"`
	ChangesetID string    `json:"changeset_id"`
	ProjectID   string    `json:"project_id"`
	Stream      string    `json:"stream"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}
