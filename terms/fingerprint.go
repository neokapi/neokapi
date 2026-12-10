package terms

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"

	"github.com/neokapi/neokapi/core/partjoin"
)

// Fingerprint summarizes what the store's terms say about where each term is
// used: every term's concept, text, locale, standing and inflected forms. Two
// stores that give the same fingerprint match the same text with the same
// standing. A context graph stamps it beside the uses_term edges it computed,
// so a reader can tell when a terms change has left those edges behind.
//
// A concept with no terms contributes nothing, because it matches nothing. A
// change to a definition or a relation leaves the fingerprint as it was.
func (tb *SQLiteStore) Fingerprint(ctx context.Context) (string, error) {
	rows, err := tb.db.QueryContext(ctx, `
		SELECT concept_id, text, text_normalized, locale, status,
		       COALESCE(valid_from, ''), COALESCE(valid_to, ''), forms
		FROM tb_terms
		ORDER BY concept_id, locale, text, status, id`)
	if err != nil {
		return "", fmt.Errorf("terms: fingerprint: %w", err)
	}
	defer rows.Close()
	h := sha256.New()
	var col [8]sql.NullString
	for rows.Next() {
		if err := rows.Scan(&col[0], &col[1], &col[2], &col[3], &col[4], &col[5], &col[6], &col[7]); err != nil {
			return "", fmt.Errorf("terms: fingerprint: %w", err)
		}
		// One record per row, its fields escaped, so moving a character
		// from one field to the next changes the sum.
		partjoin.WriteNUL(h, col[0].String, col[1].String, col[2].String, col[3].String,
			col[4].String, col[5].String, col[6].String, col[7].String)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("terms: fingerprint: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
