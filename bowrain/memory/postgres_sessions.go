package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
	fw "github.com/neokapi/neokapi/memory"
)

// CreateImportSession inserts a new session row.
func (tm *PostgresStore) CreateImportSession(ctx context.Context, session fw.ImportSession) error {
	if session.ID == "" {
		return fw.ErrSessionIDRequired
	}
	if session.FileKey == "" {
		return fw.ErrSessionFileKey
	}
	if session.ImportedAt.IsZero() {
		session.ImportedAt = time.Now()
	}
	propsJSON := []byte("{}")
	if len(session.Properties) > 0 {
		b, err := json.Marshal(session.Properties)
		if err != nil {
			return fmt.Errorf("marshal session properties: %w", err)
		}
		propsJSON = b
	}
	_, err := tm.db.ExecContext(ctx, `INSERT INTO tm_import_sessions
		(workspace_id, id, file_key, file_hash, file_size_bytes, imported_at, imported_by,
		 tool_name, tool_version, seg_type, admin_lang, src_lang, data_type,
		 original_format, original_encoding, entry_count, properties)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17::jsonb)`,
		tm.workspaceID, session.ID, session.FileKey, session.FileHash, session.FileSizeBytes,
		session.ImportedAt, session.ImportedBy,
		session.ToolName, session.ToolVersion, session.SegType,
		session.AdminLang, session.SrcLang, session.DataType,
		session.OriginalFormat, session.OriginalEncoding, session.EntryCount,
		string(propsJSON))
	if err != nil {
		return fmt.Errorf("insert import session: %w", err)
	}
	return nil
}

// GetImportSession fetches a session by ID.
func (tm *PostgresStore) GetImportSession(ctx context.Context, id string) (fw.ImportSession, bool, error) {
	return tm.querySingleSession(ctx,
		"SELECT "+pgSessionColumns+" FROM tm_import_sessions WHERE workspace_id = $1 AND id = $2",
		tm.workspaceID, id)
}

// FindImportSessionByHash returns the most recent session matching the hash.
func (tm *PostgresStore) FindImportSessionByHash(ctx context.Context, hash string) (fw.ImportSession, bool, error) {
	if hash == "" {
		return fw.ImportSession{}, false, nil
	}
	return tm.querySingleSession(ctx,
		"SELECT "+pgSessionColumns+" FROM tm_import_sessions WHERE workspace_id = $1 AND file_hash = $2 ORDER BY imported_at DESC LIMIT 1",
		tm.workspaceID, hash)
}

// ListImportSessions returns all sessions ordered by imported_at DESC.
func (tm *PostgresStore) ListImportSessions(ctx context.Context) ([]fw.ImportSession, error) {
	rows, err := tm.db.QueryContext(ctx,
		"SELECT "+pgSessionColumns+" FROM tm_import_sessions WHERE workspace_id = $1 ORDER BY imported_at DESC",
		tm.workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list import sessions: %w", err)
	}
	return storage.ScanRows(rows, scanPgSession)
}

// UpdateImportSessionCount sets the entry_count on a session.
func (tm *PostgresStore) UpdateImportSessionCount(ctx context.Context, id string, count int) error {
	res, err := tm.db.ExecContext(ctx,
		"UPDATE tm_import_sessions SET entry_count = $1 WHERE workspace_id = $2 AND id = $3",
		count, tm.workspaceID, id)
	if err != nil {
		return fmt.Errorf("update session count: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated sessions: %w", err)
	}
	if n == 0 {
		return fw.ErrImportSessionMiss
	}
	return nil
}

// DeleteImportSession removes a session row and clears origin.session_id.
func (tm *PostgresStore) DeleteImportSession(ctx context.Context, id string) error {
	return tm.db.Transition(ctx, func(tx storage.Runner) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE tm_entry_origins SET session_id = '' WHERE workspace_id = $1 AND session_id = $2",
			tm.workspaceID, id); err != nil {
			return fmt.Errorf("clear origin session_id: %w", err)
		}
		res, err := tx.ExecContext(ctx,
			"DELETE FROM tm_import_sessions WHERE workspace_id = $1 AND id = $2",
			tm.workspaceID, id)
		if err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("count deleted sessions: %w", err)
		}
		if n == 0 {
			return fw.ErrImportSessionMiss
		}
		return nil
	})
}

const pgSessionColumns = `id, file_key, file_hash, file_size_bytes, imported_at,
	imported_by, tool_name, tool_version, seg_type, admin_lang, src_lang,
	data_type, original_format, original_encoding, entry_count, properties::text`

func (tm *PostgresStore) querySingleSession(ctx context.Context, query string, args ...any) (fw.ImportSession, bool, error) {
	session, err := scanPgSession(tm.db.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return fw.ImportSession{}, false, nil
	}
	return session, err == nil, err
}

func scanPgSession(sc storage.Scanner) (fw.ImportSession, error) {
	var s fw.ImportSession
	var propsJSON string
	if err := sc.Scan(&s.ID, &s.FileKey, &s.FileHash, &s.FileSizeBytes,
		&s.ImportedAt, &s.ImportedBy, &s.ToolName, &s.ToolVersion,
		&s.SegType, &s.AdminLang, &s.SrcLang, &s.DataType,
		&s.OriginalFormat, &s.OriginalEncoding, &s.EntryCount, &propsJSON); err != nil {
		return fw.ImportSession{}, fmt.Errorf("scan import session: %w", err)
	}
	if propsJSON != "" && propsJSON != "{}" {
		if err := json.Unmarshal([]byte(propsJSON), &s.Properties); err != nil {
			return fw.ImportSession{}, fmt.Errorf("session %s: unmarshal properties: %w", s.ID, err)
		}
	}
	return s, nil
}
