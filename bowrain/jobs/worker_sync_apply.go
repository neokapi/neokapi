package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage/blobverify"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
	"google.golang.org/protobuf/proto"
)

// A push lands in two steps. Staging reads and writes nothing. Applying writes,
// and reads only what it has written.
//
// Staging downloads every chunk and verifies it against the manifest's hash.
// It decodes the chunk, checks the optimistic-concurrency hashes and merges
// forward the block properties this producer does not declare. Every check
// reads the state the push started from. A check made chunk by chunk could
// compare a client's expectation with content the same push had just written.
//
// Applying then runs on one transaction (store.PushApplyStore), so the whole
// transition lands or none of it does.

// stagedGroup is one item's blocks, decoded and checked, waiting to be written.
// An empty ItemName is the item-less group: blocks that belong to no file, which
// the desktop editor writes when it saves a target.
type stagedGroup struct {
	ItemName string
	Blocks   []*model.Block
	Meta     *pb.SyncItemMeta
	// expected are the hashes the producer read for the rows its blocks
	// replace (checkExpectedHashes).
	expected []expectedHash
	// declared are the property keys the producer's readers record
	// (keepUndeclaredProperties).
	declared []string
	// rows are the stored rows the group's blocks write back to. Such a group
	// brings translations the project's files hold onto texts the push did not
	// send (addFileTranslations), and stores no item row.
	rows []*venue.StoredBlock
}

// expectedHash is the content hash a producer read for one row, with the two
// ways a pushed block names its row: the row id a pull handed it, and the key
// the store files the row under (syncBlockKey).
type expectedHash struct{ rowID, key, hash string }

// stagePush turns the manifest's chunks into groups ready to write, or fails
// having written nothing. Every failure marks the job failed with the reason,
// because the caller cannot say more than this function already knows.
func stagePush(
	ctx context.Context,
	deps *WorkerDeps,
	job *TranslationJob,
	manifest *syncPushManifest,
	projectID, stream string,
	itemMetas map[string]*pb.SyncItemMeta,
	chunkKey func(hash string) string,
) ([]stagedGroup, []venue.FileTranslation, error) {
	var staged []stagedGroup
	var translations []venue.FileTranslation

	for _, chunkRef := range manifest.Chunks {
		emitLog(deps, job.StepID, "info",
			fmt.Sprintf("Reading chunk %d (%s, %d records)", chunkRef.Index, chunkRef.ContentType, chunkRef.RecordCount),
			nil)

		// The manifest's hash is a promise about the bytes, not just the name of
		// a place to find them. blobverify.Read re-derives it, so a manifest
		// cannot make the worker parse bytes that were never uploaded under
		// that digest. Bytes that do not match are removed (only that object,
		// never a correct copy written since), so the next push uploads the
		// chunk again instead of failing on it every time.
		chunkData, err := blobverify.Read(ctx, deps.BlobStore, chunkKey(chunkRef.Hash))
		if errors.Is(err, blobverify.ErrContentMismatch) {
			markJobFailed(ctx, deps, job.ID,
				fmt.Sprintf("chunk %d content does not match its hash", chunkRef.Index))
			return nil, nil, fmt.Errorf("chunk %d: content does not match hash %s", chunkRef.Index, chunkRef.Hash)
		}
		if err != nil {
			markJobFailed(ctx, deps, job.ID,
				fmt.Sprintf("chunk %d download failed: %s", chunkRef.Index, err.Error()))
			return nil, nil, fmt.Errorf("download chunk %d: %w", chunkRef.Index, err)
		}

		// Attempt zstd decompression (compressed chunks start with zstd magic bytes).
		if deps.Decompressor != nil && len(chunkData) > 4 {
			if decompressed, derr := deps.Decompressor.Decompress(chunkData); derr == nil {
				chunkData = decompressed
			}
			// If decompression fails, assume uncompressed data and continue.
		}

		var chunk pb.SyncChunk
		if err := proto.Unmarshal(chunkData, &chunk); err != nil {
			markJobFailed(ctx, deps, job.ID, "invalid chunk data")
			return nil, nil, fmt.Errorf("unmarshal chunk %d: %w", chunkRef.Index, err)
		}

		switch chunk.ContentType {
		case "blocks":
			groups, err := stageBlockChunk(&chunk, itemMetas, manifest.BlockPropertyKeys)
			if err != nil {
				markJobFailed(ctx, deps, job.ID, err.Error())
				return nil, nil, err
			}
			staged = append(staged, groups...)

		case venue.TranslationsChunk:
			sent, err := stageTranslationChunk(&chunk)
			if err != nil {
				markJobFailed(ctx, deps, job.ID, err.Error())
				return nil, nil, err
			}
			translations = append(translations, sent...)

		case "terms", "memory", "media":
			// These content types are not yet implemented. Rather than silently
			// dropping the payload and marking the job Completed (which would lose
			// data for any client that emits them), fail the job explicitly.
			err := fmt.Errorf("sync: content type %q (chunk %d) is not yet supported", chunk.ContentType, chunkRef.Index)
			markJobFailed(ctx, deps, job.ID, err.Error())
			return nil, nil, err

		default:
			err := fmt.Errorf("sync: unknown content type %q (chunk %d)", chunk.ContentType, chunkRef.Index)
			markJobFailed(ctx, deps, job.ID, err.Error())
			return nil, nil, err
		}
	}

	return staged, translations, nil
}

// stageBlockChunk decodes one blocks chunk into per-item groups. What the
// payload expects of the stored rows is checked on the push's transaction
// (checkExpectedHashes, keepUndeclaredProperties), under the stream's lock, so
// a web edit made after staging is seen.
func stageBlockChunk(
	chunk *pb.SyncChunk,
	itemMetas map[string]*pb.SyncItemMeta,
	declaredProperties []string,
) ([]stagedGroup, error) {
	expected := map[string][]expectedHash{}
	for _, sb := range chunk.Blocks {
		if sb.ExpectedHash != "" {
			expected[sb.ItemName] = append(expected[sb.ItemName],
				expectedHash{rowID: sb.Id, key: syncBlockKey(sb), hash: sb.ExpectedHash})
		}
	}

	// Group blocks by item. Every pushed block passes this loop, with an item
	// name or without one, so this is where the settle stamp comes off.
	itemGroups := map[string][]*model.Block{}
	for _, sb := range chunk.Blocks {
		b, err := venue.ProtoToBlock(sb)
		if err != nil {
			return nil, fmt.Errorf("decode block %s in %s: %w", sb.Id, sb.ItemName, err)
		}
		dropSettleStamp(b)
		itemGroups[sb.ItemName] = append(itemGroups[sb.ItemName], b)
	}

	// Sorted, so the order blocks are written in is the same on every run. Map
	// iteration order is not a detail here: it decides the order of rows in the
	// change log a person reads back.
	names := make([]string, 0, len(itemGroups))
	for name := range itemGroups {
		names = append(names, name)
	}
	sort.Strings(names)

	groups := make([]stagedGroup, 0, len(names))
	for _, itemName := range names {
		groups = append(groups, stagedGroup{
			ItemName: itemName,
			Blocks:   itemGroups[itemName],
			Meta:     itemMetas[itemName],
			expected: expected[itemName],
			declared: declaredProperties,
		})
	}
	return groups, nil
}

// dropSettleStamp takes the settle stamp off a block a push carries. The venue
// writes that stamp when it settles a stored block, and a producer never does,
// so a pushed block is stored without it and with the hash a producer without
// the stamp computes. The source status is left as it arrived: core/venue
// carries it on the wire, and ProtoToBlock has already moved it off the
// properties.
//
// The properties map is the decoded chunk's own, which the worker reads once
// and does not send on, so the key is deleted in place. A block the stamp was
// the only property of is left with no properties, as ProtoToBlock leaves one
// whose only property was the source status.
func dropSettleStamp(b *model.Block) {
	if _, stamped := b.Properties[store.PropSettledRevision]; !stamped {
		return
	}
	delete(b.Properties, store.PropSettledRevision)
	if len(b.Properties) == 0 {
		b.Properties = nil
	}
}

// applyStagedPush writes one push's whole transition. Every call on `tx` lands
// in the same transaction, so an error anywhere leaves the project exactly as
// the push found it.
func applyStagedPush(
	ctx context.Context,
	tx store.PushApplier,
	deps *WorkerDeps,
	job *TranslationJob,
	projectID, stream string,
	staged []stagedGroup,
	translations []venue.FileTranslation,
	plan *identityPlan,
	declared venue.Tree,
	decisions []venue.UnitDecision,
	writes []venue.EditionWrite,
	expected ref.Ref,
	gov *pushGovernor,
) (*pushOutcome, error) {
	out := &pushOutcome{}

	// The decisions ledger is read, and the decisions assertion made, before
	// this push writes anything. The assertion is about the ledger the client
	// observed. A removal or a rename this push applies below can take rows out
	// of it, and an assertion made after them compares the client's ref with a
	// ledger the push itself changed.
	var held []venue.UnitDecision
	var verdicts []venue.VerdictTime
	if len(decisions) > 0 {
		var herr error
		if held, herr = tx.ListUnitDecisions(ctx, projectID, stream); herr != nil {
			return nil, fmt.Errorf("read the decision ledger: %w", herr)
		}
		// Only records that decide something assert the decisions component.
		// Records of what was produced merge by record time, and a server run
		// writes its own between any client's pull and push.
		if venue.CarriesDecision(decisions) {
			if err := assertDecisionsHeld(expected, held); err != nil {
				return nil, err
			}
		}
	}

	// Identity first, before any content lands. A file that moved keeps the
	// item that carries its approvals, so its blocks are written to that item
	// rather than minting a second one at the new path.
	if err := plan.applyRenames(ctx, tx, projectID, stream); err != nil {
		return nil, err
	}
	out.Renamed = len(plan.Renames)
	decisions, writes, translations = plan.followMoves(declared, decisions, writes, translations)

	// Then the files that came back, for the same reason: their blocks belong
	// to the rows that hold their translations.
	returned, moved, err := plan.applyReturns(ctx, tx, projectID, stream, staged)
	if err != nil {
		return nil, err
	}
	out.Returned = returned

	// A file that moved or came back takes its decisions with it, under the
	// path and the keys this push names them by. The governance below and the
	// upsert ask which verdicts the platform holds for what the push carries,
	// so they ask the ledger as it stands now.
	if held != nil && (moved || out.Renamed > 0) {
		if held, err = tx.ListUnitDecisions(ctx, projectID, stream); err != nil {
			return nil, fmt.Errorf("read the decision ledger: %w", err)
		}
	}

	// What the producer read of the rows its blocks replace is compared with
	// what the venue holds now, on this transaction, under the stream's lock:
	// a web edit made since the push was staged is seen here.
	storedRows, err := checkStoredRows(ctx, tx, projectID, stream, staged)
	if err != nil {
		return nil, err
	}

	// Which source each block keeps when somebody changed it on the server
	// since its file last pushed it. It is settled before the gate, so the
	// gate judges the source the stream will hold.
	merge, err := mergeSources(ctx, tx, projectID, stream, gov.source, staged, storedRows, declared)
	if err != nil {
		return nil, err
	}
	decisions, writes = merge.settleRecords(held, decisions, writes)

	// The translations the project's files hold beside their source, onto the
	// texts the stream has none for. Everything below judges, stores and
	// credits them as it does a translation a block carried.
	staged, out.Translations, err = addFileTranslations(ctx, tx, projectID, stream, gov.actor, gov.source, staged, storedRows, translations)
	if err != nil {
		return nil, err
	}

	// The gate judges the push from what the venue holds now, on this
	// transaction: every file has moved and returned, under the stream's lock.
	if err := gov.judge(ctx, tx, projectID, stream, staged, decisions, writes); err != nil {
		return nil, err
	}
	// A decision the venue holds already is taken on no more texts than had it.
	// It is compared as it was sent, before anything names what it leaves out.
	decisions = gov.refuseRepeats(staged, declared, decisions, held)
	decisions = gov.nameVerdicts(held, decisions)

	// The source approvals a reviewer already declined, read on this
	// transaction before the gate judges the approvals this push carries.
	if err := gov.prepareProposals(ctx, tx, projectID, stream, staged, decisions); err != nil {
		return nil, err
	}

	// Review governance, before any content is written. Every rung above
	// translated this payload claims, and every established unit it takes back, is put
	// to the platform's own gate, and what fails it is settled here rather
	// than stored and undone later. The content is untouched: a push moves
	// content, and only the verdict on it is the platform's to withhold or to
	// keep. A verdict the venue recorded after the producer read the unit
	// stands against the pushed one, before the gate judges what remains.
	decisions, err = gov.keepNewerVerdicts(ctx, tx, projectID, stream, staged, decisions, held)
	if err != nil {
		return nil, err
	}
	gov.keepWriters(staged)
	gov.vetTargets(staged)
	// A block's own source approval goes to the same gate, whether or not the
	// block names an item.
	gov.vetSources(staged)

	// Who wrote each translation of every item this push may change, before
	// it stores, prunes or retires any, so a writer whose wording leaves its
	// path with this push is still known where the wording arrives.
	writersBefore, err := tx.WritersOf(ctx, projectID, stream, changedItems(staged, declared, plan.Removals, writes))
	if err != nil {
		return nil, err
	}

	for _, g := range staged {
		if len(g.rows) > 0 {
			if err := writeBackGroup(ctx, tx, projectID, stream, g); err != nil {
				return nil, err
			}
			out.Stored += len(g.rows)
			if !slices.Contains(out.ItemNames, g.ItemName) {
				out.ItemNames = append(out.ItemNames, g.ItemName)
			}
			continue
		}
		// Governance has judged every staged block above, and the declared
		// tree below orders and prunes the item whatever is written here. The
		// compare only decides which blocks reach the store.
		changed, err := blocksToWrite(ctx, tx, projectID, stream, g)
		if err != nil {
			return nil, err
		}
		out.Unchanged += len(g.Blocks) - len(changed)
		out.Stored += len(changed)

		if g.ItemName == "" {
			if len(changed) > 0 {
				if err := tx.StoreBlocks(ctx, projectID, stream, changed); err != nil {
					return nil, fmt.Errorf("store blocks: %w", err)
				}
			}
			continue
		}

		if len(changed) > 0 {
			if err := tx.StoreBlocksForItem(ctx, projectID, stream, g.ItemName, changed); err != nil {
				return nil, fmt.Errorf("store blocks for %s: %w", g.ItemName, err)
			}
		}
		item := stagedItemRow(ctx, tx, projectID, stream, g)
		if err := tx.StoreItem(ctx, projectID, stream, item); err != nil {
			return nil, fmt.Errorf("store item %s: %w", g.ItemName, err)
		}
		if len(changed) > 0 {
			out.ItemNames = append(out.ItemNames, g.ItemName)
		}

		// Pushed targets do not seed the content memory. A push moves content
		// and approves none of it. The content memory takes wording only from
		// an approving decision (PromoteDecisionsToMemory), so wording a push
		// carried is never offered back as approved.
	}

	for _, name := range out.Returned {
		if !slices.Contains(out.ItemNames, name) {
			out.ItemNames = append(out.ItemNames, name)
		}
	}

	// Removals land after every chunk's blocks, and inside the same
	// transaction. A push is chunked, so no single chunk knows an item's whole
	// content: pruning against one would delete everything the others carried.
	pruned, err := pruneDeclaredItems(ctx, tx, deps, job, projectID, stream, merge.pruneKeys(declared.BlockKeys()))
	if err != nil {
		return nil, err
	}
	out.Pruned = pruned

	// What each file holds now, and the conflicts a person decides, once the
	// blocks have the rows they are recorded against.
	if out.Merges, err = merge.record(ctx, tx, projectID, stream, gov.actor, job.PushID); err != nil {
		return nil, err
	}

	// Document order, from the same declaration, for the same reason: a push
	// carries only the blocks that changed, so its chunks say nothing about
	// where those blocks sit among the ones that did not. The declared tree
	// lists every block the producer read, in the order it read them, which is
	// what a reader means by the order of a file. Every declared item is
	// restated, including one this push stored nothing for, so a paragraph
	// moved with no edit still lands.
	if err := recordDeclaredOrder(ctx, tx, projectID, stream, declared); err != nil {
		return nil, err
	}

	// And then the items the declaration does not mention at all. Last, so an
	// item this push emptied is removed for what the declaration says rather
	// than for the order two statements ran in.
	if out.Retired, err = plan.applyRemovals(ctx, tx, projectID); err != nil {
		return nil, err
	}

	// The decisions ledger settles last, so decisions that arrived with the
	// content they judge can resolve their rows and project their status. The
	// ledger it asserted against and judges with was read above, on the same
	// transaction, before the push wrote anything, which is what makes the
	// assertion a compare-and-swap rather than a look followed by a hope.
	if len(decisions) > 0 {
		// A verdict the pusher may not make is kept as the basis it carries
		// and nothing more, so the venue records that the translation exists
		// without recording an approval nobody was entitled to give.
		decisions = gov.vetDecisions(held, decisions)
		applied, stamped, derr := tx.RecordPushedDecisions(ctx, projectID, stream, decisions)
		if derr != nil {
			return nil, derr
		}
		out.Decisions = applied
		// What the ledger holds for these units once the write is in. The
		// store keeps a newer record over an older one, so a record it kept
		// out moves nothing in the content memory either.
		if out.vetted, err = ledgerFor(ctx, tx, projectID, stream, decisions); err != nil {
			return nil, err
		}
		out.newVerdicts = newVerdicts(held, out.vetted)
		verdicts = stamped
		// A rejection the push recorded owes its unit a new draft, as one made
		// in the editor does, so it clears the platform's draft mark in this
		// same transition.
		if clears := gov.rejectionsToRedraft(held, decisions); len(clears) > 0 {
			if err := tx.RecordDraftBases(ctx, projectID, stream, clears); err != nil {
				return nil, fmt.Errorf("clear the draft marks the push's rejections owe: %w", err)
			}
		}
	}

	// Who else wrote each translation the push stored, from what the store
	// holds once the blocks are in and before the writes below record the
	// pusher: a writer at another path whose wording this push brought here
	// is credited with it, whatever the push declared.
	if err := tx.CreditMovedWriters(ctx, projectID, stream, gov.actor, touchedTranslations(staged, writes), writersBefore); err != nil {
		return nil, fmt.Errorf("credit the writers of the translations the push moved: %w", err)
	}

	// How each translation came to be, after the decisions. The basis a
	// translation was made from lands on the edition the venue holds and on
	// the block history row this push wrote for it. A write that names no
	// source clears the basis the edition recorded. A translation the pusher
	// wrote by hand is attributed to them in the block history.
	if len(writes) > 0 {
		n, werr := tx.RecordEditionWrites(ctx, projectID, stream, gov.actor, writes)
		if werr != nil {
			return nil, werr
		}
		out.Writes = n
	}
	// Every other translation revision the push brought in is the pusher's
	// to answer for: a tool's or an agent's work they directed, a merge, or
	// wording sent with no record of who wrote it. How a push says a
	// translation was written is the client's declaration, so it never makes
	// a new revision nobody's.
	if _, err := tx.RecordDirector(ctx, projectID, stream, gov.actor); err != nil {
		return nil, err
	}
	// The approvals of work the pusher directed that a peer decides are
	// recorded as the pusher's self-reviews, at the wording the push leaves.
	if _, err := tx.RecordSelfReviews(ctx, projectID, stream, gov.actor, gov.selfReviews); err != nil {
		return nil, err
	}

	// A permission this venue could not resolve is not a refusal. Rolling the
	// transition back leaves the producer holding the content and the
	// verdicts, to send again once the venue can answer; landing it would
	// discard an approval the pusher may well have been entitled to make.
	if err := gov.err(); err != nil {
		return nil, err
	}
	// The source approvals sent for review, once the blocks they approve are
	// stored, on the same transaction.
	if err := gov.fileProposals(ctx, tx, projectID, stream, job.ID); err != nil {
		return nil, err
	}
	out.Governance = gov.report()
	// The time each written record's verdict holds now goes back with the
	// report, so the producer names it in its next push.
	if len(verdicts) > venue.VerdictTimeLimit {
		verdicts, out.Governance.VerdictsTruncated = verdicts[:venue.VerdictTimeLimit], true
	}
	out.Governance.Verdicts = verdicts
	return out, nil
}

// pushOutcome is what a landed transition did, for the logs, events and
// analytics that run after it committed.
type pushOutcome struct {
	// Stored counts the blocks the apply wrote, and Unchanged the blocks the
	// push carried that the venue already held as they arrived.
	Stored    int
	Unchanged int
	// Pruned counts the blocks removed because the declared tree no longer
	// lists them.
	Pruned    int
	ItemNames []string
	// Retired names the items whose file the source no longer has, and
	// Returned the retired items whose file is back.
	Retired   []string
	Returned  []string
	Renamed   int
	Decisions int
	// vetted are the ledger's records, after the write, for the units whose
	// vetted decision states a review state: a verdict the gate refused is a
	// basis and names none, and an accepted one names the authenticated
	// pusher. The content memory follows these and no others.
	vetted []venue.UnitDecision
	// newVerdicts are the records of vetted whose verdict this push gave: the
	// ledger held none for the unit before, or held another verdict, or the
	// write moved its verdict time. A verdict the push re-sent is not among
	// them, and the content memory's history records only these.
	newVerdicts map[unitVariantRef]bool
	// Writes is how many edition writes described a translation the venue
	// holds a block for.
	Writes int
	// Merges is what the push left of the sources somebody changed on the
	// server, nil when it met none.
	Merges *venue.PushMerges
	// Translations is what became of the translations the push sent from the
	// project's files, nil when it sent none.
	Translations *venue.PushTranslations

	// Governance is what the platform's review gate did not accept: the
	// verdicts this push carried that the pusher was not entitled to make.
	// It travels back to the producer, which is the only way `kapi push` can
	// say what landed and what did not.
	Governance venue.PushGovernance
}

// ledgerFor returns the ledger's records, read on the push's transaction, for
// the units the decisions name. It reads nothing when no decision carries a
// review state, which is all the content memory follows.
func ledgerFor(ctx context.Context, tx store.PushApplier, projectID, stream string, decisions []venue.UnitDecision) ([]venue.UnitDecision, error) {
	named := map[unitVariantRef]bool{}
	for _, d := range decisions {
		if d.ReviewState != "" {
			named[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = true
		}
	}
	if len(named) == 0 {
		return nil, nil
	}
	all, err := tx.ListUnitDecisions(ctx, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("read the decisions the push recorded: %w", err)
	}
	out := make([]venue.UnitDecision, 0, len(named))
	for _, d := range all {
		if named[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] {
			out = append(out, d)
		}
	}
	return out, nil
}

// newVerdicts names the records of after whose verdict differs from the one
// the ledger held before the push (before), or whose verdict time the write
// moved.
func newVerdicts(before, after []venue.UnitDecision) map[unitVariantRef]bool {
	prior := make(map[unitVariantRef]venue.UnitDecision, len(before))
	for _, d := range before {
		prior[unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}] = d
	}
	out := map[unitVariantRef]bool{}
	for _, d := range after {
		ref := unitVariantRef{item: d.ItemName, unit: d.Unit, variant: d.Variant}
		p, held := prior[ref]
		if !held || store.VerdictChanged(p, d) || p.VerdictAt != d.VerdictAt {
			out[ref] = true
		}
	}
	return out
}

// blocksToWrite is the part of a staged group the store does not already hold
// as it arrived (PushApplier.UnchangedBlocks). A block left out writes no block
// row, no block history or change log row, and no audit record: nothing it
// carries differs from what the venue holds.
func blocksToWrite(ctx context.Context, tx store.PushApplier, projectID, stream string, g stagedGroup) ([]*model.Block, error) {
	if len(g.Blocks) == 0 {
		return nil, nil
	}
	unchanged, err := tx.UnchangedBlocks(ctx, projectID, stream, g.ItemName, g.Blocks)
	if err != nil {
		return nil, fmt.Errorf("compare the pushed blocks of %q with the stored ones: %w", g.ItemName, err)
	}
	changed := make([]*model.Block, 0, len(g.Blocks))
	for i, b := range g.Blocks {
		if !unchanged[i] {
			changed = append(changed, b)
		}
	}
	return changed, nil
}

// recordDeclaredOrder writes each declared item's document order, in path
// order so two applies over one tree write the same statements.
func recordDeclaredOrder(
	ctx context.Context,
	tx store.PushApplier,
	projectID, stream string,
	declared venue.Tree,
) error {
	if len(declared) == 0 {
		return nil
	}
	paths := make([]string, 0, len(declared))
	for path := range declared {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		keys := declared[path].Keys
		if len(keys) == 0 {
			continue
		}
		if err := tx.SetBlockOrder(ctx, projectID, stream, path, keys); err != nil {
			return fmt.Errorf("record the order of %s: %w", path, err)
		}
	}
	return nil
}

// changedBlocks reports whether the transition wrote or pruned a block, or
// brought an item's blocks back.
func (o *pushOutcome) changedBlocks() bool {
	return o.Stored > 0 || o.Pruned > 0 || len(o.Returned) > 0
}

// changedHeld reports whether the transition changed which blocks the stream
// holds, which is what the cached diff of the stream is taken from.
func (o *pushOutcome) changedHeld() bool { return o.changedBlocks() || len(o.Retired) > 0 }

// stagedItemRow is the item row a group writes, with its collection binding
// resolved against this transition's own writes.
func stagedItemRow(ctx context.Context, tx store.PushApplier, projectID, stream string, g stagedGroup) *store.Item {
	item := &store.Item{
		Name:     g.ItemName,
		Format:   "json", // default
		ItemType: "file",
	}
	if src := itemSourcePath(g.Blocks); src != "" {
		item.Properties = map[string]string{store.ItemPropSourcePath: src}
	}
	if g.Meta == nil {
		return item
	}
	if g.Meta.Format != "" {
		item.Format = g.Meta.Format
	}
	item.BlockIndex = g.Meta.BlockIndexJson
	item.PreviewHTML = g.Meta.PreviewHtml
	if g.Meta.Collection == "" {
		return item
	}

	// The collection this item belongs to was reconciled before the chunks
	// were stored, so this lookup finds it. When it does not, an item stored
	// with no collection id falls to the project's default collection, which
	// every project created through the API has (#1786). The default
	// collection's coordinates, voice and gates then apply to the item, and
	// the named collection's do not.
	//
	// The fallback is resolved here, so the warning names the collection the
	// item landed in. Only a project with no default collection leaves the
	// item ungrouped. An item already filed under a collection keeps that
	// binding (#1840).
	coll, err := tx.GetCollectionByName(ctx, projectID, g.Meta.Collection, stream)
	if err == nil && coll != nil {
		item.CollectionID = coll.ID
		return item
	}

	existing, exErr := tx.GetItem(ctx, projectID, stream, g.ItemName)
	if exErr == nil && existing != nil && existing.CollectionID != "" {
		item.CollectionID = existing.CollectionID
		slog.Warn("pushed item could not be bound to the collection its meta names; it keeps the collection it is already filed under, so that collection's governance goes on applying to it and the named one's does not",
			"project_id", projectID, "stream", stream,
			"item", g.ItemName, "collection", g.Meta.Collection,
			"kept_collection_id", existing.CollectionID, "error", err)
		return item
	}

	fallback, fbErr := tx.GetDefaultCollection(ctx, projectID)
	if fbErr == nil && fallback != nil {
		item.CollectionID = fallback.ID
		slog.Warn("pushed item could not be bound to its collection; it falls to the project's default collection, so the named collection's governance does not apply to it and the default collection's does",
			"project_id", projectID, "stream", stream,
			"item", g.ItemName, "collection", g.Meta.Collection,
			"default_collection", fallback.Name, "error", err)
		return item
	}

	slog.Warn("pushed item could not be bound to its collection and the project has no default collection; it is stored ungrouped, so no collection's governance applies to it",
		"project_id", projectID, "stream", stream,
		"item", g.ItemName, "collection", g.Meta.Collection,
		"error", err, "default_collection_error", fbErr)
	return item
}

// syncBlockKey is the key the store files a pushed block's row under
// (source_id): the block's resolved unit, else its structural name, else its
// id, as convergence.BlockKey reads them from the decoded block.
func syncBlockKey(sb *pb.SyncBlock) string {
	return convergence.BlockKey(&model.Block{ID: sb.Id, Name: sb.Name, Key: sb.Unit})
}

// checkStoredRows reads, once per item, the rows the push's blocks replace,
// once every file has moved and returned. It refuses the push when a block's
// expected hash is not the row's (checkExpectedHashes), and gives each block
// the stored properties the push does not declare (keepUndeclaredProperties)
// and the marks the venue recorded on its row (store.KeepRecordedMarks).
// A block of no item names its row by id alone. It returns the rows it read,
// by item.
func checkStoredRows(ctx context.Context, tx store.PushApplier, projectID, stream string, staged []stagedGroup) (map[string][]*venue.StoredBlock, error) {
	held := map[string][]*venue.StoredBlock{}
	for _, g := range staged {
		if g.ItemName == "" && len(g.Blocks) == 0 {
			continue
		}
		rows, read := held[g.ItemName]
		if !read || g.ItemName == "" {
			q := store.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: g.ItemName}
			if g.ItemName == "" {
				q.IDs = make([]string, len(g.Blocks))
				for i, b := range g.Blocks {
					q.IDs[i] = b.ID
				}
				q.Limit = len(q.IDs)
			}
			var err error
			if rows, err = tx.GetBlocks(ctx, q); err != nil {
				return nil, fmt.Errorf("read the stored rows of %q: %w", g.ItemName, err)
			}
			held[g.ItemName] = rows
		}
		if err := checkExpectedHashes(g, rows); err != nil {
			return nil, err
		}
		if g.ItemName != "" {
			keepUndeclaredProperties(rows, g.Blocks, g.declared)
		}
		store.KeepRecordedMarks(rows, g.Blocks)
	}
	return held, nil
}

// checkExpectedHashes refuses the push when a block names a hash the venue no
// longer holds for its row (optimistic concurrency). A block that came out of
// this store names its row directly: its id is the stored row id, which a pull
// handed the client. A block read from a local file carries the key the store
// files as source_id. Both joins are checked. A match on the row id alone
// finds nothing for a block read from a file, and a match on the key alone
// would orphan every hash a pull-based editor holds. A row the venue does not
// hold yet is no conflict.
func checkExpectedHashes(g stagedGroup, rows []*venue.StoredBlock) error {
	if len(g.expected) == 0 {
		return nil
	}
	byRowID := map[string]string{}
	byKey := map[string]string{}
	for _, row := range rows {
		byRowID[row.ID] = row.ContentHash
		if row.SourceID != "" && g.ItemName != "" {
			byKey[row.SourceID] = row.ContentHash
		}
	}
	for _, exp := range g.expected {
		current, found := byRowID[exp.rowID]
		if !found && exp.key != "" {
			current, found = byKey[exp.key]
		}
		if found && current != exp.hash {
			return fmt.Errorf("conflict on block %s in %s: expected hash %s but current is %s",
				exp.rowID, g.ItemName, exp.hash, current)
		}
	}
	return nil
}

// changedItems names every item a push may store into, prune or retire: the
// items its blocks and writes name, every item it declares and every item it
// retires.
func changedItems(staged []stagedGroup, declared venue.Tree, removals []string, writes []venue.EditionWrite) []string {
	seen := map[string]bool{}
	for _, g := range staged {
		if g.ItemName != "" {
			seen[g.ItemName] = true
		}
	}
	for name := range declared {
		seen[name] = true
	}
	for _, name := range removals {
		seen[name] = true
	}
	for _, w := range writes {
		seen[w.ItemName] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// touchedTranslations names every translation a push stores or writes: each
// edition of each block it stores under an item, by the unit key the store
// files the block under, and each edition write.
func touchedTranslations(staged []stagedGroup, writes []venue.EditionWrite) []store.TranslationRef {
	var out []store.TranslationRef
	for _, g := range staged {
		if g.ItemName == "" {
			continue
		}
		for _, b := range g.Blocks {
			unit := convergence.BlockKey(b)
			for _, k := range b.EditionKeys() {
				variant, err := k.MarshalText()
				if err != nil {
					continue
				}
				out = append(out, store.TranslationRef{ItemName: g.ItemName, Unit: unit, Variant: string(variant)})
			}
		}
	}
	for _, w := range writes {
		out = append(out, store.TranslationRef{ItemName: w.ItemName, Unit: w.Unit, Variant: w.Variant})
	}
	return out
}
