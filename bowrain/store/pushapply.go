package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// Push application uses one transaction across content and voice stores.
// Chunks are downloaded, hash-verified and decoded before the transaction
// starts, limiting its duration to database work.
//
// Both stores share the worker's PgDB, so storage.PgDB.Transition covers
// collection reconciliation, voice updates, items, blocks, pruning and decisions.
// Any failure rolls back the entire push.
//
// Reconcile collections before storing items. An item referencing a missing
// collection would otherwise be assigned to the project's default collection.

var (
	_ platstore.PushApplyStore  = (*PostgresStore)(nil)
	_ platstore.PushApplier     = pushApply{}
	_ platstore.StatisticsStore = (*PostgresStore)(nil)
)

// pushApply is the PushApplier bound to one transaction. Every verb runs on
// that transaction, including the reads: a push decides an item's collection
// against items this same transition may have just stored, and asserts the
// decisions ledger against rows it is about to replace.
//
// Every verb that writes a stream's content (its items, blocks and decisions)
// first holds that stream's write lock exclusively (see lockStream), so the
// server's block writes on the stream take turns with the push. The collection
// verbs write no row a block write takes, and hold nothing.
type pushApply struct {
	s  *PostgresStore
	tx Runner
	// held is the set of stream write locks this transaction holds.
	held map[string]struct{}
	// correlation names every block history row the push writes, so the rows
	// of one push can be found again: reverted as a unit, or attributed to
	// the pusher where an edition write says they wrote the translation.
	correlation string
}

func newPushApply(s *PostgresStore, tx Runner) pushApply {
	return pushApply{s: s, tx: tx, held: map[string]struct{}{}, correlation: id.New()}
}

// CorrelationID is the id every block history and change log row this push
// writes carries, so the push's audit event can name its rows.
func (a pushApply) CorrelationID() string { return a.correlation }

// WriteAuditIntents records audit events on the push's transaction
// (auditoutbox), so the trail's intent commits with the push.
func (a pushApply) WriteAuditIntents(ctx context.Context, evs []platev.Event) error {
	return auditoutbox.WriteEvents(ctx, a.tx, evs...)
}

// attributed is ctx carrying the push's correlation, for the rows the push's
// block writes append to the block history and the change log. The push's
// correlation replaces one the caller set; the rest of the caller's change
// context (actor, role, reason) is kept.
func (a pushApply) attributed(ctx context.Context) context.Context {
	return WithChangeContext(ctx, ChangeContext{CorrelationID: a.correlation})
}

// hold takes a stream's write lock before the push's first write to it. The
// lock lasts until the transaction ends, so each stream's is taken once.
func (a pushApply) hold(ctx context.Context, projectID, stream string) error {
	key := streamLockKey(projectID, stream)
	if _, ok := a.held[key]; ok {
		return nil
	}
	if err := lockStream(ctx, a.tx, projectID, stream, true); err != nil {
		return err
	}
	a.held[key] = struct{}{}
	return nil
}

func (a pushApply) StoreItem(ctx context.Context, projectID, stream string, item *platstore.Item) error {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	return storeItemTx(ctx, a.tx, projectID, stream, item)
}

// StoreBlocks stores a push's blocks that name no item, without a source
// status named as a property, as PostgresStore.StoreBlocks does.
func (a pushApply) StoreBlocks(ctx context.Context, projectID, stream string, blocks []*model.Block) error {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	platstore.DropSourceStatusProperty(blocks)
	return storeBlocksTx(a.attributed(ctx), a.tx, projectID, stream, "", blocks, nil)
}

// StoreBlocksForItem is StoreBlocks for the blocks of one item. A push brings
// back what returns before the gate judges it (ReturnItem), so a block here that
// would still bring a retired row back is an error rather than a return the
// gate never saw.
func (a pushApply) StoreBlocksForItem(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) error {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	if storeutil.DefaultStream(stream) == mainStream {
		if err := assertReturnedTx(ctx, a.tx, projectID, itemName, blocks); err != nil {
			return err
		}
	}
	platstore.DropSourceStatusProperty(blocks)
	return storeBlocksTx(a.attributed(ctx), a.tx, projectID, stream, itemName, blocks, nil)
}

// WriteBackBlocks implements platstore.PushApplier.
func (a pushApply) WriteBackBlocks(ctx context.Context, projectID, stream string, reads []*venue.StoredBlock) (platstore.WriteBackResult, error) {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return platstore.WriteBackResult{}, err
	}
	wb, blocks := storeutil.NewWriteBack(reads)
	if len(blocks) == 0 {
		return platstore.WriteBackResult{}, nil
	}
	if err := storeBlocksTx(a.attributed(ctx), a.tx, projectID, stream, "", blocks, wb); err != nil {
		return platstore.WriteBackResult{}, err
	}
	return platstore.WriteBackResult{Written: len(blocks) - len(wb.Skipped()), Skipped: wb.Skipped()}, nil
}

// LimitedBlocks implements platstore.PushApplier, on the push's transaction.
func (a pushApply) LimitedBlocks(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]platstore.BlockAccess, error) {
	return limitedBlocksOn(ctx, a.tx, projectID, stream, blockIDs)
}

func (a pushApply) SetBlockOrder(ctx context.Context, projectID, stream, itemName string, keys []string) error {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	return setBlockOrderTx(ctx, a.tx, projectID, stream, itemName, keys)
}

func (a pushApply) PruneItemBlocks(ctx context.Context, projectID, stream, itemName string, keep []string) (int, error) {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return 0, err
	}
	return pruneItemBlocksTx(ctx, a.tx, projectID, stream, itemName, keep)
}

func (a pushApply) UpsertUnitDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, error) {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return 0, err
	}
	return upsertUnitDecisionsTx(ctx, a.tx, projectID, stream, decisions)
}

// RecordPushedDecisions implements platstore.PushApplier.
func (a pushApply) RecordPushedDecisions(ctx context.Context, projectID, stream string, decisions []venue.UnitDecision) (int, []venue.VerdictTime, error) {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return 0, nil, err
	}
	var stamped []venue.VerdictTime
	n, err := upsertDecisionsGivenAt(ctx, a.tx, projectID, stream, decisions, nil, &stamped)
	return n, stamped, err
}

// ListUnitDecisions holds the stream's write lock, because a push judges its
// records against what it reads here, and no decision may be recorded between
// the reading and the push's own writes.
func (a pushApply) ListUnitDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error) {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return nil, err
	}
	return listUnitDecisionsTx(ctx, a.tx, projectID, stream)
}

// RejectedDecisions holds the stream's write lock for the reason
// ListUnitDecisions does. It reads by idx_unit_decisions_rejected, which holds
// only the rejected rows.
func (a pushApply) RejectedDecisions(ctx context.Context, projectID, stream string) ([]venue.UnitDecision, error) {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return nil, err
	}
	stream = storeutil.DefaultStream(stream)
	return queryUnitDecisions(ctx, a.tx, projectID, stream,
		`SELECT `+unitDecisionColumns+`
		 FROM unit_decisions
		 WHERE project_id=$1 AND stream=$2 AND review_state=$3`,
		projectID, stream, venue.ReviewStateRejected)
}

func (a pushApply) RecordDraftBases(ctx context.Context, projectID, stream string, drafts []platstore.DraftBasis) error {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	return recordDraftBasesTx(ctx, a.tx, projectID, stream, drafts)
}

func (a pushApply) ListCollections(ctx context.Context, projectID, stream string) ([]*platstore.Collection, error) {
	return a.s.listCollectionsTx(ctx, a.tx, projectID, stream)
}

func (a pushApply) CreateCollection(ctx context.Context, c *platstore.Collection) error {
	return a.s.createCollectionTx(ctx, a.tx, c)
}

func (a pushApply) UpdateCollection(ctx context.Context, c *platstore.Collection) error {
	return a.s.updateCollectionTx(ctx, a.tx, c)
}

func (a pushApply) RenameItem(ctx context.Context, projectID, stream, itemID, newName string) error {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	return renameItemTx(ctx, a.tx, projectID, stream, itemID, newName)
}

func (a pushApply) DeleteItem(ctx context.Context, projectID, stream, itemName string) error {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return err
	}
	return deleteItemTx(ctx, a.tx, projectID, stream, itemName)
}

// RetireItems implements platstore.PushApplier.
func (a pushApply) RetireItems(ctx context.Context, projectID string, names []string) (int, error) {
	if len(names) == 0 {
		return 0, nil
	}
	if err := a.hold(ctx, projectID, mainStream); err != nil {
		return 0, err
	}
	return retireItemsTx(a.attributed(ctx), a.tx, projectID, names)
}

// GetBlocks implements platstore.PushApplier, on the push's transaction.
func (a pushApply) GetBlocks(ctx context.Context, query platstore.BlockQuery) ([]*venue.StoredBlock, error) {
	return getBlocksOn(ctx, a.tx, query)
}

// UnitDecisionsOf implements platstore.PushApplier, on the push's transaction.
func (a pushApply) UnitDecisionsOf(ctx context.Context, projectID, stream string, units []platstore.ItemUnit) ([]venue.UnitDecision, error) {
	return unitDecisionsOn(ctx, a.tx, projectID, stream, units)
}

// EditionWriters implements platstore.PushApplier, on the push's transaction.
func (a pushApply) EditionWriters(ctx context.Context, projectID, stream string, items []string) ([]platstore.EditionWriter, error) {
	return editionWritersOn(ctx, a.tx, projectID, stream, items)
}

// LastTargetAuthors implements platstore.PushApplier, on the push's
// transaction.
func (a pushApply) LastTargetAuthors(ctx context.Context, projectID, stream string, blockIDs, locales []string) (map[platstore.TargetRef]string, error) {
	return lastTargetAuthorsOn(ctx, a.tx, projectID, stream, blockIDs, locales)
}

// ReturnItem implements platstore.PushApplier.
func (a pushApply) ReturnItem(ctx context.Context, projectID, itemName string, blocks []*model.Block) (platstore.ItemReturn, error) {
	if err := a.hold(ctx, projectID, mainStream); err != nil {
		return platstore.ItemReturn{}, err
	}
	return returnItemTx(a.attributed(ctx), a.tx, projectID, itemName, blocks)
}

// GetItem reads an item a push is writing to, retired or not: the push asks
// for the collection a returning item was filed under.
func (a pushApply) GetItem(ctx context.Context, projectID, stream, itemName string) (*platstore.Item, error) {
	row := a.tx.QueryRowContext(ctx,
		`SELECT id, project_id, name, format, item_type, properties, collection_id, created_at, updated_at
		 FROM items WHERE project_id=$1 AND stream=$2 AND name=$3`,
		projectID, storeutil.DefaultStream(stream), itemName)
	return scanItemPg(row)
}

func (a pushApply) GetCollectionByName(ctx context.Context, projectID, name, stream string) (*platstore.Collection, error) {
	return a.s.collectionByNameTx(ctx, a.tx, projectID, name, stream)
}

func (a pushApply) GetDefaultCollection(ctx context.Context, projectID string) (*platstore.Collection, error) {
	row := a.tx.QueryRowContext(ctx,
		`SELECT id, project_id, name, kind, item_label, is_default, stream, connector_config, context, owner, context_hash, preview_kind, preview_url, created_at, updated_at
		 FROM collections WHERE project_id=$1 AND is_default=TRUE`, projectID)
	return a.s.scanCollectionPg(row)
}

// ContextTx implements platstore.PushApplier.
func (a pushApply) ContextTx() platstore.ContextTx { return ContextTxOn(a.tx) }

// BindContextKey binds the project's context to key on the push's
// transaction, when it is bound to none, and returns the key it is bound to.
func (a pushApply) BindContextKey(ctx context.Context, projectID, key string) (string, error) {
	return bindContextKeyTx(ctx, a.tx, projectID, key)
}

// HoldStream implements platstore.PushApplier.
func (a pushApply) HoldStream(ctx context.Context, projectID, stream string) error {
	return a.hold(ctx, projectID, stream)
}

// RaiseContentModel records the content model of what the push stored.
func (a pushApply) RaiseContentModel(ctx context.Context, projectID, stream string, epoch int) error {
	return raiseContentModel(ctx, a.tx, projectID, stream, epoch)
}

// ClaimPushApply marks the push job applied on the push's transaction. It
// reports false when the job was applied by an earlier, committed run.
func (a pushApply) ClaimPushApply(ctx context.Context, jobID string) (bool, error) {
	res, err := a.tx.ExecContext(ctx,
		`INSERT INTO push_applies (job_id) VALUES ($1) ON CONFLICT (job_id) DO NOTHING`, jobID)
	if err != nil {
		return false, fmt.Errorf("claim push apply %s: %w", jobID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim push apply %s: %w", jobID, err)
	}
	return n == 1, nil
}

// RecordPushApply stores what the push job applied, on its transaction.
func (a pushApply) RecordPushApply(ctx context.Context, jobID string, record []byte) error {
	if _, err := a.tx.ExecContext(ctx,
		`UPDATE push_applies SET record = $2 WHERE job_id = $1`, jobID, string(record)); err != nil {
		return fmt.Errorf("record push apply %s: %w", jobID, err)
	}
	return nil
}

// PushApplied reads what an applied push job recorded, and false when the job
// has not been applied.
func (s *PostgresStore) PushApplied(ctx context.Context, jobID string) ([]byte, bool, error) {
	var record string
	err := s.db.QueryRowContext(ctx, `SELECT record FROM push_applies WHERE job_id = $1`, jobID).Scan(&record)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read push apply %s: %w", jobID, err)
	}
	return []byte(record), true, nil
}

// RefreshStatistics implements platstore.StatisticsStore. A table that another
// session analyzes or changes is left out rather than waited for.
func (s *PostgresStore) RefreshStatistics(ctx context.Context, projectID string) error {
	tables := `blocks, unit_decisions, edition_writers, ship_verdicts`
	// All translations of a project are in one partition of their table.
	var partition string
	err := s.db.QueryRowContext(ctx,
		`SELECT tableoid::regclass::text FROM translations WHERE project_id=$1 LIMIT 1`, projectID).Scan(&partition)
	if err == nil {
		tables += `, ` + partition
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("find the translations of the project: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `ANALYZE (SKIP_LOCKED) `+tables); err != nil {
		return fmt.Errorf("refresh the statistics: %w", err)
	}
	return nil
}

// ApplyPush runs fn against one transaction and commits it. An error from fn
// rolls the whole transition back, so a push either lands or does not.
// Bind returns this store's push surface bound to tx, for a caller that owns
// the transaction and is putting more than one store in it.
func (s *PostgresStore) Bind(tx storage.Runner) platstore.PushApplier {
	return newPushApply(s, tx)
}

func (s *PostgresStore) ApplyPush(ctx context.Context, fn func(platstore.PushApplier) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin push: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := fn(newPushApply(s, tx)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit push: %w", err)
	}
	return nil
}
