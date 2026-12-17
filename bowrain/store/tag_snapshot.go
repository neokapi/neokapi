package store

import (
	"context"
	"database/sql"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

var _ platstore.TagSnapshotStore = (*PostgresStore)(nil)

// MaxTagSnapshotPage bounds one page of a release tag's blocks.
const MaxTagSnapshotPage = 1000

// createReleaseTag inserts a release tag and copies its stream's translated
// blocks into it, in one transaction that reads one snapshot of the stream:
// unless the caller names a cursor, the tag's cursor and the copy describe the
// same state.
//
// Only blocks with at least one translation are copied. A pull writes nothing
// for a block with none, and the source of every copied block is kept so a pull
// at the tag can tell the source each translation was made from.
func (s *PostgresStore) createReleaseTag(ctx context.Context, tag *platstore.StreamTag, metaJSON string) error {
	stream := storeutil.DefaultStream(tag.Stream)
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return fmt.Errorf("begin release tag: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// A tag made with no cursor takes the stream's position in the same
	// snapshot the copy reads. A caller that names a cursor keeps it.
	if tag.Cursor == 0 {
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(seq), 0) FROM change_log WHERE project_id = $1 AND stream = $2`,
			tag.ProjectID, stream).Scan(&tag.Cursor); err != nil {
			return fmt.Errorf("read the stream's cursor: %w", err)
		}
	}
	tag.Snapshot = true
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO stream_tags (id, project_id, stream, name, kind, cursor, metadata, created_by, created_at, snapshot)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, TRUE)`,
		tag.ID, tag.ProjectID, tag.Stream, tag.Name, string(tag.Kind),
		tag.Cursor, metaJSON, tag.CreatedBy, tag.CreatedAt); err != nil {
		return fmt.Errorf("insert stream tag: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO tag_blocks (tag_id, seq, id, project_id, item_name, source_id, name, type, mime_type,
			translatable, content_hash, context_hash, source_revision, source_json, properties, overlays,
			stored_at, updated_at)
		 SELECT $1, ROW_NUMBER() OVER (ORDER BY b.id), b.id, b.project_id, b.item_name, b.source_id, b.name,
			b.type, b.mime_type, b.translatable, b.content_hash, b.context_hash, b.source_revision,
			b.source_json, b.properties, b.overlays, b.stored_at, b.updated_at
		 FROM blocks b
		 WHERE b.project_id = $2 AND b.stream = $3
		   AND EXISTS (SELECT 1 FROM translations t
		               WHERE t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id)`,
		tag.ID, tag.ProjectID, stream); err != nil {
		return fmt.Errorf("copy the stream's blocks into tag %s: %w", tag.Name, err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO tag_translations (tag_id, block_id, locale, target_json)
		 SELECT $1, t.block_id, t.locale, t.target_json
		 FROM translations t
		 WHERE t.project_id = $2 AND t.stream = $3`,
		tag.ID, tag.ProjectID, stream); err != nil {
		return fmt.Errorf("copy the stream's translations into tag %s: %w", tag.Name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit release tag: %w", err)
	}
	return nil
}

// ReadTagSnapshot returns one page of the blocks a release tag copied
// (platstore.TagSnapshotStore). A limit outside 1..MaxTagSnapshotPage reads
// MaxTagSnapshotPage.
func (s *PostgresStore) ReadTagSnapshot(ctx context.Context, projectID, stream, tagName string, after int64, limit int) (*platstore.TagSnapshotPage, error) {
	stream = storeutil.DefaultStream(stream)
	if limit <= 0 || limit > MaxTagSnapshotPage {
		limit = MaxTagSnapshotPage
	}
	tag, err := s.GetStreamTag(ctx, projectID, stream, tagName)
	if err != nil {
		var exists bool
		if qerr := s.db.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM stream_tags WHERE project_id = $1 AND stream = $2 AND name = $3)`,
			projectID, stream, tagName).Scan(&exists); qerr == nil && !exists {
			return nil, fmt.Errorf("%w: %s on stream %s", platstore.ErrTagNotFound, tagName, stream)
		}
		return nil, err
	}
	if !tag.Snapshot {
		return nil, fmt.Errorf("%w: %s is a %s tag", platstore.ErrNoTagSnapshot, tagName, tag.Kind)
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, id, project_id, item_name, source_id, name, type, mime_type, translatable,
			content_hash, context_hash, source_revision, source_json, properties, overlays, stored_at, updated_at
		 FROM tag_blocks WHERE tag_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`,
		tag.ID, after, limit+1)
	if err != nil {
		return nil, fmt.Errorf("read tag %s: %w", tagName, err)
	}
	defer rows.Close()

	page := &platstore.TagSnapshotPage{Tag: tag, Cursor: after}
	byID := map[string]*venue.StoredBlock{}
	ids := []string{}
	for rows.Next() {
		if len(page.Blocks) == limit {
			page.HasMore = true
			break
		}
		var seq int64
		sb, err := scanStoredBlockPg(seqScanner{rows, &seq})
		if err != nil {
			return nil, err
		}
		page.Blocks = append(page.Blocks, sb)
		page.Cursor = seq
		byID[sb.Block.ID] = sb
		ids = append(ids, sb.Block.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read tag %s: %w", tagName, err)
	}
	rows.Close()
	if len(ids) == 0 {
		return page, nil
	}

	trows, err := s.db.QueryContext(ctx,
		`SELECT block_id, locale, target_json FROM tag_translations
		 WHERE tag_id = $1 AND block_id IN (`+placeholderList("pg", 2, len(ids))+`)`,
		append([]any{tag.ID}, anyStrings(ids)...)...)
	if err != nil {
		return nil, fmt.Errorf("read the translations of tag %s: %w", tagName, err)
	}
	defer trows.Close()
	var dec targetDecoder
	for trows.Next() {
		var bid, keyText, targetJSON string
		if err := trows.Scan(&bid, &keyText, &targetJSON); err != nil {
			return nil, fmt.Errorf("scan a translation of tag %s: %w", tagName, err)
		}
		sb := byID[bid]
		var key model.EditionKey
		if err := key.UnmarshalText([]byte(keyText)); err != nil {
			return nil, fmt.Errorf("decode variant key block=%s key=%s: %w", bid, keyText, err)
		}
		if sb == nil || sb.Block.IsSourceEdition(key) {
			continue
		}
		var e model.Edition
		if targetJSON != "" && targetJSON != "null" {
			if e, err = dec.decode([]byte(targetJSON)); err != nil {
				return nil, fmt.Errorf("unmarshal target block=%s variant=%s: %w", bid, keyText, err)
			}
		}
		sb.Block.SetTargetEdition(key, e)
	}
	if err := trows.Err(); err != nil {
		return nil, fmt.Errorf("read the translations of tag %s: %w", tagName, err)
	}
	return page, nil
}

// seqScanner reads a tag_blocks row: its seq, then the columns a blocks row
// has, in the order scanStoredBlockPg reads them.
type seqScanner struct {
	rows *sql.Rows
	seq  *int64
}

func (s seqScanner) Scan(dest ...any) error {
	return s.rows.Scan(append([]any{s.seq}, dest...)...)
}
