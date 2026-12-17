package sqlitestore

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The SQLite store reads a stream's kind as PostgreSQL does (#4487): an
// overlay reads back as one from a get and a list, and a stream written
// without a kind as none.
func TestStreamKind_Reads(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := createTestProject(t, s)

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO streams (project_id, name, parent, created_at, kind) VALUES (?, 'pr-7', 'main', '2026-12-14T00:00:00Z', 'overlay')`, p.ID)
	require.NoError(t, err)
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO streams (project_id, name, parent, created_at) VALUES (?, 'feature/x', 'main', '2026-12-14T00:00:00Z')`, p.ID)
	require.NoError(t, err)

	got, err := s.GetStream(ctx, p.ID, "pr-7")
	require.NoError(t, err)
	assert.True(t, got.IsOverlay())

	branch, err := s.GetStream(ctx, p.ID, "feature/x")
	require.NoError(t, err)
	assert.False(t, branch.IsOverlay())

	streams, err := s.ListStreams(ctx, p.ID, true)
	require.NoError(t, err)
	kinds := map[string]platstore.StreamKind{}
	for _, st := range streams {
		kinds[st.Name] = st.Kind
	}
	assert.Equal(t, platstore.StreamKindOverlay, kinds["pr-7"])
	assert.Empty(t, kinds["feature/x"])
}
