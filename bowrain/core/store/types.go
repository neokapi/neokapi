// Package store defines the ContentStore interface and domain types
// for versioned content persistence.
package store

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/venue"
)

const (
	// MaxBlocksPerRequest limits the number of blocks in a single sync push request.
	MaxBlocksPerRequest = 10000

	// DefaultBlockLimit is the default limit for block queries.
	DefaultBlockLimit = 10000
)

// Project represents a localization project in the store.
type Project struct {
	ID                    string            `json:"id"`
	Name                  string            `json:"name"`
	DefaultSourceLanguage model.LocaleID    `json:"default_source_language"`
	TargetLanguages       []model.LocaleID  `json:"target_languages"`
	TargetLanguageMode    string            `json:"target_language_mode"`
	DefaultStream         string            `json:"default_stream,omitempty"`
	DashboardVisibility   string            `json:"dashboard_visibility"`
	Properties            map[string]string `json:"properties,omitempty"`
	WorkspaceID           string            `json:"workspace_id,omitempty"`
	// ConvergePolicy is the server-side continuous-convergence policy
	// (on-push | manual): whether a completed push starts a convergence run on
	// the server's own clock. Empty is treated as on-push (the connected default).
	ConvergePolicy string `json:"converge_policy,omitempty"`
	// ContextKey is the key the project's context is recorded under
	// (workspace.ProjectKey), which a checkout connecting to the project
	// adopts as its recipe's id. The server mints it when the project is
	// created (MintContextKey); a create may name it, as a checkout creating
	// the project from its recipe does.
	ContextKey string     `json:"context_key,omitempty"`
	Archived   bool       `json:"archived"`
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Convergence-policy values for a server-side project (Project.ConvergePolicy).
const (
	ConvergePolicyOnPush = "on-push"
	ConvergePolicyManual = "manual"
)

// NormalizeConvergePolicy defaults an empty or unrecognized policy to on-push
// (the connected-project default), so stored rows always carry a canonical
// value.
func NormalizeConvergePolicy(v string) string {
	if v == ConvergePolicyManual {
		return ConvergePolicyManual
	}
	return ConvergePolicyOnPush
}

// Item represents a file or data object within a project.
type Item struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	Name         string `json:"name"`
	Format       string `json:"format"`
	ItemType     string `json:"item_type"`
	CollectionID string `json:"collection_id,omitempty"`
	// BlockIndex and PreviewHTML are for StoreItem. A read of the item leaves
	// them empty (ItemStore.ItemPreview).
	BlockIndex  string            `json:"block_index"`
	PreviewHTML string            `json:"preview_html,omitempty"`
	Properties  map[string]string `json:"properties,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`

	// NamesBlocksByKey says of a fresh read that each block's name is a key of
	// the file, as in a JSON catalog, and not its place (ReplaceItem). It is not
	// stored.
	NamesBlocksByKey bool `json:"-"`
}

// ItemPreview is how an item was drawn when it was stored.
type ItemPreview struct {
	// HTML is the document as a page, and BlockIndex its blocks as JSON, for an
	// item stored without a page.
	HTML, BlockIndex string
}

// Item.Properties keys this server assigns meaning to. Everything else in the
// map is a producer's own and is stored untouched.
const (
	// ItemPropSourcePath identifies the source file of a generated item. For
	// example, a KBF catalog extracted from App.tsx retains its App.kbf.json item
	// identity while the UI can display App.tsx as its source. Omitted when the
	// item is its own source.
	ItemPropSourcePath = "source_path"
)

// BlockQuery filters blocks when listing or searching.
type BlockQuery struct {
	ProjectID     string
	Stream        string          // Stream name (empty defaults to "main")
	ItemName      string          // Filter by item name
	IDs           []string        // Filter by block IDs
	ContentHash   string          // Filter by content hash
	Translatable  *bool           // Filter by translatable flag
	HasTarget     *model.LocaleID // Filter blocks that have a target for this locale
	MissingTarget *model.LocaleID // Filter blocks missing a target for this locale

	// TargetLocale scopes the per-locale filters: the Status bucket and the
	// target side of Text. It names a locale-only target variant ("fr"), the
	// variant the editor writes. Empty leaves both filters source-only.
	TargetLocale string
	// Status keeps only blocks whose TargetLocale target sits in one bucket:
	// BlockStatusNotStarted, BlockStatusDraft, BlockStatusTranslated or
	// BlockStatusEstablished. Empty keeps every bucket.
	Status string
	// Text keeps only blocks whose source text, or whose TargetLocale target
	// text, contains it case-insensitively. Source matching is per run, so a
	// substring spanning an inline-code boundary does not match.
	Text string
	// TextAny keeps only blocks whose source text contains at least one of
	// its strings, case-insensitively and per run as Text matches. Empty
	// keeps every block. A caller that matches a pattern rule passes the
	// rule's words (profile.PatternWords) to read only the candidates.
	TextAny []string

	// Order says how a page is sorted. Empty is the keyset order, by id, which
	// is what a walk needs: AfterID and BeforeID are cursors over that order,
	// and a walk starts with neither set. BlockOrderDocument sorts by the
	// position each block holds in its item, which is how a surface listing a
	// file has to read it.
	//
	// The two do not combine. An id cursor set alongside document order is read
	// as the cursor, because a page ordered by anything but the cursor's own
	// key would visit a block twice or not at all; EachBlockBatch clears the
	// field for the same reason. A DocumentBefore or DocumentAfter cursor
	// already reads in document order and needs no Order to say so.
	//
	// OrderingOf resolves the field and the cursors into the one order a query
	// is read in, so the stores cannot disagree about it.
	Order string

	Limit  int // Max results (0 = no limit)
	Offset int // Pagination offset

	// AfterID is a keyset cursor for scanning blocks in ID order. It avoids the
	// increasing query cost of Offset and keeps row updates from shifting page
	// boundaries. Use EachBlockBatch to bound memory use during project scans.
	AfterID string

	// BeforeID is the same keyset cursor pointing the other way: the blocks
	// whose id sorts before the one it names, nearest first. A surface asking
	// "what precedes this block" pairs `BeforeID` with `Limit: 1` and pays for
	// one row, where a scan from the start of the item pays for the item.
	//
	// Results still arrive in ascending id order, so a caller can hand them to
	// the same projection an AfterID page goes through.
	BeforeID string

	// DocumentBefore and DocumentAfter are the cursor a reader wants: they name
	// a block id, and keep the blocks of the same item that sit before or after
	// it in the order the document reads. Block ids are minted when content is
	// pushed, so the id cursors above name the block's id neighbours, which on
	// a file stored in an order other than its reading order are two different
	// paragraphs.
	//
	// The coordinate is the pair a document listing sorts by, (position, id),
	// and the store resolves it from the named block itself. A surface asking
	// "what precedes this unit" pays for the window it asked for plus the
	// anchor's own row, wherever the block sits in a file of any size.
	//
	// The window arrives in document order on both sides, so the two lists and
	// the unit between them read as the document does.
	DocumentBefore string
	DocumentAfter  string
}

// BlockOrderDocument lists blocks in the order their item is read: the position
// a push declared for each, and the id for a block nothing has placed. Block ids
// are minted when content is pushed, so a listing left in id order showed a
// file in the order it happened to be stored.
const BlockOrderDocument = "document"

// The per-locale status buckets a block falls into, as the editor names them.
// They partition the translatable blocks of a query: every block sits in
// exactly one for a given locale.
const (
	// BlockStatusNotStarted is a locale with no target text.
	BlockStatusNotStarted = "not-started"
	// BlockStatusDraft is unrevised content: a draft rung, the legacy
	// block-global draft flag, or machine/pseudo provenance with no rung.
	BlockStatusDraft = "draft"
	// BlockStatusTranslated is committed content awaiting review.
	BlockStatusTranslated = "translated"
	// BlockStatusEstablished is content a person reviewed and let stand.
	BlockStatusEstablished = "established"
)

// BlockStatusBuckets lists the buckets in ladder order.
func BlockStatusBuckets() []string {
	return []string{BlockStatusNotStarted, BlockStatusDraft, BlockStatusTranslated, BlockStatusEstablished}
}

// BlockCounts summarizes a BlockQuery for one locale without hydrating a
// single block. Total and Translatable count the blocks the query's
// non-status filters keep; the four buckets partition Translatable by the
// query's TargetLocale, so they sum to it.
type BlockCounts struct {
	Total        int
	Translatable int
	NotStarted   int
	Draft        int
	Translated   int
	Established  int
}

// PendingReviewRef names one (block, locale) pair awaiting review, with the
// collection its item belongs to so a queue row can be grouped and filtered
// without a second source for the pairing.
type PendingReviewRef struct {
	BlockID  string `json:"block_id"`
	ItemName string `json:"item_name"`
	Locale   string `json:"locale"`
	// CollectionID identifies the collection of the block's item. It is empty
	// for ungrouped items and items without a row in the selected stream. The
	// queue includes both cases in the ungrouped bucket.
	CollectionID string `json:"collection_id"`
}

// PendingReviewKey names one waiting translation and its place in document
// order: its item, its block's position there, the block and the locale.
type PendingReviewKey struct {
	ItemName string
	Position int
	BlockID  string
	Locale   string
}

// PendingReviewPager reads the waiting translations a PendingReviewQuery
// selects by key instead of by offset, so a translation decided between two
// pages moves no other out of sight. A query's Limit and Offset are not read.
type PendingReviewPager interface {
	// CountPendingReviewByLocale counts them by locale. A locale with none is
	// absent.
	CountPendingReviewByLocale(ctx context.Context, q PendingReviewQuery) (map[string]int, error)
	// PendingReviewAfter returns up to limit of them in document order, after
	// the key when there is one.
	PendingReviewAfter(ctx context.Context, q PendingReviewQuery, after *PendingReviewKey, limit int) ([]PendingReviewKey, error)
}

// PreReview is advice on one translation: the score a reviewer that decides
// nothing (an agent) gives it and the reasons for the score, recorded against
// the translation's revision. A person reviewing reads it beside the
// translation for as long as it judges the translation as it stands.
type PreReview struct {
	BlockID string `json:"block_id"`
	Locale  string `json:"locale"`
	// Score is from 0 to 100.
	Score int `json:"score"`
	// Reviewer names who advised: agent/<client> for an agent.
	Reviewer string   `json:"reviewer"`
	Reasons  []string `json:"reasons,omitempty"`
	// Revision is the revision of the translation the advice judged.
	Revision string    `json:"revision"`
	At       time.Time `json:"at"`
}

// PendingReviewQuery scopes one page of the review queue.
type PendingReviewQuery struct {
	ProjectID string
	Stream    string
	// Locales narrows to these target locales; empty imposes no constraint.
	Locales []string
	// CollectionID narrows the queue to the items of one collection. Nil
	// imposes no constraint; a non-nil empty string selects the items belonging
	// to no collection, the ungrouped bucket the dashboard rollups also name.
	// A pointer rather than a string because the empty collection is a scope,
	// not the absence of one.
	CollectionID *string
	// ItemName and BlockID narrow the queue to one item, and to one block.
	// Empty imposes no constraint.
	ItemName string
	BlockID  string
	// ExcludeCollections leaves out the items of these collections: the
	// source-only ones, whose content has no target language.
	ExcludeCollections []string
	// ContentKeys, when set, keeps the blocks whose content key is one of
	// these: a block set, such as the blocks of a pinned collection. A
	// caller with an empty set asks nothing of the store.
	ContentKeys []string
	// CoAuthored and DirectedBy narrow the queue as they narrow the review
	// deck (ReviewDeckQuery.CoAuthored).
	CoAuthored string
	DirectedBy string
	// SelfReviewedBy leaves out what this member self-reviewed, as
	// ReviewDeckQuery.SelfReviewedBy does.
	SelfReviewedBy string
	Limit          int
	Offset         int
}

// Version represents a named snapshot of project state.
type Version struct {
	ID          string    `json:"id"`
	ProjectID   string    `json:"project_id"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	BlockCount  int       `json:"block_count"`
	CreatedAt   time.Time `json:"created_at"`
}

// VersionDiff describes the differences between two versions.
type VersionDiff struct {
	FromVersion string
	ToVersion   string
	Changes     []BlockChange
}

// ChangeType describes what changed between versions.
type ChangeType string

const (
	ChangeAdded    ChangeType = "added"
	ChangeRemoved  ChangeType = "removed"
	ChangeModified ChangeType = "modified"
)

// BlockChange describes a single block change between versions.
type BlockChange struct {
	BlockID    string     `json:"block_id"`
	ChangeType ChangeType `json:"change_type"`
	OldHash    string     `json:"old_hash,omitempty"` // Empty for added blocks
	NewHash    string     `json:"new_hash,omitempty"` // Empty for removed blocks
}

// ---------------------------------------------------------------------------
// Collections
// ---------------------------------------------------------------------------

// CollectionKind controls how a collection is populated.
type CollectionKind string

const (
	// CollectionUploaded allows ad-hoc file uploads and manual item creation.
	CollectionUploaded CollectionKind = "uploaded"
	// CollectionConnected is linked to integration connectors; no manual upload.
	CollectionConnected CollectionKind = "connected"
)

// Collection groups items within a project. A non-empty Stream restricts
// visibility to that stream.
//
// Owner determines who may modify the collection. Collections created through
// the web hub, editor or connectors are workspace-owned. Collections declared
// in a project recipe and synchronized by push are recipe-owned.
type Collection struct {
	ID              string            `json:"id"`
	ProjectID       string            `json:"project_id"`
	Name            string            `json:"name"`
	Kind            CollectionKind    `json:"kind"`
	ItemLabel       string            `json:"item_label"` // e.g. "item", "page", "post", "document"
	IsDefault       bool              `json:"is_default"`
	Stream          string            `json:"stream,omitempty"`           // empty = project-wide
	ConnectorConfig map[string]string `json:"connector_config,omitempty"` // connector type + settings

	// Context is the point this collection's content occupies in the project's
	// context space: axis → value, as the recipe declares under `context:`.
	// Empty for a workspace-owned collection, which sits at no declared point.
	Context map[string]string `json:"context,omitempty"`

	// Owner is "recipe" or "workspace" (core/venue.ContextOwner*). It
	// arrives as a protocol field on the pushed context entry and is stored
	// verbatim: every later ownership decision is a lookup of this field, not a
	// rule reconstructed from how the row happens to look.
	Owner string `json:"owner,omitempty"`

	// ContextHash is the hash of the context entry this row was reconciled
	// from (core/venue.ComputeContextEntryHash). It is what makes a
	// re-push idempotent: an entry arriving with an unchanged hash leaves the
	// row and its UpdatedAt untouched.
	ContextHash string `json:"context_hash,omitempty"`

	// Preview is where this collection's strings can be read in place: the
	// component explorer or running site that shows them as a reader sees
	// them. Declared per collection because a repository publishes one per
	// surface it ships, and carried on the context entry with the coordinates
	// and the voice. Empty when the recipe declares none, which is how a
	// reviewer decides to offer document reading only.
	//
	// PreviewKind says how a view is found within that host. A kind this
	// server does not recognise is stored and served unchanged: what can be
	// read is the client's judgement, not the store's.
	PreviewKind string `json:"preview_kind,omitempty"`
	PreviewURL  string `json:"preview_url,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CollectionConfigSourceOnly is the ConnectorConfig key a recipe's
// `source_only: true` collection is stored under, set to "true". Its items have
// no target language: the platform drafts no translation of them, counts no
// translation as missing, and deals none for review.
const CollectionConfigSourceOnly = "source_only"

// CollectionConfigPriority is the ConnectorConfig key a collection's review
// priority is stored under: "high" or "low". Absent is normal.
const CollectionConfigPriority = "priority"

// Priority is the collection's review priority: "high", "normal" or "low".
func (c *Collection) Priority() string {
	if c == nil {
		return "normal"
	}
	switch p := c.ConnectorConfig[CollectionConfigPriority]; p {
	case "high", "low":
		return p
	}
	return "normal"
}

// SourceOnly reports whether the collection's content has no target language.
func (c *Collection) SourceOnly() bool {
	return c != nil && c.ConnectorConfig[CollectionConfigSourceOnly] == "true"
}

// ---------------------------------------------------------------------------
// Streams
// ---------------------------------------------------------------------------

// Stream represents a named branch of content within a project.
// Every project has a "main" stream. Additional streams branch
// from a parent stream at a specific cursor position (copy-on-write).
// Everyone who can open the project can see each of its streams.
type Stream struct {
	ProjectID   string            `json:"project_id"`
	Name        string            `json:"name"`           // "main", "v2.0", "feature/new-ui"
	Kind        StreamKind        `json:"kind,omitempty"` // "" for main and branch streams; StreamKindOverlay for a preview push's overlay
	Parent      string            `json:"parent"`         // parent stream name; empty for "main"
	BaseCursor  int64             `json:"base_cursor"`    // cursor in parent at branch point
	Archived    bool              `json:"archived"`
	Locked      bool              `json:"locked"`               // when true, no further content changes are allowed
	LockedBy    string            `json:"locked_by,omitempty"`  // user who locked the stream
	LockedAt    *time.Time        `json:"locked_at,omitempty"`  // when the stream was locked
	Description string            `json:"description"`          // human-readable purpose
	Properties  map[string]string `json:"properties,omitempty"` // extensible metadata (voice bindings, etc.)
	CreatedAt   time.Time         `json:"created_at"`
	CreatedBy   string            `json:"created_by"`
	// CopiedState says which state of its parent a branch copied. A merge
	// compares the parent with it. Only the store reads and writes it.
	CopiedState string `json:"-"`
}

// StreamRetired is the reserved stream value that holds the content of retired
// items: the blocks, translations, notes and history of a file the source no
// longer has (PushApplier.RetireItems). It names no stream. No row of the
// streams table carries it, no request may name it (ReservedStream), and a
// read of main or of any other stream does not see it. The item's own row
// stays on main, marked retired, and anchors the decisions recorded on it.
//
// Git refuses "~" in a branch name, so a stream named after a branch never
// equals it.
const StreamRetired = "~retired"

// ErrReservedStream answers a request that names StreamRetired as a stream.
var ErrReservedStream = refusal.New("the stream name \"" + StreamRetired + "\" is reserved")

// ReservedStream reports whether name is a value no stream may have.
func ReservedStream(name string) bool { return name == StreamRetired }

// StreamKind says what a stream is for. It is set when the stream is created
// and never changes.
type StreamKind string

// StreamKindOverlay is an overlay stream (#4487, core/venue.OverlayOrigin):
// it holds what a preview push wrote over its parent, and nothing in it is
// drafted by an AI provider. Main and branch streams have the empty kind.
const StreamKindOverlay StreamKind = "overlay"

// IsOverlay reports whether the stream is an overlay. A nil stream is not.
func (s *Stream) IsOverlay() bool { return s != nil && s.Kind == StreamKindOverlay }

// The stream properties that hold an overlay's origin. The preview that
// creates the overlay sets them, and they never change.
const (
	StreamPropertyOriginKind = StreamPropertyOverlayPrefix + "origin_kind"
	StreamPropertyOriginRef  = StreamPropertyOverlayPrefix + "origin_ref"
)

// StreamPropertyBranchedAt is the stream property the store keeps
// Stream.CopiedState in. The stream API refuses to set it.
const StreamPropertyBranchedAt = "branched_at"

// StreamPropertyOverlayPrefix begins every stream property the server keeps
// for an overlay. The stream API refuses to set one.
const StreamPropertyOverlayPrefix = "overlay_"

// Origin returns where an overlay came from: a pull request, a merge
// request, or a named preview. Any other stream has the zero origin.
func (s *Stream) Origin() venue.OverlayOrigin {
	if !s.IsOverlay() {
		return venue.OverlayOrigin{}
	}
	return venue.OverlayOrigin{Kind: s.Properties[StreamPropertyOriginKind], Ref: s.Properties[StreamPropertyOriginRef]}
}

// SetOrigin records an overlay's origin in its properties.
func (s *Stream) SetOrigin(o venue.OverlayOrigin) {
	if s.Properties == nil {
		s.Properties = map[string]string{}
	}
	s.Properties[StreamPropertyOriginKind] = o.Kind
	if o.Ref != "" {
		s.Properties[StreamPropertyOriginRef] = o.Ref
	}
}

// ContentModel returns the highest content model (core/venue.ContentModelEpoch)
// a push stored in the stream, and 0 for a stream that records none.
func (s *Stream) ContentModel() int {
	if s == nil {
		return 0
	}
	n, err := strconv.Atoi(s.Properties[venue.ContentModelEpochProperty])
	if err != nil {
		return 0
	}
	return n
}

// ---------------------------------------------------------------------------
// Stream Tags
// ---------------------------------------------------------------------------

// StreamTagKind classifies stream tags.
type StreamTagKind string

const (
	TagKindMerge     StreamTagKind = "merge"
	TagKindRelease   StreamTagKind = "release"
	TagKindMilestone StreamTagKind = "milestone"
	TagKindCustom    StreamTagKind = "custom"
)

// StreamTag is an immutable marker pinned to a point in a stream's change log.
type StreamTag struct {
	ID        string            `json:"id"`
	ProjectID string            `json:"project_id"`
	Stream    string            `json:"stream"`
	Name      string            `json:"name"`
	Kind      StreamTagKind     `json:"kind"`
	Cursor    int64             `json:"cursor"`
	Metadata  map[string]string `json:"metadata,omitempty"`
	CreatedBy string            `json:"created_by"`
	CreatedAt time.Time         `json:"created_at"`
	// Snapshot reports that the tag holds a copy of its stream's translated
	// blocks as they stood when it was made (TagSnapshotStore), so a pull at
	// the tag gives the same translations however the stream moves on. Only a
	// release tag holds one.
	Snapshot bool `json:"snapshot"`
}

// ErrStreamLocked is returned when a write operation is attempted on a locked stream.
var ErrStreamLocked = errors.New("stream is locked")

// MergeOptions controls stream merge behavior.
type MergeOptions struct {
	// DryRun when true returns the diff without applying changes.
	DryRun bool
}

// MergeResult describes the outcome of a stream merge.
type MergeResult struct {
	MergedBlocks   int           `json:"merged_blocks"`
	AddedBlocks    int           `json:"added_blocks"`
	ModifiedBlocks int           `json:"modified_blocks"`
	RemovedBlocks  int           `json:"removed_blocks"`
	Changes        []BlockChange `json:"changes,omitempty"`
}

// StreamDiff is how a stream and its parent differ, as both are now.
type StreamDiff struct {
	StreamName string `json:"stream_name"`
	ParentName string `json:"parent_name"`
	// Added, Modified and Removed count every difference, and Changes lists some
	// of them: by document, in reading order, a text before its translations.
	Added    int            `json:"added"`
	Modified int            `json:"modified"`
	Removed  int            `json:"removed"`
	Changes  []StreamChange `json:"changes"`
}

// StreamChange is a text or a translation that reads differently in a stream and
// its parent. ChangeAdded is one that only the stream has, and ChangeRemoved one
// that only the parent has. A text that one of them lacks is one change, whatever
// translations it has.
type StreamChange struct {
	ChangeType ChangeType `json:"change_type"`
	// Place is the address in the stream, and in the parent for what the stream
	// does not have.
	Place passage.Address `json:"place"`
	// Locale is the language of a translation, empty for the text itself.
	Locale string `json:"locale,omitempty"`
	// Source is the text, and Text the translation when the change is about one:
	// both as the stream has them, or as the parent does when only that has them.
	Source []model.Run `json:"source"`
	Text   []model.Run `json:"text,omitempty"`
	// Was is what the parent says where the two differ.
	Was []model.Run `json:"was,omitempty"`
}

// ---------------------------------------------------------------------------
// Change Log (incremental sync)
// ---------------------------------------------------------------------------

// BlockHistoryEntry represents a single historical change to a block's translation.
// JSON `codedText` is preserved on the wire for client compatibility; the Go field
// is named `Coded` to stay clear of the RFC 0001 Phase 2 acceptance grep.
type BlockHistoryEntry struct {
	Seq           int64  `json:"seq"`
	ChangeType    string `json:"changeType"`
	Text          string `json:"text"`
	Coded         string `json:"codedText"`
	Origin        string `json:"origin"`
	Author        string `json:"author"`
	ActorRole     string `json:"actorRole,omitempty"`
	EditReason    string `json:"editReason,omitempty"`
	CorrelationID string `json:"correlationId,omitempty"`
	// Basis is the revision of the edition the translation was made from, as
	// the edition recorded it when this entry was written
	// (model.Edition.Derived), and BasisFrom that edition's key in text form
	// ("" for the edition the document is written in). Basis is empty when
	// the translation recorded no derivation.
	Basis     string    `json:"basis,omitempty"`
	BasisFrom string    `json:"basisFrom,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// ChangeEntry represents a single entry in the append-only change log.
type ChangeEntry struct {
	Seq         int64     `json:"seq"`
	BlockID     string    `json:"block_id"`
	ChangeType  string    `json:"change_type"`      // source_added, source_modified, source_removed, target_added, target_modified, target_removed
	Locale      string    `json:"locale,omitempty"` // Empty for source changes
	ContentHash string    `json:"content_hash,omitempty"`
	LoggedAt    time.Time `json:"logged_at"`
}

// ChangeSet is the result of a GetChanges query.
type ChangeSet struct {
	Changes   []ChangeEntry `json:"changes"`
	NewCursor int64         `json:"new_cursor"` // Latest seq in this batch
	HasMore   bool          `json:"has_more"`   // True if more changes exist beyond this batch
}

// ---------------------------------------------------------------------------
// Assets (binary media content, Bowrain AD-007)
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Block Statistics (lightweight projection for dashboard queries)
// ---------------------------------------------------------------------------

// BlockStatRow is a lightweight projection of a block for dashboard aggregation.
// It avoids full deserialization of source segments, target segments, properties,
// and annotations. Only the fields needed for word/block counting are included.
type BlockStatRow struct {
	ItemName      string   // which item (file) this block belongs to
	Translatable  bool     // whether the block is translatable
	SourceWords   int      // word count from source text
	TargetLocales []string // locales that have non-empty target translations
	// ApprovedLocales is the subset of TargetLocales whose stored target carries
	// a review decision (Edition.Status at reviewed or above on the lifecycle
	// ladder). Used to derive per-locale ship states without deserializing runs.
	ApprovedLocales []string
}

// ItemBlockTotals is one item's block count and the source words of its
// translatable blocks.
type ItemBlockTotals struct {
	Blocks int
	Words  int
}

// BlockHashRow is a block's identity and hash columns: what a sync tree or an
// item hash is folded from.
type BlockHashRow struct {
	ItemName       string
	ID             string
	SourceID       string
	ContentHash    string
	ContextHash    string
	SourceRevision string
	// LayoutHash is the PropLayoutHash property: the file's, whichever source
	// the row holds.
	LayoutHash   string
	Translatable bool
	// Position is the block's place in its document, counted from 1, and zero
	// for a block no push or upload has placed (BlockStore.SetBlockOrder).
	Position int
	// Pushed is the version the block's file held in the last push that read
	// it, nil when no push recorded one. It differs from the fields above
	// once somebody changed the block's source on the server.
	Pushed *BlockVersion
	// Gone says the block's file no longer holds it. The stream keeps the
	// block because its source was changed on the server.
	Gone bool
}

// Stored is the version the row's own columns name.
func (r BlockHashRow) Stored() BlockVersion {
	return BlockVersion{
		ContentHash: r.ContentHash, ContextHash: r.ContextHash,
		SourceRevision: r.SourceRevision, LayoutHash: r.LayoutHash, Translatable: r.Translatable,
	}
}

// Key is the block's durable key: its source id, or its row id for a block
// stored before durable keying.
func (r BlockHashRow) Key() string {
	if r.SourceID != "" {
		return r.SourceID
	}
	return r.ID
}

// ---------------------------------------------------------------------------
// Translation Dashboard Statistics
// ---------------------------------------------------------------------------

// TranslationDashboardStats holds aggregated translation metrics for a project.
//
// ItemStats can contain a page selected by limit/offset and sort/dir. ItemTotal
// is the full count, allowing clients to display page progress. Without a limit,
// the endpoint returns all items and ItemTotal equals len(ItemStats).
type TranslationDashboardStats struct {
	LocaleStats []LocaleTranslationStats `json:"locale_stats"`
	ItemStats   []ItemTranslationStats   `json:"item_stats"`
	ItemTotal   int                      `json:"item_total"`

	// ItemBase is the common directory prefix of items in scope, including a
	// trailing slash, or empty if there is no common prefix. Consumers display
	// item names relative to it. It is computed over the full scope so it stays
	// stable across pagination and sorting.
	ItemBase string `json:"item_base,omitempty"`

	CollectionStats    []CollectionTranslationStats `json:"collection_stats"`
	TotalBlocks        int                          `json:"total_blocks"`
	TranslatableBlocks int                          `json:"translatable_blocks"`
	TotalSourceWords   int                          `json:"total_source_words"`
}

// LocaleTranslationStats holds translation progress for a single target locale.
//
// ApprovedBlocks, FailingChecks, and ShipState are additive extensions: older
// consumers ignore them, and producers that do not compute checks (the
// convergence derive path) leave FailingChecks at 0 and ShipState empty (the
// field is then omitted from JSON).
type LocaleTranslationStats struct {
	Locale           string  `json:"locale"`
	DisplayName      string  `json:"display_name,omitempty"`
	TranslatedBlocks int     `json:"translated_blocks"`
	TotalBlocks      int     `json:"total_blocks"`
	TranslatedWords  int     `json:"translated_words"`
	TotalWords       int     `json:"total_words"`
	Percentage       float64 `json:"percentage"`
	// ApprovedBlocks counts translatable blocks whose target for this locale
	// carries a review decision (Edition.Status established).
	ApprovedBlocks int `json:"approved_blocks"`
	// FailingChecks counts translated blocks whose target for this locale fails
	// the project's ship gate: a rule-based check with error severity, OR a
	// terminology violation (a forbidden/competitor term used, or a mandated preferred/
	// approved rendering missing). Only computed for locales at full coverage in
	// some scope (checks cannot promote an under-covered locale, so the expensive
	// pass is skipped below the coverage gate).
	FailingChecks int `json:"failing_checks"`
	// SameTextBlocks counts the FailingChecks whose only failure is that the
	// translation is its source's text. The public ship manifest reads it, and
	// it is not serialized.
	SameTextBlocks int `json:"-"`
	// FoundByNewChecks counts the FailingChecks that began to fail when the
	// checks changed and have not passed since. The gate events leave them out,
	// and it is not serialized.
	FoundByNewChecks int `json:"-"`
	// TermsNotCheckedBlocks counts translated blocks in a locale terms govern that
	// have no terminology result, such as a target whose only run is an inline
	// code. Like FailingChecks it withholds the scope from shipping, and it is
	// attributed only to locales at full coverage in some scope. Additive:
	// producers that do not grade terminology leave it 0 (omitted from JSON).
	TermsNotCheckedBlocks int `json:"terms_not_checked_blocks,omitempty"`
	// StaleBlocks counts this scope's (block, locale) pairs whose recorded
	// decision blessed source wording the block no longer carries, found by comparing the basis
	// the decision names with the block's current content hash. A stale pair
	// withholds the scope from shipping whether or not any coverage bar was
	// declared (see DeriveShipState). Additive: producers that do not grade the
	// basis leave it 0 (omitted from JSON).
	StaleBlocks int `json:"stale_blocks,omitempty"`
	// StaleAwaitingDraftBlocks and StaleAwaitingReviewBlocks split StaleBlocks
	// by what the pair is waiting on, and sum to it. A convergence pass drafts
	// a stale pair once against the source the block holds now. A pair it has
	// drafted waits on a person, and so does a translation written by hand
	// (WrittenByHand) that nobody has rejected. A surface that shows only the
	// total sends a reader to a loop that has nothing left to do.
	// Additive: producers that do not grade the basis leave both 0.
	StaleAwaitingDraftBlocks  int `json:"stale_awaiting_draft_blocks,omitempty"`
	StaleAwaitingReviewBlocks int `json:"stale_awaiting_review_blocks,omitempty"`
	// RejectedAwaitingDraftBlocks counts pairs a reviewer turned down that the
	// loop has not drafted again since. They sit at `draft` with a basis that
	// may well name the source the block still holds, so StaleBlocks does not
	// hold them and the two counts never overlap. The work is a convergence
	// pass either way, which is why the number is published beside the stale
	// split rather than folded into it. Additive: producers that do not read
	// the ledger's verdicts leave it 0.
	RejectedAwaitingDraftBlocks int `json:"rejected_awaiting_draft_blocks,omitempty"`
	// RejectedAwaitingPersonBlocks counts pairs that still have the wording a
	// reviewer turned down and that the loop drafts no more
	// (DecisionBasisTally.RejectedForPerson). A person writes the translation,
	// or approves it after all. Additive, like the count above.
	RejectedAwaitingPersonBlocks int `json:"rejected_awaiting_person_blocks,omitempty"`
	// BasisUnknownBlocks counts records that name no source they were made
	// from: a translation written outside kapi, which a push records with no
	// basis. These retain their existing lifecycle state and remain eligible
	// to ship. A decision on the unit supplies a basis and clears the unknown
	// status.
	BasisUnknownBlocks int `json:"basis_unknown_blocks,omitempty"`
	// ShipState is the derived per-locale ship state (see DeriveShipState).
	// Empty when the producer did not derive it.
	ShipState ShipState `json:"ship_state,omitempty"`
	// ShipGates are the gates ShipState was decided on (EvaluateShipState), which
	// the quality gate events announce. Not serialized: surfaces read ShipState.
	ShipGates []ShipGateResult `json:"-"`
	// CompliantBlocks counts translated blocks that pass, with a result, every
	// dimension governing their locale: the rule-based checks with no
	// error-severity finding, terminology where terms or voice profile rules
	// govern the locale, and the voice bar where a voice profile governs it. A
	// block in a locale neither terms nor a voice profile govern is counted in
	// NotGovernedBlocks instead. Additive: producers that do not derive the
	// compliance rate leave it 0 (omitted from JSON).
	CompliantBlocks int `json:"compliant_blocks,omitempty"`
	// NotCheckedBlocks counts translated blocks no bar failed that lack a result
	// for a dimension governing their locale: terms govern it and the target had
	// nothing to check, a voice governs it that could not score the block, or
	// the block waits to be judged (CheckPendingBlocks). They count toward
	// neither side of ComplianceRate. Additive: producers that do not derive the
	// rate leave it 0 (omitted from JSON).
	NotCheckedBlocks int `json:"not_checked_blocks,omitempty"`
	// CheckPendingBlocks counts the NotCheckedBlocks nothing has judged yet: the
	// words or the rules changed and the pass that judges them is under way. A
	// surface says "not checked yet" for them and reads again. Additive: omitted
	// from JSON when none waits.
	CheckPendingBlocks int `json:"check_pending_blocks,omitempty"`
	// NotGovernedBlocks counts translated blocks no bar failed in a locale that
	// neither terms nor a voice profile govern. Only the rule-based checks apply
	// to them, so they count toward neither side of ComplianceRate. Additive:
	// producers that do not derive the rate leave it 0 (omitted from JSON).
	NotGovernedBlocks int `json:"not_governed_blocks,omitempty"`
	// ComplianceRate is CompliantBlocks over the translated blocks with a
	// verdict (TranslatedBlocks less NotCheckedBlocks and NotGovernedBlocks), in
	// [0,1]. Nil when the producer did not derive it, the scope has no
	// translated blocks, or none of them has a verdict.
	ComplianceRate *float64 `json:"compliance_rate,omitempty"`
	// ComplianceBasis names the dimensions governing the locale (see
	// ComplianceBasisFor): rule-based checks always, plus "+terms" where terms
	// or voice profile rules govern it and "voice" where a voice profile does. A
	// dimension the basis leaves out is not governed for the locale. Empty when
	// the numbers were not derived, and consumers hide the metric then.
	ComplianceBasis ComplianceBasis `json:"compliance_basis,omitempty"`
}

// ComplianceBasis identifies the dimensions included in a compliance rate.
// Rule-based checks always apply. Terms and voice are included when configured
// for the locale. Consumers must distinguish checks-only rates from rates that
// also include voice or terms.
type ComplianceBasis string

const (
	// ComplianceBasisChecks: only the rule-based checks apply. Neither terms nor
	// a voice profile govern the locale.
	ComplianceBasisChecks ComplianceBasis = "checks"
	// ComplianceBasisChecksTerms: rule-based checks plus deterministic terminology
	// compliance (forbidden or competitor presence, mandated-rendering absence).
	// No voice profile governs the locale.
	ComplianceBasisChecksTerms ComplianceBasis = "checks+terms"
	// ComplianceBasisVoice: rule-based checks plus the voice bar of the profile
	// governing the locale. No terms govern it.
	ComplianceBasisVoice ComplianceBasis = "voice+checks"
	// ComplianceBasisVoiceTerms: rule-based checks, terminology compliance and
	// the voice bar.
	ComplianceBasisVoiceTerms ComplianceBasis = "voice+checks+terms"
)

// ComplianceBasisFor names the basis from whether a voice profile and terms
// govern the locale. Rule-based checks are always part of it.
func ComplianceBasisFor(voice, terms bool) ComplianceBasis {
	switch {
	case voice && terms:
		return ComplianceBasisVoiceTerms
	case voice:
		return ComplianceBasisVoice
	case terms:
		return ComplianceBasisChecksTerms
	default:
		return ComplianceBasisChecks
	}
}

// GovernsTerms reports whether the basis names terminology, which is to say
// whether terms or voice profile rules govern the locale.
func (b ComplianceBasis) GovernsTerms() bool {
	return b == ComplianceBasisChecksTerms || b == ComplianceBasisVoiceTerms
}

// TermCompliance is one target's terminology verdict, as a review surface
// receives it per (block, locale). It is the per-block half of what
// ComplianceBasis names in aggregate: the deterministic, offline check that the
// target uses no forbidden or competitor term and omits no mandated rendering
// its source concept requires.
//
// A locale nothing governs and a target nothing was checked in are different
// answers, and neither is "compliant". Where no terms and no voice profile rule
// govern the locale there is nothing to comply with, so approval rests on the
// other bars. Where terms do govern it and the target had nothing to check,
// approving would claim a check nobody ran.
type TermCompliance string

const (
	// TermComplianceUnchecked means terms or voice profile rules govern the
	// locale, but the target has no verdict because it holds no text. The
	// server will not auto-approve it, and a compliance rate counts it as not
	// checked.
	TermComplianceUnchecked TermCompliance = ""
	// TermComplianceNotGoverned means no concept answers for the locale
	// (terms.RuleForConcept) and no voice profile rule applies to a block
	// there. Nothing is claimed either way: the server approves the target on
	// its other bars, and a compliance rate counts it as not governed.
	TermComplianceNotGoverned TermCompliance = "not_governed"
	// TermComplianceCompliant: the target was checked and respects the
	// project's terminology.
	TermComplianceCompliant TermCompliance = "compliant"
	// TermComplianceViolation: the target uses a forbidden or competitor term,
	// or omits a rendering its source concept mandates for the locale, and the
	// rule is one that fails. The server will not auto-approve it.
	TermComplianceViolation TermCompliance = "violation"
)

// VoiceCompliance is one target's standing against the voice bar, as a review
// surface receives it per (block, locale). It separates the same states
// TermCompliance does: a locale no voice profile governs, a block a profile
// governs that has no score, and a scored block. A score is of the target's
// present words under the voice in force where the block sits: its collection's
// voice where the collection binds one.
type VoiceCompliance string

const (
	// VoiceComplianceUnchecked means a voice governs the block and could not
	// score it: the target holds no text, or the voice bound there is gone or
	// invalid. The server will not auto-approve it.
	VoiceComplianceUnchecked VoiceCompliance = ""
	// VoiceComplianceNotGoverned means no voice profile applies at the block's
	// point, so no voice bar applies to it.
	VoiceComplianceNotGoverned VoiceCompliance = "not_governed"
	// VoiceCompliancePassing: the target's score meets the bar.
	VoiceCompliancePassing VoiceCompliance = "passing"
	// VoiceComplianceBelowBar: the target's score is under the bar. The server
	// will not auto-approve it.
	VoiceComplianceBelowBar VoiceCompliance = "below_bar"
)

// ItemTranslationStats holds per-file translation progress.
type ItemTranslationStats struct {
	ItemName     string `json:"item_name"`
	ItemID       string `json:"item_id"`
	Format       string `json:"format"`
	CollectionID string `json:"collection_id"`
	// SourcePath is the file this item's content was lifted out of, when the
	// item is a generated catalog rather than the source itself
	// (Item.Properties[ItemPropSourcePath]). It is what a list SHOWS; ItemName
	// stays what everything ADDRESSES. Empty for an item that is its own
	// source, which is most of them.
	SourcePath string `json:"source_path,omitempty"`
	// CollectionName is the name of the collection CollectionID refers to.
	// Empty when the item is ungrouped, or when its collection id names a row
	// this project no longer holds.
	CollectionName string                   `json:"collection_name,omitempty"`
	BlockCount     int                      `json:"block_count"`
	WordCount      int                      `json:"word_count"`
	Locales        []LocaleTranslationStats `json:"locales"`
}

// CollectionTranslationStats holds per-collection translation progress.
//
// Channel and Coordinates project what the collection row already persists, so
// a consumer can group the rollup by the point in context space the content
// occupies without a second round trip. Both are omitted for a collection that
// declares neither, the ungrouped bucket included.
type CollectionTranslationStats struct {
	CollectionID   string `json:"collection_id"`
	CollectionName string `json:"collection_name"`
	// Channel is the delivery channel the collection is bound to, as the
	// context push stored it on the collection's connector config.
	Channel string `json:"channel,omitempty"`
	// Coordinates is the collection's point in the project's context space:
	// axis → value, as Collection.Context holds it.
	Coordinates map[string]string `json:"coordinates,omitempty"`
	// PreviewKind and PreviewURL are where this collection's strings can be
	// read in place, as the context push stored them on the collection row.
	// Projected here because the items view opens a preview from this rollup
	// and has no other route to the collection: without them the in-context
	// reading is offered on the project page and missing on the page where a
	// reviewer actually opens a file.
	PreviewKind string `json:"preview_kind,omitempty"`
	PreviewURL  string `json:"preview_url,omitempty"`
	// Ungrouped marks the synthetic bucket that holds items belonging to no
	// collection (CollectionID is empty and no collection row exists). It is
	// the flag rather than an invented id, so a consumer can label and place
	// the bucket without an id that resolves to nothing.
	Ungrouped  bool                     `json:"ungrouped,omitempty"`
	ItemCount  int                      `json:"item_count"`
	BlockCount int                      `json:"block_count"`
	WordCount  int                      `json:"word_count"`
	Locales    []LocaleTranslationStats `json:"locales"`
}

// DecisionStore is the optional capability of a content store that keeps the
// decision ledger (Bowrain side of core/state). It is optional, so
// callers assert for it and every existing ContentStore fake keeps compiling; both real stores
// implement it.
type DecisionStore interface {
	// UpsertUnitDecisions records decisions idempotently, keyed by
	// (item, unit, variant): an identical record is a no-op, a changed one
	// replaces the latest state and appends a history event. Returns how many
	// records actually changed.
	UpsertUnitDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, error)
	// ListUnitDecisions returns the project's latest decision per
	// (item, unit, variant) on a stream.
	ListUnitDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error)
	// TallyDecisionBasis grades the stream's recorded decisions against the
	// source the project holds NOW, grouped by (item, variant). A decision
	// records the basis it blessed (UnitDecision.Basis) and the block records
	// the revision of its current source (StoredBlock.SourceRevision); the two
	// are taken the same way (venue.SourceRevision), so the grading is an
	// equality join and never a re-derivation. A decision is current while its
	// basis is the block's source revision, stale when it names another, and
	// unknown when it names none (BasisStale). Decisions naming a unit this
	// store holds no block for are omitted, since nothing grades them.
	TallyDecisionBasis(ctx context.Context, projectID, stream string) ([]DecisionBasisTally, error)
	// RecordDraftBases stamps each named unit's ledger row with the source the
	// platform's latest draft of it was made against. The decision half of
	// the row is never touched, and a unit with no row is not given one: the
	// stamp only qualifies an existing record. An empty
	// Basis clears the mark, which is how a rejection puts a unit back in line
	// for a draft.
	RecordDraftBases(ctx context.Context, projectID, stream string, drafts []DraftBasis) error
	// ListDraftBases returns every stamped draft basis on the stream.
	ListDraftBases(ctx context.Context, projectID, stream string) ([]DraftBasis, error)
	// ListItemLedger returns the ledger rows of one item in one language, in
	// every tone and channel, ordered by unit and variant. A translation job
	// drafts one item into one language, and a worker runs many jobs at once,
	// so its read is sized by the item and never by the stream.
	ListItemLedger(ctx context.Context, projectID, stream, itemName string, locale model.LocaleID) ([]LedgerRow, error)
}

// LedgerRow is one decision with the platform's own marks on its row.
type LedgerRow struct {
	venue.UnitDecision
	// DraftBasis is the revision of the source the platform last drafted the
	// unit from (DraftBasis.Basis). Empty for a unit it has not drafted.
	DraftBasis string
	// Rejections counts the drafts of one source a reviewer turned down. The
	// zero tally for a unit that has none.
	Rejections RejectionTally
}

// GoverningTallier is the optional capability of a decision store that grades
// its approvals by the governing context they were made under, for an impact
// question (core/contextnav.Impact). Both persistent stores implement it.
type GoverningTallier interface {
	// TallyGoverningBases counts the stream's approvals per (item, variant,
	// governing fingerprint), in one grouped query, over the units the store
	// holds a translatable block for, as TallyDecisionBasis counts them.
	TallyGoverningBases(ctx context.Context, projectID, stream string) ([]GoverningBasisTally, error)
}

// GoverningBasisTally counts the approvals on one item in one variant that
// were made under one governing fingerprint (UnitDecision.GoverningFingerprint).
type GoverningBasisTally struct {
	ItemName    string
	Variant     string
	Fingerprint string
	Approvals   int
}

// UnitDecisionReader reads a unit's latest decision. It is separate from
// DecisionStore so review surfaces can fetch one row without reading the
// project's full ledger. Both persistent stores implement this optional
// capability.
type UnitDecisionReader interface {
	// GetUnitDecision returns the latest decision for (item, unit, variant), or
	// nil with no error when the ledger holds none: a unit awaiting its first
	// decision is the ordinary case, not a failure.
	GetUnitDecision(ctx context.Context, projectID, stream, itemName, unit, variant string) (*venue.UnitDecision, error)
}

// UnitVerdict is the review state on record for one unit and variant.
type UnitVerdict struct {
	ItemName    string
	Unit        string
	Variant     string
	ReviewState string
}

// VerdictReader reads what was decided on each unit of a stream and nothing
// else of the ledger, for a caller that asks about every unit. Both persistent
// stores implement this optional capability (ListVerdicts).
type VerdictReader interface {
	// ListVerdicts returns the units with a review state, by item, unit and
	// variant. It leaves out the units of a retired item.
	ListVerdicts(ctx context.Context, projectID, stream string) ([]UnitVerdict, error)
}

// ListVerdicts reads the verdicts of a stream from cs, from its whole ledger
// where cs is no VerdictReader, and none where cs keeps no decisions.
func ListVerdicts(ctx context.Context, cs any, projectID, stream string) ([]UnitVerdict, error) {
	if vr, ok := cs.(VerdictReader); ok {
		return vr.ListVerdicts(ctx, projectID, stream)
	}
	ds, ok := cs.(DecisionStore)
	if !ok {
		return nil, nil
	}
	decisions, err := ds.ListUnitDecisions(ctx, projectID, stream)
	if err != nil {
		return nil, err
	}
	var out []UnitVerdict
	for _, d := range decisions {
		if d.ReviewState != "" {
			out = append(out, UnitVerdict{ItemName: d.ItemName, Unit: d.Unit, Variant: d.Variant, ReviewState: d.ReviewState})
		}
	}
	return out, nil
}

// UntranslatedUnit is a text that asks for a translation, with the languages
// it has none in.
type UntranslatedUnit struct {
	ItemName string
	// Unit is the block's durable key (BlockHashRow.Key).
	Unit      string
	Languages []string
}

// UntranslatedReader reads which texts of a stream have no translation. It is
// an optional capability of a server's store.
type UntranslatedReader interface {
	// ListUntranslated returns the texts that ask for a translation and have
	// none in one or more of languages. A translation somebody emptied is
	// still one.
	ListUntranslated(ctx context.Context, projectID, stream string, languages []string) ([]UntranslatedUnit, error)
}

// DecisionBasisTally is one (item, variant) scope's standing of recorded
// decisions against the source the project holds now.
type DecisionBasisTally struct {
	// ItemName scopes the units, so a consumer can attribute the counts to the
	// collection the item belongs to.
	ItemName string
	// Variant is the decision's locale (and optional tone/channel) in
	// EditionKey text form, as the ledger stores it.
	Variant string
	// Stale counts decisions whose basis names a revision of the source other
	// than the one the block carries: the translation renders a source the
	// project has since changed, its wording or an inline code. It also counts
	// the translations no decision records whose own derivation
	// (model.Edition.Derived) names such a source (AddDerivedStale).
	Stale int
	// BasisUnknown counts records that name no basis: a translation written
	// outside kapi, made from no recorded source. Unknown is never stale:
	// reading that silence as drift would re-draft a person's translation on
	// a guess.
	BasisUnknown int
	// Owed counts the stale decisions whose unit still owes a draft: the unit
	// carries a target for the variant, and the platform has recorded no
	// draft against the source the block holds now (DraftBasis). It is the
	// part of Stale a convergence pass can settle. The remainder waits on a
	// reviewer: it has been re-drafted, or a person or an agent wrote it
	// (WrittenByHand) and nobody has rejected it.
	Owed int
	// RejectedOwed counts the units a REJECTION owes a draft: the row's verdict
	// is a rejection, the unit carries a target for the variant, and no draft
	// has been recorded against the source the block holds now. A reviewer
	// turning a translation down is a statement that the wording will not do,
	// on whatever source it was made against, so the unit is work even where
	// nothing has been rewritten.
	//
	// It counts the rejections Stale does NOT hold, which keeps Owed a subset
	// of Stale and the two counts disjoint. A convergence pass owes a draft for
	// Owed + RejectedOwed units, which is the number the derive withholds from
	// the produced count and the number the worker's own predicate
	// (jobs.decisionLedger.needsDraft) partitions out.
	RejectedOwed int
	// Rejected counts the translations whose latest decision rejects the
	// wording they have (RejectsTranslation), stale or not, and whether or
	// not a draft is owed. A delivery leaves each of them out, and the ship
	// state withholds the scope for as long as one is left.
	Rejected int
	// RejectedForPerson is the part of Rejected that no pass drafts again: the
	// unit reached the stop (RejectionTally.Holds), or its last draft gave the
	// rejected wording once more. Like RejectedOwed it leaves out what Stale
	// holds.
	RejectedForPerson int
}

// AddRejected adds one translation of (item, variant) to Rejected, and to
// RejectedForPerson where forPerson is set. It returns tallies with the
// scope's counts raised, adding the scope when it is new.
func AddRejected(tallies []DecisionBasisTally, item, variant string, forPerson bool) []DecisionBasisTally {
	i := slices.IndexFunc(tallies, func(t DecisionBasisTally) bool { return t.ItemName == item && t.Variant == variant })
	if i < 0 {
		tallies = append(tallies, DecisionBasisTally{ItemName: item, Variant: variant})
		i = len(tallies) - 1
	}
	tallies[i].Rejected++
	if forPerson {
		tallies[i].RejectedForPerson++
	}
	return tallies
}

// AddDerivedStale adds the translations of (item, variant) that no decision
// records and whose recorded derivation names a source the block no longer
// holds. All of them are stale. owed is the part to draft again: the write that
// left each was the platform's latest word on the unit, made from the old
// source. The others were written by hand (WrittenByHand) and wait on a
// reviewer. It returns tallies with the scope's counts raised, adding the scope
// when it is new.
func AddDerivedStale(tallies []DecisionBasisTally, item, variant string, stale, owed int) []DecisionBasisTally {
	for i := range tallies {
		if tallies[i].ItemName == item && tallies[i].Variant == variant {
			tallies[i].Stale += stale
			tallies[i].Owed += owed
			return tallies
		}
	}
	return append(tallies, DecisionBasisTally{ItemName: item, Variant: variant, Stale: stale, Owed: owed})
}

// DraftBasis is the platform's own record of the latest draft it produced for
// one unit and variant: the source that draft was made against. It sits on
// the unit's ledger row beside the decision and is never confused with it: a
// decision's basis is what a person blessed, and the draft basis is what the
// platform last translated. The two differ for exactly as long as a changed
// source waits on a re-review, which is how a stale decided unit is drafted
// once per source change rather than once per pass.
type DraftBasis struct {
	ItemName string
	Unit     string
	// Variant is the locale (and optional tone/channel) in EditionKey text
	// form, as the ledger stores it.
	Variant string
	// Basis is the revision of the block's source at the time of the draft
	// (StoredBlock.SourceRevision, the value a decision's basis records).
	// Empty clears the mark: the unit is owed a draft again, which is what a
	// reviewer turning one down leaves behind.
	Basis string
}

// ChannelAliasProposal is the workspace's observation that two channel slugs
// look like one channel.
//
// A workspace owns EQUIVALENCE, never RESOLUTION. A project resolves its own
// coordinates from its own recipe, offline, and a server that rewrote a pushed
// slug would make the same recipe mean different things depending on whether it
// had been connected. So this is a proposal, with its evidence attached, and
// nothing reads it to resolve anything.
type ChannelAliasProposal struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Profile is the product-axis value both slugs sit under. Equivalence is
	// only ever proposed within one profile: a channel is a surface OF a
	// product, so two products' identically named channels are two channels.
	Profile string `json:"profile,omitempty"`
	// ProposedChannel is the slug that arrived; ExistingChannel is the one the
	// workspace already held.
	ProposedChannel string `json:"proposed_channel"`
	ExistingChannel string `json:"existing_channel"`
	// Evidence names why the two look alike, so a reviewer judges the
	// observation rather than trusting it.
	Evidence string `json:"evidence,omitempty"`
	// ProjectID and Collection locate the push that raised it.
	ProjectID  string `json:"project_id,omitempty"`
	Collection string `json:"collection,omitempty"`
	// Status is proposed | accepted | dismissed. Accepting records agreement;
	// it still rewrites nothing.
	Status string `json:"status,omitempty"`
	// JudgedBy and JudgedAt record who settled the proposal and when. They are
	// distinct from UpdatedAt, which moves every time the same fragmentation is
	// observed again: the sighting is fresh, the judgement is not.
	JudgedBy  string `json:"judged_by,omitempty"`
	JudgedAt  string `json:"judged_at,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// ChannelAliasJudgement settles one proposal: the key that identifies it, the
// status a reviewer chose, and the reviewer.
type ChannelAliasJudgement struct {
	WorkspaceID     string
	Profile         string
	ProposedChannel string
	ExistingChannel string
	// Status is ChannelAliasAccepted or ChannelAliasDismissed.
	Status string
	// JudgedBy is the user id of the reviewer.
	JudgedBy string
}

// Channel-alias proposal statuses.
const (
	ChannelAliasProposed  = "proposed"
	ChannelAliasAccepted  = "accepted"
	ChannelAliasDismissed = "dismissed"
)

// ChannelAliasStore is the optional capability of a content store that keeps
// channel-slug equivalence proposals. It is optional, so callers
// assert for it and every existing ContentStore fake keeps compiling.
type ChannelAliasStore interface {
	// UpsertChannelAliasProposals records proposals idempotently, keyed by
	// (workspace, profile, proposed, existing). A proposal a reviewer already
	// judged keeps its status: re-observing the same fragmentation must not
	// reopen a dismissal.
	UpsertChannelAliasProposals(ctx context.Context, proposals []ChannelAliasProposal) (int, error)
	// ListChannelAliasProposals returns a workspace's proposals, newest first.
	// An empty status returns every one.
	ListChannelAliasProposals(ctx context.Context, workspaceID, status string) ([]ChannelAliasProposal, error)
	// JudgeChannelAliasProposal settles one proposal. It reports false when the
	// workspace holds no such proposal, so a stale page cannot invent one.
	// Accepting records equivalence between two spellings; it rewrites no
	// project's slug, because resolution is the recipe's and stays offline.
	JudgeChannelAliasProposal(ctx context.Context, j ChannelAliasJudgement) (bool, error)
}

// BlockAccessStore is the optional capability for block editing permissions
// (ABAC), separate from target review status. Assert this interface rather
// than a concrete store type so decorated stores remain supported.
// All methods are stream-scoped because the same block ID can occur on
// multiple branches with different permissions.
type BlockAccessStore interface {
	// GetBlockAccess returns a block's access state and owner; a missing
	// block reports open/empty.
	GetBlockAccess(ctx context.Context, projectID, stream, blockID string) (access, ownerID string, err error)
	// LimitedBlocks reads the access state and owner of those of blockIDs that
	// are not open, by id.
	LimitedBlocks(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]BlockAccess, error)
	// SetBlockAccess updates a block's access state and (when non-empty) its
	// owner.
	SetBlockAccess(ctx context.Context, projectID, stream, blockID, access, ownerID string) error
}

// BlockAccess is a block's access state and the member who owns it, if any.
type BlockAccess struct {
	State   string
	OwnerID string
}

// TargetRef names one block's target in one locale.
type TargetRef struct {
	BlockID string
	Locale  string
}

// SelfReview is a member's self-review of one translation: they checked the
// work they directed at Text, and a peer's approval decides it.
type SelfReview struct {
	By   string
	At   time.Time
	Text string
}

// HistorySelfReview is the block_history change type of a self-review.
const HistorySelfReview = "self_review"

// TargetAuthorStore is the optional capability that names who answers for
// each target's current wording. Separation of duties asks the question per
// language, both where a reviewer approves a target and where one is
// published: approving the French wording you typed is a conflict of
// interest, approving the German wording somebody else typed is not.
//
// The answer reads the latest content change of each target, so the decision
// rows the ledger files against the same block do not make the previous
// reviewer look like the author. That change names the person who wrote the
// wording by hand (author), or else the member who directed the tool, agent or
// push that wrote it (directed_by), or nobody. A target a run or a connector
// fetch wrote with no acting member names nobody, so anyone with review
// permission may approve it.
//
// Assert for it, because the event-emitting decorator hides the store's
// concrete type.
type TargetAuthorStore interface {
	// LastTargetAuthors returns the member who answers for the current
	// wording of each (block, locale) target in the cross product of blockIDs
	// and locales: its author, or else its director. A pair whose latest
	// content change names nobody, or that has none, is absent from the map.
	// One query answers a whole batch, so a bulk approval does not become a
	// round trip per block.
	LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[TargetRef]string, error)
	// TargetCredits returns, for each (block, locale) target in the cross
	// product, the people credited with writing the revision its translation
	// holds now: people who wrote that wording by hand at another path before
	// a push copied it here. Each of them counts as its author beside the last
	// one. A pair with no credit for its current revision is absent.
	TargetCredits(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[TargetRef]TargetCredit, error)
	// DirectedTargets reports, for each pair LastTargetAuthors names, whether
	// that member directed the current wording rather than wrote it by hand:
	// an agent or a model wrote it (origin agent or ai), or no person is
	// recorded writing it and directed_by names the member.
	DirectedTargets(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[TargetRef]bool, error)
	// RecordSelfReview records that member checked the translation of
	// blockID in locale, at text, where a peer's approval decides it. It
	// moves no rung.
	RecordSelfReview(ctx context.Context, projectID, stream, blockID, locale, member, text string) error
	// SelfReviews returns the latest self-review of each pair of the cross
	// product that has one.
	SelfReviews(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[TargetRef]SelfReview, error)
}

// TargetCredit is who else counts as the writer of one revision of a
// translation.
type TargetCredit struct {
	Revision string
	Authors  []string
}

// EditionWriter is who wrote one translation a checkout holds by hand, as the
// push that carried the write said (venue.EditionWrite.ByHand): the pusher,
// and the revision of the translation the write left.
type EditionWriter struct {
	ItemName string
	// Unit is the durable unit, the key the decisions a push carries name it
	// by.
	Unit     string
	Variant  string
	Revision string
	Author   string
	// Directed is set when an agent wrote the translation for Author
	// (venue.WriterAgent): Author directed it and did not write it by hand.
	Directed bool
}

// EditionWriterStore keeps who wrote each translation a checkout holds by
// hand. A push records the writes it carries (PushApplier.RecordEditionWrites),
// and a later push that carries an approval of the translation reads its
// author here, which the venue's block history holds only for a translation
// the venue holds and the push wrote.
type EditionWriterStore interface {
	// EditionWriters returns the recorded writers of the translations of the
	// units of items, one query for the batch.
	EditionWriters(ctx context.Context, projectID, stream string, items []string) ([]EditionWriter, error)
}
