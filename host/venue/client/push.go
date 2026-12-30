package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"slices"
	"sort"

	"google.golang.org/protobuf/proto"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
)

// This file also carries the context content type's client half: the recipe's
// declared collections travel with the push (PushContext) instead of being
// uploaded by a separate call afterwards.

// PushInitRequest is the request for the Merkle tree diff negotiation.
type PushInitRequest struct {
	ProjectID  string            `json:"project_id"`
	Stream     string            `json:"stream"`
	ItemHashes map[string]string `json:"item_hashes"` // item_name → hash
	RootHash   string            `json:"root_hash"`

	// ContextHash is the fast path for the context content type: a hash over
	// every declared collection's context entry. When it matches the server's,
	// the recipe's structure and governance are already in force and the
	// manifest carries no contexts.
	ContextHash string `json:"context_hash,omitempty"`

	// Collections names the collections the recipe declares, so the server can
	// answer which of the ones it holds are no longer declared.
	Collections []string `json:"collections,omitempty"`

	// ContentModelEpoch states the generation of content model this producer
	// reads into. A stream that has received a higher one refuses this push
	// rather than letting it flatten what a richer kapi wrote. See
	// core/venue.ContentModelEpoch. Stated at init so the refusal costs no
	// upload.
	ContentModelEpoch int `json:"content_model_epoch,omitempty"`

	// AllowModelDowngrade carries `kapi push --force` past that refusal: the
	// deliberate downgrade, for when flattening is what you meant.
	AllowModelDowngrade bool `json:"allow_model_downgrade,omitempty"`

	// SourceLanguage is the language the push takes each block's source
	// revision under (TransferUnder): the recipe's source language. A venue
	// whose project is written in another language refuses the push, since it
	// stamps every source revision under its own and would read every basis
	// the push carries as stale.
	SourceLanguage model.LocaleID `json:"source_language,omitempty"`

	// Preview and Origin say the push is a preview into an overlay of that
	// origin. The venue refuses at init a push its stream's kind or origin
	// does not take, so a refused push uploads nothing.
	Preview bool                 `json:"preview,omitempty"`
	Origin  *venue.OverlayOrigin `json:"origin,omitempty"`
}

// PushInitResponse is the response from the init endpoint.
type PushInitResponse struct {
	// UploadID is the id of the upload. With CommitOnce it is also the id of
	// the push: the server makes one push of an upload, however often its
	// commit arrives. A server older than the field makes one push for each
	// commit, so the commit is then sent once.
	UploadID           string   `json:"upload_id"`
	CommitOnce         bool     `json:"commit_once"`
	Status             string   `json:"status"` // "unchanged", "diff_computed"
	ChangedItems       []string `json:"changed_items"`
	NewItems           []string `json:"new_items"`
	DeletedItems       []string `json:"deleted_items"`
	UnchangedItemCount int      `json:"unchanged_item_count"`

	// ContextChanged reports whether the declared context differs from what the
	// server holds.
	ContextChanged bool `json:"context_changed"`

	// UndeclaredCollections lists recipe-owned collections the server holds
	// that this push no longer declares. Reported, never acted on. It is the same
	// contract as DeletedItems, and for a stronger reason: a collection is
	// where content lives, so dropping one on a recipe edit would take the
	// server-side content grouped under it with it.
	UndeclaredCollections []string `json:"undeclared_collections,omitempty"`

	// Transport is how this venue takes chunks: "direct" when it can grant
	// presigned PUTs to object storage, "proxy" when the bytes have to come
	// through the API. Stated at init because it decides how large a chunk may
	// be: the 2 MiB cap that shaped chunking is the API's request limit, and
	// nothing imposes it on a write that never reaches the API.
	Transport string `json:"transport,omitempty"`

	// Ref is the server's freshness ref for the stream, as of this
	// negotiation. It is what the commit that follows asserts, so a push does
	// not pay a second round trip to learn what it last saw. Absent from a
	// server too old to publish one.
	Ref *ref.Ref `json:"ref,omitempty"`

	// Parts names the parts beside content this venue applies with a push
	// (PushParts). A venue that names none predates them.
	Parts []string `json:"parts,omitempty"`
}

// PushCommitRequest finalizes the push.
type PushCommitRequest struct {
	UploadID      string          `json:"upload_id"`
	ProjectID     string          `json:"project_id"`
	Stream        string          `json:"stream"`
	Chunks        []ChunkRef      `json:"chunks"`
	Items         json.RawMessage `json:"items"`
	ActorID       string          `json:"actor_id"`
	WorkspaceSlug string          `json:"workspace_slug"`

	// Contexts carries the context content type: the collections the recipe
	// declares, their coordinates and their resolved governance. It rides in
	// the manifest rather than in a chunk because it is the shape the uploaded
	// items are stored into: one push is one consistent state.
	Contexts []*pb.SyncContextEntry `json:"contexts,omitempty"`

	// Decisions carries the project's committed decision record (core/state):
	// who approved which unit, when, and the hash of the translation each
	// decision blesses. A sidecar like Contexts rather than a chunk: the
	// ledger is small next to content, and it belongs in the same transaction
	// as the content it judges. The server upserts idempotently, so sending
	// the full set every push is correct first; a hash fast-path is an
	// optimization this field's shape does not preclude.
	Decisions []venue.UnitDecision `json:"decisions,omitempty"`

	// Writes carries, beside the decisions, the last recorded write of each
	// translation the project holds for the documents the push reads (see
	// CarryEditionWrites). They decide nothing and assert no component.
	Writes []venue.EditionWrite `json:"writes,omitempty"`

	// ExpectedRef is the compare-and-swap assertion: the governance components
	// this push last observed on the server. The server asserts only the ones
	// this manifest writes, and rejects with a conflict when one has moved.
	ExpectedRef ref.Ref `json:"expected_ref,omitzero"`

	// BlockPropertyKeys declares the property keys this producer's readers
	// emit, so the server knows what this push is authoritative about and
	// leaves the rest of a stored block's properties alone. See
	// core/venue.BlockPropertyKeys: it scopes deletion, never transfer.
	BlockPropertyKeys []string `json:"block_property_keys,omitempty"`

	// Scope is the set of paths this push is authoritative over: the recipe's
	// globs, or the resolved paths of a scoped push. Within it the declared
	// tree is exactly what the project holds; outside it nothing is touched.
	// A push declaring no scope removes no item. See core/venue.Scope.
	Scope venue.Scope `json:"scope,omitempty"`

	// Tree declares, per item this producer read, the block keys it holds and
	// the content hash of each, so the venue can remove what the source no
	// longer has, and can recognise a file that moved by what is inside it. A
	// push carries only what changed, so what it carries cannot say what is
	// gone; this is what says it. See core/venue.Tree.
	Tree venue.Tree `json:"tree,omitempty"`

	// WholeRecipe says the scope is the recipe's own, rather than the paths
	// of a scoped push, so the venue can report the items it holds that no
	// pattern of the recipe mentions (venue.PushOutside).
	WholeRecipe bool `json:"whole_recipe,omitempty"`

	// ContentModelEpoch is the generation this push wrote, recorded on the
	// stream once the manifest commits.
	ContentModelEpoch int `json:"content_model_epoch,omitempty"`

	// Terms is the project's terminology edits (see TermsEdits). The venue
	// applies them in the push's transaction.
	Terms *TermsEdits `json:"terms,omitempty"`

	// ContextObjects are the context ledger objects the venue does not hold,
	// when the project's context lives on the venue. The venue stores them in
	// the push's transaction.
	ContextObjects []ContextObjectWire `json:"context_objects,omitempty"`

	// Preview makes the push a preview (#4487): content only, into an
	// overlay stream over main that no AI provider drafts. A preview carries
	// no context, decisions, writes, terms or context objects.
	Preview bool `json:"preview,omitempty"`
	// Origin says where a preview's overlay came from. The venue records it
	// when the preview creates the overlay, and refuses a preview without
	// one, or one whose origin differs from the overlay's.
	Origin *venue.OverlayOrigin `json:"origin,omitempty"`
	// Head is the commit a preview's content was built from. The venue
	// records it on the overlay before the content lands, and drafts in a
	// pull request's overlay only while that head is the one approved.
	Head string `json:"head,omitempty"`
}

// PushUnchanged is the push id a push reports when the negotiation found
// nothing to send: no chunks were uploaded, no manifest was committed, and no
// worker job exists to confirm. A caller reads it as "the server already holds
// this state", never as "the server accepted a write".
const PushUnchanged = "unchanged"

// PushOption adjusts one push.
type PushOption func(*pushSettings)

type pushSettings struct {
	expected       ref.Ref
	propertyKeys   []string
	scope          venue.Scope
	tree           venue.Tree
	wholeRecipe    bool
	allowDowngrade bool
	writes         []venue.EditionWrite
	source         model.LocaleID
	terms          *TermsEdits
	ledger         []ContextObjectWire
	preview        bool
	origin         venue.OverlayOrigin
	head           string
	translations   []venue.FileTranslation
}

// AsPreview makes the push a preview: content only, into an overlay stream
// of the given origin, built from the given head commit ("" when none is
// known). The context, decisions, writes, terms and context objects the
// other options and arguments name are left out of it, and so are the
// translations of the project's files.
func AsPreview(origin venue.OverlayOrigin, head string) PushOption {
	return func(s *pushSettings) { s.preview, s.origin, s.head = true, origin, head }
}

// AssertRef makes the push a compare-and-swap over the governance it carries:
// the server refuses the commit when a component this push writes has moved
// since observed.
//
// The value to pass is the ref the caller LAST OBSERVED: the cached one, not
// one fetched at the start of this push. The payload was built by diffing
// against the cached ref, so that is the state the write is correct against; a
// freshly fetched value would happily accept a write computed from ground that
// had already shifted.
func AssertRef(observed ref.Ref) PushOption {
	return func(s *pushSettings) { s.expected = observed }
}

// DeclareBlockProperties tells the server which block property keys this
// producer's readers emit, so a push is authoritative about those and about
// nothing else. Computed over every block the producer read. See
// core/venue.BlockPropertyKeys.
//
// A push that declares nothing is read as knowing nothing, so it adds and
// updates but never removes: an older kapi cannot delete a field it has never
// heard of.
func DeclareBlockProperties(keys []string) PushOption {
	return func(s *pushSettings) { s.propertyKeys = keys }
}

// DeclareTree tells the venue what this producer read: the scope it is
// authoritative over, and every item within it, with the block keys and content
// hashes each holds now.
//
// Scope and tree together state what was removed. A payload of changed blocks
// cannot: a removed string is no longer sent, and a venue that upserts what
// arrives keeps it forever. The venue treats an item missing from the tree as
// removed when it is inside the scope, and leaves every other item alone, so
// `kapi push <subdir>` changes nothing outside that subdir.
//
// A push that declares no scope removes no item. An older producer makes no
// claim about what is missing, so its push only adds.
func DeclareTree(scope venue.Scope, tree venue.Tree) PushOption {
	return func(s *pushSettings) {
		s.scope = scope
		s.tree = tree
	}
}

// ForWholeRecipe says the declared scope is the whole recipe's.
func ForWholeRecipe() PushOption {
	return func(s *pushSettings) { s.wholeRecipe = true }
}

// CarryEditionWrites sends, beside the decisions, the last recorded write of
// each translation the project holds for the documents this push reads: the
// source it was made from and who wrote it (venue.EditionWrite). A venue grades
// a translation stale against that source and asks separation of duties of its
// writer, and a translation a run on this checkout produced reaches the venue
// with neither otherwise. A push carrying them commits even when the venue
// holds every block it sends.
func CarryEditionWrites(writes []venue.EditionWrite) PushOption {
	return func(s *pushSettings) { s.writes = writes }
}

// CarryTranslations sends translations the project's files hold for texts the
// venue said have none (TreeResponse.Languages), beside the blocks. The venue
// writes one only where it still has none, for a pusher who may translate into
// its language, and says how many it took (venue.PushTranslations).
func CarryTranslations(translations []venue.FileTranslation) PushOption {
	return func(s *pushSettings) { s.translations = translations }
}

// TransferUnder names the project's source language, the language a venue
// takes the revision of each block's source under. The push folds that
// revision into each block's transfer hash (venue.RecordHash) as the venue
// folds the one it stored, so a block whose inline codes alone changed is
// sent. A push that names none takes the revision under no language, and a
// venue holding a project with a source language then reads every block it
// sends as changed.
func TransferUnder(source model.LocaleID) PushOption {
	return func(s *pushSettings) { s.source = source }
}

// AllowModelDowngrade lets this push write content from an older model
// generation than the stream has already received. It is what `kapi push --force`
// means when the two disagree. Without it the server refuses, because the
// alternative is silently flattening work a richer kapi did.
func AllowModelDowngrade() PushOption {
	return func(s *pushSettings) { s.allowDowngrade = true }
}

// PushContext is everything the context content type contributes to one push:
// the entries themselves and the hash negotiated at init. Callers build it with
// NewPushContext so the two cannot drift apart.
//
// Settings and Governance are the recipe-owned project settings, resolved to
// their effective values, and the recipe's governance document
// (core/project.EncodeGovernance). Neither travels on the push's wire: the
// push records them as a governance write in the project's log
// (core/projector.Governance), which travels with the context ledger.
type PushContext struct {
	Entries    []*pb.SyncContextEntry
	Hash       string
	Settings   venue.ProjectSettings
	Governance json.RawMessage
}

// NewPushContext stamps each entry's content hash, folds them into the push's
// context hash, and returns both. A push with no declared collections yields
// the empty-fold hash, which is exactly what a server holding no collections
// computes, so an uncoordinated project negotiates "unchanged" rather than
// re-reconciling nothing on every push.
func NewPushContext(entries []*pb.SyncContextEntry) *PushContext {
	return &PushContext{Entries: entries, Hash: venue.ContextHashOf(entries)}
}

// names returns the declared collection names, for the init negotiation.
func (p *PushContext) names() []string {
	if p == nil {
		return nil
	}
	out := make([]string, 0, len(p.Entries))
	for _, e := range p.Entries {
		if e != nil && e.Name != "" {
			out = append(out, e.Name)
		}
	}
	return out
}

// ChunkRef identifies a single uploaded chunk in the push commit manifest.
// Hash is the SHA-256 of the exact bytes uploaded (after optional zstd compression)
// and must match how the blob store keys the chunk so the worker can retrieve it.
type ChunkRef struct {
	Index       int    `json:"index"`
	ContentType string `json:"content_type"`
	Hash        string `json:"hash"`
	RecordCount int    `json:"record_count"`
	ByteSize    int64  `json:"byte_size"`
}

const (
	// maxChunkRecords caps the number of blocks per chunk regardless of size.
	maxChunkRecords = 500

	// maxProxyChunkMarshaledBytes bounds the *marshaled* (uncompressed) size of
	// a single chunk's blocks when the chunk travels through the API. The proxy
	// upload path reads the request body with io.LimitReader(body, 2 MiB) and
	// silently truncates anything larger, which would make the client-computed
	// chunk hash diverge from the stored bytes and fail the commit's
	// BlobStore.Exists check.
	//
	// The 2 MiB cap applies to the *compressed* chunk. zstd never expands
	// real-world content, so a marshaled chunk kept under this threshold stays
	// safely under the compressed cap even in the pathological no-compression
	// case (incompressible payloads), with comfortable headroom for the proto
	// chunk envelope. Sizing the boundary from proto.Size of each block (which
	// accounts for source text, targets, annotations, skeleton, runs: the
	// whole serialized block) rather than from SourceText alone is what
	// prevents oversized chunks from slipping through.
	maxProxyChunkMarshaledBytes = 1536 * 1024 // 1.5 MiB

	// maxDirectChunkMarshaledBytes is the same bound when the chunk goes
	// straight to object storage. No request handler is in the path, so the API
	// imposes nothing; what remains is the producer's own memory, since a
	// window of chunks is held while it uploads in parallel.
	//
	// Sized from object-storage guidance, which puts useful part sizes at
	// 16–64 MB: below that band the per-request overhead starts to dominate,
	// above it a failure costs more to retry than it saves. This is the bottom
	// of the band on purpose: the bound is on the MARSHALED bytes, which are
	// then compressed, so the object that lands is smaller again, and the
	// window holds several of them at once.
	maxDirectChunkMarshaledBytes = 16 * 1024 * 1024 // 16 MiB
)

// Push performs a complete push: init → upload chunks → commit.
//
// blocksByItem maps item_name → the blocks the producer found changed when it
// diffed its scan against the venue's tree. An unchanged item is absent from
// it. The hashes sent at init cover that subset and are change indicators,
// never Merkle roots over the project. items is the item metadata.
//
// pushCtx is the context content type, the collections the recipe declares.
// They travel in the commit manifest, so they land in the same transaction as
// the items stored into them. A nil pushCtx leaves the declared context alone.
//
// What was removed travels as the declared scope and tree (DeclareTree). A
// collection the recipe no longer names is reported
// (initResp.UndeclaredCollections), never deleted.
func (c *Client) Push(ctx context.Context, blocksByItem map[string][]*model.Block, items []ItemMeta, pushCtx *PushContext, decisions []venue.UnitDecision, opts ...PushOption) (*SyncPushResponse, error) {
	var settings pushSettings
	for _, opt := range opts {
		opt(&settings)
	}
	if settings.preview {
		pushCtx, decisions = nil, nil
		settings.writes, settings.terms, settings.ledger = nil, nil, nil
		settings.translations = nil
	}
	// Guard a nil client: callers build the client from the recipe's server:
	// block, which is absent until the project is connected. Return a clear
	// error instead of a nil-pointer panic in projectPrefix/streamPrefix.
	if c == nil {
		return nil, errors.New("bowrain: project is not connected to a server. Run 'kapi init --server <url>' to connect")
	}
	// 1. Hashes over the blocks being sent, for init's fast path only. They are
	//    change indicators, not authoritative roots. What this push claims
	//    about the project's whole content is the declared tree, and what it is
	//    authoritative over is the declared scope.
	itemHashes := make(map[string]string)
	for itemName, blocks := range blocksByItem {
		blockHashes := make(map[string]string, len(blocks))
		for _, b := range blocks {
			// Keyed on the DURABLE identity, matching what the venue stores as
			// source_id. Keyed on the reader's id instead, deleting a paragraph
			// renumbered every block below it and the push reported an untouched
			// file as wholly changed.
			blockHashes[convergence.BlockKey(b)] = venue.RecordHash(b, settings.source)
		}
		itemHashes[itemName] = venue.ComputeItemHash(blockHashes)
	}
	rootHash := venue.ComputeRootHash(itemHashes)

	// A venue answers "unchanged" by the hashes of the blocks, which say
	// nothing of a translation, so a push that brings one asks for no such
	// answer.
	translations := make([]*pb.SyncTranslation, 0, len(settings.translations))
	for _, t := range settings.translations {
		sent, err := venue.TranslationToProto(t)
		if err != nil {
			return nil, fmt.Errorf("translation of %s in %s: %w", t.Unit, t.Item, err)
		}
		translations = append(translations, sent)
	}
	if len(translations) > 0 {
		rootHash = ""
	}

	// 2. Init: send item hashes and the declared context.
	initResp, err := c.pushInit(ctx, PushInitRequest{
		ItemHashes:          itemHashes,
		RootHash:            rootHash,
		ContextHash:         contextHashOf(pushCtx),
		Collections:         pushCtx.names(),
		ContentModelEpoch:   venue.ContentModelEpoch,
		AllowModelDowngrade: settings.allowDowngrade,
		SourceLanguage:      settings.source,
		Preview:             settings.preview,
		Origin:              previewOrigin(settings),
	})
	if err != nil {
		return nil, fmt.Errorf("push init: %w", err)
	}
	if err := settings.checkParts(initResp.Parts); err != nil {
		return nil, err
	}

	if initResp.Status == "unchanged" {
		// Content and context are already in force. A caller carrying
		// decisions, terms or context ledger objects still has them to land,
		// so it proceeds to an empty-chunk commit rather than returning here.
		// The caller only passes decisions when they changed, so the common
		// unchanged push still takes this exit.
		if len(decisions) == 0 && len(settings.writes) == 0 &&
			settings.terms == nil && len(settings.ledger) == 0 {
			resp := &SyncPushResponse{
				PushID:                PushUnchanged,
				UndeclaredCollections: initResp.UndeclaredCollections,
				ServerRef:             initResp.Ref,
			}
			return resp, nil
		}
		commitResp, err := c.pushCommit(ctx, initResp, PushCommitRequest{
			Stream:         c.stream,
			Decisions:      decisions,
			Writes:         settings.writes,
			ExpectedRef:    settings.expected,
			Terms:          settings.terms,
			ContextObjects: settings.ledger,
		})
		if err != nil {
			return nil, fmt.Errorf("push commit (records, terms and context): %w", err)
		}
		if commitResp != nil {
			commitResp.UndeclaredCollections = initResp.UndeclaredCollections
			commitResp.ServerRef = initResp.Ref
		}
		return commitResp, nil
	}

	// initResp's item verdicts are not read: without a declared scope, an item
	// absent from a push means "not looked at" as readily as "removed". The
	// declared tree and scope state both.
	//
	// The context reconcile is skipped when the server already holds this
	// context. The entries are dropped from the manifest rather than sent and
	// ignored, so an unedited recipe costs nothing beyond the hash it
	// negotiated on.
	contexts := pushCtx.entriesIfChanged(initResp.ContextChanged)

	// 3. The blocks to send were decided before this call: the producer fetched
	// the venue's tree and diffed its scan against it locally, which is what
	// replaced a negotiation that descended one item at a time. What arrives
	// here IS the pack.
	//
	// How it travels is the venue's to say. A deployment whose blob store is a
	// directory has no presigning, and its pushes proxy exactly as before.
	transport := initResp.Transport
	if transport == "" {
		transport = TransportProxy
	}

	// 4. Stage and write the pack.
	var chunks []ChunkRef
	chunkIndex, blocksUploaded := 0, 0

	// Sorted, so a push's chunks are the same bytes on every run and a retry
	// re-uploads to the same content-addressed keys.
	sendItems := make([]string, 0, len(blocksByItem))
	for itemName := range blocksByItem {
		sendItems = append(sendItems, itemName)
	}
	sort.Strings(sendItems)

	// Chunks are staged into a window and written a window at a time: the
	// window bounds how much of the pack is in memory at once, and is the unit
	// one grant of presigned URLs covers and one round of parallel PUTs writes.
	chunkLimit := maxProxyChunkMarshaledBytes
	if transport == TransportDirect {
		chunkLimit = maxDirectChunkMarshaledBytes
	}
	var window []*stagedChunk

	flushWindow := func() error {
		refs, err := c.uploadWindowOfChunks(ctx, initResp.UploadID, window)
		if err != nil {
			return err
		}
		chunks = append(chunks, refs...)
		window = nil
		return nil
	}

	seal := func(chunk *pb.SyncChunk) error {
		staged, err := c.stageChunk(chunkIndex, chunk)
		if err != nil {
			return fmt.Errorf("stage chunk %d: %w", chunkIndex, err)
		}
		chunkIndex++
		window = append(window, staged)
		if len(window) >= uploadWindow {
			return flushWindow()
		}
		return nil
	}

	err = blockChunks(sendItems, blocksByItem, chunkLimit, func(blocks []*pb.SyncBlock) error {
		blocksUploaded += len(blocks)
		return seal(&pb.SyncChunk{ContentType: "blocks", RecordCount: int32(len(blocks)), Blocks: blocks})
	})
	if err != nil {
		return nil, err
	}
	err = inChunks(slices.Values(translations), chunkLimit, func(run []*pb.SyncTranslation) error {
		return seal(&pb.SyncChunk{ContentType: venue.TranslationsChunk, RecordCount: int32(len(run)), Translations: run})
	})
	if err != nil {
		return nil, err
	}
	if err := flushWindow(); err != nil {
		return nil, err
	}

	// 5. Commit.
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		return nil, fmt.Errorf("marshal items: %w", err)
	}
	commitResp, err := c.pushCommit(ctx, initResp, PushCommitRequest{
		// The server takes the stream from the authorized route path; this
		// field only matters to a deployment whose commit route carries no ref.
		Stream:            c.stream,
		Chunks:            chunks,
		Items:             itemsJSON,
		Contexts:          contexts,
		Decisions:         decisions,
		Writes:            settings.writes,
		ExpectedRef:       settings.expected,
		BlockPropertyKeys: settings.propertyKeys,
		Scope:             settings.scope,
		Tree:              settings.tree,
		WholeRecipe:       settings.wholeRecipe && len(settings.scope) > 0,
		ContentModelEpoch: venue.ContentModelEpoch,
		Terms:             settings.terms,
		ContextObjects:    settings.ledger,
		Preview:           settings.preview,
		Origin:            previewOrigin(settings),
		Head:              settings.head,
	})
	if err != nil {
		return nil, fmt.Errorf("push commit: %w", err)
	}
	if commitResp != nil {
		commitResp.UndeclaredCollections = initResp.UndeclaredCollections
		commitResp.ServerRef = initResp.Ref
		commitResp.ChunkCount = len(chunks)
		commitResp.BlocksUploaded = blocksUploaded
	}

	return commitResp, nil
}

// blockChunks hands the blocks of items to seal in chunks that stay under the two
// limits of inChunks. Small items share a chunk, because each chunk costs an upload
// and a lookup at the commit. An item is split only when it is too large for one.
func blockChunks(items []string, blocksByItem map[string][]*model.Block, limit int, seal func([]*pb.SyncBlock) error) error {
	var run []*pb.SyncBlock
	size := 0
	flush := func() error {
		if len(run) == 0 {
			return nil
		}
		full := run
		run, size = nil, 0
		return seal(full)
	}
	for _, item := range items {
		blocks := blocksToSend(item, blocksByItem[item])
		whole, wholeSize, fits := oneChunk(blocks, limit)
		if !fits || len(run)+len(whole) > maxChunkRecords || size+wholeSize > limit {
			if err := flush(); err != nil {
				return err
			}
		}
		if !fits {
			if err := inChunks(blocks, limit, seal); err != nil {
				return err
			}
			continue
		}
		run, size = append(run, whole...), size+wholeSize
	}
	return flush()
}

// oneChunk returns all records and their marshaled size when they fit in one chunk.
// It stops at the first record that does not, so a large item is never held whole.
func oneChunk[T proto.Message](records iter.Seq[T], limit int) (run []T, size int, fits bool) {
	for r := range records {
		size += proto.Size(r)
		if len(run) == maxChunkRecords || size > limit {
			return nil, 0, false
		}
		run = append(run, r)
	}
	return run, size, true
}

// blocksToSend returns the blocks of an item as a push sends them.
func blocksToSend(item string, blocks []*model.Block) iter.Seq[*pb.SyncBlock] {
	return func(yield func(*pb.SyncBlock) bool) {
		for _, b := range blocks {
			sb := venue.BlockToProto(b, item)
			// Skeleton is format scaffolding that belongs at the connector edge,
			// not durably in the content store: the standing invariant keeps it
			// off the default push wire. The proto field stays reserved for the
			// future opt-in (backlog 014); until that exists, the default push
			// drops it so skeleton bytes never land in the staging chunk blobs.
			// The converter still round-trips it losslessly for the parity guard.
			sb.SkeletonJson = nil
			if !yield(sb) {
				return
			}
		}
	}
}

// inChunks hands records to seal in runs that stay under the two limits of a
// chunk: limit marshaled bytes, the full size of each record rather than its
// text, and maxChunkRecords records. A record larger than the limit goes alone.
func inChunks[T proto.Message](records iter.Seq[T], limit int, seal func([]T) error) error {
	var run []T
	size := 0
	for r := range records {
		n := proto.Size(r)
		if len(run) >= maxChunkRecords || len(run) > 0 && size+n > limit {
			if err := seal(run); err != nil {
				return err
			}
			run, size = nil, 0
		}
		run, size = append(run, r), size+n
	}
	if len(run) == 0 {
		return nil
	}
	return seal(run)
}

// contextHashOf returns the push's negotiated context hash, or "" when the
// caller pushes no context at all. The empty string is distinct from the
// empty-fold hash: it means "this push makes no claim about the declared
// context", which is what stops a content-only caller from looking like a
// recipe that just deleted every collection.
func contextHashOf(p *PushContext) string {
	if p == nil {
		return ""
	}
	return p.Hash
}

// entriesIfChanged returns the entries to put in the manifest: none when the
// server reported the context unchanged, and none when the caller pushes no
// context.
func (p *PushContext) entriesIfChanged(changed bool) []*pb.SyncContextEntry {
	if p == nil || !changed {
		return nil
	}
	return p.Entries
}

func (c *Client) pushInit(ctx context.Context, req PushInitRequest) (*PushInitResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal push init request: %w", err)
	}
	u := c.streamPrefix() + "/push/init"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	// Init compares and stores nothing.
	resp, err := c.Do(sameEffect(httpReq))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, NewStatusError("push init", resp.StatusCode, b)
	}
	var result PushInitResponse
	return &result, json.NewDecoder(resp.Body).Decode(&result)
}

// PushCommitOp is the StatusError.Path of a refused push commit, the request
// that stores a push or none of it.
const PushCommitOp = "push commit"

// pushCommit commits the upload that init opened.
func (c *Client) pushCommit(ctx context.Context, init *PushInitResponse, req PushCommitRequest) (*SyncPushResponse, error) {
	req.UploadID = init.UploadID
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal push commit request: %w", err)
	}
	u := c.streamPrefix() + "/push/commit"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if init.CommitOnce && init.UploadID != "" {
		httpReq = sameEffect(httpReq)
	}
	resp, err := c.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, NewStatusError(PushCommitOp, resp.StatusCode, b)
	}
	var result SyncPushResponse
	return &result, json.NewDecoder(resp.Body).Decode(&result)
}

// previewOrigin is the origin a commit carries: a preview's, and none for any
// other push.
func previewOrigin(s pushSettings) *venue.OverlayOrigin {
	if !s.preview {
		return nil
	}
	o := s.origin
	return &o
}
