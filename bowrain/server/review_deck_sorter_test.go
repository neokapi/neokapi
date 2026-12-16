package server

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

// The sorter classifies every translation waiting for review, past the
// batch a deck request classifies at once, so the deck's counts hold no
// unclassified part afterwards. A second sweep finds nothing to do.
func TestDeckSorter_SortsEveryWaitingTranslation(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	const n = deckClassifyBatch*2 + 50
	blocks := make([]*model.Block, 0, n)
	for i := range n {
		b := &model.Block{ID: fmt.Sprintf("b%d", i), Translatable: true}
		b.SetSourceText(fmt.Sprintf("Sentence number %d.", i))
		b.SetTargetText("fr", fmt.Sprintf("Phrase numéro %d.", i))
		blocks = append(blocks, b)
	}
	pid, _ := seedReviewProject(t, cs, blocks)

	decks, ok := store.ReviewDeckStores(srv.ContentStore)
	require.True(t, ok)
	q := store.ReviewDeckQuery{ProjectID: pid, Stream: "main", Locale: "fr", Policy: deckPolicyKey(srv.deckPolicy())}
	before, err := decks.CountReviewDeck(t.Context(), q)
	require.NoError(t, err)
	assert.Equal(t, n, before.Unclassified, "nothing is sorted before the sweep")

	d := &deckSorter{s: srv, db: cs.SQLDB(), stop: make(chan struct{})}
	d.sweep(time.Time{})

	after, err := decks.CountReviewDeck(t.Context(), q)
	require.NoError(t, err)
	assert.Zero(t, after.Unclassified, "the sweep sorts every waiting translation")
	sorted := 0
	for _, c := range after.ByRank {
		sorted += c
	}
	assert.Equal(t, n, sorted)

	again, err := srv.sortDecks(t.Context())
	require.NoError(t, err)
	assert.Zero(t, again, "a second sweep finds nothing to sort")
}

// sorterBlocks builds n translated blocks whose ids and texts start with tag.
func sorterBlocks(tag string, n int) []*model.Block {
	out := make([]*model.Block, 0, n)
	for i := range n {
		b := &model.Block{ID: fmt.Sprintf("%s%d", tag, i), Translatable: true}
		b.SetSourceText(fmt.Sprintf("%s sentence %d.", tag, i))
		b.SetTargetText("fr", fmt.Sprintf("%s phrase %d.", tag, i))
		out = append(out, b)
	}
	return out
}

// Every task of a deploy runs a sorter. A timed sweep right after another
// task's finds the sweep made and does nothing; a sweep asked for by an event
// that arrived after that sweep started runs.
func TestDeckSorter_ASweepAnotherTaskMadeIsNotRepeated(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	pid, _ := seedReviewProject(t, cs, sorterBlocks("a", 10))
	decks, ok := store.ReviewDeckStores(srv.ContentStore)
	require.True(t, ok)
	q := store.ReviewDeckQuery{ProjectID: pid, Stream: "main", Locale: "fr", Policy: deckPolicyKey(srv.deckPolicy())}

	first := &deckSorter{s: srv, db: cs.SQLDB(), stop: make(chan struct{})}
	first.sweep(time.Time{})
	counts, err := decks.CountReviewDeck(t.Context(), q)
	require.NoError(t, err)
	require.Zero(t, counts.Unclassified)

	// More arrives, and a second task's timer fires: another task swept a
	// moment ago, so this one leaves the new translations to the next turn.
	require.NoError(t, cs.StoreBlocksForItem(t.Context(), pid, "main", "greetings.txt",
		append(sorterBlocks("a", 10), sorterBlocks("b", 5)...)))
	second := &deckSorter{s: srv, db: cs.SQLDB(), stop: make(chan struct{})}
	second.sweep(time.Time{})
	counts, err = decks.CountReviewDeck(t.Context(), q)
	require.NoError(t, err)
	assert.Equal(t, 5, counts.Unclassified, "a timed sweep within the interval of another is skipped")

	// The push that brought them nudges the sorter: no sweep has started
	// since, so this one runs.
	second.sweep(time.Now())
	counts, err = decks.CountReviewDeck(t.Context(), q)
	require.NoError(t, err)
	assert.Zero(t, counts.Unclassified, "a sweep after an event no sweep has answered runs")

	// The same event, answered: a sweep started after it, so a second task
	// nudged by it does nothing.
	kicked := time.Now().Add(-time.Minute)
	assert.Zero(t, sweepRuns(t, cs.SQLDB(), kicked), "an event another task's sweep answered is not swept again")
}

// sweepRuns reports whether a sweep for an event that arrived at kicked would
// run now, without running it: the claim is rolled back.
func sweepRuns(t *testing.T, db *sql.DB, kicked time.Time) int {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	due, err := deckSweepDue(t.Context(), tx, kicked)
	require.NoError(t, err)
	if due {
		return 1
	}
	return 0
}

// Facts expire after one to one and a half days, the extra part fixed per
// translation, so a deck classified at once comes due over hours rather than
// all in the same sweep.
func TestReviewDeckFacts_ExpireSpreadOverHalfADay(t *testing.T) {
	srv, cs := newReviewTestServer(t)
	const n = 200
	pid, _ := seedReviewProject(t, cs, sorterBlocks("c", n))
	decks, ok := store.ReviewDeckStores(srv.ContentStore)
	require.True(t, ok)
	q := store.ReviewDeckQuery{ProjectID: pid, Stream: "main", Locale: "fr", Policy: deckPolicyKey(srv.deckPolicy())}
	_, err := srv.sortDecks(t.Context())
	require.NoError(t, err)

	unclassifiedAt := func(age string) int {
		t.Helper()
		_, err := cs.SQLDB().ExecContext(t.Context(),
			`UPDATE review_deck_facts SET computed_at = NOW() - $2::interval WHERE project_id = $1`, pid, age)
		require.NoError(t, err)
		counts, err := decks.CountReviewDeck(t.Context(), q)
		require.NoError(t, err)
		return counts.Unclassified
	}
	assert.Zero(t, unclassifiedAt("23 hours"), "no fact expires within a day")
	assert.Equal(t, n, unclassifiedAt("37 hours"), "every fact expires within a day and a half")
	half := unclassifiedAt("30 hours")
	assert.Greater(t, half, n/4, "halfway through the spread, part of the deck has come due")
	assert.Less(t, half, 3*n/4, "and part of it has not")
}
