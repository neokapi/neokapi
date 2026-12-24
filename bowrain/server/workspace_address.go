package server

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/service"
)

// rowsUnderAddress finds the addresses (slugs) that stored rows name.
const rowsUnderAddress = `SELECT slug FROM unnest($1::text[]) AS slug
	WHERE EXISTS (SELECT 1 FROM activities WHERE workspace_id = slug)
	   OR EXISTS (SELECT 1 FROM ai_quotas WHERE workspace_slug = slug)
	   OR EXISTS (SELECT 1 FROM ai_usage WHERE workspace_slug = slug)
	   OR EXISTS (SELECT 1 FROM context_scan_jobs WHERE workspace_slug = slug)
	   OR EXISTS (SELECT 1 FROM memory_entry_decisions WHERE workspace_id = slug)
	   OR EXISTS (SELECT 1 FROM tb_concepts WHERE workspace_id = slug)
	   OR EXISTS (SELECT 1 FROM tb_imports WHERE workspace_id = slug)
	   OR EXISTS (SELECT 1 FROM tm_entries WHERE workspace_id = slug)
	   OR EXISTS (SELECT 1 FROM tm_import_sessions WHERE workspace_id = slug)
	   OR EXISTS (SELECT 1 FROM translation_jobs WHERE workspace_slug = slug)`

// newAuthService returns the service that makes workspaces. With a database, it
// gives a new workspace an address that no stored row names.
func (s *Server) newAuthService(store auth.AuthStore, jwtSecret string) *service.AuthService {
	svc := service.NewAuthService(store, jwtSecret)
	if s.wsStores.pgDB != nil {
		db := s.wsStores.pgDB.DB
		svc.SetAddressesWithRows(func(ctx context.Context, slugs []string) (map[string]bool, error) {
			return addressesWithRows(ctx, db, slugs)
		})
	}
	return svc
}

// addressesWithRows returns the addresses in slugs that stored rows name.
func addressesWithRows(ctx context.Context, db *sql.DB, slugs []string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, rowsUnderAddress, slugs)
	if err != nil {
		return nil, fmt.Errorf("look for the addresses in use: %w", err)
	}
	defer rows.Close()
	used := map[string]bool{}
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, fmt.Errorf("look for the addresses in use: %w", err)
		}
		used[slug] = true
	}
	return used, rows.Err()
}
