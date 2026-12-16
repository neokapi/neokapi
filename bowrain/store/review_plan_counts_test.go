package store

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// seedReviewPlanDeck seeds a deck that reaches every branch the plan's counts
// take: items in four collections, in none and with no item row, copies (one source revision
// and one translation) inside and across collections, blocks with no source
// revision, untranslatable blocks, empty and approved translations, facts
// that are fresh, missing, stale by target, by age and by decision, set
// aside, failing and carrying rules, and components.
func seedReviewPlanDeck(t *testing.T, s *PostgresStore, projectID, policy string) {
	t.Helper()
	ctx := context.Background()
	for i := range 4 {
		require.NoError(t, s.CreateCollection(ctx, &platstore.Collection{
			ID: fmt.Sprintf("col-%d", i), ProjectID: projectID, Name: fmt.Sprintf("docs-%d", i),
			Kind: platstore.CollectionKind("uploaded"), ItemLabel: "page",
		}))
	}
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.db.ExecContext(ctx, q, args...)
		require.NoError(t, err, q)
	}
	const blocks = 400
	exec(`INSERT INTO items (project_id, stream, id, name, collection_id, format, item_type)
		SELECT $1, 'main', 'it-' || g, 'page-' || lpad(g::text, 3, '0') || '.md',
			CASE WHEN g % 5 = 4 THEN '' ELSE 'col-' || (g % 5) END, 'markdown', 'file'
		FROM generate_series(0, $2 / 25 - 2) g`, projectID, blocks)
	exec(`INSERT INTO blocks (project_id, stream, id, item_id, item_name, position, source_id,
			source_json, source_revision, translatable, type, properties)
		SELECT $1, 'main', 'b-' || lpad(g::text, 4, '0'), 'it-' || (g / 25), 'page-' || lpad((g / 25)::text, 3, '0') || '.md',
			g % 25, 's' || g, '[{"text":"Source ' || g || '"}]',
			CASE WHEN g % 37 = 0 THEN '' ELSE 'rev-' || (g % 150) END,
			g % 29 <> 0, 'paragraph',
			CASE WHEN g % 4 = 0 THEN '{}' ELSE '{"component":"c' || (g % 3) || '"}' END
		FROM generate_series(0, $2 - 1) g`, projectID, blocks)
	for _, loc := range []string{"nb", "de"} {
		exec(`INSERT INTO translations (project_id, stream, block_id, locale, text, target_json, updated_at)
			SELECT $1, 'main', 'b-' || lpad(g::text, 4, '0'), $3,
				CASE WHEN g % 31 = 0 THEN '' WHEN g % 7 = 0 THEN 'T ' || g ELSE 'T ' || (g % 150) END,
				CASE WHEN g % 6 = 0 THEN '{"status":"established"}'::jsonb ELSE '{"status":"draft"}'::jsonb END,
				TIMESTAMPTZ '2026-11-01 00:00:00+00'
			FROM generate_series(0, $2 - 1) g`, projectID, blocks, loc)
		exec(`INSERT INTO unit_decisions (project_id, stream, item_id, item_name, unit, variant, review_state, updated_at)
			SELECT $1, 'main', 'it-' || (g / 25), 'page-' || lpad((g / 25)::text, 3, '0') || '.md', 's' || g, $3,
				'rejected', TIMESTAMPTZ '2026-11-02 00:00:00+00'
			FROM generate_series(0, $2 - 1) g WHERE g % 8 = 0`, projectID, blocks, loc)
		exec(`INSERT INTO review_deck_facts (project_id, stream, block_id, locale, target_updated_at,
				source_revision, policy, group_rank, deck_group, findings, failing, rules, decision_at, computed_at)
			SELECT $1, 'main', 'b-' || lpad(g::text, 4, '0'), $3,
				CASE WHEN g % 11 = 0 THEN TIMESTAMPTZ '2026-10-01 00:00:00+00' ELSE TIMESTAMPTZ '2026-11-01 00:00:00+00' END,
				CASE WHEN g % 37 = 0 THEN '' ELSE 'rev-' || (g % 150) END, $4,
				CASE WHEN g % 9 = 0 THEN -1 ELSE g % 4 END, 'g' || (g % 4),
				g % 3, CASE WHEN g % 3 = 0 THEN 1 ELSE 0 END,
				CASE WHEN g % 2 = 0 THEN jsonb_build_array(
					jsonb_build_object('key', 'k' || (g % 5), 'rule', 'r' || (g % 5), 'subject', 's' || (g % 5),
						'message', 'm' || (g % 5), 'concept_id', 'c' || (g % 2), 'count', g % 3 + 1, 'fails', g % 4 = 0),
					jsonb_build_object('key', 'k9', 'rule', 'r9', 'count', 1))
				ELSE '[]'::jsonb END,
				CASE WHEN g % 16 = 0 THEN TIMESTAMPTZ '2026-11-02 00:00:00+00' END,
				CASE WHEN g % 13 = 0 THEN NOW() - INTERVAL '3 days' ELSE NOW() END
			FROM generate_series(0, $2 - 1) g WHERE g % 5 <> 0`, projectID, blocks, loc, policy)
	}
}

// TestCountReviewPlanByLocale_AnswersAsTheQueriesItStandsFor: the one read
// gives, for each language, what the separate count, rule and page queries
// give, for every split of the deck and with and without priorities and an
// excluded collection.
func TestCountReviewPlanByLocale_AnswersAsTheQueriesItStandsFor(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	const policy = "test-policy"
	seedReviewPlanDeck(t, s, p.ID, policy)

	locales := []string{"nb", "de", "fr"}
	const desk, ruleLimit, pageLimit = 2, 3, 7
	scopes := map[string]platstore.ReviewDeckQuery{
		"no scope": {ProjectID: p.ID, Stream: "main", Policy: policy},
		"priorities and an excluded collection": {ProjectID: p.ID, Stream: "main", Policy: policy,
			HighCollections: []string{"col-1"}, LowCollections: []string{"col-2"}, ExcludeCollections: []string{"col-3"}},
	}
	splits := map[string]platstore.ReviewPlanSplit{
		"rest only": {Rest: true},
		"open only": {Open: true},
		"both":      {Rest: true, Open: true, Every: []string{"col-0", "col-2"}},
	}
	for scopeName, q := range scopes {
		for splitName, split := range splits {
			t.Run(scopeName+", "+splitName, func(t *testing.T) {
				got, err := s.CountReviewPlanByLocale(ctx, q, locales, split, desk, ruleLimit, pageLimit)
				require.NoError(t, err)

				var rest, open map[string]platstore.ReviewDeckCounts
				switch {
				case split.Rest && split.Open:
					r, o := q, q
					r.ExcludeCollections = slices.Concat(q.ExcludeCollections, split.Every)
					o.OnlyCollections = split.Every
					rest, err = s.CountReviewDeckByLocale(ctx, r, locales)
					require.NoError(t, err)
					open, err = s.CountReviewDeckByLocale(ctx, o, locales)
					require.NoError(t, err)
				case split.Open:
					open, err = s.CountReviewDeckByLocale(ctx, q, locales)
					require.NoError(t, err)
				default:
					rest, err = s.CountReviewDeckByLocale(ctx, q, locales)
					require.NoError(t, err)
				}
				rules, err := s.CountReviewDeckRulesByLocale(ctx, q, locales, desk, ruleLimit)
				require.NoError(t, err)
				pages, err := s.ListReviewDeckPagesByLocale(ctx, q, locales, pageLimit)
				require.NoError(t, err)

				require.Len(t, got, len(locales))
				for _, loc := range locales {
					want := platstore.ReviewPlanLanguage{Rest: rest[loc], Open: open[loc], Rules: rules[loc], Pages: pages[loc]}
					assert.Equal(t, want, got[loc], loc)
				}
				// The seed reaches what the comparison is for.
				nb := got["nb"]
				assert.NotEmpty(t, nb.Rules, "rules behind the group")
				assert.Len(t, nb.Pages, pageLimit, "pages past the limit")
				if split.Rest {
					assert.Positive(t, nb.Rest.Unclassified, "unclassified translations")
					assert.NotEmpty(t, nb.Rest.ByRank, "classified translations")
				}
				assert.Empty(t, got["fr"].Pages, "a language with nothing waiting")
			})
		}
	}
}

// TestCountReviewPlanByLocale_RefusesOneCollection: the plan counts a whole
// deck; a query narrowed to one collection is a caller's mistake.
func TestCountReviewPlanByLocale_RefusesOneCollection(t *testing.T) {
	s := newTestStore(t)
	coll := "col-0"
	_, err := s.CountReviewPlanByLocale(t.Context(), platstore.ReviewDeckQuery{ProjectID: "p", Stream: "main", CollectionID: &coll},
		[]string{"nb"}, platstore.ReviewPlanSplit{Rest: true}, 2, 3, 7)
	require.Error(t, err)
}
