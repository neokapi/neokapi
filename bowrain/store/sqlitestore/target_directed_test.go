package sqlitestore

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDirectedTargets_TellsDirectedWorkFromHandWork is the twin of the
// Postgres store's test, over history rows written as the push path writes
// them: an author for hand work, a director for an agent's or a tool's work,
// and a director with no directed mark for a revision a push declared
// nothing about, which reads as the pusher's own.
func TestDirectedTargets_TellsDirectedWorkFromHandWork(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	row := func(block, locale, author, directedBy, origin string, directed bool) {
		t.Helper()
		_, err := s.DB().ExecContext(ctx,
			`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, origin, author, directed_by, directed, created_at)
			 VALUES (?, 'main', ?, ?, 'target_modified', 'x', ?, ?, ?, ?, '2026-12-10T00:00:00Z')`,
			p.ID, block, locale, origin, author, directedBy, directed)
		require.NoError(t, err)
	}
	row("b1", "fr", "u-1", "", "human", false)
	row("b2", "fr", "u-1", "", "agent", true)
	row("b3", "fr", "", "u-1", "mt", true)
	row("b4", "fr", "", "", "mt", false)
	row("b5", "fr", "", "u-1", "agent", false)

	got, err := s.DirectedTargets(ctx, p.ID, "main", []string{"b1", "b2", "b3", "b4", "b5"}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, map[platstore.TargetRef]bool{
		{BlockID: "b1", Locale: "fr"}: false,
		{BlockID: "b2", Locale: "fr"}: true,
		{BlockID: "b3", Locale: "fr"}: true,
		{BlockID: "b5", Locale: "fr"}: false,
	}, got)

	require.NoError(t, s.RecordSelfReview(ctx, p.ID, "main", "b2", "fr", "u-1", "x"))
	require.NoError(t, s.RecordSelfReview(ctx, p.ID, "main", "b2", "fr", "u-2", "x"))
	reviews, err := s.SelfReviews(ctx, p.ID, "main", []string{"b1", "b2"}, []string{"fr"})
	require.NoError(t, err)
	require.Len(t, reviews, 1)
	assert.Equal(t, "u-2", reviews[platstore.TargetRef{BlockID: "b2", Locale: "fr"}].By)

	authors, err := s.LastTargetAuthors(ctx, p.ID, "main", []string{"b2"}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, "u-1", authors[platstore.TargetRef{BlockID: "b2", Locale: "fr"}], "a self-review leaves the author")
}

// A row that names nobody and stores a person's wording again leaves the
// wording theirs. One that stores other wording leaves it nobody's.
func TestLastTargetAuthors_AnUnattributedCopyKeepsTheWriter(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)
	row := func(block, text, author, directedBy string, directed bool) {
		t.Helper()
		_, err := s.DB().ExecContext(ctx,
			`INSERT INTO block_history (project_id, stream, block_id, locale, change_type, text, origin, author, directed_by, directed, created_at)
			 VALUES (?, 'main', ?, 'fr', 'target_modified', ?, 'human', ?, ?, ?, '2026-12-10T00:00:00Z')`,
			p.ID, block, text, author, directedBy, directed)
		require.NoError(t, err)
	}
	row("same", "Salut", "u-1", "", false)
	row("same", "Salut", "", "", false)
	row("other", "Salut", "u-1", "", false)
	row("other", "Bonjour", "", "", false)
	row("directed", "Salut", "", "u-2", true)
	row("directed", "Salut", "", "", false)
	row("revert", "Salut", "u-1", "", false)
	row("revert", "Bonjour", "u-3", "", false)
	row("revert", "Salut", "", "", false)

	authors, err := s.LastTargetAuthors(ctx, p.ID, "main", []string{"same", "other", "directed", "revert"}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, map[platstore.TargetRef]string{
		{BlockID: "same", Locale: "fr"}:     "u-1",
		{BlockID: "directed", Locale: "fr"}: "u-2",
		{BlockID: "revert", Locale: "fr"}:   "u-1",
	}, authors, "an unattributed revert to earlier wording leaves it its writer's")
	directed, err := s.DirectedTargets(ctx, p.ID, "main", []string{"same", "other", "directed"}, []string{"fr"})
	require.NoError(t, err)
	assert.Equal(t, map[platstore.TargetRef]bool{
		{BlockID: "same", Locale: "fr"}:     false,
		{BlockID: "directed", Locale: "fr"}: true,
	}, directed)
}
