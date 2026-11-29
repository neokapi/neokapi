package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// UnchangedBlocks reports, for each of blocks, whether the stream already
// holds it exactly as StoreBlocksForItem (itemName set) or StoreBlocks
// (itemName empty) would write it (see unchangedBlocksTx). It reads on the
// push's transaction, under the stream's write lock, so the answer holds until
// the push commits.
func (a pushApply) UnchangedBlocks(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) ([]bool, error) {
	if err := a.hold(ctx, projectID, stream); err != nil {
		return nil, err
	}
	platstore.DropSourceStatusProperty(blocks)
	return unchangedBlocksTx(ctx, a.tx, projectID, stream, itemName, blocks)
}

// storedBlockRow is the part of a blocks row a block write sets.
type storedBlockRow struct {
	id, sourceID, itemID                     string
	name, typ, mimeType                      string
	translatable                             bool
	contentHash, contextHash, sourceRevision string
	sourceJSON, properties, overlays         string
}

// unchangedBlocksTx is the comparison. A block is unchanged when it resolves to
// a stored row as storeBlocksTx resolves it, and every value its write would
// set equals the stored one:
//
//   - name, type, MIME type, translatability and, for an item's block, item;
//   - content hash, context hash and source revision, the transfer hash a
//     push diffs on (venue.RecordHash), whose context hash covers properties;
//   - source runs and overlays;
//   - properties as the store writes them (platstore.PropsForStore), source
//     status included. The venue's settle stamp is left out: a pushed block
//     never carries it, and the row a push leaves alone keeps it;
//   - every translation and annotation the block carries, as
//     SyncBlockOverlays writes them.
//
// Rows the block does not carry are not compared, since the write leaves them.
// Two blocks resolving to one row are both reported changed. Skipping an
// unchanged block leaves out a write that appends no history or change log row.
func unchangedBlocksTx(ctx context.Context, tx Runner, projectID, stream, itemName string, blocks []*model.Block) ([]bool, error) {
	stream = storeutil.DefaultStream(stream)
	out := make([]bool, len(blocks))
	if len(blocks) == 0 {
		return out, nil
	}

	source, err := projectSourceLanguagePg(ctx, tx, projectID)
	if err != nil {
		return nil, err
	}

	rows, err := loadStoredBlockRows(ctx, tx, projectID, stream, itemName, blocks)
	if err != nil {
		return nil, err
	}

	// The item's id, read and never created: a block of an item that has no
	// row yet is not stored, so it is not unchanged.
	var itemID string
	if itemName != "" {
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3`,
			projectID, stream, itemName).Scan(&itemID)
		if errors.Is(err, sql.ErrNoRows) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("resolve item %q to compare its blocks: %w", itemName, err)
		}
	}

	// Resolve each block to its row as storeBlocksTx does: an id the item's
	// rows carry names that row, and otherwise the block's durable key names
	// the row filed under it as source_id. An item-less block names its row
	// by id.
	byID := map[string]*storedBlockRow{}
	bySourceID := map[string]*storedBlockRow{}
	for _, r := range rows {
		byID[r.id] = r
		if r.sourceID != "" {
			bySourceID[r.sourceID] = r
		}
	}
	resolved := make([]*storedBlockRow, len(blocks))
	claims := map[string]int{}
	for i, b := range blocks {
		if b == nil {
			continue
		}
		r := byID[b.ID]
		if r == nil && itemName != "" {
			r = bySourceID[convergence.BlockKey(b)]
		}
		if r == nil {
			continue
		}
		resolved[i] = r
		claims[r.id]++
	}

	var matched []string
	for i, r := range resolved {
		if r == nil || claims[r.id] > 1 {
			resolved[i] = nil
			continue
		}
		same, err := sameBlockRow(blocks[i], r, source, itemName, itemID)
		if err != nil {
			return nil, err
		}
		if !same {
			resolved[i] = nil
			continue
		}
		matched = append(matched, r.id)
	}
	if len(matched) == 0 {
		return out, nil
	}

	targets, annotations, err := loadStoredOverlayRows(ctx, tx, projectID, stream, matched)
	if err != nil {
		return nil, err
	}
	for i, r := range resolved {
		if r == nil {
			continue
		}
		same, err := sameOverlayRows(blocks[i], targets[r.id], annotations[r.id])
		if err != nil {
			return nil, err
		}
		out[i] = same
	}
	return out, nil
}

// loadStoredBlockRows reads the rows blocks may resolve to: an item's rows, or
// for item-less blocks the rows their ids name.
func loadStoredBlockRows(ctx context.Context, tx Runner, projectID, stream, itemName string, blocks []*model.Block) ([]*storedBlockRow, error) {
	const cols = `id, source_id, item_id, name, type, mime_type, translatable,
		content_hash, context_hash, source_revision, source_json, properties, overlays::text`
	var out []*storedBlockRow
	scan := func(query string, args ...any) error {
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("load stored blocks to compare: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			r := &storedBlockRow{}
			if err := rows.Scan(&r.id, &r.sourceID, &r.itemID, &r.name, &r.typ, &r.mimeType, &r.translatable,
				&r.contentHash, &r.contextHash, &r.sourceRevision, &r.sourceJSON, &r.properties, &r.overlays); err != nil {
				return fmt.Errorf("scan stored block to compare: %w", err)
			}
			out = append(out, r)
		}
		return rows.Err()
	}

	if itemName != "" {
		err := scan(`SELECT `+cols+` FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
			projectID, stream, itemName)
		return out, err
	}

	ids := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b != nil && b.ID != "" {
			ids = append(ids, b.ID)
		}
	}
	const chunk = 5000
	for start := 0; start < len(ids); start += chunk {
		part := ids[start:min(start+chunk, len(ids))]
		err := scan(`SELECT `+cols+` FROM blocks WHERE project_id=$1 AND stream=$2 AND id IN (`+
			placeholderList("pg", 3, len(part))+`)`,
			append([]any{projectID, stream}, anyStrings(part)...)...)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// sameBlockRow reports whether writing b would set r's columns to the values
// they hold.
func sameBlockRow(b *model.Block, r *storedBlockRow, source model.LocaleID, itemName, itemID string) (bool, error) {
	if itemName != "" && r.itemID != itemID {
		return false, nil
	}
	identity := model.ComputeIdentity(b)
	if r.name != b.Name || r.typ != b.Type || r.mimeType != b.MimeType || r.translatable != b.Translatable ||
		r.contentHash != identity.ContentHash || r.contextHash != identity.ContextHash ||
		r.sourceRevision != venue.SourceRevision(b, source) {
		return false, nil
	}

	src, _ := b.Edition(model.EditionKey{})
	sourceJSON, err := json.Marshal(src.Runs)
	if err != nil {
		return false, fmt.Errorf("marshal source for block %s: %w", b.ID, err)
	}
	if r.sourceJSON != string(sourceJSON) {
		return false, nil
	}

	overlays, err := MarshalOverlays(b.Overlays)
	if err != nil {
		return false, fmt.Errorf("marshal overlays for block %s: %w", b.ID, err)
	}
	if same, err := sameJSON([]byte(r.overlays), overlays); err != nil || !same {
		return false, err
	}

	var stored map[string]string
	if err := json.Unmarshal([]byte(r.properties), &stored); err != nil {
		// An unreadable row is rewritten.
		return false, nil
	}
	stored = maps.Clone(stored)
	delete(stored, platstore.PropSettledRevision)
	pushed := platstore.PropsForStore(b)
	if len(stored) != len(pushed) || (len(pushed) > 0 && !maps.Equal(stored, pushed)) {
		return false, nil
	}
	return true, nil
}

// storedTargetRow is the part of a translations row UpsertBlockTarget sets.
type storedTargetRow struct {
	text, targetJSON, provider, metadata string
}

// loadStoredOverlayRows reads the translations and annotations of the rows ids
// name, keyed by block id and then by variant or annotation kind.
func loadStoredOverlayRows(ctx context.Context, tx Runner, projectID, stream string, ids []string) (map[string]map[string]storedTargetRow, map[string]map[string]string, error) {
	targets := map[string]map[string]storedTargetRow{}
	annotations := map[string]map[string]string{}
	const chunk = 5000
	for start := 0; start < len(ids); start += chunk {
		part := ids[start:min(start+chunk, len(ids))]
		args := append([]any{projectID, stream}, anyStrings(part)...)
		in := placeholderList("pg", 3, len(part))

		rows, err := tx.QueryContext(ctx,
			`SELECT block_id, locale, text, target_json::text, provider, metadata::text FROM translations
			 WHERE project_id=$1 AND stream=$2 AND block_id IN (`+in+`)`, args...)
		if err != nil {
			return nil, nil, fmt.Errorf("load stored translations to compare: %w", err)
		}
		for rows.Next() {
			var bid, locale string
			var t storedTargetRow
			if err := rows.Scan(&bid, &locale, &t.text, &t.targetJSON, &t.provider, &t.metadata); err != nil {
				rows.Close()
				return nil, nil, fmt.Errorf("scan stored translation to compare: %w", err)
			}
			if targets[bid] == nil {
				targets[bid] = map[string]storedTargetRow{}
			}
			targets[bid][locale] = t
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, fmt.Errorf("stored translation rows: %w", err)
		}

		rows, err = tx.QueryContext(ctx,
			`SELECT block_id, kind, payload::text FROM annotations
			 WHERE project_id=$1 AND stream=$2 AND block_id IN (`+in+`)`, args...)
		if err != nil {
			return nil, nil, fmt.Errorf("load stored annotations to compare: %w", err)
		}
		for rows.Next() {
			var bid, kind, payload string
			if err := rows.Scan(&bid, &kind, &payload); err != nil {
				rows.Close()
				return nil, nil, fmt.Errorf("scan stored annotation to compare: %w", err)
			}
			if annotations[bid] == nil {
				annotations[bid] = map[string]string{}
			}
			annotations[bid][kind] = payload
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, fmt.Errorf("stored annotation rows: %w", err)
		}
	}
	return targets, annotations, nil
}

// sameOverlayRows reports whether SyncBlockOverlays, writing b, would leave
// every translation and annotation row it touches as it is.
func sameOverlayRows(b *model.Block, targets map[string]storedTargetRow, annotations map[string]string) (bool, error) {
	src := b.EditionKeyOf(model.EditionKey{})
	for key, e := range b.EachEdition {
		if key == src {
			continue
		}
		keyText, err := key.MarshalText()
		if err != nil {
			// The write reports the key.
			return false, nil
		}
		stored, ok := targets[string(keyText)]
		if !ok || stored.text != model.RunsText(e.Runs) || stored.provider != e.Origin.Engine {
			return false, nil
		}
		edition, err := MarshalTargetJSON(e)
		if err != nil {
			return false, fmt.Errorf("marshal target for block %s variant %s: %w", b.ID, keyText, err)
		}
		if same, err := sameJSON([]byte(stored.targetJSON), edition); err != nil || !same {
			return false, err
		}
		if same, err := sameJSON([]byte(stored.metadata), []byte("{}")); err != nil || !same {
			return false, err
		}
	}
	for key, ann := range b.AnnoMap() {
		stored, ok := annotations[key]
		if !ok {
			return false, nil
		}
		body, err := serializeSingleAnnotation(ann)
		if err != nil {
			return false, fmt.Errorf("marshal annotation block=%s key=%s: %w", b.ID, key, err)
		}
		if same, err := sameJSON([]byte(stored), body); err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

// sameJSON reports whether a jsonb column's text and the bytes a write would
// store are the same JSON value. PostgreSQL stores jsonb normalised (key order,
// whitespace), so the comparison is of decoded values, as the column's own
// IS DISTINCT FROM compares them.
func sameJSON(stored, written []byte) (bool, error) {
	if bytes.Equal(stored, written) {
		return true, nil
	}
	var a, b any
	if err := json.Unmarshal(stored, &a); err != nil {
		// An unreadable value is rewritten.
		return false, nil
	}
	if err := json.Unmarshal(written, &b); err != nil {
		return false, fmt.Errorf("decode the value a write stores: %w", err)
	}
	return reflect.DeepEqual(a, b), nil
}
