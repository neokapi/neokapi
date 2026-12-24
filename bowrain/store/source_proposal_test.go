package store

import (
	"testing"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestSourceProposalStore(t *testing.T) *SourceProposalStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	_, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return NewSourceProposalStore(db.DB)
}

func TestSourceProposalStore_CRUD(t *testing.T) {
	store := newTestSourceProposalStore(t)
	ctx := t.Context()

	p := &ProposedSourceChange{
		WorkspaceID:    "ws-1",
		ProjectID:      "proj-1",
		ItemName:       "ui.json",
		BlockID:        "b1",
		OriginalSource: "Colour picker",
		ProposedSource: "Color picker",
		Rationale:      "US spelling",
		FoundInLocale:  "fr",
		FinderUser:     "reviewer-1",
	}
	require.NoError(t, store.Create(ctx, p))
	assert.NotEmpty(t, p.ID)
	assert.Equal(t, SourceProposalOpen, p.Status)
	assert.Equal(t, SourceProposalTextFix, p.Kind, "kind defaults to text-fix")
	assert.Equal(t, "main", p.Stream, "stream defaults to main")

	got, err := store.Get(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, "Colour picker", got.OriginalSource)
	assert.Equal(t, "Color picker", got.ProposedSource)
	assert.Equal(t, "fr", got.FoundInLocale)
	assert.Nil(t, got.DecidedAt)

	// ListOpen returns the open proposal.
	open, err := store.ListOpen(ctx, "proj-1")
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.Equal(t, p.ID, open[0].ID)

	// A proposal for a different project is not listed.
	other := &ProposedSourceChange{WorkspaceID: "ws-1", ProjectID: "proj-2", BlockID: "b9", ProposedSource: "x"}
	require.NoError(t, store.Create(ctx, other))
	open, err = store.ListOpen(ctx, "proj-1")
	require.NoError(t, err)
	assert.Len(t, open, 1, "ListOpen is scoped to the project")

	// Resolve moves it to approved and stamps the decider.
	resolved, err := store.Resolve(ctx, p.ID, SourceProposalApproved, "owner-1", "looks right")
	require.NoError(t, err)
	assert.True(t, resolved)
	got, err = store.Get(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, SourceProposalApproved, got.Status)
	assert.Equal(t, "owner-1", got.DecidedBy)
	assert.Equal(t, "looks right", got.DecisionReason)
	require.NotNil(t, got.DecidedAt)

	// It is no longer open.
	open, err = store.ListOpen(ctx, "proj-1")
	require.NoError(t, err)
	assert.Empty(t, open)

	// Resolving an already-resolved proposal is a no-op (stays approved).
	resolved, err = store.Resolve(ctx, p.ID, SourceProposalRejected, "owner-2", "")
	require.NoError(t, err)
	assert.False(t, resolved, "a second decision resolves nothing")
	got, err = store.Get(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, SourceProposalApproved, got.Status, "resolve only acts on an open proposal")
}

// The open proposals of a stream are counted by kind and paged oldest first,
// each kind only where it is asked for.
func TestSourceProposalStore_OpenByKindAndPage(t *testing.T) {
	store := newTestSourceProposalStore(t)
	ctx := t.Context()
	add := func(project, stream string, kind SourceProposalKind) string {
		t.Helper()
		p := &ProposedSourceChange{
			WorkspaceID: "ws-1", ProjectID: project, Stream: stream, Kind: kind,
			ItemName: "ui.json", BlockID: "b1", OriginalSource: "Colour", ProposedSource: "Color",
		}
		require.NoError(t, store.Create(ctx, p))
		return p.ID
	}
	fix := add("p1", "main", SourceProposalTextFix)
	approve := add("p1", "main", SourceProposalApprove)
	dnt := add("p1", "main", SourceProposalMarkDNT)
	decided := add("p1", "main", SourceProposalTextFix)
	add("p1", "spring", SourceProposalTextFix)
	add("p2", "main", SourceProposalTextFix)
	ok, err := store.Resolve(ctx, decided, SourceProposalRejected, "u", "")
	require.NoError(t, err)
	require.True(t, ok)

	counts, err := store.CountOpenByKind(ctx, "p1", "")
	require.NoError(t, err)
	assert.Equal(t, map[SourceProposalKind]int{SourceProposalTextFix: 1, SourceProposalApprove: 1, SourceProposalMarkDNT: 1}, counts)

	read := func(kinds ...SourceProposalKind) []string {
		t.Helper()
		var ids []string
		var after *OpenProposalKey
		for {
			page, err := store.ListOpenAfter(ctx, "p1", "main", kinds, after, 1)
			require.NoError(t, err)
			if len(page) == 0 {
				return ids
			}
			require.Len(t, page, 1)
			ids = append(ids, page[0].ID)
			after = &OpenProposalKey{CreatedAt: page[0].CreatedAt, ID: page[0].ID}
		}
	}
	assert.Equal(t, []string{fix, approve, dnt}, read(SourceProposalTextFix, SourceProposalMarkDNT, SourceProposalApprove))
	assert.Equal(t, []string{approve}, read(SourceProposalApprove))
}

// A decision that comes first wins: the write that would carry the proposal out
// fails with an error of its own, and the text stays as it was.
func TestApprovedWrite_ARejectionThatComesFirstWins(t *testing.T) {
	db := pgtest.NewTestDB(t)
	s, err := NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	proposals := NewSourceProposalStore(db.DB)
	p := &platstore.Project{Name: "Approvals", DefaultSourceLanguage: "en"}
	require.NoError(t, s.CreateProject(t.Context(), p))
	require.NoError(t, s.StoreItem(t.Context(), p.ID, "main", &platstore.Item{Name: "a.json", Format: "json"}))
	require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", "a.json", []*model.Block{model.NewBlock("greeting", "Hello")}))
	read := func() *venue.StoredBlock {
		rows, err := s.ItemBlocks(t.Context(), p.ID, "main", "a.json", nil)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	proposal := &ProposedSourceChange{WorkspaceID: "ws-1", ProjectID: p.ID, ItemName: "a.json", BlockID: read().Block.ID,
		OriginalSource: "Hello", ProposedSource: "Hello there", FinderUser: "rita"}
	require.NoError(t, proposals.Create(t.Context(), proposal))

	ctx := platstore.WithSourceApprovalLapses(t.Context(), &platstore.SourceApprovalLapses{
		Writer: "dana", Approving: &platstore.SourceProposalApproval{ID: proposal.ID},
	})
	w, err := s.BeginBlockWrite(ctx, p.ID, "main")
	require.NoError(t, err)
	defer func() { _ = w.Rollback() }()
	held, err := w.Hold(ctx, "a.json", nil)
	require.NoError(t, err)
	held[0].Block.SetSourceText("Hello there")
	require.NoError(t, w.Store(ctx, held))
	rejected, err := proposals.Resolve(t.Context(), proposal.ID, SourceProposalRejected, "olaf", "")
	require.NoError(t, err)
	require.True(t, rejected)

	require.ErrorIs(t, w.Commit(), platstore.ErrSourceProposalDecided)
	assert.Equal(t, "Hello", read().Block.SourceText())
	got, err := proposals.Get(t.Context(), proposal.ID)
	require.NoError(t, err)
	assert.Equal(t, SourceProposalRejected, got.Status)
	assert.Equal(t, "olaf", got.DecidedBy)
}
