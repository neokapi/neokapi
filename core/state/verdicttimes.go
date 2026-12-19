package state

import (
	"context"
	"fmt"
)

// VenueUnit names one record as a venue names it: the item, the unit key the
// venue files the block by, and the variant as text.
type VenueUnit struct {
	Item, Unit, Variant string
}

// VerdictTimes returns the time each record's verdict was recorded at venue,
// as the venue last reported it (venue.UnitDecision.VerdictAt).
func (w *WorkStore) VerdictTimes(ctx context.Context, venue string) (map[VenueUnit]string, error) {
	rows, err := w.db.QueryContext(ctx,
		`SELECT item, unit, variant, verdict_at FROM venue_verdict_time WHERE venue = ?`, venue)
	if err != nil {
		return nil, fmt.Errorf("state: read verdict times: %w", err)
	}
	defer rows.Close()
	out := map[VenueUnit]string{}
	for rows.Next() {
		var u VenueUnit
		var at string
		if err := rows.Scan(&u.Item, &u.Unit, &u.Variant, &at); err != nil {
			return nil, fmt.Errorf("state: read verdict times: %w", err)
		}
		out[u] = at
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("state: read verdict times: %w", err)
	}
	return out, nil
}

// RecordVerdictTimes keeps the verdict time venue reported for each record. An
// empty time drops what was kept: the venue holds no time for that record.
func (w *WorkStore) RecordVerdictTimes(ctx context.Context, venue string, times map[VenueUnit]string) error {
	if len(times) == 0 {
		return nil
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: record verdict times: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for u, at := range times {
		if at == "" {
			_, err = tx.ExecContext(ctx,
				`DELETE FROM venue_verdict_time WHERE venue = ? AND item = ? AND unit = ? AND variant = ?`,
				venue, u.Item, u.Unit, u.Variant)
		} else {
			_, err = tx.ExecContext(ctx, `
INSERT INTO venue_verdict_time (venue, item, unit, variant, verdict_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT(venue, item, unit, variant) DO UPDATE SET verdict_at = excluded.verdict_at`,
				venue, u.Item, u.Unit, u.Variant, at)
		}
		if err != nil {
			return fmt.Errorf("state: record the verdict time of %s/%s: %w", u.Unit, u.Variant, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: record verdict times: %w", err)
	}
	return nil
}
