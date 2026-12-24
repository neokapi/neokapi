package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// settledDeckLimit bounds the decks a store remembers as settled. Past it the
// store forgets them all, and each deck scans once more.
const settledDeckLimit = 1024

// settledDecks remembers the decks whose last scan for translations to
// classify found none (UnclassifiedReview), so the next request asks the
// indexes whether anything changed before it scans the deck again.
type settledDecks struct {
	mu sync.Mutex
	m  map[string]settledDeck
	// scans counts the scans of a deck, for tests.
	scans atomic.Int64
}

// settledDeck is what a scan that found nothing to classify read from: its
// snapshot (pg_current_snapshot) and the oldest transaction the snapshot
// still saw running, the number of rows of each table whose removal can leave
// a translation unclassified, and when the first facts of a waiting
// translation expire (none: never).
type settledDeck struct {
	snapshot                            string
	position                            int64
	items, preReviews, decisions, facts int64
	expires                             sql.NullTime
}

func (d *settledDecks) get(key string) (settledDeck, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	m, ok := d.m[key]
	return m, ok
}

func (d *settledDecks) put(key string, m settledDeck) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.m == nil || len(d.m) >= settledDeckLimit {
		d.m = map[string]settledDeck{}
	}
	d.m[key] = m
}

func (d *settledDecks) drop(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.m, key)
}

// settledDeckKey names a deck query as UnclassifiedReview reads it. A query
// that narrows to the translations a person directed reads block history,
// which records no position; it is never remembered.
func settledDeckKey(q platstore.ReviewDeckQuery) (string, bool) {
	if q.CoAuthored != "" {
		return "", false
	}
	q.Stream = storeutil.DefaultStream(q.Stream)
	b, err := json.Marshal(q)
	if err != nil {
		return "", false
	}
	return string(b), true
}

// settledDeckCounts reads the position and the row counts a settled deck
// records, in the transaction of the scan it stands for.
const settledDeckCounts = `SELECT pg_current_snapshot()::text, pg_snapshot_xmin(pg_current_snapshot())::text::bigint,
	(SELECT count(*) FROM items WHERE project_id = $1 AND stream = $2),
	(SELECT count(*) FROM pre_reviews WHERE project_id = $1 AND stream = $2),
	(SELECT count(*) FROM unit_decisions WHERE project_id = $1 AND stream = $2),
	(SELECT count(*) FROM review_deck_facts WHERE project_id = $1 AND stream = $2)`

// settledDeckExpiry is when the first facts of a waiting translation of the
// languages expire: the time reviewDeckFresh stops holding for them.
var settledDeckExpiry = `SELECT MIN(f.computed_at + INTERVAL '1 day' + ` + reviewDeckFactsSpread + `)
	FROM review_deck_facts f JOIN translations t
	ON t.project_id = f.project_id AND t.stream = f.stream AND t.block_id = f.block_id AND t.locale = f.locale
	WHERE f.project_id = $1 AND f.stream = $2 AND f.locale = ANY($3) AND t.text <> ''` + reviewDeckPending + `
	AND (f.block_id, f.locale) NOT IN (` + pgRejectedRefs + `)`

// stillSettled reports whether a deck that a scan found settled still is:
// its first facts have not expired, no row the deck's freshness reads was
// written by a transaction the scan's snapshot did not see, and no table
// whose removals matter has lost a row.
//
// A translation is classified while its facts hold (reviewDeckFresh). Its
// facts stop holding when they expire, or when its translation, its block,
// its item, its pre-review, its decision or its facts are written or
// removed. A write the scan did not see was made by a transaction its
// snapshot does not count as committed, which pg_visible_in_snapshot names,
// and every such transaction is at or after the snapshot's oldest running
// one, which the written_xid indexes find. A removed
// translation or block leaves nothing to classify, and any other removal
// lowers a count. With none of these, every translation the scan found
// classified still is.
func (s *PostgresStore) stillSettled(ctx context.Context, q platstore.ReviewDeckQuery, m settledDeck) (bool, error) {
	var still bool
	err := s.db.DB.QueryRowContext(ctx, `SELECT ($3::timestamptz IS NULL OR NOW() < $3::timestamptz)
		AND NOT EXISTS (SELECT 1 FROM translations WHERE project_id = $1 AND stream = $2 AND written_xid >= $4::text::xid8 AND NOT pg_visible_in_snapshot(written_xid, $10::pg_snapshot) AND locale = $9)
		AND NOT EXISTS (SELECT 1 FROM blocks WHERE project_id = $1 AND stream = $2 AND written_xid >= $4::text::xid8 AND NOT pg_visible_in_snapshot(written_xid, $10::pg_snapshot))
		AND NOT EXISTS (SELECT 1 FROM items WHERE project_id = $1 AND stream = $2 AND written_xid >= $4::text::xid8 AND NOT pg_visible_in_snapshot(written_xid, $10::pg_snapshot))
		AND NOT EXISTS (SELECT 1 FROM pre_reviews WHERE project_id = $1 AND stream = $2 AND written_xid >= $4::text::xid8 AND NOT pg_visible_in_snapshot(written_xid, $10::pg_snapshot))
		AND NOT EXISTS (SELECT 1 FROM unit_decisions WHERE project_id = $1 AND stream = $2 AND written_xid >= $4::text::xid8 AND NOT pg_visible_in_snapshot(written_xid, $10::pg_snapshot))
		AND NOT EXISTS (SELECT 1 FROM review_deck_facts WHERE project_id = $1 AND stream = $2 AND written_xid >= $4::text::xid8 AND NOT pg_visible_in_snapshot(written_xid, $10::pg_snapshot))
		AND (SELECT count(*) FROM items WHERE project_id = $1 AND stream = $2) = $5
		AND (SELECT count(*) FROM pre_reviews WHERE project_id = $1 AND stream = $2) = $6
		AND (SELECT count(*) FROM unit_decisions WHERE project_id = $1 AND stream = $2) = $7
		AND (SELECT count(*) FROM review_deck_facts WHERE project_id = $1 AND stream = $2) = $8`,
		q.ProjectID, storeutil.DefaultStream(q.Stream), m.expires, strconv.FormatInt(m.position, 10),
		m.items, m.preReviews, m.decisions, m.facts, q.Locale, m.snapshot).Scan(&still)
	if err != nil {
		return false, fmt.Errorf("check the settled review deck: %w", err)
	}
	return still, nil
}

// unclassifiedOrSettled scans the deck for translations to classify in one
// read-only snapshot, and when it finds none, records the deck as settled
// as of that snapshot.
func (s *PostgresStore) unclassifiedOrSettled(ctx context.Context, q platstore.ReviewDeckQuery, limit int, key string, remember bool) ([]platstore.ReviewDeckEntry, error) {
	tx, err := s.db.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, fmt.Errorf("list unclassified review: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stream := storeutil.DefaultStream(q.Stream)
	var m settledDeck
	if remember {
		if err := tx.QueryRowContext(ctx, settledDeckCounts, q.ProjectID, stream).
			Scan(&m.snapshot, &m.position, &m.items, &m.preReviews, &m.decisions, &m.facts); err != nil {
			return nil, fmt.Errorf("list unclassified review: read the position: %w", err)
		}
	}
	s.settledDecks.scans.Add(1)
	out, err := unclassifiedReview(ctx, tx, q, limit)
	if err != nil {
		return nil, err
	}
	if remember {
		if len(out) > 0 {
			s.settledDecks.drop(key)
		} else {
			if err := tx.QueryRowContext(ctx, settledDeckExpiry, q.ProjectID, stream, []string{q.Locale}).Scan(&m.expires); err != nil {
				return nil, fmt.Errorf("list unclassified review: read the first expiry: %w", err)
			}
			if m.position > 0 {
				s.settledDecks.put(key, m)
			}
		}
	}
	return out, tx.Commit()
}
