package venue

import (
	"time"

	"github.com/neokapi/neokapi/core/model"
)

// The types in this file are the only part of the store's vocabulary that the
// venue client and the sync converter reach for. Everything else the package
// declares (the dashboards, the translation statistics, the ContentStore
// interface and its role sub-interfaces) is the server's persistence contract
// and is read by the server alone.
//
// The distinction is worth a file: these four are the shape of content and
// decisions in transit, and the surfaces that carry content between a project
// and a venue need them without needing the store that persists them.

// StoredBlock wraps a model.Block with store metadata.
type StoredBlock struct {
	*model.Block
	ProjectID   string
	ItemName    string
	SourceID    string // format-reader-assigned ID (e.g., "tu1"); empty for blocks stored without an item
	ContentHash string
	ContextHash string
	// SourceRevision is the revision of the block's source as the store holds
	// it (SourceRevision under the project's source language), stamped when
	// the source is written. A decision's basis is graded against it.
	SourceRevision string
	StoredAt       time.Time
	UpdatedAt      time.Time
}

// Asset represents a binary asset (image, audio, video) stored in BlobStore
// with metadata tracked in the ContentStore.
type Asset struct {
	ID               string            `json:"id"`
	ProjectID        string            `json:"project_id"`
	ItemName         string            `json:"item_name"` // source file this asset belongs to
	SourceID         string            `json:"source_id"` // format-reader-assigned ID within the item
	BlobKey          string            `json:"blob_key"`  // content-addressed key in BlobStore
	MimeType         string            `json:"mime_type"`
	Filename         string            `json:"filename"` // original filename
	SizeBytes        int64             `json:"size_bytes"`
	AltText          string            `json:"alt_text"`          // extractable localized text
	Properties       map[string]string `json:"properties"`        // dimensions, duration, codec, etc.
	ProcessingStatus string            `json:"processing_status"` // none, pending, processing, processed, failed
	ProcessingHint   string            `json:"processing_hint"`   // ocr, chart-text, subtitle-extract, asr
	Stream           string            `json:"stream,omitempty"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

// AssetVariant represents a locale-specific variant of an asset.
type AssetVariant struct {
	AssetID    string            `json:"asset_id"`
	Locale     string            `json:"locale"`   // BCP-47 tag
	BlobKey    string            `json:"blob_key"` // locale-specific binary in BlobStore
	Status     string            `json:"status"`   // pending, draft, approved
	MimeType   string            `json:"mime_type"`
	SizeBytes  int64             `json:"size_bytes"`
	Properties map[string]string `json:"properties"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// UnitDecision is the server's record of one workflow decision for one unit in
// one locale variant: the wire form of core/state.UnitState plus the item that
// scopes the unit's durable identity (the same structural name recurs across
// items, so an unscoped unit key cannot be joined safely). It records the
// decision as a FACT: who, when, which rung, and the pairing it blesses by
// revision: the translation, and the source that translation was approved
// for. Freshness is derived by whoever reads it, never stored: a record is
// current while the unit's source still has the basis revision and its
// translation still has the revision.
type UnitDecision struct {
	ProjectID string `json:"project_id,omitempty"`
	Stream    string `json:"stream,omitempty"`
	// ItemName is the item whose durable identity namespace Unit lives in.
	// Empty when the decision arrived for content this store has never held.
	ItemName string `json:"item"`
	// Unit is the durable unit identity (convergence.BlockKey: the source_id
	// a stored row carries).
	Unit string `json:"unit"`
	// Variant is the locale (and optional tone/channel) in EditionKey text form.
	Variant string `json:"variant"`
	// Status is the target-ladder rung the decision lands the unit on.
	Status string `json:"status,omitempty"`
	// Revision is the revision of the translation the decision blesses
	// (model.TargetRevision; state.UnitState.Revision). Empty on a source
	// approval, which is about the source alone.
	Revision string `json:"revision,omitempty"`
	// Basis is the revision of the SOURCE the decision blessed that
	// translation for, taken under the project's source language
	// (SourceRevision). A checkout records it (state.UnitState.Basis) under
	// the key its reader filed the source by, and a push sends it as Basis
	// gives it. A revision counts inline codes with their data and
	// attributes, so a changed link target moves it. A record whose basis is
	// not the source the unit holds now is stale.
	Basis       string `json:"basis,omitempty"`
	ReviewState string `json:"reviewState,omitempty"` // approved | rejected
	DecidedBy   string `json:"by,omitempty"`          // "" human · "ai/<model>" · "agent/<client>" · server identity
	DecidedAt   string `json:"at,omitempty"`          // RFC 3339
	// Note is what the person wrote with the decision.
	Note string `json:"note,omitempty"`
	// Reasons are the reason codes the person chose for a rejection or a
	// correction (DecisionReasons), sorted. A nil list means the sender did
	// not say: a client older than the field sends none, and a store keeps
	// the reasons it holds for the same decision (CarryReasons). An empty,
	// non-nil list ("reasons": []) means the decision has no reasons.
	Reasons  []string `json:"reasons,omitzero"`
	Parked   bool     `json:"parked,omitempty"`
	Assignee string   `json:"assignee,omitempty"`
	// AgentHost is the agent host whose shell a person declared themselves in to
	// record the decision (KAPI_ACTOR=person), such as "claude-code". Absent
	// when the sender did not say: a client older than the field folds the
	// host into Note instead, and a store reads it out (SplitNote) and keeps
	// the host it holds for the same decision (CarryHost).
	AgentHost string `json:"agent_host,omitempty"`
	// GoverningFingerprint is the governing context the record's answer stands
	// under (state.UnitState.GoverningFingerprint): the voice guidance and term
	// rules in force when the decision was made, or the producer's stamp on a
	// basis. Empty on an ungoverned record and on one written before the field
	// existed.
	GoverningFingerprint string `json:"governingFingerprint,omitempty"`
	// Updated orders conflicting records for last-writer-wins reconciliation.
	Updated string `json:"updated,omitempty"`
	// VerdictAt is when the venue recorded the record's verdict (its status,
	// review state, revision and basis), by the venue's clock, in RFC 3339
	// with microseconds. A venue sets it; a producer keeps the value it last
	// read and sends it back unchanged, also when it records a verdict of its
	// own, so that the venue accepts a changed verdict only while its own is
	// still the one the producer read (RefusedNewerVerdict). Empty on a record
	// the venue has no time for, and from a producer older than the field.
	VerdictAt string `json:"verdict_at,omitempty"`
}

// MadeDecision names one decision by what it judges, what it says and when it
// was made. Two records with one name are copies of one decision, under
// whichever units they are filed.
type MadeDecision struct {
	item, variant, basis, revision, state, at string
}

// Made names the decision d records, and reports false for a record that
// neither approves nor rejects.
func (d UnitDecision) Made() (MadeDecision, bool) {
	state := d.ReviewState
	if d.CarriesVerdict() {
		state = ReviewStateApproved
	}
	at := d.DecidedAt
	if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
		at = t.UTC().Format(time.RFC3339Nano)
	}
	return MadeDecision{item: d.ItemName, variant: d.Variant, basis: d.Basis, revision: d.Revision, state: state, at: at},
		state == ReviewStateApproved || state == ReviewStateRejected
}

// Item is the document the decision was made in.
func (m MadeDecision) Item() string { return m.item }

// Verdict is what the decision says: ReviewStateApproved or ReviewStateRejected.
func (m MadeDecision) Verdict() string { return m.state }
