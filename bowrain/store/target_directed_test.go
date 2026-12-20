package store

import (
	"testing"
	"time"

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

// A tool or a flow a member starts writes nothing by hand: whatever origin
// the wording carries, the member directed it, and so they directed the
// removal of a target the tool drops.
func TestDirectedTargets_AToolWriteIsDirected(t *testing.T) {
	s := newTestStore(t)
	p := createTestProject(t, s)
	b := &model.Block{ID: "b1", Translatable: true}
	b.SetSourceText("Hello")
	require.NoError(t, s.StoreBlocks(t.Context(), p.ID, "main", []*model.Block{b}))
	stored, err := s.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: p.ID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	bid := stored[0].Block.ID
	fr := platstore.TargetRef{BlockID: bid, Locale: "fr"}

	tool := platstore.WithToolWrite(WithChangeContext(t.Context(), ChangeContext{Actor: "u-1"}))
	sb := stored[0]
	sb.Block.SetTargetText("fr", "Bonjour")
	e, _ := sb.Block.TargetEdition("fr")
	e.Origin = model.Origin{Kind: model.OriginHuman}
	sb.Block.SetEdition(model.EditionKey{Locale: "fr"}, e)
	require.NoError(t, s.StoreBlocks(tool, p.ID, "main", []*model.Block{sb.Block}))

	got, err := s.DirectedTargets(t.Context(), p.ID, "main", []string{bid}, []string{"fr"})
	require.NoError(t, err)
	assert.True(t, got[fr], "a tool's write is work the member directed")
	authors, err := s.LastTargetAuthors(t.Context(), p.ID, "main", []string{bid}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, "u-1", authors[fr], "the director answers for it")

	tx, err := s.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	require.NoError(t, removeTargetTx(tool, tx, p.ID, "main", bid, "fr", time.Now().UTC()))
	require.NoError(t, tx.Commit())
	var author, directedBy string
	var directed bool
	require.NoError(t, s.db.QueryRowContext(t.Context(),
		`SELECT author, directed_by, directed FROM block_history
		 WHERE project_id = $1 AND block_id = $2 AND locale = 'fr' AND change_type = $3`,
		p.ID, bid, HistoryTargetRemoved).Scan(&author, &directedBy, &directed))
	assert.Empty(t, author)
	assert.Equal(t, "u-1", directedBy)
	assert.True(t, directed, "the removal a tool made is directed")
}

// A write with nobody behind it that stores a person's wording again, such as
// an import or a fetch of the same text, leaves the wording theirs. One that
// stores other wording leaves it nobody's.
func TestLastTargetAuthors_AnUnattributedCopyKeepsTheWriter(t *testing.T) {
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
	row := func(text, author string) {
		t.Helper()
		_, err := s.db.ExecContext(ctx,
			`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, author)
			 VALUES ($1, 'main', $2, 'fr', 'target_modified', $3, $4)`, p.ID, bid, text, author)
		require.NoError(t, err)
	}
	author := func() (string, bool) {
		t.Helper()
		got, err := s.LastTargetAuthors(ctx, p.ID, "main", []string{bid}, []string{"fr"})
		require.NoError(t, err)
		a, ok := got[fr]
		return a, ok
	}

	row("Salut", "u-1")
	row("Salut", "")
	a, ok := author()
	require.True(t, ok, "the same wording stored again is still the writer's")
	assert.Equal(t, "u-1", a)
	d, err := s.DirectedTargets(ctx, p.ID, "main", []string{bid}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, map[platstore.TargetRef]bool{fr: false}, d, "and still written by hand")

	row("Bonjour", "")
	_, ok = author()
	assert.False(t, ok, "other wording with nobody behind it is nobody's")

	// u-2 writes other wording, then a revert with nobody behind it brings
	// back u-1's: the words are u-1's again.
	row("Hei", "u-2")
	row("Salut", "")
	a, ok = author()
	require.True(t, ok)
	assert.Equal(t, "u-1", a, "a revert to earlier wording leaves it its writer's")
}
