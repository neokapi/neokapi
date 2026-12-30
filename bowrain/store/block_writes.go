package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
)

// writeChunk is how many rows one statement of a write of blocks takes.
const writeChunk = 1000

// blockWrites holds the rows that a write of blocks adds (storeBlocksTx) until
// flush sends them. A push of a file then takes a few statements for all of its
// blocks, and none for each of them.
//
// A row that is added twice is written once, as it was added last. The change log
// and the block history keep every row, in the order it was added.
type blockWrites struct {
	projectID, stream string
	itemName, itemID  string
	now               time.Time

	blocks       lastRows[string, blockRow]
	translations lastRows[[2]string, translationRow]
	annotations  lastRows[[2]string, annotationRow]
	history      []historyRow
	changes      []changeRow
}

// lastRows are rows by key, in the order in which each key was added first.
type lastRows[K comparable, R any] struct {
	rows []R
	at   map[K]int
}

func (l *lastRows[K, R]) add(key K, row R) {
	if i, ok := l.at[key]; ok {
		l.rows[i] = row
		return
	}
	if l.at == nil {
		l.at = map[K]int{}
	}
	l.at[key] = len(l.rows)
	l.rows = append(l.rows, row)
}

type blockRow struct {
	id, sourceID, name, kind, mimeType       string
	contentHash, contextHash, sourceRevision string
	source, properties, overlays             string
	translatable                             bool
	words                                    int
}

// newBlockRow is the row of a block. There is no column for the status of its
// source, so that is in the properties (platstore.PropsForStore). Its stand-off
// overlays (segmentation, term, entity, term candidate, qa, alignment) are JSON.
func newBlockRow(id, sourceID string, b *model.Block, identity *model.BlockIdentity, sourceRevision string) (blockRow, error) {
	src, _ := b.Edition(model.EditionKey{})
	source, err := json.Marshal(src.Runs)
	if err != nil {
		return blockRow{}, fmt.Errorf("marshal source for block %s: %w", id, err)
	}
	properties, err := json.Marshal(platstore.PropsForStore(b))
	if err != nil {
		return blockRow{}, fmt.Errorf("marshal properties for block %s: %w", id, err)
	}
	overlays, err := MarshalOverlays(b.Overlays)
	if err != nil {
		return blockRow{}, fmt.Errorf("marshal overlays for block %s: %w", id, err)
	}
	return blockRow{
		id: id, sourceID: sourceID, name: b.Name, kind: b.Type, mimeType: b.MimeType, translatable: b.Translatable,
		contentHash: identity.ContentHash, contextHash: identity.ContextHash, sourceRevision: sourceRevision,
		source: string(source), properties: string(properties), overlays: string(overlays),
		words: model.CountWordsInRunsJSON(string(source)),
	}, nil
}

type historyRow struct {
	blockID, variant, changeType, text, coded, origin string
	author, directedBy, basis, basisFrom              string
	directed                                          bool
}

type changeRow struct{ blockID, changeType, locale, contentHash string }

// overlaysOf adds the translations and annotations of a block, as
// SyncBlockOverlays writes them.
func (w *blockWrites) overlaysOf(blockID string, b *model.Block) error {
	src := b.EditionKeyOf(model.EditionKey{})
	for key, e := range b.EachEdition {
		if key == src {
			continue
		}
		row, err := newTranslationRow(blockID, key, e, nil)
		if err != nil {
			return err
		}
		w.translations.add([2]string{blockID, row.variant}, row)
	}
	for key, ann := range b.AnnoMap() {
		row, err := newAnnotationRow(blockID, key, ann)
		if err != nil {
			return err
		}
		w.annotations.add([2]string{blockID, key}, row)
	}
	return nil
}

// change adds a row of the change log.
func (w *blockWrites) change(blockID, changeType, locale, contentHash string) {
	w.changes = append(w.changes, changeRow{blockID, changeType, locale, contentHash})
}

// targetHistory adds the history of the translations of b that differ from
// oldText, the text the block held before the write by variant. The prior content
// supports a rollback of one edit. author stays empty where a tool wrote;
// audit_log records the user through block.updated.
//
// The rows carry the time of the process, not the database's NOW().
// ComputePointInTimeReverts compares history with versions.created_at and
// change_log.logged_at, which use the process clock. Mixing clocks could exclude
// required reverts or revert content older than the selected version.
func (w *blockWrites) targetHistory(ctx context.Context, blockID string, oldText map[string]string, b *model.Block) error {
	// A tool's write is nobody's by hand: the member who started the tool
	// directed it.
	author, directedBy, directed := historyContext(ctx).Actor, "", false
	if platstore.ToolWrite(ctx) && author != "" {
		author, directedBy, directed = "", author, true
	}
	src := b.EditionKeyOf(model.EditionKey{})
	for key, nt := range b.EachEdition {
		if key == src {
			continue
		}
		variant := VariantKeyText(key)
		newText := model.RunsText(nt.Runs)
		prev := oldText[variant]
		if newText == prev {
			continue
		}
		changeType := HistoryTargetModified
		if prev == "" {
			changeType = HistoryTargetAdded
		}
		coded := ""
		if len(nt.Runs) > 0 {
			if raw, err := json.Marshal(nt.Runs); err == nil {
				coded = string(raw)
			}
		}
		// The derivation the edition carries, so the history keeps the source
		// each revision of the translation was made from.
		basisFrom, basis, err := derivationColumns(nt.Derived)
		if err != nil {
			return fmt.Errorf("encode the basis of %s/%s: %w", blockID, variant, err)
		}
		w.history = append(w.history, historyRow{
			blockID: blockID, variant: variant, changeType: changeType, text: newText, coded: coded, origin: originText(nt.Origin),
			author: author, directedBy: directedBy, basis: basis, basisFrom: basisFrom, directed: directed || directedOrigin(nt.Origin),
		})
	}
	return nil
}

// flush writes the rows on tx.
func (w *blockWrites) flush(ctx context.Context, tx Runner) error {
	for _, write := range []func(context.Context, Runner) error{w.writeBlocks, w.writeTranslations, w.writeAnnotations, w.writeHistory, w.writeChanges} {
		if err := write(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

// column is one value of each row, as an array parameter.
func column[R, V any](rows []R, value func(R) V) []V {
	out := make([]V, len(rows))
	for i, r := range rows {
		out[i] = value(r)
	}
	return out
}

func (w *blockWrites) writeBlocks(ctx context.Context, tx Runner) error {
	for part := range slices.Chunk(w.blocks.rows, writeChunk) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO blocks (id, project_id, stream, item_name, item_id, source_id, name, type, mime_type, translatable,
				content_hash, context_hash, source_revision, source_json, properties, overlays, word_count, stored_at, updated_at)
			 SELECT r.id, $1, $2, $3, $4, r.source_id, r.name, r.type, r.mime_type, r.translatable,
				r.content_hash, r.context_hash, r.source_revision, r.source, r.properties, r.overlays::jsonb, r.words, $5, $5
			 FROM unnest($6::text[], $7::text[], $8::text[], $9::text[], $10::text[], $11::bool[], $12::text[], $13::text[],
				$14::text[], $15::text[], $16::text[], $17::text[], $18::int[]) WITH ORDINALITY
				AS r(id, source_id, name, type, mime_type, translatable, content_hash, context_hash,
				source_revision, source, properties, overlays, words, n)
			 ORDER BY r.n
			 ON CONFLICT(project_id, stream, id) DO UPDATE SET
				-- An item-less write (StoreBlocks, the editor saving one target)
				-- carries no item, and must not be read as the block having lost the
				-- one it has. Blank means unsaid, exactly as it does one level up in
				-- keepUndeclaredProperties.
				item_name=CASE WHEN EXCLUDED.item_name <> '' THEN EXCLUDED.item_name ELSE blocks.item_name END,
				item_id=CASE WHEN EXCLUDED.item_id <> '' THEN EXCLUDED.item_id ELSE blocks.item_id END,
				name=EXCLUDED.name, type=EXCLUDED.type, mime_type=EXCLUDED.mime_type,
				translatable=EXCLUDED.translatable, content_hash=EXCLUDED.content_hash,
				context_hash=EXCLUDED.context_hash, source_revision=EXCLUDED.source_revision,
				source_json=EXCLUDED.source_json, word_count=EXCLUDED.word_count,
				properties=EXCLUDED.properties, overlays=EXCLUDED.overlays, updated_at=EXCLUDED.updated_at`,
			w.projectID, w.stream, w.itemName, w.itemID, w.now,
			column(part, func(r blockRow) string { return r.id }),
			column(part, func(r blockRow) string { return r.sourceID }),
			column(part, func(r blockRow) string { return r.name }),
			column(part, func(r blockRow) string { return r.kind }),
			column(part, func(r blockRow) string { return r.mimeType }),
			column(part, func(r blockRow) bool { return r.translatable }),
			column(part, func(r blockRow) string { return r.contentHash }),
			column(part, func(r blockRow) string { return r.contextHash }),
			column(part, func(r blockRow) string { return r.sourceRevision }),
			column(part, func(r blockRow) string { return r.source }),
			column(part, func(r blockRow) string { return r.properties }),
			column(part, func(r blockRow) string { return r.overlays }),
			column(part, func(r blockRow) int64 { return int64(r.words) }),
		); err != nil {
			return fmt.Errorf("store %d blocks from %s: %w", len(part), part[0].id, err)
		}
	}
	return nil
}

// writeBackRows writes rows over the stored ones that still hold the source
// revision wb read, and adds their ids to landed. It locks a row before it writes
// it, so a push that commits after wb read the row, and before the write, is
// caught too. Rows are locked in the order the caller has them: the jobs of two
// languages write the same blocks at the same time, both in document order.
func (w *blockWrites) writeBackRows(ctx context.Context, tx Runner, rows []blockRow, wb *storeutil.WriteBack, landed map[string]bool) error {
	for part := range slices.Chunk(rows, writeChunk) {
		held, err := tx.QueryContext(ctx,
			`SELECT b.id FROM unnest($3::text[], $4::text[]) WITH ORDINALITY AS r(id, base, n)
			 JOIN blocks b ON b.project_id=$1 AND b.stream=$2 AND b.id=r.id AND b.source_revision=r.base
			 ORDER BY r.n FOR NO KEY UPDATE OF b`,
			w.projectID, w.stream,
			column(part, func(r blockRow) string { return r.id }),
			column(part, func(r blockRow) string { return wb.Base(r.id) }))
		if err != nil {
			return fmt.Errorf("hold %d blocks to write back from %s: %w", len(part), part[0].id, err)
		}
		ids, err := storage.ScanRows(held, func(sc storage.Scanner) (string, error) {
			var id string
			err := sc.Scan(&id)
			return id, err
		})
		if err != nil {
			return fmt.Errorf("hold %d blocks to write back from %s: %w", len(part), part[0].id, err)
		}
		for _, id := range ids {
			landed[id] = true
		}
		write := make([]blockRow, 0, len(ids))
		for _, r := range part {
			if !landed[r.id] {
				wb.Skip(r.id)
				continue
			}
			write = append(write, r)
		}
		if len(write) == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE blocks b SET name=r.name, type=r.type, mime_type=r.mime_type, translatable=r.translatable,
				content_hash=r.content_hash, source_revision=r.source_revision, source_json=r.source,
				properties=r.properties, overlays=r.overlays::jsonb, word_count=r.words, updated_at=$3
			 FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::bool[], $9::text[], $10::text[],
				$11::text[], $12::text[], $13::text[], $14::int[])
				AS r(id, name, type, mime_type, translatable, content_hash, source_revision, source, properties, overlays, words)
			 WHERE b.project_id=$1 AND b.stream=$2 AND b.id=r.id`,
			w.projectID, w.stream, w.now,
			column(write, func(r blockRow) string { return r.id }),
			column(write, func(r blockRow) string { return r.name }),
			column(write, func(r blockRow) string { return r.kind }),
			column(write, func(r blockRow) string { return r.mimeType }),
			column(write, func(r blockRow) bool { return r.translatable }),
			column(write, func(r blockRow) string { return r.contentHash }),
			column(write, func(r blockRow) string { return r.sourceRevision }),
			column(write, func(r blockRow) string { return r.source }),
			column(write, func(r blockRow) string { return r.properties }),
			column(write, func(r blockRow) string { return r.overlays }),
			column(write, func(r blockRow) int64 { return int64(r.words) }),
		); err != nil {
			return fmt.Errorf("write back %d blocks from %s: %w", len(write), write[0].id, err)
		}
	}
	return nil
}

func (w *blockWrites) writeTranslations(ctx context.Context, tx Runner) error {
	for part := range slices.Chunk(w.translations.rows, writeChunk) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO translations (project_id, stream, block_id, locale, text, target_json, provider, metadata, updated_at)
			 SELECT $1, $2, r.block_id, r.locale, r.text, r.target::jsonb, r.provider, r.metadata::jsonb, $3
			 FROM unnest($4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[]) WITH ORDINALITY
				AS r(block_id, locale, text, target, provider, metadata, n)
			 ORDER BY r.n `+pgTranslationConflict,
			w.projectID, w.stream, w.now,
			column(part, func(r translationRow) string { return r.blockID }),
			column(part, func(r translationRow) string { return r.variant }),
			column(part, func(r translationRow) string { return r.text }),
			column(part, func(r translationRow) string { return r.target }),
			column(part, func(r translationRow) string { return r.provider }),
			column(part, func(r translationRow) string { return r.metadata }),
		); err != nil {
			return fmt.Errorf("store %d translations from block %s: %w", len(part), part[0].blockID, err)
		}
	}
	return nil
}

func (w *blockWrites) writeAnnotations(ctx context.Context, tx Runner) error {
	for part := range slices.Chunk(w.annotations.rows, writeChunk) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO annotations (project_id, stream, block_id, kind, payload, updated_at)
			 SELECT $1, $2, r.block_id, r.kind, r.payload::jsonb, $3
			 FROM unnest($4::text[], $5::text[], $6::text[]) WITH ORDINALITY AS r(block_id, kind, payload, n)
			 ORDER BY r.n `+pgAnnotationConflict,
			w.projectID, w.stream, w.now,
			column(part, func(r annotationRow) string { return r.blockID }),
			column(part, func(r annotationRow) string { return r.kind }),
			column(part, func(r annotationRow) string { return r.payload }),
		); err != nil {
			return fmt.Errorf("store %d annotations from block %s: %w", len(part), part[0].blockID, err)
		}
	}
	return nil
}

func (w *blockWrites) writeHistory(ctx context.Context, tx Runner) error {
	cc := historyContext(ctx)
	for part := range slices.Chunk(w.history, writeChunk) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO block_history
				(project_id, stream, block_id, locale, change_type, text, coded_text, origin, author, directed_by, directed, actor_role, edit_reason, correlation_id, basis, basis_from, created_at)
			 SELECT $1, $2, r.block_id, r.locale, r.change_type, r.text, r.coded, r.origin, r.author, r.directed_by, r.directed, $3, $4, $5, r.basis, r.basis_from, $6
			 FROM unnest($7::text[], $8::text[], $9::text[], $10::text[], $11::text[], $12::text[], $13::text[], $14::text[], $15::bool[], $16::text[], $17::text[]) WITH ORDINALITY
				AS r(block_id, locale, change_type, text, coded, origin, author, directed_by, directed, basis, basis_from, n)
			 ORDER BY r.n`,
			w.projectID, w.stream, cc.ActorRole, cc.Reason, cc.CorrelationID, w.now,
			column(part, func(r historyRow) string { return r.blockID }),
			column(part, func(r historyRow) string { return r.variant }),
			column(part, func(r historyRow) string { return r.changeType }),
			column(part, func(r historyRow) string { return r.text }),
			column(part, func(r historyRow) string { return r.coded }),
			column(part, func(r historyRow) string { return r.origin }),
			column(part, func(r historyRow) string { return r.author }),
			column(part, func(r historyRow) string { return r.directedBy }),
			column(part, func(r historyRow) bool { return r.directed }),
			column(part, func(r historyRow) string { return r.basis }),
			column(part, func(r historyRow) string { return r.basisFrom }),
		); err != nil {
			return fmt.Errorf("record the history of %d translations from block %s: %w", len(part), part[0].blockID, err)
		}
	}
	return nil
}

func (w *blockWrites) writeChanges(ctx context.Context, tx Runner) error {
	for part := range slices.Chunk(w.changes, writeChunk) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO change_log (project_id, stream, block_id, change_type, locale, content_hash, correlation_id, logged_at)
			 SELECT $1, $2, r.block_id, r.change_type, NULLIF(r.locale, ''), NULLIF(r.content_hash, ''), $3, $4
			 FROM unnest($5::text[], $6::text[], $7::text[], $8::text[]) WITH ORDINALITY AS r(block_id, change_type, locale, content_hash, n)
			 ORDER BY r.n`,
			w.projectID, w.stream, ChangeContextFromContext(ctx).CorrelationID, w.now,
			column(part, func(r changeRow) string { return r.blockID }),
			column(part, func(r changeRow) string { return r.changeType }),
			column(part, func(r changeRow) string { return r.locale }),
			column(part, func(r changeRow) string { return r.contentHash }),
		); err != nil {
			return fmt.Errorf("log %d changes from block %s: %w", len(part), part[0].blockID, err)
		}
	}
	return nil
}

// itemlessBlock is a block that a write brings for a source id its item does not
// have yet. The row of that id may be one that no item holds.
type itemlessBlock struct{ id, sourceID string }

// adoptItemlessPg gives the rows that no item holds to itemName, each under its
// source id, and adds them to adopted, the row of each source id. An item has one
// row for a source id, so of two blocks with the same one the first takes its row.
func adoptItemlessPg(ctx context.Context, tx Runner, projectID, stream, itemName string, brought []itemlessBlock, adopted map[string]string) error {
	for part := range slices.Chunk(brought, writeChunk) {
		part = slices.DeleteFunc(slices.Clone(part), func(b itemlessBlock) bool { _, done := adopted[b.sourceID]; return done })
		rows, err := tx.QueryContext(ctx,
			`WITH brought AS (
				SELECT DISTINCT ON (u.id) u.id, u.source_id, u.n
				FROM unnest($4::text[], $5::text[]) WITH ORDINALITY AS u(id, source_id, n)
				JOIN blocks b ON b.project_id=$1 AND b.stream=$2 AND b.id=u.id AND b.item_name=''
				ORDER BY u.id, u.n
			 ), taken AS (
				SELECT DISTINCT ON (source_id) id, source_id FROM brought ORDER BY source_id, n
			 )
			 UPDATE blocks b SET item_name=$3, source_id=taken.source_id FROM taken
			 WHERE b.project_id=$1 AND b.stream=$2 AND b.id=taken.id AND b.item_name=''
			 RETURNING b.source_id, b.id`,
			projectID, stream, itemName,
			column(part, func(b itemlessBlock) string { return b.id }),
			column(part, func(b itemlessBlock) string { return b.sourceID }))
		if err != nil {
			return fmt.Errorf("adopt the blocks of no item for %s: %w", itemName, err)
		}
		for rows.Next() {
			var sourceID, id string
			if err := rows.Scan(&sourceID, &id); err != nil {
				rows.Close()
				return fmt.Errorf("scan an adopted block: %w", err)
			}
			adopted[sourceID] = id
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("adopt the blocks of no item for %s: %w", itemName, err)
		}
	}
	return nil
}

// movedSource is a block whose source a write changed, and what the block holds
// since.
type movedSource struct {
	blockID, revision string
	source            []model.Run
}
