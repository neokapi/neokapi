package store

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// pendingReviewSelect selects the translations of one project's stream that
// wait for a review decision, over a column list and a scope
// (pendingReviewScope). Constant skeleton and $N placeholders only; every
// value binds through args (this package's G201 contract).
//
// The test is the review-completion gate's (server/review_loop.go,
// targetPendingReview): anything below established is pending, an empty status
// included, except a rejected translation, which waits for a new draft
// (pgRejected). Known edge: a code-only target (RunsHaveContent true, text
// empty) is pending for the gate but skipped here, where the text has to be
// non-empty.
//
// The items join carries each block's collection. It is a LEFT join, so a
// block whose item has no row for the stream stays in the queue as
// ungrouped. The filter tests the same COALESCE the projection returns.
var pendingReviewSelect = `SELECT %s FROM blocks b JOIN translations t
	ON t.project_id = b.project_id AND t.block_id = b.id AND t.stream = $2
	LEFT JOIN items i
	ON i.project_id = b.project_id AND i.stream = $2 AND i.name = b.item_name
	WHERE b.project_id = $1 AND b.stream = $2 AND b.translatable AND ` + pgWaits + `%s`

// pgWaits says translation t of block b waits for a review decision, in a
// query over the project ($1) and the stream ($2).
var pgWaits = `t.text <> '' AND ` + pgUndecided

// pgUndecided says nobody has decided translation t of block b.
var pgUndecided = `COALESCE(t.target_json->>'status', '') <> 'established' AND NOT ` + pgRejected

// pendingReviewOrder reads the waiting translations in document order.
const pendingReviewOrder = BlockListOrder + `, t.locale`

// pendingReviewScope is the scope of pendingReviewSelect a query names, with
// the arguments it binds: the project as $1 and the stream as $2, then one per
// filter.
func pendingReviewScope(q platstore.PendingReviewQuery) (scope string, args []any) {
	args = []any{q.ProjectID, storeutil.DefaultStream(q.Stream)}
	bind := func(clause string, value any) {
		args = append(args, value)
		scope += fmt.Sprintf(clause, len(args))
	}
	if len(q.Locales) > 0 {
		bind(` AND t.locale = ANY($%d)`, q.Locales)
	}
	if q.ItemName != "" {
		bind(` AND b.item_name = $%d`, q.ItemName)
	}
	if q.BlockID != "" {
		bind(` AND b.id = $%d`, q.BlockID)
	}
	if q.CollectionID != nil {
		bind(` AND COALESCE(i.collection_id, '') = $%d`, *q.CollectionID)
	}
	if len(q.ExcludeCollections) > 0 {
		bind(` AND COALESCE(i.collection_id, '') <> ALL($%d)`, q.ExcludeCollections)
	}
	if len(q.ContentKeys) > 0 {
		bind(` AND b.content_hash = ANY($%d)`, q.ContentKeys)
	}
	scope, args = coAuthoredScope(scope, args, q.CoAuthored, q.DirectedBy)
	return selfReviewedScope(scope, args, q.SelfReviewedBy)
}

// CountPendingReviewByLocale counts what ListPendingReview lists, by locale.
// See platstore.PendingReviewPager.
func (s *PostgresStore) CountPendingReviewByLocale(ctx context.Context, q platstore.PendingReviewQuery) (map[string]int, error) {
	defer observe.StartSpan(ctx, "db.query", "store.CountPendingReviewByLocale")()

	scope, args := pendingReviewScope(q)
	rows, err := s.db.DB.QueryContext(ctx,
		fmt.Sprintf(pendingReviewSelect, "t.locale, count(*)", scope)+` GROUP BY t.locale`, args...)
	if err != nil {
		return nil, fmt.Errorf("count pending review by locale: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var locale string
		var n int
		if err := rows.Scan(&locale, &n); err != nil {
			return nil, fmt.Errorf("scan pending review count: %w", err)
		}
		out[locale] = n
	}
	return out, rows.Err()
}

// PendingReviewAfter reads what ListPendingReview lists, from after a key. See
// platstore.PendingReviewPager.
func (s *PostgresStore) PendingReviewAfter(ctx context.Context, q platstore.PendingReviewQuery, after *platstore.PendingReviewKey, limit int) ([]platstore.PendingReviewKey, error) {
	defer observe.StartSpan(ctx, "db.query", "store.PendingReviewAfter")()

	scope, args := pendingReviewScope(q)
	if after != nil {
		n := len(args)
		// The first test is the second without the locale. It is on the blocks
		// alone, so their index starts the read at the key.
		scope += fmt.Sprintf(` AND (`+BlockListOrder+`) >= ($%[1]d, $%[2]d, $%[3]d)
			AND (`+pendingReviewOrder+`) > ($%[1]d, $%[2]d, $%[3]d, $%[4]d)`, n+1, n+2, n+3, n+4)
		args = append(args, after.ItemName, after.Position, after.BlockID, after.Locale)
	}
	args = append(args, limit)
	rows, err := s.db.DB.QueryContext(ctx,
		fmt.Sprintf(pendingReviewSelect, pendingReviewOrder, scope)+
			` ORDER BY `+pendingReviewOrder+fmt.Sprintf(` LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, fmt.Errorf("page pending review: %w", err)
	}
	defer rows.Close()
	var out []platstore.PendingReviewKey
	for rows.Next() {
		var k platstore.PendingReviewKey
		if err := rows.Scan(&k.ItemName, &k.Position, &k.BlockID, &k.Locale); err != nil {
			return nil, fmt.Errorf("scan pending review page: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
