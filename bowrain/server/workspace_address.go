package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/storage"
)

// rowsUnderAddress reports whether stored rows name an address (slug): the rows
// that a workspace since deleted has left. Each table names a workspace by its
// key (storekey).
const rowsUnderAddress = `SELECT EXISTS (SELECT 1 FROM activities WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM ai_quotas WHERE workspace_slug = $1)
	   OR EXISTS (SELECT 1 FROM ai_usage WHERE workspace_slug = $1)
	   OR EXISTS (SELECT 1 FROM digest_settings WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM digest_state WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM memory_entry_decisions WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM notification_preferences WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM tb_concepts WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM tb_imports WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM tm_entries WHERE workspace_id = $1)
	   OR EXISTS (SELECT 1 FROM tm_import_sessions WHERE workspace_id = $1)`

// hasRowsUnderAddress runs rowsUnderAddress for one address.
func hasRowsUnderAddress(ctx context.Context, tx storage.Runner, slug string) (bool, error) {
	var found bool
	if err := tx.QueryRowContext(ctx, rowsUnderAddress, slug).Scan(&found); err != nil {
		return false, fmt.Errorf("look for rows under the address: %w", err)
	}
	return found, nil
}

// addressRefused answers a request for an address a workspace cannot have: 409
// when another workspace has it, and 400 when nobody can.
func addressRefused(c *echo.Context, err error) error {
	if errors.Is(err, auth.ErrAddressTaken) {
		return refusedOr(c, http.StatusConflict, err)
	}
	return refusedOr(c, http.StatusBadRequest, err)
}
