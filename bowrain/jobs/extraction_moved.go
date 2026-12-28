package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"github.com/neokapi/neokapi/bowrain/changes"
	bstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// A push that moves a file moves its scanned-block record with it. A connector
// has no list of moves: it stores the file at its new path as a new file, with
// blocks of its own, beside the one at the old path. The texts are the same, so
// what an extraction found in them is copied and no model is called.

// textHash is the part of a scanned-block key that depends on the text alone.
func textHash(key string) string { return key[max(0, len(key)-64):] }

func (s *extractionJobStore) FileWithTexts(ctx context.Context, projectID, itemName, settings string, keys []string) (string, error) {
	hashes := make([]string, len(keys))
	for i, key := range keys {
		hashes[i] = textHash(key)
	}
	slices.Sort(hashes)
	hashes = slices.Compact(hashes)
	var other string
	err := s.db.QueryRowContext(ctx,
		`SELECT item_name FROM extraction_scanned_blocks
		 WHERE project_id = $1 AND settings = $2 AND right(block_key, 64) = ANY($3) AND item_name <> $4
		 GROUP BY item_name HAVING COUNT(DISTINCT right(block_key, 64)) = $5
		 ORDER BY item_name LIMIT 1`,
		projectID, settings, hashes, itemName, len(hashes)).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find the file a text was read in: %w", err)
	}
	return other, nil
}

// copyMoved gives the blocks of a file that no extraction has read the names
// and the term candidates found in the same texts of one other file, and
// reports whether it did so for all of them. keys are the blocks' scanned-block
// keys. The blocks are changed in place, for the caller to store.
func copyMoved(ctx context.Context, cs bstore.ContentStore, scans ExtractionScanStore, job *ExtractionJob, settings string, blocks []*venue.StoredBlock, keys []string) (bool, error) {
	other, err := scans.FileWithTexts(ctx, job.ProjectID, job.ItemName, settings, keys)
	if err != nil || other == "" {
		return false, err
	}
	read, err := cs.GetBlocks(ctx, bstore.BlockQuery{ProjectID: job.ProjectID, Stream: "main", ItemName: other})
	if err != nil {
		return false, fmt.Errorf("get the blocks of %q: %w", other, err)
	}
	byText := make(map[string]*model.Block, len(read))
	for _, sb := range read {
		byText[textHash(scannedBlockKey(sb))] = sb.Block
	}
	from := make([]*model.Block, len(blocks))
	for i, sb := range blocks {
		// The spans are positions in the runs, so equal text is not enough.
		b := byText[textHash(keys[i])]
		if b == nil || !reflect.DeepEqual(b.SourceRuns(), sb.Block.SourceRuns()) {
			return false, nil
		}
		from[i] = b
	}
	for i, sb := range blocks {
		for _, kind := range []model.OverlayType{model.OverlayEntity, model.OverlayTermCandidate} {
			found := from[i].OverlayOf(kind)
			if found == nil || sb.Block.OverlayOf(kind) != nil {
				continue
			}
			for _, span := range found.Spans {
				sb.Block.AddOverlaySpan(kind, span)
			}
		}
	}
	return true, nil
}

// storeMoved stores what copyMoved gave the blocks and records them as read, so
// the next extraction of the file reads only what changes in it.
func storeMoved(ctx context.Context, deps *ExtractionWorkerDeps, producer *changes.Producer, scans ExtractionScanStore, job *ExtractionJob, epoch int64, settings string, blocks []*venue.StoredBlock, keys []string) error {
	owner, err := deps.ExtractionJobStore.RenewLease(ctx, job.ID, epoch)
	if err != nil {
		return fmt.Errorf("renew lease: %w", err)
	}
	if !owner {
		return errLeaseLost
	}
	annotated := make([]*model.Block, len(blocks))
	for i, sb := range blocks {
		annotated[i] = sb.Block
	}
	if _, err := producer.Commit(ctx, "extract", annotated); err != nil {
		return fmt.Errorf("store the names of a moved file: %w", err)
	}
	return scans.MarkBlocksScanned(ctx, job.ProjectID, job.ItemName, settings, keys, keys)
}
