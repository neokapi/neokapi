package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// settledDeckFixture is a deck of one language: ten translations in a
// collection the deck reads and five in one it excludes, every one waiting.
type settledDeckFixture struct {
	s      *PostgresStore
	q      platstore.ReviewDeckQuery
	policy string
}

func newSettledDeckFixture(t *testing.T) settledDeckFixture {
	t.Helper()
	s := newTestStore(t)
	ctx := context.Background()
	p := createTestProject(t, s)
	const policy = "test-policy"
	for _, c := range []string{"col-in", "col-out"} {
		require.NoError(t, s.CreateCollection(ctx, &platstore.Collection{
			ID: c, ProjectID: p.ID, Name: c, Kind: platstore.CollectionKind("uploaded"), ItemLabel: "page",
		}))
	}
	f := settledDeckFixture{s: s, policy: policy, q: platstore.ReviewDeckQuery{
		ProjectID: p.ID, Stream: "main", Locale: "nb", Policy: policy, ExcludeCollections: []string{"col-out"},
	}}
	f.exec(t, `INSERT INTO items (project_id, stream, id, name, collection_id, format, item_type) VALUES
		($1, 'main', 'it-in', 'in.md', 'col-in', 'markdown', 'file'),
		($1, 'main', 'it-out', 'out.md', 'col-out', 'markdown', 'file')`, p.ID)
	f.exec(t, `INSERT INTO blocks (project_id, stream, id, item_id, item_name, position, source_id, source_json, source_revision, translatable, type)
		SELECT $1, 'main', 'b-' || lpad(g::text, 2, '0'), CASE WHEN g < 10 THEN 'it-in' ELSE 'it-out' END,
			CASE WHEN g < 10 THEN 'in.md' ELSE 'out.md' END, g, 's' || g, '[{"text":"Source ' || g || '"}]', 'rev-' || g, true, 'paragraph'
		FROM generate_series(0, 14) g`, p.ID)
	f.exec(t, `INSERT INTO translations (project_id, stream, block_id, locale, text, target_json, updated_at)
		SELECT $1, 'main', 'b-' || lpad(g::text, 2, '0'), 'nb', 'Mål ' || g, '{"status":"draft"}'::jsonb, TIMESTAMPTZ '2026-11-01 00:00:00+00'
		FROM generate_series(0, 14) g`, p.ID)
	return f
}

func (f settledDeckFixture) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	_, err := f.s.db.ExecContext(context.Background(), q, args...)
	require.NoError(t, err, q)
}

// classifyAll writes facts that hold for every translation of the project as
// its rows stand, as a classification of the whole deck does.
func (f settledDeckFixture) classifyAll(t *testing.T) {
	t.Helper()
	f.exec(t, `INSERT INTO review_deck_facts (project_id, stream, block_id, locale, target_updated_at, source_revision,
			policy, group_rank, deck_group, prereview_at, decision_at, computed_at)
		SELECT t.project_id, t.stream, t.block_id, t.locale, t.updated_at, b.source_revision, $2, 1, 'fast',
			pr.created_at, d.updated_at, NOW()
		FROM translations t JOIN blocks b ON b.project_id = t.project_id AND b.stream = t.stream AND b.id = t.block_id
		LEFT JOIN pre_reviews pr ON pr.project_id = b.project_id AND pr.stream = b.stream AND pr.block_id = b.id AND pr.locale = t.locale
		LEFT JOIN unit_decisions d ON d.project_id = b.project_id AND d.stream = b.stream AND d.item_id = b.item_id
			AND d.unit = b.source_id AND d.variant = t.locale
		WHERE t.project_id = $1
		ON CONFLICT (project_id, stream, block_id, locale) DO UPDATE SET
			target_updated_at = EXCLUDED.target_updated_at, source_revision = EXCLUDED.source_revision,
			policy = EXCLUDED.policy, prereview_at = EXCLUDED.prereview_at, decision_at = EXCLUDED.decision_at,
			computed_at = EXCLUDED.computed_at`, f.q.ProjectID, f.policy)
}

// settle classifies the whole deck and has the store find it settled: the
// first call scans and finds nothing, the second answers without a scan.
func (f settledDeckFixture) settle(t *testing.T) {
	t.Helper()
	f.classifyAll(t)
	f.settled(t)
}

// settled has the store find the deck settled as its rows stand.
func (f settledDeckFixture) settled(t *testing.T) {
	t.Helper()
	got, err := f.s.UnclassifiedReview(t.Context(), f.q, 50)
	require.NoError(t, err)
	require.Empty(t, got, "a classified deck has nothing to classify")
	scans := f.s.settledDecks.scans.Load()
	got, err = f.s.UnclassifiedReview(t.Context(), f.q, 50)
	require.NoError(t, err)
	require.Empty(t, got)
	require.Equal(t, scans, f.s.settledDecks.scans.Load(), "a settled deck is not scanned again")
}

// answers asks the store and holds its answer to a scan's, which must find
// the translation the change unsettled.
func (f settledDeckFixture) answers(t *testing.T, unsettled string) {
	t.Helper()
	got, err := f.s.UnclassifiedReview(t.Context(), f.q, 50)
	require.NoError(t, err)
	want, err := unclassifiedReview(t.Context(), f.s.db.DB, f.q, 50)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	ids := make([]string, 0, len(got))
	for _, e := range got {
		ids = append(ids, e.BlockID)
	}
	assert.Contains(t, ids, unsettled)
}

// TestUnclassifiedReview_ASettledDeckIsScannedAgainAfterAChange: every change
// that can leave a translation of the deck unclassified is found by the next
// call, which answers as a scan does.
func TestUnclassifiedReview_ASettledDeckIsScannedAgainAfterAChange(t *testing.T) {
	changes := []struct {
		name      string
		unsettled string
		change    func(t *testing.T, f settledDeckFixture)
	}{
		{"a translation is rewritten", "b-03", func(t *testing.T, f settledDeckFixture) {
			f.exec(t, `UPDATE translations SET text = 'Ny', updated_at = NOW() WHERE project_id = $1 AND block_id = 'b-03'`, f.q.ProjectID)
		}},
		{"a block's source changes", "b-04", func(t *testing.T, f settledDeckFixture) {
			f.exec(t, `UPDATE blocks SET source_revision = 'rev-new' WHERE project_id = $1 AND id = 'b-04'`, f.q.ProjectID)
		}},
		{"a block and its translation are added", "b-20", func(t *testing.T, f settledDeckFixture) {
			f.exec(t, `INSERT INTO blocks (project_id, stream, id, item_id, item_name, position, source_id, source_json, source_revision, translatable, type)
				VALUES ($1, 'main', 'b-20', 'it-in', 'in.md', 20, 's20', '[{"text":"New"}]', 'rev-20', true, 'paragraph')`, f.q.ProjectID)
			f.exec(t, `INSERT INTO translations (project_id, stream, block_id, locale, text, target_json, updated_at)
				VALUES ($1, 'main', 'b-20', 'nb', 'Ny', '{"status":"draft"}'::jsonb, NOW())`, f.q.ProjectID)
		}},
		{"a decision is recorded", "b-05", func(t *testing.T, f settledDeckFixture) {
			f.exec(t, `INSERT INTO unit_decisions (project_id, stream, item_id, item_name, unit, variant, review_state, by_reviewer)
				VALUES ($1, 'main', 'it-in', 'in.md', 's5', 'nb', 'approved', TRUE)`, f.q.ProjectID)
		}},
		{"a rejected translation is drafted again", "b-05", func(t *testing.T, f settledDeckFixture) {
			// Rejected, it is in no deck, and the deck without it is settled.
			f.exec(t, `INSERT INTO unit_decisions (project_id, stream, item_id, item_name, unit, variant, review_state, revision, by_reviewer)
				VALUES ($1, 'main', 'it-in', 'in.md', 's5', 'nb', 'rejected', 'r:rejected', TRUE)`, f.q.ProjectID)
			f.settled(t)
			f.exec(t, `UPDATE unit_decisions SET draft_basis = 'rev-5' WHERE project_id = $1 AND unit = 's5'`, f.q.ProjectID)
		}},
		{"a pre-review is recorded", "b-06", func(t *testing.T, f settledDeckFixture) {
			f.exec(t, `INSERT INTO pre_reviews (project_id, stream, block_id, locale, score) VALUES ($1, 'main', 'b-06', 'nb', 80)`, f.q.ProjectID)
		}},
		{"facts are removed", "b-07", func(t *testing.T, f settledDeckFixture) {
			f.exec(t, `DELETE FROM review_deck_facts WHERE project_id = $1 AND block_id = 'b-07'`, f.q.ProjectID)
		}},
		{"facts are written under another policy", "b-08", func(t *testing.T, f settledDeckFixture) {
			f.exec(t, `UPDATE review_deck_facts SET policy = 'other' WHERE project_id = $1 AND block_id = 'b-08'`, f.q.ProjectID)
		}},
		{"an item moves into the deck's collections", "b-11", func(t *testing.T, f settledDeckFixture) {
			// The excluded translation's facts no longer hold, which the
			// deck does not read.
			f.exec(t, `UPDATE review_deck_facts SET policy = 'other' WHERE project_id = $1 AND block_id = 'b-11'`, f.q.ProjectID)
			f.settled(t)
			f.exec(t, `UPDATE items SET collection_id = 'col-in' WHERE project_id = $1 AND id = 'it-out'`, f.q.ProjectID)
		}},
		{"an item is removed from an excluded collection", "b-12", func(t *testing.T, f settledDeckFixture) {
			// The excluded translation's facts no longer hold, which the
			// deck does not read.
			f.exec(t, `UPDATE review_deck_facts SET policy = 'other' WHERE project_id = $1 AND block_id = 'b-12'`, f.q.ProjectID)
			f.settled(t)
			f.exec(t, `DELETE FROM items WHERE project_id = $1 AND id = 'it-out'`, f.q.ProjectID)
		}},
	}
	for _, c := range changes {
		t.Run(c.name, func(t *testing.T) {
			f := newSettledDeckFixture(t)
			f.settle(t)
			c.change(t, f)
			f.answers(t, c.unsettled)
		})
	}

	// Removals that leave a translation's facts naming a row that is gone.
	removals := []struct {
		name, unsettled string
		add, remove     string
	}{
		{"a decision is removed", "b-01",
			`INSERT INTO unit_decisions (project_id, stream, item_id, item_name, unit, variant, review_state) VALUES ($1, 'main', 'it-in', 'in.md', 's1', 'nb', 'approved')`,
			`DELETE FROM unit_decisions WHERE project_id = $1 AND unit = 's1'`},
		{"a pre-review is removed", "b-02",
			`INSERT INTO pre_reviews (project_id, stream, block_id, locale, score) VALUES ($1, 'main', 'b-02', 'nb', 80)`,
			`DELETE FROM pre_reviews WHERE project_id = $1 AND block_id = 'b-02'`},
	}
	for _, r := range removals {
		t.Run(r.name, func(t *testing.T) {
			f := newSettledDeckFixture(t)
			f.exec(t, r.add, f.q.ProjectID)
			f.settle(t)
			f.exec(t, r.remove, f.q.ProjectID)
			f.answers(t, r.unsettled)
		})
	}
}

// TestUnclassifiedReview_ASettledDeckExpiresWithItsFirstFacts: a settled deck
// is remembered until the first facts of a waiting translation expire, and
// is scanned again after.
func TestUnclassifiedReview_ASettledDeckExpiresWithItsFirstFacts(t *testing.T) {
	f := newSettledDeckFixture(t)
	f.settle(t)
	key, ok := settledDeckKey(f.q)
	require.True(t, ok)
	m, ok := f.s.settledDecks.get(key)
	require.True(t, ok)

	var first time.Time
	require.NoError(t, f.s.db.QueryRowContext(t.Context(), `SELECT MIN(f.computed_at + INTERVAL '1 day' + `+reviewDeckFactsSpread+`)
		FROM review_deck_facts f WHERE f.project_id = $1 AND f.locale = 'nb' AND f.block_id < 'b-10'`, f.q.ProjectID).Scan(&first))
	require.True(t, m.expires.Valid)
	assert.WithinDuration(t, first, m.expires.Time, time.Millisecond, "the first expiry of the deck's waiting translations")

	m.expires = sql.NullTime{Time: time.Now().Add(-time.Second), Valid: true}
	f.s.settledDecks.put(key, m)
	scans := f.s.settledDecks.scans.Load()
	got, err := f.s.UnclassifiedReview(t.Context(), f.q, 50)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, scans+1, f.s.settledDecks.scans.Load(), "past its first expiry the deck is scanned")
}

// TestUnclassifiedReview_ADeckWithWorkIsNotRemembered: a scan that finds
// translations to classify leaves nothing remembered, and every call scans
// until one finds none.
func TestUnclassifiedReview_ADeckWithWorkIsNotRemembered(t *testing.T) {
	f := newSettledDeckFixture(t)
	for range 2 {
		scans := f.s.settledDecks.scans.Load()
		got, err := f.s.UnclassifiedReview(t.Context(), f.q, 50)
		require.NoError(t, err)
		assert.Len(t, got, 10, "the deck's own translations, none of the excluded collection's")
		assert.Equal(t, scans+1, f.s.settledDecks.scans.Load())
	}
	key, _ := settledDeckKey(f.q)
	_, ok := f.s.settledDecks.get(key)
	assert.False(t, ok)

	// Another language's deck is its own.
	other := f.q
	other.Locale = "de"
	f.settle(t)
	got, err := f.s.UnclassifiedReview(t.Context(), other, 50)
	require.NoError(t, err)
	assert.Empty(t, got, "no %s translations", other.Locale)
}

// TestUnclassifiedReview_ALateCommitUnsettlesTheDeck: a write whose
// transaction was running when the deck was found settled, and that commits
// after, is found by the next call.
func TestUnclassifiedReview_ALateCommitUnsettlesTheDeck(t *testing.T) {
	f := newSettledDeckFixture(t)
	f.classifyAll(t)
	slow, err := f.s.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer slow.Rollback() //nolint:errcheck // committed below; a failed test leaves it to roll back
	_, err = slow.ExecContext(t.Context(), `UPDATE translations SET text = 'Sein', updated_at = NOW() WHERE project_id = $1 AND block_id = 'b-09'`, f.q.ProjectID)
	require.NoError(t, err)

	f.settled(t)
	require.NoError(t, slow.Commit())
	f.answers(t, "b-09")
}
