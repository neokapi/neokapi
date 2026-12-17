package jobs

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sweep deletes an overlay no preview has touched for fourteen days,
// with its content, and keeps an overlay previewed since, a branch stream
// and main, however old.
func TestOverlayIdleSweeper_DeletesIdleOverlaysOnly(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)

	const projectID = "proj-overlay-sweep"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Overlay sweep", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"},
	}))
	require.NoError(t, cs.CreateStream(ctx, &store.Stream{ProjectID: projectID, Name: "main"}))
	require.NoError(t, cs.CreateStream(ctx, &store.Stream{ProjectID: projectID, Name: "feature/old", Parent: "main"}))

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	overlay := func(name string, previewed time.Time) {
		st := &store.Stream{
			ProjectID: projectID, Name: name, Parent: "main", Kind: store.StreamKindOverlay,
			Properties: map[string]string{store.StreamPropertyPreviewedAt: previewed.Format(time.RFC3339)},
		}
		st.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginPreview})
		require.NoError(t, cs.CreateStream(ctx, st))
		require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, name, "a.json", []*model.Block{model.NewBlock("b1", "Hello")}))
	}
	overlay("try-idle", now.Add(-15*24*time.Hour))
	overlay("try-recent", now.Add(-13*24*time.Hour))

	w := newOverlayIdleSweeper(OverlaySweepConfig{List: cs, Delete: cs, Now: func() time.Time { return now }})
	assert.Equal(t, 1, w.SweepOnce(ctx))

	_, err = cs.GetStream(ctx, projectID, "try-idle")
	require.Error(t, err, "the idle overlay is gone")
	items, err := cs.ListItems(ctx, projectID, "try-idle")
	require.NoError(t, err)
	assert.Empty(t, items, "its content went with it")
	for _, kept := range []string{"try-recent", "feature/old", "main"} {
		_, err := cs.GetStream(ctx, projectID, kept)
		require.NoError(t, err, kept)
	}
	assert.Equal(t, 0, w.SweepOnce(ctx), "a second sweep finds nothing more")
}
