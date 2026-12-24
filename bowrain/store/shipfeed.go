package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// ShipFeed implements platstore.ShipVerdictStore.
func (s *PostgresStore) ShipFeed(ctx context.Context, projectID, stream string) (map[string]platstore.ShipFeedEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT locale, state, terms_not_governed, waiting_since FROM ship_feed WHERE project_id=$1 AND stream=$2`,
		projectID, storeutil.DefaultStream(stream))
	if err != nil {
		return nil, fmt.Errorf("read the ship feed: %w", err)
	}
	defer rows.Close()
	out := map[string]platstore.ShipFeedEntry{}
	for rows.Next() {
		var locale string
		var e platstore.ShipFeedEntry
		var since sql.NullTime
		if err := rows.Scan(&locale, &e.State, &e.TermsNotGoverned, &since); err != nil {
			return nil, fmt.Errorf("scan the ship feed: %w", err)
		}
		e.WaitingSince = since.Time
		out[locale] = e
	}
	return out, rows.Err()
}

// PutShipFeed implements platstore.ShipVerdictStore.
func (s *PostgresStore) PutShipFeed(ctx context.Context, projectID, stream string, entries map[string]platstore.ShipFeedEntry) error {
	if len(entries) == 0 {
		return nil
	}
	var locales, states []string
	var ungoverned []bool
	var since []*time.Time
	// In one order, so that two writers never wait for each other.
	for _, locale := range slices.Sorted(maps.Keys(entries)) {
		e := entries[locale]
		locales, states, ungoverned = append(locales, locale), append(states, e.State), append(ungoverned, e.TermsNotGoverned)
		if e.WaitingSince.IsZero() {
			since = append(since, nil)
		} else {
			since = append(since, &e.WaitingSince)
		}
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ship_feed (project_id, stream, locale, state, terms_not_governed, waiting_since)
		SELECT $1, $2, e.locale, e.state, e.ungoverned, e.since
		FROM unnest($3::text[], $4::text[], $5::bool[], $6::timestamptz[]) AS e(locale, state, ungoverned, since)
		ON CONFLICT (project_id, stream, locale) DO UPDATE
		SET state = EXCLUDED.state, terms_not_governed = EXCLUDED.terms_not_governed,
			waiting_since = EXCLUDED.waiting_since`,
		projectID, storeutil.DefaultStream(stream), locales, states, ungoverned, since)
	if err != nil {
		return fmt.Errorf("record the ship feed: %w", err)
	}
	return nil
}
