package jobs

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/venue"
)

// extractorVersion names the extraction the scanned-block record was written
// under. Change it when the prompt or the tool changes what a scan finds, so
// every block is read again under the new extraction.
const extractorVersion = "entity-extract/1"

// ExtractionScanStore is the optional capability of an ExtractionJobStore that
// keeps one extraction per file in flight and remembers which blocks an
// extraction has already read, so a file is scanned once and a block is sent
// to the model again only when its text changes.
type ExtractionScanStore interface {
	// QueuedExtractionOf returns the id of the job queued for the same
	// project, file and locale as job, other than job itself, or "".
	QueuedExtractionOf(ctx context.Context, job *ExtractionJob) (string, error)
	// ScannedBlocks returns which of keys an extraction of the file has
	// already read under settings.
	ScannedBlocks(ctx context.Context, projectID, itemName, settings string, keys []string) (map[string]bool, error)
	// MarkBlocksScanned records scanned as read under settings, and forgets
	// the file's keys that are not in current, so the record holds the
	// file's present blocks and no history.
	MarkBlocksScanned(ctx context.Context, projectID, itemName, settings string, scanned, current []string) error
	// FileWithTexts returns another file of the project in which an extraction
	// under settings has read the text of every one of keys, or "".
	FileWithTexts(ctx context.Context, projectID, itemName, settings string, keys []string) (string, error)
	// RecordSkippedBlocks sets how many blocks the job did not send to the
	// model because they had been read already.
	RecordSkippedBlocks(ctx context.Context, id string, skipped int) error
}

var _ ExtractionScanStore = (*extractionJobStore)(nil)

func (s *extractionJobStore) QueuedExtractionOf(ctx context.Context, job *ExtractionJob) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM extraction_jobs
		 WHERE project_id = $1 AND item_name = $2 AND locale = $3 AND status = 'queued' AND id <> $4`,
		job.ProjectID, job.ItemName, job.Locale, job.ID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find queued extraction of the same file: %w", err)
	}
	return id, nil
}

func (s *extractionJobStore) ScannedBlocks(ctx context.Context, projectID, itemName, settings string, keys []string) (map[string]bool, error) {
	out := make(map[string]bool, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT block_key FROM extraction_scanned_blocks
		 WHERE project_id = $1 AND item_name = $2 AND settings = $3 AND block_key = ANY($4)`,
		projectID, itemName, settings, keys)
	if err != nil {
		return nil, fmt.Errorf("read scanned blocks: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, fmt.Errorf("scan scanned block: %w", err)
		}
		out[key] = true
	}
	return out, rows.Err()
}

func (s *extractionJobStore) MarkBlocksScanned(ctx context.Context, projectID, itemName, settings string, scanned, current []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin marking scanned blocks: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM extraction_scanned_blocks
		 WHERE project_id = $1 AND item_name = $2 AND NOT (settings = $3 AND block_key = ANY($4))`,
		projectID, itemName, settings, current); err != nil {
		return fmt.Errorf("forget scanned blocks the file no longer has: %w", err)
	}
	if len(scanned) > 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO extraction_scanned_blocks (project_id, item_name, settings, block_key)
			 SELECT $1, $2, $3, unnest($4::text[])
			 ON CONFLICT DO NOTHING`,
			projectID, itemName, settings, scanned); err != nil {
			return fmt.Errorf("mark scanned blocks: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit scanned blocks: %w", err)
	}
	return nil
}

func (s *extractionJobStore) RecordSkippedBlocks(ctx context.Context, id string, skipped int) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE extraction_jobs SET skipped_blocks = $1, updated_at = NOW() WHERE id = $2`, skipped, id); err != nil {
		return fmt.Errorf("record skipped blocks: %w", err)
	}
	return nil
}

// extractionSettings names what a block's extraction depends on besides its
// text: the extractor, the locale, the model and whether a NER pass ran. A
// block read under other settings is read again.
func extractionSettings(locale model.LocaleID, modelName string, ner bool) string {
	return strings.Join([]string{extractorVersion, string(locale), cmp.Or(modelName, unsetExtractionModel), strconv.FormatBool(ner)}, "|")
}

// unsetExtractionModel is the model part of the settings for a project that sets
// no extraction model, whichever model the platform runs. It is a fixed part of a
// stored key: with another value, every block of these projects is read again.
const unsetExtractionModel = "gpt-4o-mini"

// scannedBlockKey identifies a block's text for the scanned-block record: the
// block's id and a hash of the text the extractor reads from its source, so a
// change to that text gives a new key.
func scannedBlockKey(sb *venue.StoredBlock) string {
	h := sha256.Sum256([]byte(redaction.VisibleForms(sb.Block.SourceRuns())))
	return sb.Block.ID + ":" + hex.EncodeToString(h[:])
}
