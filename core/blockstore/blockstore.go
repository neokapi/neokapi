// Package blockstore defines the substrate for kapi flows: a
// block-addressed, append-only overlay store with multiple providers
// (in-memory, local sqlite cache, remote). Tools operate against a
// Session opened on a Store; the executor wires the right provider
// based on the project's declared store.
//
// See Framework AD-008 for the design.
//
// Design summary:
//   - Blocks are content-addressed by hash. Once written, they are
//     immutable. Flows don't rewrite them; they append overlays.
//   - Overlays are append layers keyed by (kind, blockHash). "kind"
//     is a namespace string ("targets", "annotations/terms", …).
//     Different tools write different kinds in parallel.
//   - Every provider supports forward-only streaming via
//     Session.Blocks. Random access (GetBlock, GetOverlay) is
//     optional and declared via Capabilities.RandomAccess.
//   - Transactional semantics: Begin → Put*/Get* → Commit or
//     Rollback. Providers that don't support rollback (memory)
//     commit-on-close.
package blockstore

import (
	"context"
	"errors"
	"iter"

	"github.com/neokapi/neokapi/core/kbf"
)

// Block is the unit of translation tracking. Aliased from core/kbf
// so the store speaks the same type extractors produce.
type Block = kbf.Block

// Capabilities advertises what a provider supports. Tools that need
// more than bare streaming probe this at Session.Capabilities() and
// fail fast when missing.
type Capabilities struct {
	// RandomAccess: GetBlock / GetOverlay / ListOverlays are O(log n)
	// or better. Memory and cache: yes. remote: server-dependent.
	RandomAccess bool
	// Concurrent: multiple Sessions can write different overlay kinds
	// in parallel without corrupting state. cache (SQLite WAL): yes.
	// memory: no (single goroutine). remote: depends on server-side
	// semantics.
	Concurrent bool
	// Remote: provider is network-backed. Hint for tools to prefer
	// batched reads/writes and avoid per-block RTTs.
	Remote bool
	// Writable: PutBlock / PutOverlay are allowed.
	Writable bool
	// Persistent: the store survives the process and reuses its state
	// across runs (SQLite cache, remote ContentStore). The default
	// in-memory store is NOT persistent, its overlay cache is discarded
	// when the process exits, so writing overlays during a one-shot run
	// is wasted work. Executors use this to route one-shot runs through
	// the plain streaming Tool.Process path instead of SessionTool's
	// overlay-caching SessionProcess. memory: no. cache/remote: yes.
	Persistent bool
}

// Store is the top-level provider handle. A Store is opened once per
// kapi process against a project's declared location, then each flow
// opens Sessions on it.
//
// What a block's key is, and what an overlay's payload is, differ by
// implementation. The memory store and sqlitestore keep a block under the
// Hash its caller gives it and an overlay's Payload as the bytes given; the
// shared conformance suite (runStoreSuite) asserts that. A server-side store
// that files blocks in its content tables keys a block by the content hash it
// computes from the block's runs, and decodes a target overlay into columns.
// The Session methods below say, for each operation, what holds in both and
// what holds in only one.
type Store interface {
	// Begin opens a Session. Sessions hold the transaction scope:
	// every Put* is buffered until Commit succeeds (or discarded
	// on Rollback/Close-without-Commit). For streaming read-only
	// work, Commit is a no-op.
	Begin(ctx context.Context) (Session, error)

	// Capabilities advertises what this provider supports. Safe to
	// call before Begin.
	Capabilities() Capabilities

	// Close releases any long-lived resources (DB handle, open
	// zip). Safe to call multiple times.
	Close() error
}

// Overlay is one append-layer entry for a block. Opaque JSON-serialisable
// payload; schema is owned by the tool kind ("targets", "annotations/qa",
// …).
type Overlay struct {
	// Kind namespaces the overlay. Conventions:
	//   "targets/<locale>"            → translated targets
	//   "annotations/<name>"          → term matches, content memory fuzzies, findings
	//   "skeletons/<format>"          → round-trip skeletons
	// Dots and slashes in Kind are allowed; stores must not interpret
	// them beyond indexing.
	Kind string
	// BlockHash is the content-addressed key.
	BlockHash string
	// Payload is the tool-owned JSON body.
	Payload []byte
	// UpdatedAt in UTC. Zero value means the store picks (usually
	// time.Now()).
	UpdatedAt int64 // Unix seconds
}

// BlockFilter scopes a Blocks iteration. Providers that support
// random access can push the filter down; streaming providers iterate
// everything and apply it client-side.
type BlockFilter struct {
	// Collection restricts to one collection by name. Empty = all.
	Collection string
	// Translatable, if set, restricts to blocks where
	// Block.Translatable matches the flag value.
	Translatable *bool
	// Limit caps the number of blocks returned. 0 = no limit.
	Limit int
}

// Session is the transaction handle on a Store. One Session per flow
// run (or per logical unit of work). Close-without-Commit is treated
// as Rollback.
type Session interface {
	Capabilities() Capabilities

	// Blocks streams every block visible to this session, filtered.
	// Providers with RandomAccess may push the filter down; others
	// iterate everything. Order is stable within one session but
	// otherwise unspecified.
	//
	// A caller may read and write through the session between items. A
	// provider may read the store a page at a time to allow that (the
	// SQLite store does), so a session without a transaction of its own
	// (an autocommit session) can see blocks other sessions commit while
	// it iterates. Each block is still yielded at most once.
	Blocks(filter BlockFilter) iter.Seq2[*Block, error]

	// GetBlock returns a single block by hash. Requires RandomAccess.
	// Returns (nil, ErrNotFound) when the hash is unknown. In the memory
	// store and sqlitestore the hash is the Block.Hash the block was put
	// under. A store that keys blocks by content finds a block by its
	// computed content hash only, so a caller-chosen Hash that is not the
	// content hash is not found there.
	GetBlock(hash string) (*Block, error)

	// PutBlock writes or replaces a block. Provider may coalesce;
	// visible after Commit. The memory store and sqlitestore reject a
	// block with an empty Hash; a store that keys blocks by content
	// computes the key and ignores Hash.
	PutBlock(collection string, b *Block) error

	// GetOverlay returns one overlay by (kind, blockHash). Returns
	// ErrNotFound when absent. Requires RandomAccess.
	GetOverlay(kind, blockHash string) (Overlay, error)

	// PutOverlay appends or replaces an overlay. Idempotent per
	// (kind, blockHash) in every store: putting the payload the overlay
	// already holds changes nothing, its UpdatedAt included.
	//
	// What "the payload it already holds" means differs. The memory store
	// and sqlitestore compare Payload bytes, accept an overlay on a hash no
	// block holds, and return the bytes given from GetOverlay. A store that
	// decodes a target overlay into columns compares the decoded content,
	// refuses an overlay on a hash that names no block (ErrNotFound), and
	// returns an equivalent payload from GetOverlay rather than the same
	// bytes.
	PutOverlay(s Overlay) error

	// ListOverlays streams every overlay of a given kind. It reads the
	// store as Blocks does: the session stays usable between items, and an
	// autocommit session can see overlays committed meanwhile.
	ListOverlays(kind string) iter.Seq2[Overlay, error]

	// Commit makes buffered writes visible. After Commit the session
	// is closed; further Put* calls return ErrClosed.
	Commit() error

	// Rollback discards buffered writes and closes the session.
	Rollback() error

	// Close releases the session. Equivalent to Rollback if not
	// already committed. Safe to call multiple times.
	Close() error
}

// OverlayEnumerator is an optional Session capability: enumerate every
// overlay regardless of kind, in (kind, blockHash) order. Stores that can
// scan their full overlay space (memory, sqlite cache) implement it; it is
// what the block-store exporter uses to snapshot all in-progress work
// without knowing the kinds up front. Streaming/remote sessions that can't
// enumerate need not implement it, callers fall back to per-kind
// ListOverlays.
type OverlayEnumerator interface {
	// AllOverlays streams every overlay the session can see, ordered by
	// (kind, blockHash) for deterministic export.
	AllOverlays() iter.Seq2[Overlay, error]
}

// BlockPurger is an optional Session capability: drop every block in one call,
// leaving overlays intact. A full re-extraction rebuilds the block set from
// source, so it clears the previous set first rather than relying on per-key
// upserts (whose keys can change between kapi versions). Stores that can't
// bulk-delete need not implement it, callers treat its absence as a no-op.
type BlockPurger interface {
	DeleteBlocks() error
}

// BlockIndex is what a store indexes a block by beside its payload: the facts
// a decision ledger names and grades a block with, which the wire block does
// not carry.
type BlockIndex struct {
	// Unit is the key a decision names the block by within its document: the
	// block's durable key, else its name, else its id.
	Unit string
	// SourceRevisions are the revisions of the block's source under every key
	// a reader may have taken one under (model.Block.SourceRevisions), the one
	// the block files its source by first. A decision's basis is current when
	// it is any of them.
	SourceRevisions []string
	// SourceHash is the content hash of the source text (state.SourceHash),
	// which a decision recorded before revisions is graded by.
	SourceHash string
}

// IndexedPutter is an optional Session capability: write a block together with
// the facts it is indexed by. Extraction, which reads the model block those
// facts come from, writes through it; a store without it is written with
// PutBlock and indexes the block by its id.
type IndexedPutter interface {
	PutIndexedBlock(collection string, b *Block, at BlockIndex) error
}

// Sentinel errors returned by Store/Session implementations.
var (
	// ErrNotFound indicates a block hash or overlay (kind,hash) not
	// present in the store.
	ErrNotFound = errors.New("blockstore: not found")
	// ErrClosed indicates an operation on a session that has already
	// been committed, rolled back, or closed.
	ErrClosed = errors.New("blockstore: session closed")
	// ErrReadOnly indicates a write attempt against a read-only store.
	ErrReadOnly = errors.New("blockstore: read-only")
	// ErrCapability indicates an operation requiring a capability the
	// provider doesn't advertise (e.g. GetBlock without RandomAccess).
	ErrCapability = errors.New("blockstore: capability not supported")
)
