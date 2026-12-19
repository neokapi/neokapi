package store

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDirectedTargets_TellsDirectedWorkFromHandWork covers how the review
// gate tells a self-review from a refusal: a translation an agent or a model
// wrote for a member is work they directed; one they typed is their own.
// Self-reviews are kept apart from the rungs and read back latest first.
func TestDirectedTargets_TellsDirectedWorkFromHandWork(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	require.NoError(t, s.StoreBlocks(ctx, p.ID, "main", []*model.Block{b}))
	stored, err := s.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	bid := stored[0].Block.ID
	fr := platstore.TargetRef{BlockID: bid, Locale: "fr"}

	write := func(actor, text string, kind string) {
		t.Helper()
		sb, err := s.GetBlock(ctx, p.ID, "main", bid)
		require.NoError(t, err)
		sb.Block.SetTargetText("fr", text)
		e, _ := sb.Block.TargetEdition("fr")
		e.Origin = model.Origin{Kind: kind}
		sb.Block.SetEdition(model.EditionKey{Locale: "fr"}, e)
		require.NoError(t, s.StoreBlocks(WithChangeContext(ctx, ChangeContext{Actor: actor}), p.ID, "main", []*model.Block{sb.Block}))
	}
	directed := func() (bool, bool) {
		t.Helper()
		got, err := s.DirectedTargets(ctx, p.ID, "main", []string{bid}, []string{"fr"})
		require.NoError(t, err)
		d, ok := got[fr]
		return d, ok
	}

	write("", "Bonjour", model.OriginMT)
	_, ok := directed()
	assert.False(t, ok, "machine work with nobody behind it is absent")

	write("u-1", "Salut", model.OriginHuman)
	d, ok := directed()
	require.True(t, ok)
	assert.False(t, d, "a translation the member typed is their own work")

	write("u-1", "Bonjour à tous", model.OriginAgent)
	d, _ = directed()
	assert.True(t, d, "an agent's translation is work the member directed")

	require.NoError(t, s.RecordSelfReview(ctx, p.ID, "main", bid, "fr", "u-1", "Bonjour à tous"))
	d, _ = directed()
	assert.True(t, d, "a self-review is not a write")
	authors, err := s.LastTargetAuthors(ctx, p.ID, "main", []string{bid}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, "u-1", authors[fr], "a self-review leaves the author")

	// A connector fetch writes with nobody behind it: the wording is
	// nobody's, whoever wrote what it replaced, so anyone with review
	// permission decides it and nobody self-reviews it.
	write("", "Bonjour tout le monde", model.OriginHuman)
	_, ok = directed()
	assert.False(t, ok, "fetched wording is directed by nobody")
	authors, err = s.LastTargetAuthors(ctx, p.ID, "main", []string{bid}, []string{"fr"})
	require.NoError(t, err)
	assert.NotContains(t, authors, fr, "fetched wording has no author")

	require.NoError(t, s.RecordSelfReview(ctx, p.ID, "main", bid, "fr", "u-2", "Bonjour à tous"))
	reviews, err := s.SelfReviews(ctx, p.ID, "main", []string{bid}, []string{"fr", "de"})
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	assert.Equal(t, "u-2", reviews[fr].By, "the latest self-review")
	assert.Equal(t, "Bonjour à tous", reviews[fr].Text)
	assert.False(t, reviews[fr].At.IsZero())
}
