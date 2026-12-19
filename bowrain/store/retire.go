package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A retired item is one whose source file is gone. Its row stays on main,
// marked by items.retired_at, because the decision ledger is keyed on the
// item's id. Its content moves to the reserved stream value
// platstore.StreamRetired: the blocks, and each table about one block
// (storeutil.BlockScopedTables). Every read of a stream's content names the
// stream, so none of them sees a retired item, and only the reads of the items
// table carry a condition (itemIsLive).
//
// Content that arrives at the item's path takes the content back. The blocks
// that match the arriving ones (platstore.MatchRetired) return to main under
// the keys they arrive with. A retired block nothing matches stays under the
// reserved value, where a later write to the same path can still match it.

// itemIsLive is the condition every read of the items table carries, so a
// retired item is absent from lists, counts and lookups.
const itemIsLive = `retired_at IS NULL`

// decisionOnLiveItem is the condition that leaves the decisions of retired
// items out of a statement over unit_decisions. The ledger itself keeps them
// and is read whole.
const decisionOnLiveItem = `NOT EXISTS (SELECT 1 FROM items i WHERE i.project_id=unit_decisions.project_id
	AND i.stream=unit_decisions.stream AND i.id=unit_decisions.item_id AND i.retired_at IS NOT NULL)`

// historyStreams are the stream values a read of one block's history covers.
// The history of a retired item's block moves with the block, and stays
// readable for whoever asks for that block: its id names one block wherever it
// is held.
func historyStreams(stream string) []string {
	stream = storeutil.DefaultStream(stream)
	if stream == mainStream {
		return []string{mainStream, platstore.StreamRetired}
	}
	return []string{stream}
}

// namedBlocks puts the blocks a statement names, $3 under the stream value $2,
// in a table the statement joins as r. The planner expects almost no rows under
// the reserved value, which most projects never use, and given the value as a
// constant it reads every retired row to find the few named ones. Joined, it
// looks each of them up by key, whatever the statistics say.
const namedBlocks = `WITH r AS MATERIALIZED (SELECT $2::text AS stream, unnest($3::text[]) AS id) `

// mainStream is the only stream whose items are retired.
const mainStream = "main"

// retireItemsTx retires the named items of main and returns how many it found.
// A name main does not hold, or holds retired already, is left as it is.
//
// The whole set moves in one statement per table. A block already under the
// reserved value with the id or the key of one that moves now was retired
// earlier and has been superseded, so it goes first: the copy retired last is
// the one kept.
func retireItemsTx(ctx context.Context, tx Runner, projectID string, names []string) (int, error) {
	if len(names) == 0 {
		return 0, nil
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, name FROM items
		 WHERE project_id=$1 AND stream=$2 AND name=ANY($3) AND `+itemIsLive+`
		 ORDER BY name FOR UPDATE`,
		projectID, mainStream, names)
	if err != nil {
		return 0, fmt.Errorf("look up the items to retire: %w", err)
	}
	var ids, live []string
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan an item to retire: %w", err)
		}
		ids = append(ids, id)
		live = append(live, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("look up the items to retire: %w", err)
	}
	if len(live) == 0 {
		return 0, nil
	}

	var superseded []string
	if superseded, err = stringColumn(ctx, tx,
		`SELECT r.id FROM blocks r
		 WHERE r.project_id=$1 AND r.stream=$2 AND (
			EXISTS (SELECT 1 FROM blocks b WHERE b.project_id=$1 AND b.stream=$3 AND b.id=r.id AND b.item_name=ANY($4))
			OR (r.source_id<>'' AND r.item_name=ANY($4) AND EXISTS (SELECT 1 FROM blocks b
				WHERE b.project_id=$1 AND b.stream=$3 AND b.item_name=r.item_name AND b.source_id=r.source_id)))`,
		projectID, platstore.StreamRetired, mainStream, live); err != nil {
		return 0, fmt.Errorf("read the retired blocks this retirement supersedes: %w", err)
	}
	if err := deleteBlocksTx(ctx, tx, projectID, platstore.StreamRetired, superseded); err != nil {
		return 0, err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO change_log (project_id, stream, block_id, change_type, locale, content_hash, correlation_id, logged_at)
		 SELECT project_id, stream, id, 'source_removed', NULL, NULL, $4, $5 FROM blocks
		 WHERE project_id=$1 AND stream=$2 AND item_name=ANY($3) ORDER BY item_name, position, id`,
		projectID, mainStream, live, ChangeContextFromContext(ctx).CorrelationID, time.Now().UTC()); err != nil {
		return 0, fmt.Errorf("log the retired blocks: %w", err)
	}
	for _, table := range storeutil.BlockScopedTables() {
		// table is a fixed literal from storeutil, never user input.
		if _, err := tx.ExecContext(ctx,
			`UPDATE `+table+` SET stream=$4 WHERE project_id=$1 AND stream=$2
			 AND block_id IN (SELECT id FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=ANY($3))`,
			projectID, mainStream, live, platstore.StreamRetired); err != nil {
			return 0, fmt.Errorf("retire %s: %w", table, err)
		}
	}
	for _, st := range []struct {
		what, sql string
		args      []any
	}{
		{"retire their blocks", `UPDATE blocks SET stream=$4 WHERE project_id=$1 AND stream=$2 AND item_name=ANY($3)`,
			[]any{projectID, mainStream, live, platstore.StreamRetired}},
		{"mark them retired", `UPDATE items SET retired_at=$4 WHERE project_id=$1 AND stream=$2 AND id=ANY($3)`,
			[]any{projectID, mainStream, ids, time.Now().UTC()}},
		// What is worked out from the content is dropped rather than moved: a
		// returning file is checked again, and owes the drafts it owes then.
		{"drop their check tallies", `DELETE FROM item_check_tallies WHERE project_id=$1 AND stream=$2 AND item_id=ANY($3)`,
			[]any{projectID, mainStream, ids}},
		{"drop their queued work", `DELETE FROM convergence_work WHERE project_id=$1 AND stream=$2 AND item=ANY($3)`,
			[]any{projectID, mainStream, live}},
	} {
		if _, err := tx.ExecContext(ctx, st.sql, st.args...); err != nil {
			return 0, fmt.Errorf("retire items: %s: %w", st.what, err)
		}
	}
	return len(live), nil
}

// returnItemTx gives an item of main its retired content back, for the blocks
// that arrive at its path, and reports what returned. It is called before those
// blocks are written, so a block that returns is an update of the row that
// holds its translations. platstore.PlanReturn decides what returns.
//
// A returning translation is the one retired with the block. Where main holds
// a block at the same key already, which a server of an earlier release writes
// when it applies the push a file returns in, main's translation of a language
// stands and the retired one fills a language main lacks.
//
// An item that is not retired is looked at as well, because a block that did
// not match when the file returned stays retired. Only the words match there:
// a new paragraph that happens to stand where a retired one stood is not the
// same paragraph.
func returnItemTx(ctx context.Context, tx Runner, projectID, itemName string, blocks []*model.Block) (platstore.ItemReturn, error) {
	var out platstore.ItemReturn
	if itemName == "" {
		return out, nil
	}
	var held bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM items WHERE project_id=$1 AND stream=$2 AND name=$4 AND retired_at IS NOT NULL),
			EXISTS (SELECT 1 FROM blocks WHERE project_id=$1 AND stream=$3 AND item_name=$4)`,
		projectID, mainStream, platstore.StreamRetired, itemName).Scan(&out.Retired, &held); err != nil {
		return out, fmt.Errorf("look for retired content at %q: %w", itemName, err)
	}
	if out.Retired {
		if _, err := tx.ExecContext(ctx,
			`UPDATE items SET retired_at=NULL, updated_at=$4 WHERE project_id=$1 AND stream=$2 AND name=$3`,
			projectID, mainStream, itemName, time.Now().UTC()); err != nil {
			return out, fmt.Errorf("clear the retired mark of %q: %w", itemName, err)
		}
	}
	if !held {
		return out, nil
	}
	itemID, err := resolveItemIDPg(ctx, tx, projectID, mainStream, itemName)
	if err != nil {
		return out, err
	}

	shelf, plan, err := returnPlanTx(ctx, tx, projectID, itemName, blocks, out.Retired)
	if err != nil {
		return out, err
	}
	if len(plan) == 0 {
		return out, nil
	}
	out.Blocks = len(plan)
	var back, filled []string
	rekey := map[string]string{} // block id to the key it returns under
	for _, r := range plan {
		from := shelf[r.Retired]
		if r.Into != "" {
			if err := fillFromRetiredTx(ctx, tx, projectID, itemID, itemName, r.Key, from, r.Into); err != nil {
				return out, err
			}
			filled = append(filled, r.Into)
			continue
		}
		back = append(back, from.ID)
		if from.Key != r.Key {
			rekey[from.ID] = r.Key
		}
	}

	for _, table := range storeutil.BlockScopedTables() {
		// table is a fixed literal from storeutil, never user input.
		if _, err := tx.ExecContext(ctx,
			namedBlocks+`UPDATE `+table+` t SET stream=$4 FROM r WHERE t.project_id=$1 AND t.stream=r.stream AND t.block_id=r.id`,
			projectID, platstore.StreamRetired, back, mainStream); err != nil {
			return out, fmt.Errorf("return %s of %q: %w", table, itemName, err)
		}
	}
	// The keys that change are blanked first, so two blocks can trade keys
	// under the unique index on them.
	moved := make([]string, 0, len(rekey))
	for id := range rekey {
		moved = append(moved, id)
	}
	if _, err := tx.ExecContext(ctx,
		namedBlocks+`UPDATE blocks t SET stream=$4, item_id=$5,
			source_id=CASE WHEN t.id=ANY($6) THEN '' ELSE t.source_id END
		 FROM r WHERE t.project_id=$1 AND t.stream=r.stream AND t.id=r.id`,
		projectID, platstore.StreamRetired, back, mainStream, itemID, moved); err != nil {
		return out, fmt.Errorf("return the blocks of %q: %w", itemName, err)
	}
	if err := rekeyReturnedTx(ctx, tx, projectID, itemID, itemName, rekey, platstore.Rekeyed(plan, shelf)); err != nil {
		return out, err
	}

	// The ledger can have moved while the blocks were gone: a decision is
	// pushed whether or not its block is there.
	if err := settleReturnedTx(ctx, tx, projectID, itemID, slices.Concat(back, filled)); err != nil {
		return out, err
	}

	// A pull reads the change log, so the returned rows are announced on it:
	// a client that dropped the file gets its translations again.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO change_log (project_id, stream, block_id, change_type, locale, content_hash, correlation_id, logged_at)
		 SELECT project_id, stream, id, change_type, locale, content_hash, $4, $5 FROM (
			SELECT project_id, stream, id, 'source_added' AS change_type, NULL AS locale, content_hash, position, 0 AS n
			FROM blocks WHERE project_id=$1 AND stream=$2 AND id=ANY($3)
			UNION ALL
			SELECT t.project_id, t.stream, t.block_id, 'target_added', t.locale, NULL, b.position, 1
			FROM translations t JOIN blocks b ON b.project_id=t.project_id AND b.stream=t.stream AND b.id=t.block_id
			WHERE t.project_id=$1 AND t.stream=$2 AND t.block_id=ANY($3)) r
		 ORDER BY position, id, n, locale`,
		projectID, mainStream, back, ChangeContextFromContext(ctx).CorrelationID, time.Now().UTC()); err != nil {
		return out, fmt.Errorf("log the returned blocks of %q: %w", itemName, err)
	}
	return out, nil
}

// returnPlanTx reads what main holds of an item, live and retired, and decides
// which retired blocks the arriving blocks bring back (platstore.PlanReturn).
// retired reports whether the item itself was retired.
func returnPlanTx(ctx context.Context, tx Runner, projectID, itemName string, blocks []*model.Block, retired bool) ([]platstore.HeldBlock, []platstore.Returning, error) {
	shelf, err := heldBlocks(ctx, tx, projectID, platstore.StreamRetired, itemName)
	if err != nil {
		return nil, nil, err
	}
	live, err := heldBlocks(ctx, tx, projectID, mainStream, itemName)
	if err != nil {
		return nil, nil, err
	}
	shelfIDs := make([]string, len(shelf))
	for i, b := range shelf {
		shelfIDs[i] = b.ID
	}
	looseIDs, err := stringColumn(ctx, tx,
		`SELECT id FROM blocks WHERE project_id=$1 AND stream=$2 AND id=ANY($3)`,
		projectID, mainStream, shelfIDs)
	if err != nil {
		return nil, nil, fmt.Errorf("read the rows main holds of %q: %w", itemName, err)
	}
	loose := make(map[string]bool, len(looseIDs))
	for _, id := range looseIDs {
		loose[id] = true
	}
	return shelf, platstore.PlanReturn(retired, blocks, live, shelf, loose), nil
}

// assertReturnedTx reports an error when blocks arriving at itemName would
// still bring back something main holds as retired there. A push returns
// everything before its gate judges it, so what is left to return here is
// content the gate never saw.
func assertReturnedTx(ctx context.Context, tx Runner, projectID, itemName string, blocks []*model.Block) error {
	if itemName == "" {
		return nil
	}
	var retired, held bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM items WHERE project_id=$1 AND stream=$2 AND name=$4 AND retired_at IS NOT NULL),
			EXISTS (SELECT 1 FROM blocks WHERE project_id=$1 AND stream=$3 AND item_name=$4)`,
		projectID, mainStream, platstore.StreamRetired, itemName).Scan(&retired, &held); err != nil {
		return fmt.Errorf("look for retired content at %q: %w", itemName, err)
	}
	if retired {
		return fmt.Errorf("%q is still retired where the push writes its blocks", itemName)
	}
	if !held {
		return nil
	}
	_, plan, err := returnPlanTx(ctx, tx, projectID, itemName, blocks, false)
	if err != nil {
		return err
	}
	if len(plan) > 0 {
		return fmt.Errorf("%d block(s) written to %q would return retired content the push did not return first", len(plan), itemName)
	}
	return nil
}

// heldBlocks reads the blocks a stream holds of one item, in document order.
func heldBlocks(ctx context.Context, tx Runner, projectID, stream, itemName string) ([]platstore.HeldBlock, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, source_id, content_hash, context_hash FROM blocks
		 WHERE project_id=$1 AND stream=$2 AND item_name=$3 ORDER BY position, id`,
		projectID, stream, itemName)
	if err != nil {
		return nil, fmt.Errorf("read the blocks of %q: %w", itemName, err)
	}
	defer rows.Close()
	var out []platstore.HeldBlock
	for rows.Next() {
		var b platstore.HeldBlock
		if err := rows.Scan(&b.ID, &b.Key, &b.ContentHash, &b.ContextHash); err != nil {
			return nil, fmt.Errorf("scan a block of %q: %w", itemName, err)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// rekeyReturnedTx files what is recorded against a returned block under the
// key the block returned with: the block's own source id, its decisions, its
// open source proposals and the record of who wrote its translations. Each is
// moved through a key no producer writes, so two blocks can trade keys. A
// record already at the new key stands, and the returning one keeps its old
// key.
//
// rekey names the rows by id, and rekeyed the keys their records move between.
func rekeyReturnedTx(ctx context.Context, tx Runner, projectID, itemID, itemName string, rekey, rekeyed map[string]string) error {
	var ids, keys, from, to []string
	for id, key := range rekey {
		ids, keys = append(ids, id), append(keys, key)
	}
	for old, key := range rekeyed {
		from, to = append(from, old), append(to, key)
	}
	if len(ids) == 0 && len(from) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE blocks b SET source_id=v.key FROM unnest($3::text[], $4::text[]) AS v(id, key)
		 WHERE b.project_id=$1 AND b.stream=$2 AND b.id=v.id`,
		projectID, mainStream, ids, keys); err != nil {
		return fmt.Errorf("file the returned blocks of %q under their keys: %w", itemName, err)
	}

	const parked = "~returning:"
	for _, t := range []struct{ table, item, itemVal, same string }{
		{"unit_decisions", "item_id", itemID, "o.variant=d.variant"},
		{"edition_writers", "item_name", itemName, "o.variant=d.variant"},
		{"proposed_source_changes", "item_name", itemName,
			"o.kind='approve' AND o.status='open' AND d.kind='approve' AND d.status='open' AND o.source_revision=d.source_revision"},
	} {
		scope := `d.project_id=$1 AND d.stream=$2 AND d.` + t.item + `=$3`
		for _, q := range []string{
			`UPDATE ` + t.table + ` d SET unit='` + parked + `' || d.unit WHERE ` + scope + ` AND d.unit=ANY($4) AND $5::text[] IS NOT NULL`,
			`UPDATE ` + t.table + ` d SET unit=v.new FROM unnest($4::text[], $5::text[]) AS v(old, new)
			 WHERE ` + scope + ` AND d.unit='` + parked + `' || v.old
			   AND NOT EXISTS (SELECT 1 FROM ` + t.table + ` o WHERE o.project_id=$1 AND o.stream=$2
				AND o.` + t.item + `=$3 AND o.unit=v.new AND ` + t.same + `)`,
			`UPDATE ` + t.table + ` d SET unit=v.old FROM unnest($4::text[], $5::text[]) AS v(old, new)
			 WHERE ` + scope + ` AND d.unit='` + parked + `' || v.old
			   AND NOT EXISTS (SELECT 1 FROM ` + t.table + ` o WHERE o.project_id=$1 AND o.stream=$2
				AND o.` + t.item + `=$3 AND o.unit=v.old AND ` + t.same + `)`,
		} {
			if _, err := tx.ExecContext(ctx, q, projectID, mainStream, t.itemVal, from, to); err != nil {
				return fmt.Errorf("file the %s of %q under the returned keys: %w", t.table, itemName, err)
			}
		}
	}
	return nil
}

// settleReturnedTx gives each translation of the named blocks of main the
// status the ledger's decision on it gives it (platstore.DecidedStatus). Only a
// decision recorded while the block was retired changes anything: one made
// before was projected when it was recorded.
func settleReturnedTx(ctx context.Context, tx Runner, projectID, itemID string, ids []string) error {
	rows, err := tx.QueryContext(ctx,
		`WITH r AS MATERIALIZED (SELECT unnest($3::text[]) AS id)
		 SELECT b.id, b.source_revision, t.target_json, d.variant, d.status, d.basis, d.revision,
			d.review_state, d.decided_by, d.note
		 FROM r
		 JOIN blocks b ON b.project_id=$1 AND b.stream=$2 AND b.id=r.id
		 JOIN unit_decisions d ON d.project_id=$1 AND d.stream=$2 AND d.item_id=$4 AND d.unit=b.source_id
		 JOIN translations t ON t.project_id=$1 AND t.stream=$2 AND t.block_id=b.id AND t.locale=d.variant
		 WHERE d.status <> '' AND d.status <> COALESCE(t.target_json->>'status','')
		 ORDER BY b.id, d.variant`,
		projectID, mainStream, ids, itemID)
	if err != nil {
		return fmt.Errorf("read the decisions on the returned blocks: %w", err)
	}
	type settled struct {
		block    string
		decision venue.UnitDecision
	}
	var out []settled
	for rows.Next() {
		var s settled
		var source, target string
		d := &s.decision
		if err := rows.Scan(&s.block, &source, &target, &d.Variant, &d.Status, &d.Basis, &d.Revision,
			&d.ReviewState, &d.DecidedBy, &d.Note); err != nil {
			rows.Close()
			return fmt.Errorf("scan a decision on a returned block: %w", err)
		}
		if _, ok := platstore.DecidedStatus(*d, source, TargetRevisionFromJSON(d.Variant, target)); ok {
			out = append(out, s)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read the decisions on the returned blocks: %w", err)
	}
	now := time.Now().UTC()
	for _, s := range out {
		d := s.decision
		if _, err := tx.ExecContext(ctx,
			`UPDATE translations SET target_json = jsonb_set(target_json, '{status}', to_jsonb($5::text)), updated_at=$6
			 WHERE project_id=$1 AND stream=$2 AND block_id=$3 AND locale=$4`,
			projectID, mainStream, s.block, d.Variant, d.Status, now); err != nil {
			return fmt.Errorf("settle returned block %s: %w", s.block, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history
				(project_id, block_id, locale, change_type, text, origin, author, actor_role, edit_reason, stream, created_at)
			 VALUES ($1,$2,$3,'decision','',$4,$5,$6,$7,$8,$9)`,
			projectID, s.block, d.Variant, d.ReviewState, d.DecidedBy, platstore.DeciderRole(d.DecidedBy),
			d.Note, mainStream, now); err != nil {
			return fmt.Errorf("log the decision on returned block %s: %w", s.block, err)
		}
	}
	return nil
}

// fillFromRetiredTx gives a block main holds what its retired copy has and it
// lacks, and drops the copy. Each translation it gains is announced on the
// change log, as the ones of a returning row are.
//
// A translation moves with what is recorded about it, language by language:
// its history, so the gate judges an approval of it as its author's, and,
// where the copy was retired under another key, the decision on it and the
// record of who wrote it by hand. A language main already holds keeps its own.
func fillFromRetiredTx(ctx context.Context, tx Runner, projectID, itemID, itemName, key string, from platstore.HeldBlock, into string) error {
	filled, err := stringColumn(ctx, tx,
		`SELECT d.locale FROM translations d
		 WHERE d.project_id=$1 AND d.stream=$2 AND d.block_id=$4
		   AND NOT EXISTS (SELECT 1 FROM translations o WHERE o.project_id=$1 AND o.stream=$3 AND o.block_id=$5 AND o.locale=d.locale)
		 ORDER BY d.locale`,
		projectID, platstore.StreamRetired, mainStream, from.ID, into)
	if err != nil {
		return fmt.Errorf("read the translations block %s takes: %w", into, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO change_log (project_id, stream, block_id, change_type, locale, content_hash, correlation_id, logged_at)
		 SELECT $1, $2, $3, 'target_added', l, NULL, $5, $6 FROM unnest($4::text[]) AS l ORDER BY l`,
		projectID, mainStream, into, filled,
		ChangeContextFromContext(ctx).CorrelationID, time.Now().UTC()); err != nil {
		return fmt.Errorf("log the translations block %s takes: %w", into, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE block_history SET stream=$3, block_id=$5
		 WHERE project_id=$1 AND stream=$2 AND block_id=$4 AND locale=ANY($6)`,
		projectID, platstore.StreamRetired, mainStream, from.ID, into, filled); err != nil {
		return fmt.Errorf("move the history of the translations block %s takes: %w", into, err)
	}
	for _, t := range []struct{ table, same string }{
		{"translations", "o.locale=d.locale"},
		{"annotations", "o.kind=d.kind"},
		{"overlays_ext", "o.kind=d.kind"},
		{"pre_reviews", "o.locale=d.locale"},
		{"proposed_source_changes", "o.kind=d.kind AND o.source_revision=d.source_revision AND o.status=d.status"},
	} {
		if _, err := tx.ExecContext(ctx,
			`UPDATE `+t.table+` d SET stream=$3, block_id=$5 WHERE d.project_id=$1 AND d.stream=$2 AND d.block_id=$4
			 AND NOT EXISTS (SELECT 1 FROM `+t.table+` o WHERE o.project_id=$1 AND o.stream=$3 AND o.block_id=$5 AND `+t.same+`)`,
			projectID, platstore.StreamRetired, mainStream, from.ID, into); err != nil {
			return fmt.Errorf("fill %s from retired block %s: %w", t.table, from.ID, err)
		}
	}
	if from.Key != "" && from.Key != key && len(filled) > 0 {
		for _, t := range []struct{ table, item, itemVal string }{
			{"unit_decisions", "item_id", itemID},
			{"edition_writers", "item_name", itemName},
		} {
			// table and item are fixed literals, never user input.
			if _, err := tx.ExecContext(ctx,
				`UPDATE `+t.table+` d SET unit=$4
				 WHERE d.project_id=$1 AND d.stream=$2 AND d.`+t.item+`=$3 AND d.unit=$5 AND d.variant=ANY($6)
				   AND NOT EXISTS (SELECT 1 FROM `+t.table+` o WHERE o.project_id=$1 AND o.stream=$2
					AND o.`+t.item+`=$3 AND o.unit=$4 AND o.variant=d.variant)`,
				projectID, mainStream, t.itemVal, key, from.Key, filled); err != nil {
				return fmt.Errorf("carry the %s of the translations block %s takes: %w", t.table, into, err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE blocks SET item_id=$4, item_name=$5, source_id=$6 WHERE project_id=$1 AND stream=$2 AND id=$3`,
		projectID, mainStream, into, itemID, itemName, key); err != nil {
		return fmt.Errorf("file block %s under its item: %w", into, err)
	}
	return deleteBlocksTx(ctx, tx, projectID, platstore.StreamRetired, []string{from.ID})
}

// deleteBlocksTx removes blocks of one stream by id, with every row about them.
func deleteBlocksTx(ctx context.Context, tx Runner, projectID, stream string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	for _, table := range storeutil.BlockScopedTables() {
		// table is a fixed literal from storeutil, never user input.
		if _, err := tx.ExecContext(ctx,
			namedBlocks+`DELETE FROM `+table+` t USING r WHERE t.project_id=$1 AND t.stream=r.stream AND t.block_id=r.id`,
			projectID, stream, ids); err != nil {
			return fmt.Errorf("delete %s: %w", table, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		namedBlocks+`DELETE FROM blocks t USING r WHERE t.project_id=$1 AND t.stream=r.stream AND t.id=r.id`,
		projectID, stream, ids); err != nil {
		return fmt.Errorf("delete blocks: %w", err)
	}
	return nil
}

// stringColumn reads a one-column query.
func stringColumn(ctx context.Context, tx Runner, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RetiredAmong returns which of the named items of main are retired, sorted.
func (s *PostgresStore) RetiredAmong(ctx context.Context, projectID string, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	out, err := stringColumn(ctx, s.db,
		`SELECT name FROM items WHERE project_id=$1 AND stream=$2 AND name=ANY($3) AND retired_at IS NOT NULL ORDER BY name`,
		projectID, mainStream, names)
	if err != nil {
		return nil, fmt.Errorf("read which items are retired: %w", err)
	}
	return out, nil
}
