package projector_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/storage"
	"github.com/neokapi/neokapi/memory"
)

// Callers can discover extra methods with a type assertion. A view keeps
// optional reads such as version history and hides direct database access.
func TestViewsHideBackendWrites(t *testing.T) {
	_, _, db := open(t)
	tb, mem, voice := projector.TermsView(db), projector.MemoryView(db), projector.VoiceView(db)
	type database interface{ DB() *storage.DB }
	for _, view := range []any{tb, mem, voice} {
		_, ok := view.(database)
		assert.False(t, ok, "%T exposes the shared database", view)
	}
	_, ok := tb.(interface {
		DeleteShadowConcepts(context.Context, string) error
	})
	assert.False(t, ok)
	_, ok = mem.(memory.BulkReplacer)
	assert.False(t, ok)
	_, ok = mem.(memory.SearchIndexRebuilder)
	assert.False(t, ok)
	_, ok = voice.(interface {
		DeleteSurface(context.Context, string) error
	})
	assert.False(t, ok)

	assert.Implements(t, (*memory.VersionReader)(nil), mem)
	assert.Implements(t, (*profile.BlockScoreReader)(nil), voice)
}

func TestVoiceViewRefusesWrites(t *testing.T) {
	_, _, db := open(t)
	v := projector.VoiceView(db)
	ctx := t.Context()
	require.ErrorIs(t, v.CreateProfileTag(ctx, &profile.ProfileTag{}), projector.ErrReadOnlyView)
	require.ErrorIs(t, v.DeleteProfileTag(ctx, "docs", "live"), projector.ErrReadOnlyView)
	require.ErrorIs(t, v.StoreScore(ctx, &profile.StoredScore{}), projector.ErrReadOnlyView)
	require.ErrorIs(t, v.StoreCorrection(ctx, &profile.Correction{}), projector.ErrReadOnlyView)
	require.ErrorIs(t, v.RecordRuleDecision(ctx, &profile.RuleDecision{}), projector.ErrReadOnlyView)
}

func TestClosingViewsLeavesTheProjectOpen(t *testing.T) {
	p, _, db := open(t)
	ctx := t.Context()
	require.NoError(t, p.Terms().AddConcept(ctx, concept("widget", "widget", model.TermPreferred)))
	require.NoError(t, projector.TermsView(db).Close())
	require.NoError(t, projector.MemoryView(db).Close())
	require.NoError(t, projector.VoiceView(db).Close())
	_, found, err := p.Terms().GetConcept(ctx, "widget")
	require.NoError(t, err)
	assert.True(t, found)
}
