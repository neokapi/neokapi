package store

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The persistence surface is decomposed into role interfaces by concern so
// handlers and test doubles can depend on the narrow slice they actually use
// (e.g. the sync worker needs only BlockStore + ChangeFeed). ContentStore is
// the umbrella the concrete server store satisfies; it is exactly the union of
// the roles below, so existing implementations and callers are unchanged.

// ProjectEdit changes the current project under a write lock. It returns true
// to persist the edit. Properties is initialized before the edit runs.
type ProjectEdit func(*Project) (bool, error)

// ProjectStore persists projects and their archive lifecycle.
type ProjectStore interface {
	CreateProject(ctx context.Context, p *Project) error
	GetProject(ctx context.Context, id string) (*Project, error)
	// ListProjects lists every workspace's active projects. A request answers
	// for one workspace and calls ListWorkspaceProjects; only the platform-wide
	// callers named in scripts/check-unscoped-project-list.sh call this.
	ListProjects(ctx context.Context) ([]*Project, error)
	// ListWorkspaceProjects lists one workspace's active projects, by name.
	ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*Project, error)
	UpdateProject(ctx context.Context, p *Project) error
	EditProject(ctx context.Context, id string, edit ProjectEdit) (project *Project, changed bool, err error)
	DeleteProject(ctx context.Context, id string) error
	// DeleteUnclaimedProject deletes a project that is in no workspace and whose
	// time for a claim is over, with its claim record. The deletion itself looks
	// at both, so a claim that lands beside it either keeps the project or finds
	// it gone, and a project that is made again with the id stays. deleted is
	// false when there is no such project.
	DeleteUnclaimedProject(ctx context.Context, id string) (deleted bool, err error)
	ArchiveProject(ctx context.Context, id string) error
	RestoreProject(ctx context.Context, id string) error
	ListArchivedProjects(ctx context.Context, workspaceID string) ([]*Project, error)
}

// StreamStore manages streams and their locks, tags and membership.
//
// Branching lives in StreamBranchStore. This is the surface a store keeps
// whether or not it can branch: naming streams, listing them, locking one,
// tagging it.
type StreamStore interface {
	GetStream(ctx context.Context, projectID, name string) (*Stream, error)
	ListStreams(ctx context.Context, projectID string, includeArchived bool) ([]*Stream, error)
	UpdateStream(ctx context.Context, s *Stream) error
	DeleteStream(ctx context.Context, projectID, name string) error

	LockStream(ctx context.Context, projectID, streamName, userID string) error
	UnlockStream(ctx context.Context, projectID, streamName string) error

	CreateStreamTag(ctx context.Context, tag *StreamTag) error
	ListStreamTags(ctx context.Context, projectID, stream string) ([]*StreamTag, error)
	GetStreamTag(ctx context.Context, projectID, stream, tagName string) (*StreamTag, error)
	DeleteStreamTag(ctx context.Context, projectID, stream, tagName string) error
	ListProjectTags(ctx context.Context, projectID string, kind StreamTagKind) ([]*StreamTag, error)
}

// StreamBranchStore is the optional capability behind branching: taking a
// branch, comparing it with its parent, and merging it back.
//
// Optional because branching is a SERVER concern. The desktop app keeps a local
// store for offline and cached editing and works on one stream. It hardcodes
// "main" at every call site and calls no stream verb. A branch implementation
// there would be code no caller can reach, kept in step with a model it never
// exercises.
//
// Assert for it rather than for a concrete store type: a concrete-type
// assertion dies the moment the store is wrapped, which is how the access
// endpoint went dead on every deployment using the event-emitting decorator.
type StreamBranchStore interface {
	// CreateStream takes a branch: the new stream starts as its parent, with
	// the parent's content, translations and approvals under the same ids.
	CreateStream(ctx context.Context, s *Stream) error
	// MergeStream fast-forwards a stream's parent onto it, or refuses because
	// the parent has moved since the branch was taken.
	MergeStream(ctx context.Context, projectID, streamName string, opts MergeOptions) (*MergeResult, error)
	// DiffStream compares the texts and translations of a stream with its
	// parent's. The answer lists the changes from offset on, as many as one
	// answer holds, and none past the last.
	DiffStream(ctx context.Context, projectID, streamName string, offset int) (*StreamDiff, error)
}

// TagSnapshotStore is the optional capability behind a pull at a release tag:
// reading the translated blocks a release tag copied when it was made.
//
// A store that has it copies the blocks when CreateStreamTag is given a tag of
// kind TagKindRelease, and marks the tag with Snapshot.
type TagSnapshotStore interface {
	// ReadTagSnapshot returns one page of the blocks the release tag tagName
	// of stream holds, with their translations, in the order they were copied.
	// after is the Cursor of the previous page (0 for the first). It returns
	// ErrTagNotFound for a tag the stream does not have, and ErrNoTagSnapshot
	// for a tag that holds no copy.
	ReadTagSnapshot(ctx context.Context, projectID, stream, tagName string, after int64, limit int) (*TagSnapshotPage, error)
}

// TagSnapshotPage is one page of a release tag's blocks.
type TagSnapshotPage struct {
	Tag     *StreamTag
	Blocks  []*venue.StoredBlock
	Cursor  int64
	HasMore bool
}

// ErrTagNotFound reports a tag the stream does not have.
var ErrTagNotFound = errors.New("tag not found")

// ErrTagExists refuses a tag whose name the stream already has.
var ErrTagExists = refusal.New("the stream has a tag of that name already")

// ErrNoTagSnapshot reports a tag that holds no copy of its stream's
// translations: a tag of a kind other than release, or one made before release
// tags held a copy.
var ErrNoTagSnapshot = errors.New("the tag has no snapshot of the translations")

// CollectionStore manages collections (project-scoped, optionally stream-scoped).
type CollectionStore interface {
	CreateCollection(ctx context.Context, c *Collection) error
	GetCollection(ctx context.Context, projectID, collectionID string) (*Collection, error)
	GetCollectionByName(ctx context.Context, projectID, name, stream string) (*Collection, error)
	GetDefaultCollection(ctx context.Context, projectID string) (*Collection, error)
	ListCollections(ctx context.Context, projectID, stream string) ([]*Collection, error)
	UpdateCollection(ctx context.Context, c *Collection) error
	DeleteCollection(ctx context.Context, projectID, collectionID string) error
}

// ItemStore manages items (stream-scoped).
type ItemStore interface {
	// StoreItem writes an item whole, its preview and block index included, so
	// an item read back needs its ItemPreview before it is stored again.
	StoreItem(ctx context.Context, projectID, stream string, item *Item) error
	// GetItem, GetItemByID and ListItems read what an item is. They leave out
	// its preview and block index, which grow with the document to many times
	// the size of its texts.
	GetItem(ctx context.Context, projectID, stream, itemName string) (*Item, error)
	// ItemPreview reads the preview and block index an item was stored with.
	ItemPreview(ctx context.Context, projectID, stream, itemName string) (ItemPreview, error)
	// FormatPreview reads the preview of an item that its format drew. It is
	// empty for an item with no preview and for one whose preview lists its
	// blocks (editor.GenericPreviewMark).
	FormatPreview(ctx context.Context, projectID, stream, itemName string) (string, error)
	ListItems(ctx context.Context, projectID, stream string) ([]*Item, error)
	DeleteItem(ctx context.Context, projectID, stream, itemName string) error
	GetItemByID(ctx context.Context, projectID, stream, itemID string) (*Item, error)
}

// BlockStore manages blocks and their notes/history (stream-scoped).
type BlockStore interface {
	StoreBlocks(ctx context.Context, projectID, stream string, blocks []*model.Block) error
	StoreBlocksForItem(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) error
	// WriteBackBlocks stores blocks a caller read from this store and then
	// changed: drafted targets, a settled status, added annotations. Each
	// StoredBlock carries the block to write and, as SourceRevision, the
	// revision of the source the caller read. A block lands only on the row it
	// was read from, and only while that row still holds that source revision,
	// so a push that removed the row or changed its source after the read
	// (an inline code included) is never undone. Blocks that do not land are
	// reported in the result. It creates no row and no item.
	//
	// It keeps each row's stored context hash, which is the producer's: the
	// producer's next push compares against it. The properties a server step
	// records, such as the source settlement stamp, are the server's own, and
	// a hash over them would make every settled block read as changed.
	WriteBackBlocks(ctx context.Context, projectID, stream string, reads []*venue.StoredBlock) (WriteBackResult, error)
	// UpdateBlock changes one block the way a single interactive write does. It
	// reads the block, holds its row until the write ends, passes the block to
	// update, and stores what update leaves on it. When update returns an error
	// nothing is written, and the error comes back with the block as it stands,
	// so a caller that refuses a write made against an older read, by returning
	// ErrBlockChanged, can answer with the current block. update decides before
	// it changes the block.
	UpdateBlock(ctx context.Context, projectID, stream, blockID string, update func(current *venue.StoredBlock) error) (*venue.StoredBlock, error)
	// SetBlockOrder records an item's document order: the position of each of
	// its blocks, named by the durable block key the store holds as source_id
	// (core/venue.TreeItem.Keys, which a push declares in document order).
	//
	// Ids are minted when content is pushed, so ordering a listing by id gives
	// the order blocks happened to be stored rather than the order they are
	// read in. A key the item has no row for is skipped; a row whose key the
	// order does not name keeps the position it had.
	SetBlockOrder(ctx context.Context, projectID, stream, itemName string, keys []string) error
	// PruneItemBlocks removes the blocks of one item whose keys `keep` does not
	// name, and reports how many went.
	//
	// A push carries only what changed, so a deleted paragraph or a removed
	// `t()` call sends nothing. The producer declares what each item it read
	// now holds (core/venue.ItemBlockKeys), and this removes the rest. Without
	// it a deleted block would stay in the item's totals, its content, the
	// review queue and the coverage a ship gate reads.
	//
	// `keep` holds producer keys, the ids a caller sends, which the store maps
	// to its own. An empty slice is a real answer: an item whose last
	// translatable string was deleted keeps none. A caller that means "say
	// nothing" does not call.
	//
	// Scoped to one stream. A branch holding the same item at the same ids is
	// untouched, so a prune is safe to run on a branch.
	PruneItemBlocks(ctx context.Context, projectID, stream, itemName string, keep []string) (int, error)
	GetBlock(ctx context.Context, projectID, stream, blockID string) (*venue.StoredBlock, error)
	GetBlocks(ctx context.Context, query BlockQuery) ([]*venue.StoredBlock, error)
	// CountBlocks answers a BlockQuery's totals and its per-locale status
	// histogram in SQL, hydrating nothing. Limit and Offset are ignored, since
	// the counts describe the whole matching set, and so is Status, which is
	// the histogram the call reports.
	CountBlocks(ctx context.Context, query BlockQuery) (BlockCounts, error)
	// CountBlocksEach counts, for each word list, the blocks of a query whose
	// source text contains one of its words, matched as TextAny matches, in
	// one aggregate: the count at i is the Total CountBlocks would answer with
	// TextAny set to words[i]. The query's own TextAny is ignored. An empty
	// list counts zero.
	CountBlocksEach(ctx context.Context, query BlockQuery, words [][]string) ([]int, error)
	// EachSourceText calls fn with the source text of the translatable blocks
	// query selects, by item name and then in document order. It reads only the
	// source and keeps none of it, so a caller that looks for wordings in a
	// whole project holds the texts it picks and no others. fn makes no call on
	// the store: the query is open while it runs. It answers the mark of the
	// texts it handed over, whatever is written while it reads.
	EachSourceText(ctx context.Context, query SourceTextQuery, fn func(SourceText) error) (SourceMark, error)
	// SourceTextMark answers the mark EachSourceText would answer now. A caller
	// that kept texts asks it whether they are still the stream's. A write that
	// leaves the source as it is, a translation above all, leaves the mark.
	SourceTextMark(ctx context.Context, query SourceTextQuery) (SourceMark, error)
	// EachOriginal calls fn with every translatable block of a stream as the
	// checks of its original read it: the original, its properties and the
	// annotations stored beside it, and none of its translations. It reads one
	// block at a time in one query, in no order.
	//
	// fn makes no call on the store: the query is open while it runs.
	EachOriginal(ctx context.Context, query OriginalsQuery, fn func(sb *venue.StoredBlock, at OriginalState) error) error
	GetBlockStats(ctx context.Context, projectID, stream string) ([]BlockStatRow, error)
	// CountItemBlocks answers each item's block count and the source words
	// of its translatable blocks, keyed by item name, in one aggregate. It
	// decodes no block.
	CountItemBlocks(ctx context.Context, projectID, stream string) (map[string]ItemBlockTotals, error)
	// CountItemTranslations answers how many translatable blocks of each item
	// have a translation in the locale, keyed by item name, in one aggregate.
	// It counts what GetBlockStats lists: an item with none has no entry.
	CountItemTranslations(ctx context.Context, projectID, stream, locale string) (map[string]int, error)
	// ListBlockHashes reads the identity and hash columns of every block in
	// the stream, ordered by item name and then block id, the order GetBlocks
	// reads one item in. It decodes no block.
	ListBlockHashes(ctx context.Context, projectID, stream string) ([]BlockHashRow, error)
	// ListPendingReview pages the (block, locale) pairs awaiting a review
	// decision: translatable blocks whose stored target has text and a status
	// still below reviewed. Ordered by item then block so a session walks the
	// project in a stable, file-grouped order. Total counts the whole queue the
	// query scopes. With a collection filter that is the collection's queue,
	// so a caller paging a collection is never told the project's total.
	ListPendingReview(ctx context.Context, query PendingReviewQuery) ([]PendingReviewRef, int, error)
	// RecordPreReview stores an agent's advice on one translation in place of
	// any advice recorded on it before.
	RecordPreReview(ctx context.Context, projectID, stream string, r PreReview) error
	// PreReviews reads the advice recorded on the named blocks, in every
	// language.
	PreReviews(ctx context.Context, projectID, stream string, blockIDs []string) ([]PreReview, error)
	DeleteBlock(ctx context.Context, projectID, stream, blockID string) error

	GetBlockHistory(ctx context.Context, projectID, stream, blockID string, locale string, limit int) ([]BlockHistoryEntry, error)
}

// WriteBackResult reports a WriteBackBlocks call: how many blocks landed, and
// the ids of the blocks that did not because their row is gone or its content
// hash moved after the caller read it.
type WriteBackResult struct {
	Written int
	Skipped []string
}

// VersionStore manages named versions (stream-scoped).
type VersionStore interface {
	CreateVersion(ctx context.Context, projectID, stream, label, description string) (*Version, error)
	GetVersion(ctx context.Context, versionID string) (*Version, error)
	ListVersions(ctx context.Context, projectID, stream string) ([]*Version, error)
	Diff(ctx context.Context, fromVersion, toVersion string) (*VersionDiff, error)
}

// ChangeFeed exposes the incremental sync change log (stream-scoped).
type ChangeFeed interface {
	GetChanges(ctx context.Context, projectID, stream string, sinceCursor int64, locales []string, limit int) (*ChangeSet, error)
	// GetLatestChanges returns one entry per block changed since the cursor:
	// its latest change within the locale scope, ordered and paged by that
	// change's seq. A pull serves each block's current state, so a page of
	// these serves every block once, and a block that changes after its page
	// has a later entry past that page's cursor.
	GetLatestChanges(ctx context.Context, projectID, stream string, sinceCursor int64, locales []string, limit int) (*ChangeSet, error)
	LatestCursor(ctx context.Context, projectID, stream string) (int64, error)
	CompactChangeLog(ctx context.Context, projectID, stream string, retainDays int) (int64, error)
}

// AssetStore manages assets and their locale variants (Bowrain AD-007).
type AssetStore interface {
	StoreAsset(ctx context.Context, projectID, stream string, asset *venue.Asset) error
	GetAsset(ctx context.Context, projectID, stream, assetID string) (*venue.Asset, error)
	ListAssets(ctx context.Context, projectID, stream, itemName string) ([]*venue.Asset, error)
	DeleteAsset(ctx context.Context, projectID, stream, assetID string) error

	StoreAssetVariant(ctx context.Context, projectID string, variant *venue.AssetVariant) error
	GetAssetVariant(ctx context.Context, projectID, assetID, locale string) (*venue.AssetVariant, error)
	ListAssetVariants(ctx context.Context, projectID, assetID string) ([]*venue.AssetVariant, error)

	// WorkspaceHoldsBlob reports whether an asset or an asset variant of a
	// project of the workspace, in any stream, names blobKey.
	WorkspaceHoldsBlob(ctx context.Context, workspaceID, blobKey string) (bool, error)
}

// ContentStore is the primary persistence interface for localization content,
// the union of the role interfaces above. All content operations are
// stream-scoped; omitting the stream name (empty string) defaults to "main".
// Every project implicitly has a "main" stream.
type ContentStore interface {
	ProjectStore
	StreamStore
	CollectionStore
	ItemStore
	BlockStore
	VersionStore
	ChangeFeed
	AssetStore

	// Close releases the store's resources.
	Close() error
}

// UnitVariant names one translation of a unit of an item.
type UnitVariant struct {
	ItemName, Unit, Variant string
}

// PushApplier is the write surface one push performs, every call landing in
// the same transaction. It holds the verbs a push uses and no others, so what a
// push can do inside a transition is a readable list rather than the whole
// store.
//
// The reads on it are here for one reason: a push must see what the push has
// already written. An item's collection binding is decided against items this
// same transition may have just stored, and the decisions ledger is asserted
// against the rows this same transition is about to replace. A lookup made on
// the pool would answer from the state the push started in, and the answer
// would be wrong in exactly the cases that matter.
type PushApplier interface {
	// Which source a push leaves on a block that changed on the server too.
	PushMergeStore

	StoreItem(ctx context.Context, projectID, stream string, item *Item) error
	StoreBlocks(ctx context.Context, projectID, stream string, blocks []*model.Block) error
	StoreBlocksForItem(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) error
	// UnchangedBlocks reports, for each block, whether the stream already
	// holds it exactly as StoreBlocksForItem (or StoreBlocks, for an empty
	// itemName) would write it, read on the push's transaction. A push writes
	// only the blocks it reports false for.
	UnchangedBlocks(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) ([]bool, error)
	// WriteBackBlocks is BlockStore.WriteBackBlocks on the push's transaction.
	// A push writes a translation this way onto a block it did not send.
	WriteBackBlocks(ctx context.Context, projectID, stream string, reads []*venue.StoredBlock) (WriteBackResult, error)
	// LimitedBlocks is BlockAccessStore.LimitedBlocks on the push's
	// transaction.
	LimitedBlocks(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]BlockAccess, error)
	SetBlockOrder(ctx context.Context, projectID, stream, itemName string, keys []string) error
	PruneItemBlocks(ctx context.Context, projectID, stream, itemName string, keep []string) (int, error)
	UpsertUnitDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, error)
	// RecordPushedDecisions is UpsertUnitDecisions for the records a push
	// carried. It also returns, for each record it wrote, the verdict time
	// the record holds after the write, which the push reports back.
	RecordPushedDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, []venue.VerdictTime, error)
	ListUnitDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error)
	// RejectedDecisions reads the stream's rejection records, on the push's
	// transaction. A push that approves a translation without a record of
	// its own is judged against them.
	RejectedDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error)
	// RecordDraftBases writes draft marks inside the push, so a rejection the
	// push records clears its unit's mark in the same transition (see
	// DecisionStore.RecordDraftBases).
	RecordDraftBases(ctx context.Context, projectID, stream string, drafts []DraftBasis) error
	// RecordEditionWrites records how each translation a push's project holds
	// came to be (venue.EditionWrite), after the push's blocks and decisions.
	// A write about another translation than the one the venue holds is left
	// out. On a unit nobody has decided, the write's basis becomes the unit's
	// record; a tool's write from a recorded source marks the unit drafted
	// against it; and a translation the pusher wrote by hand names author in
	// the block history row this push wrote for it. It returns how many writes
	// it recorded.
	RecordEditionWrites(ctx context.Context, projectID, stream, author string, writes []venue.EditionWrite) (int, error)
	// WritersOf reads who the venue records writing each translation of the
	// items by hand, before a push stores, prunes or retires any of them, so
	// CreditMovedWriters sees the writers of wording the push removes.
	WritersOf(ctx context.Context, projectID, stream string, items []string) ([]RecordedWriter, error)
	// CreditMovedWriters credits the people who wrote a translation's wording
	// by hand at another path of the project (translation_credits). A push
	// calls it once it has stored its blocks and before it records its
	// edition writes. touched names every translation the push stored or
	// wrote. before is WritersOf over every item the push stores, prunes or
	// retires, read before it wrote any. The credits follow from what the store holds,
	// never from what the push declared.
	CreditMovedWriters(ctx context.Context, projectID, stream, pusher string, touched []TranslationRef, before []RecordedWriter) error
	// RecordDirector names member as answering for every translation this
	// push brought in that no person is recorded writing by hand: the block
	// history rows the push wrote for a new translation revision. A revision
	// the venue already held writes no row, so it keeps the attribution it
	// has. Separation of duties then judges member as its author
	// (TargetAuthorStore), whatever the push declared about how it was
	// written. It returns how many rows it named.
	RecordDirector(ctx context.Context, projectID, stream, member string) (int, error)
	// RecordSelfReviews records member's self-review of each translation at,
	// at the wording the push leaves it: approvals the push carried of work
	// member directed, which in a team under a warn or block policy another
	// member's approval decides. A unit or a translation the venue does not
	// hold is left out. It returns how many it recorded.
	RecordSelfReviews(ctx context.Context, projectID, stream, member string, at []UnitVariant) (int, error)
	GetItem(ctx context.Context, projectID, stream, itemName string) (*Item, error)

	// The reads a push is judged from, on its transaction once its files
	// have moved and returned: the rows, the decisions on the named units,
	// who wrote each translation by hand, and the last author of each
	// translation (TargetAuthorStore). The review gate reads nothing about
	// the content on a connection of its own.
	GetBlocks(ctx context.Context, query BlockQuery) ([]*venue.StoredBlock, error)
	UnitDecisionsOf(ctx context.Context, projectID, stream string, units []ItemUnit) ([]venue.UnitDecision, error)
	EditionWriters(ctx context.Context, projectID, stream string, items []string) ([]EditionWriter, error)
	LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[TargetRef]string, error)
	TargetCredits(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[TargetRef]TargetCredit, error)

	GetCollectionByName(ctx context.Context, projectID, name, stream string) (*Collection, error)
	GetDefaultCollection(ctx context.Context, projectID string) (*Collection, error)

	// The collection verbs. A push declares the context its content sits in,
	// and reconciling that is part of the same transition rather than a
	// preamble to it: an updated collection moves existing governance, so a
	// reconcile that survived a failed push would leave the project governed
	// by a declaration that never landed.
	//
	// The list read is on the transaction for the same reason the item reads
	// are: reconciliation answers "does this collection exist yet" against
	// collections this same transition may have just created.
	ListCollections(ctx context.Context, projectID, stream string) ([]*Collection, error)
	CreateCollection(ctx context.Context, c *Collection) error
	UpdateCollection(ctx context.Context, c *Collection) error

	// The context ledger verbs. When a project's context lives on the venue,
	// a push carries the ledger objects the venue does not hold, and storing
	// them is part of the same transition as the content: a ledger that
	// outlived a failed push would record decisions about content that never
	// landed. Admission stores them, on the transaction ContextTx answers.
	// BindContextKey binds an unbound project and returns the key it is bound
	// to after the call.
	BindContextKey(ctx context.Context, projectID, key string) (string, error)
	// ContextTx is the push's transaction as a context transaction, which
	// admission appends the ledger through.
	ContextTx() ContextTx

	// The apply marker. A push job claims it on its own transaction, so a job
	// redelivered after the transaction committed applies nothing twice:
	// ClaimPushApply reports false for a job an earlier run applied.
	// RecordPushApply stores what the run applied, which the redelivered run
	// finishes from (see PushApplyStore.PushApplied).
	ClaimPushApply(ctx context.Context, jobID string) (bool, error)
	// HoldStream takes the stream's write lock for the rest of the push.
	// A push takes it before anything else it locks, the workspace's context
	// lock included, so two pushes to one stream never wait on each other in
	// opposite orders.
	HoldStream(ctx context.Context, projectID, stream string) error
	// RaiseContentModel records that the stream holds content of the content
	// model epoch (core/venue.ContentModelEpoch). A stream that holds content
	// of a higher one keeps its mark: the push left what it did not name.
	RaiseContentModel(ctx context.Context, projectID, stream string, epoch int) error
	RecordPushApply(ctx context.Context, jobID string, record []byte) error

	// The identity verbs. A push declares a tree, and the document each entry
	// names is resolved against what the venue holds and acted on before any
	// content lands. A renamed file's blocks are then written to the item that
	// already carries its approvals rather than to a freshly minted one.
	//
	// RenameItem moves an item to a new path, keeping its id and everything
	// hanging from it. DeleteItem removes an item the declared scope covers and
	// the declared tree does not mention.
	RenameItem(ctx context.Context, projectID, stream, itemID, newName string) error
	DeleteItem(ctx context.Context, projectID, stream, itemName string) error

	// RetireItems hides items of main whose source file is gone, and keeps
	// everything about them: blocks, translations, notes, history and
	// decisions. No read of main returns them afterwards. It returns how many
	// of the named items it retired; a name main does not hold is skipped.
	// Only main retires, so it takes no stream.
	//
	// ReturnItem brings an item of main back for the blocks that arrive at
	// its path, before they are written, and reports what returned. blocks is
	// everything that arrives for the item, so two blocks with the same words
	// each take their own retired one. A block that returns keeps its id, its
	// translations and its history, under the key it arrives with.
	RetireItems(ctx context.Context, projectID string, names []string) (int, error)
	ReturnItem(ctx context.Context, projectID, itemName string, blocks []*model.Block) (ItemReturn, error)
}

// RetiredItemStore is the optional capability of retiring items
// (PushApplier.RetireItems). A store without it has none.
type RetiredItemStore interface {
	// RetiredAmong returns which of the named items of a project's main
	// stream are retired, sorted.
	RetiredAmong(ctx context.Context, projectID string, names []string) ([]string, error)
}

// PushApplyStore is the optional capability of applying a whole push as one
// transition. A store that has it gets atomicity; one that does not is asked
// for its verbs one at a time, as before, and a push that fails partway leaves
// what it managed to write.
//
// It is asserted for by interface rather than required of ContentStore because
// the offline SQLite store on the desktop has no push to apply. It is the
// thing being pushed FROM.
type PushApplyStore interface {
	// ApplyPush runs fn against one transaction and commits it. An error from
	// fn rolls the whole transition back: nothing fn wrote survives.
	ApplyPush(ctx context.Context, fn func(PushApplier) error) error
	// PushApplied reads what an applied push job recorded (PushApplier.
	// RecordPushApply), and false for a job no committed run applied.
	PushApplied(ctx context.Context, jobID string) ([]byte, bool, error)
}

// StatisticsStore is the optional capability of a database that plans a read
// from statistics it takes from time to time.
type StatisticsStore interface {
	// RefreshStatistics takes them anew for the tables that get a row for each
	// block or translation of a project: those a push writes, and the verdicts
	// of the ship gate. Without it, a read that joins two of them can compare
	// every block of a new project with every translation of it, until the
	// database next takes them by itself.
	RefreshStatistics(ctx context.Context, projectID string) error
}
