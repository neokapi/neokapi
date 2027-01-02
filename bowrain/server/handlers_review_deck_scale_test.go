package server

import (
	"context"
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/reviewdeck"
)

// blockReadCounter is the PostgreSQL store with a count of the block ids each
// GetBlocks call reads whole.
type blockReadCounter struct {
	*bstore.PostgresStore
	ids int
}

func (s *blockReadCounter) GetBlocks(ctx context.Context, q platstore.BlockQuery) ([]*venue.StoredBlock, error) {
	s.ids += len(q.IDs)
	if len(q.IDs) == 0 {
		// A read naming no ids reads its whole scope.
		s.ids += 1 << 20
	}
	return s.PostgresStore.GetBlocks(ctx, q)
}

// Once a deck's translations are classified, a request reads blocks whole only
// for the page it returns, however long the queue.
func TestReviewDeck_ReadsBlocksOnlyForThePage(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	const n = 300
	blocks := make([]*model.Block, 0, n)
	for i := range n {
		blocks = append(blocks, pendingFrBlock(fmt.Sprintf("b%03d", i), fmt.Sprintf("Source %03d", i), fmt.Sprintf("Cible %03d", i)))
	}
	projID, _ := seedGovernedProject(t, s, wsID, blocks)
	counter := &blockReadCounter{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
	s.ContentStore = counter

	first := readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}, "limit": {"10"}})
	assert.Equal(t, n, first.Counts.Total)
	assert.Zero(t, first.Counts.Unclassified)
	assert.Equal(t, n+10, counter.ids, "the first request classifies the queue in batches, then reads the page")

	counter.ids = 0
	second := readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}, "limit": {"10"}, "cursor": {first.NextCursor}})
	require.Len(t, second.Cards, 10)
	assert.Equal(t, 10, counter.ids, "a classified deck reads only the page's blocks")
	assert.NotEqual(t, first.Cards[0].BlockID, second.Cards[0].BlockID)
}

// A translation is classified again when a row its group was read from
// changes: a pre-review recorded after the first read moves it from closer to
// fast, and a new draft moves it back.
func TestReviewDeck_ReclassifiesWhatChanged(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := seedGovernedProject(t, s, wsID, []*model.Block{pendingFrBlock("b1", "Hello", "Bonjour")})
	bid := ids["Hello"]

	deck := readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}})
	require.Len(t, deck.Cards, 1)
	assert.Equal(t, reviewdeck.DeckCloser, deck.Cards[0].Group, "no pre-review score")

	recordScore(t, s, projID, bid, 95)
	deck = readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}})
	require.Len(t, deck.Cards, 1)
	assert.Equal(t, reviewdeck.DeckFast, deck.Cards[0].Group)
	require.NotNil(t, deck.Cards[0].PreReview)

	attributeTarget(t, s, projID, bid, "fr", "u-translator", "Bonjour à tous")
	deck = readDeck(t, s, wsID, projID, url.Values{"locale": {"fr"}})
	require.Len(t, deck.Cards, 1)
	assert.Equal(t, reviewdeck.DeckCloser, deck.Cards[0].Group, "the score judged the old draft")
	assert.Nil(t, deck.Cards[0].PreReview)
}

// deckListCounter is the PostgreSQL store with a count of the times the
// translations to classify are listed. changed runs after the first listing.
type deckListCounter struct {
	*bstore.PostgresStore
	lists   int
	changed func()
}

func (s *deckListCounter) UnclassifiedReview(ctx context.Context, q platstore.ReviewDeckQuery, limit int) ([]platstore.ReviewDeckEntry, error) {
	s.lists++
	entries, err := s.PostgresStore.UnclassifiedReview(ctx, q, limit)
	if s.lists == 1 && s.changed != nil {
		s.changed()
	}
	return entries, err
}

// The listing of the translations to classify reads every one that waits, so a
// call makes it once, whether one batch waits or the whole budget.
func TestClassifyDeck_ListsTheDeckOnceForACall(t *testing.T) {
	for _, n := range []int{deckClassifyBatch, deckClassifyBudget} {
		t.Run(fmt.Sprintf("%d waiting", n), func(t *testing.T) {
			s, wsID, _ := newRecheckHarness(t)
			projID, _ := seedGovernedProject(t, s, wsID, sorterBlocks("a", n))
			counter := &deckListCounter{PostgresStore: s.ContentStore.(*bstore.PostgresStore)}
			s.ContentStore = counter

			done, left := classifyFrench(t, s, counter, wsID, projID)
			assert.Equal(t, n, done)
			assert.Zero(t, left)
			assert.Equal(t, 1, counter.lists)
		})
	}
}

// A translation that changes after the listing is classified again by the next
// call, because its facts are stored with what the listing read.
func TestClassifyDeck_ATranslationThatChangesMeanwhileIsClassifiedAgain(t *testing.T) {
	s, wsID, _ := newRecheckHarness(t)
	projID, ids := seedGovernedProject(t, s, wsID, sorterBlocks("a", deckClassifyBatch+10))
	cs := s.ContentStore.(*bstore.PostgresStore)
	counter := &deckListCounter{PostgresStore: cs, changed: func() {
		changeTargetText(t, cs, projID, ids["a sentence 7."], "fr", "Une autre phrase.")
	}}
	s.ContentStore = counter

	done, left := classifyFrench(t, s, counter, wsID, projID)
	assert.Equal(t, deckClassifyBatch+10, done)
	assert.Equal(t, 1, left)
	done, left = classifyFrench(t, s, counter, wsID, projID)
	assert.Equal(t, 1, done)
	assert.Zero(t, left)
}

// classifyFrench classifies what waits in French, as one deck request does, and
// returns how many translations that were and how many are left.
func classifyFrench(t *testing.T, s *Server, decks platstore.ReviewDeckStore, wsID, projID string) (done, left int) {
	t.Helper()
	proj, err := s.ContentStore.GetProject(t.Context(), projID)
	require.NoError(t, err)
	policy := s.deckPolicy()
	q := platstore.ReviewDeckQuery{ProjectID: projID, Stream: "main", Locale: "fr", Policy: deckPolicyKey(policy)}
	done, err = s.classifyDeck(t.Context(), wsID, decks, proj, q, policy, deckClassifyBudget)
	require.NoError(t, err)
	counts, err := decks.CountReviewDeck(t.Context(), q)
	require.NoError(t, err)
	return done, counts.Unclassified
}
