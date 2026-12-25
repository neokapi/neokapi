package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// Block access states control editing permissions. Review progress is separate
// and stored per target locale: draft, translated, established.
const (
	// BlockAccessOpen: normal permissions apply.
	BlockAccessOpen = "open"
	// BlockAccessRestricted: editing requires review permission for the
	// locale, unless the actor owns the block.
	BlockAccessRestricted = "restricted"
	// BlockAccessPublished: re-opening is privileged (manage-project).
	BlockAccessPublished = "published"
)

// ValidBlockAccess is the set of acceptable access values.
var ValidBlockAccess = map[string]bool{
	BlockAccessOpen:       true,
	BlockAccessRestricted: true,
	BlockAccessPublished:  true,
}

// AccessPermits is the rule of a block's access state (ABAC) for actor, who
// changes its content in locale and has what holds answers:
//
//   - open: nothing beyond the permission for the change itself
//   - restricted: PermReview for the locale, unless the actor owns the block
//   - published: PermManageProject
//
// The change policy, the actions beside it, the document page and a push that
// brings translations read it here.
func AccessPermits(a platstore.BlockAccess, actor, locale string, holds func(p platauth.Permission, locale string) bool) bool {
	switch a.State {
	case BlockAccessPublished:
		return holds(platauth.PermManageProject, "")
	case BlockAccessRestricted:
		return (a.OwnerID != "" && a.OwnerID == actor) || holds(platauth.PermReview, locale)
	}
	return true
}

// sourceEditable is whether a member who may edit the project's source may edit
// the source of block b, given sourceEditorArgs as $3, $4 and $5. It is the rule
// of an edit (server.streamPolicy.access) for a statement that lists blocks, or
// that holds one.
const sourceEditable = `CASE b.access
	 WHEN 'published' THEN $3::boolean
	 WHEN 'restricted' THEN $4::boolean OR (b.owner_id <> '' AND b.owner_id = $5)
	 ELSE TRUE END`

func sourceEditorArgs(by platstore.SourceEditor) []any {
	return []any{by.Manages, by.Reviews, by.UserID}
}

// NormalizeBlockAccess maps the retired vocabulary onto the current one, so a
// caller still speaking the old ladder is corrected rather than rejected.
// Unknown values pass through for the validity check to refuse.
func NormalizeBlockAccess(v string) string {
	switch v {
	case "draft":
		return BlockAccessOpen
	case "in_review":
		return BlockAccessRestricted
	default:
		return v
	}
}

// GetBlockAccess returns a block's access state and owner. A missing block
// reports open/empty (so callers treat unknown content as freely editable).
func (s *PostgresStore) GetBlockAccess(ctx context.Context, projectID, stream, blockID string) (access, ownerID string, err error) {
	return blockAccess(ctx, s.db, projectID, stream, blockID)
}

func blockAccess(ctx context.Context, db Runner, projectID, stream, blockID string) (access, ownerID string, err error) {
	err = db.QueryRowContext(ctx,
		`SELECT access, owner_id FROM blocks WHERE project_id = $1 AND stream = $2 AND id = $3`,
		projectID, storeutil.DefaultStream(stream), blockID).
		Scan(&access, &ownerID)
	if err == sql.ErrNoRows {
		return BlockAccessOpen, "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("get block access: %w", err)
	}
	if access == "" {
		access = BlockAccessOpen
	}
	return access, ownerID, nil
}

// LimitedBlocks implements platstore.BlockAccessStore.
func (s *PostgresStore) LimitedBlocks(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]platstore.BlockAccess, error) {
	return limitedBlocksOn(ctx, s.db, projectID, stream, blockIDs)
}

func limitedBlocksOn(ctx context.Context, db Runner, projectID, stream string, blockIDs []string) (map[string]platstore.BlockAccess, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT id, access, owner_id FROM blocks
		 WHERE project_id = $1 AND stream = $2 AND id = ANY($3) AND access NOT IN ('', '`+BlockAccessOpen+`')`,
		projectID, storeutil.DefaultStream(stream), blockIDs)
	if err != nil {
		return nil, fmt.Errorf("read the access state of blocks: %w", err)
	}
	defer rows.Close()
	out := map[string]platstore.BlockAccess{}
	for rows.Next() {
		var id string
		var a platstore.BlockAccess
		if err := rows.Scan(&id, &a.State, &a.OwnerID); err != nil {
			return nil, fmt.Errorf("read the access state of a block: %w", err)
		}
		out[id] = a
	}
	return out, rows.Err()
}

// SetBlockAccess updates a block's access state and (when non-empty) its
// owner. Returns an error if the block does not exist.
func (s *PostgresStore) SetBlockAccess(ctx context.Context, projectID, stream, blockID, access, ownerID string) error {
	stream = storeutil.DefaultStream(stream)
	// Shared with other block writes, so a push or a merge applying to the
	// stream commits first or waits for this write to.
	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`UPDATE blocks SET access = $1, owner_id = CASE WHEN $2 <> '' THEN $2 ELSE owner_id END, updated_at = $3
		 WHERE project_id = $4 AND stream = $5 AND id = $6`,
		access, ownerID, time.Now().UTC(), projectID, stream, blockID)
	if err != nil {
		return fmt.Errorf("set block access: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("block %s not found: %w", blockID, sql.ErrNoRows)
	}
	return tx.Commit()
}
