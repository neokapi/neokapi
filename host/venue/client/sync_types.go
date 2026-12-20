package client

import (
	"encoding/json"

	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
)

// SyncBlock carries the full block model through the sync boundary (Bowrain AD-009 Phase 7).
// Unlike BlockContent which only carries plain text, SyncBlock preserves structured
// segments with inline spans, annotations, skeleton, display hints, and metadata.
type SyncBlock struct {
	ID       string `json:"id"`
	ItemName string `json:"item_name"`
	Name     string `json:"name"`
	// Unit is the block's durable identity (model.Block.Key) — what a decision
	// and a translation are filed under. Distinct from Name, which is the
	// format's own structural address and shifts when a sibling is deleted.
	Unit         string                   `json:"unit,omitempty"`
	Type         string                   `json:"type,omitempty"`
	MimeType     string                   `json:"mime_type,omitempty"`
	Translatable bool                     `json:"translatable"`
	SourceLocale string                   `json:"source_locale,omitempty"`
	SourceStatus string                   `json:"source_status,omitempty"`
	Source       []SyncSegment            `json:"source"`
	SourceText   string                   `json:"source_text"`
	Targets      map[string][]SyncSegment `json:"targets,omitempty"`
	Properties   map[string]string        `json:"properties,omitempty"`
	Annotations  json.RawMessage          `json:"annotations,omitempty"`
	// Overlays are the block's positional, run-anchored stand-off layers
	// (segmentation, term, entity, term-candidate, qa, alignment, plugin-defined),
	// carried as the canonical overlay JSON (core/venue.MarshalBlockOverlays) so
	// a term/entity/segmentation marked in kapi survives push→store→pull. A span's
	// typed Value rides as a discriminated {"type","data"} envelope, matching the
	// annotations blob above.
	Overlays           json.RawMessage   `json:"overlays,omitempty"`
	Skeleton           json.RawMessage   `json:"skeleton,omitempty"`
	PreserveWhitespace bool              `json:"preserve_whitespace,omitempty"`
	IsReferent         bool              `json:"is_referent,omitempty"`
	DisplayHint        json.RawMessage   `json:"display_hint,omitempty"`
	ContentRef         json.RawMessage   `json:"content_ref,omitempty"`
	ConnectorData      map[string]string `json:"connector_data,omitempty"`
	ContentHash        string            `json:"content_hash,omitempty"`
}

// SyncSegment represents a segment within a SyncBlock.
type SyncSegment struct {
	ID         string            `json:"id"`
	Runs       []SyncRun         `json:"runs,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
}

// SyncRunConstraints mirrors model.RunConstraints on the sync wire.
type SyncRunConstraints struct {
	Deletable   bool `json:"deletable,omitempty"`
	Cloneable   bool `json:"cloneable,omitempty"`
	Reorderable bool `json:"reorderable,omitempty"`
}

// SyncTextRun carries a plain-text span on the sync wire.
type SyncTextRun struct {
	Text string `json:"text"`
	// NoTranslate marks text kept as written, such as a code span's contents
	// (model.TextRun.NoTranslate).
	NoTranslate bool `json:"noTranslate,omitempty"`
}

// SyncPlaceholderRun is a non-paired inline code (model.PlaceholderRun) on the sync wire.
type SyncPlaceholderRun struct {
	ID          string              `json:"id"`
	Type        string              `json:"type"`
	SubType     string              `json:"subType,omitempty"`
	Data        string              `json:"data"`
	Equiv       string              `json:"equiv"`
	Disp        string              `json:"disp,omitempty"`
	Attrs       map[string]string   `json:"attrs,omitempty"`
	Constraints *SyncRunConstraints `json:"constraints,omitempty"`
}

// SyncPcOpenRun is the opening half of a paired inline code (model.PcOpenRun) on the sync wire.
type SyncPcOpenRun struct {
	ID          string              `json:"id"`
	Type        string              `json:"type"`
	SubType     string              `json:"subType,omitempty"`
	Data        string              `json:"data"`
	Equiv       string              `json:"equiv"`
	Disp        string              `json:"disp,omitempty"`
	Attrs       map[string]string   `json:"attrs,omitempty"`
	Constraints *SyncRunConstraints `json:"constraints,omitempty"`
}

// SyncPcCloseRun is the closing half of a paired inline code (model.PcCloseRun) on the sync wire.
type SyncPcCloseRun struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	SubType string `json:"subType,omitempty"`
	Data    string `json:"data"`
	Equiv   string `json:"equiv,omitempty"`
}

// SyncSubRun is a sub-flow run (model.SubRun) on the sync wire, referencing a nested content unit.
type SyncSubRun struct {
	ID    string `json:"id"`
	Ref   string `json:"ref"`
	Equiv string `json:"equiv"`
}

// SyncPluralRun carries a plural-form run (model.PluralRun) on the sync wire.
// Forms maps ICU plural-category strings (e.g. "one", "other") to run sequences.
type SyncPluralRun struct {
	Pivot string               `json:"pivot"`
	Forms map[string][]SyncRun `json:"forms"`
}

// SyncSelectRun carries a select/switch run (model.SelectRun) on the sync wire.
// Cases maps case-key strings to run sequences.
type SyncSelectRun struct {
	Pivot string               `json:"pivot"`
	Cases map[string][]SyncRun `json:"cases"`
}

// SyncRun is the discriminated-union inline-content primitive on
// the sync wire. Exactly one of the pointer fields is non-nil per
// record.
type SyncRun struct {
	Text    *SyncTextRun        `json:"text,omitempty"`
	Ph      *SyncPlaceholderRun `json:"ph,omitempty"`
	PcOpen  *SyncPcOpenRun      `json:"pcOpen,omitempty"`
	PcClose *SyncPcCloseRun     `json:"pcClose,omitempty"`
	Sub     *SyncSubRun         `json:"sub,omitempty"`
	Plural  *SyncPluralRun      `json:"plural,omitempty"`
	Select  *SyncSelectRun      `json:"select,omitempty"`
}

// SyncTerm carries terminology entries through the sync boundary.
type SyncTerm struct {
	ConceptID    string                `json:"concept_id"`
	SourceTerm   string                `json:"source_term"`
	SourceLocale string                `json:"source_locale"`
	Translations []SyncTermTranslation `json:"translations,omitempty"`
	Definition   string                `json:"definition,omitempty"`
	Domain       string                `json:"domain,omitempty"`
	Properties   map[string]string     `json:"properties,omitempty"`
	Status       string                `json:"status,omitempty"`
}

// SyncTermTranslation is a single term translation for a locale.
type SyncTermTranslation struct {
	Text   string `json:"text"`
	Locale string `json:"locale"`
	Status string `json:"status,omitempty"`
}

// SyncMedia carries media asset metadata through the sync boundary.
type SyncMedia struct {
	ID        string `json:"id"`
	ItemName  string `json:"item_name"`
	MimeType  string `json:"mime_type"`
	Filename  string `json:"filename"`
	AltText   string `json:"alt_text,omitempty"`
	SizeBytes int64  `json:"size_bytes"`
	BlobKey   string `json:"blob_key,omitempty"`
	// SourceID is the asset's durable name within its item — for a packaged
	// format, the path inside the archive the asset replaces. A write-out reads
	// it to know WHERE the variant goes, so a pull that carried everything else
	// about an asset and not this one still could not use what it was sent.
	SourceID      string            `json:"source_id,omitempty"`
	Locale        string            `json:"locale,omitempty"`
	SourceMediaID string            `json:"source_media_id,omitempty"`
	Properties    map[string]string `json:"properties,omitempty"`
}

// RichPullResponse is the response from a rich pull (Bowrain AD-009 Phase 7).
// It carries full content (blocks, terms, media) instead of change log entries.
type RichPullResponse struct {
	Cursor  int64       `json:"cursor"`
	HasMore bool        `json:"has_more"`
	Blocks  []SyncBlock `json:"blocks"`
	Terms   []SyncTerm  `json:"terms,omitempty"`
	Media   []SyncMedia `json:"media,omitempty"`

	// Contexts is the project's collections, each carrying its owner. Unlike
	// the other content types this one is not cursor-driven: the declared
	// context is small and always current, so every page carries it rather
	// than replaying changes to it. A recipe-owned entry is descriptive here —
	// the client reads it and leaves the local governance alone, because
	// kapi.yaml is the authority for it.
	Contexts []*pb.SyncContextEntry `json:"contexts,omitempty"`

	// Decisions is the project's decision ledger: the latest workflow
	// decision per (item, unit, variant), with decider identity, time, and
	// the pairing each decision blesses, by revision. It is not driven by the
	// content cursor. A pull that sends no ledger position gets the whole
	// ledger on every page; one that sends a position gets the records
	// written since it (DecisionsPosition). The client reconciles either
	// last-writer-wins into its working store, where `kapi commit` remains
	// the only door into the git-tracked record.
	Decisions []venue.UnitDecision `json:"decisions,omitempty"`

	// DecisionsPosition answers a pull that sent decisions_since: Decisions
	// then holds only the records written since that position, and this is
	// the position to ask from on the next page and the next pull. Zero when
	// the pull sent none, or when the server answered with the whole ledger
	// and no position, as a server that predates the field does.
	DecisionsPosition int64 `json:"decisions_position,omitempty"`

	// Ref is the server's freshness ref for this stream. A pointer because a
	// server too old to publish one and a server publishing an empty one are
	// different facts: the first says nothing, the second says its governance
	// is empty, and a client that conflated them would clear a cached ref on
	// contact with a server that never mentioned it.
	Ref *ref.Ref `json:"ref,omitempty"`

	// At names the release tag the page was read at, when the pull asked for
	// one (?at=). A server that does not know the parameter serves the live
	// stream and leaves At empty, so a client that asked for a tag reads an
	// empty At as a refusal rather than writing live translations as pinned
	// ones.
	At string `json:"at,omitempty"`
}
