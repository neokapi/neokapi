package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/storage"
)

// CreateImportSession inserts a new import session row.
func (tm *SQLiteStore) CreateImportSession(ctx context.Context, session ImportSession) error {
	if session.ID == "" {
		return ErrSessionIDRequired
	}
	if session.FileKey == "" {
		return ErrSessionFileKey
	}
	if session.ImportedAt.IsZero() {
		session.ImportedAt = time.Now()
	}
	propsJSON := ""
	if len(session.Properties) > 0 {
		b, err := json.Marshal(session.Properties)
		if err != nil {
			return fmt.Errorf("marshal session properties: %w", err)
		}
		propsJSON = string(b)
	}
	_, err := tm.db.ExecContext(ctx, `INSERT INTO tm_import_sessions
		(id, file_key, file_hash, file_size_bytes, imported_at, imported_by,
		 tool_name, tool_version, seg_type, admin_lang, src_lang, data_type,
		 original_format, original_encoding, entry_count, properties_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		session.ID, session.FileKey, session.FileHash, session.FileSizeBytes,
		session.ImportedAt.Format(time.RFC3339), session.ImportedBy,
		session.ToolName, session.ToolVersion, session.SegType,
		session.AdminLang, session.SrcLang, session.DataType,
		session.OriginalFormat, session.OriginalEncoding, session.EntryCount,
		propsJSON)
	if err != nil {
		return fmt.Errorf("insert import session: %w", err)
	}
	return nil
}

// GetImportSession fetches a session by ID.
func (tm *SQLiteStore) GetImportSession(ctx context.Context, id string) (ImportSession, bool, error) {
	return tm.querySingleSession(ctx, "SELECT "+sessionColumns+" FROM tm_import_sessions WHERE id = ?", id)
}

// FindImportSessionByHash returns the most recent session matching the hash.
func (tm *SQLiteStore) FindImportSessionByHash(ctx context.Context, hash string) (ImportSession, bool, error) {
	if hash == "" {
		return ImportSession{}, false, nil
	}
	return tm.querySingleSession(ctx,
		"SELECT "+sessionColumns+" FROM tm_import_sessions WHERE file_hash = ? ORDER BY imported_at DESC LIMIT 1",
		hash)
}

// ListImportSessions returns all sessions ordered by imported_at DESC.
func (tm *SQLiteStore) ListImportSessions(ctx context.Context) ([]ImportSession, error) {
	rows, err := tm.db.QueryContext(ctx, "SELECT "+sessionColumns+" FROM tm_import_sessions ORDER BY imported_at DESC")
	if err != nil {
		return nil, fmt.Errorf("list import sessions: %w", err)
	}
	defer rows.Close()
	var out []ImportSession
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// UpdateImportSessionCount sets the entry_count on a session.
func (tm *SQLiteStore) UpdateImportSessionCount(ctx context.Context, id string, count int) error {
	res, err := tm.db.ExecContext(ctx, `UPDATE tm_import_sessions SET entry_count = ? WHERE id = ?`, count, id)
	if err != nil {
		return fmt.Errorf("update session count: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated sessions: %w", err)
	}
	if n == 0 {
		return ErrImportSessionMiss
	}
	return nil
}

// DeleteImportSession removes a session and clears its ID from each origin.
func (tm *SQLiteStore) DeleteImportSession(ctx context.Context, id string) error {
	tx, err := tm.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin session deletion: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE tm_entry_origins SET session_id = '' WHERE session_id = ?`, id); err != nil {
		return fmt.Errorf("clear origin session_id: %w", storage.CancelledBy(ctx, err))
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM tm_import_sessions WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete session: %w", storage.CancelledBy(ctx, err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count deleted sessions: %w", err)
	}
	if n == 0 {
		return ErrImportSessionMiss
	}
	return tx.Commit()
}

const sessionColumns = `id, file_key, file_hash, file_size_bytes, imported_at,
	imported_by, tool_name, tool_version, seg_type, admin_lang, src_lang,
	data_type, original_format, original_encoding, entry_count, properties_json`

type sessionScanner interface {
	Scan(dest ...any) error
}

func scanSession(sc sessionScanner) (ImportSession, error) {
	var s ImportSession
	var importedAtStr, propsJSON string
	if err := sc.Scan(&s.ID, &s.FileKey, &s.FileHash, &s.FileSizeBytes,
		&importedAtStr, &s.ImportedBy, &s.ToolName, &s.ToolVersion,
		&s.SegType, &s.AdminLang, &s.SrcLang, &s.DataType,
		&s.OriginalFormat, &s.OriginalEncoding, &s.EntryCount, &propsJSON); err != nil {
		return ImportSession{}, fmt.Errorf("scan import session: %w", err)
	}
	var err error
	if s.ImportedAt, err = parseStoredTime(importedAtStr); err != nil {
		return ImportSession{}, fmt.Errorf("session %s: parse imported_at: %w", s.ID, err)
	}
	if propsJSON != "" {
		if err := json.Unmarshal([]byte(propsJSON), &s.Properties); err != nil {
			return ImportSession{}, fmt.Errorf("session %s: unmarshal properties: %w", s.ID, err)
		}
	}
	return s, nil
}

func (tm *SQLiteStore) querySingleSession(ctx context.Context, q string, args ...any) (ImportSession, bool, error) {
	row := tm.db.QueryRowContext(ctx, q, args...)
	session, err := scanSession(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ImportSession{}, false, nil
	}
	return session, err == nil, err
}
