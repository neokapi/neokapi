package blockstore

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

func TestTargetOverlay_CopiedFrom(t *testing.T) {
	old := []model.Run{model.TextR("La flotte")}
	assert.True(t, TargetOverlay{Runs: old}.CopiedFrom(old))
	assert.True(t, TargetOverlay{Text: "La flotte"}.CopiedFrom(old))
	assert.False(t, TargetOverlay{Text: "Notre flotte"}.CopiedFrom(old))
	assert.False(t, TargetOverlay{Runs: old, InPlaceOf: TranslationStamp(old)}.CopiedFrom(old))
	assert.True(t, TargetOverlay{Runs: old, InPlaceOf: TranslationStamp([]model.Run{model.TextR("Flotte")})}.CopiedFrom(old))
}

// A later step without a fingerprint of its own stores the same translation. It
// stays on record what the producer made it in place of.
func TestPutTarget_KeepsWhatTheTranslationIsInPlaceOf(t *testing.T) {
	ctx := context.Background()
	sess, err := NewMemoryStore().Begin(ctx)
	require.NoError(t, err)
	b := model.NewBlock("fleet", "Our fleet")
	runs := []model.Run{model.TextR("La flotte")}
	stamp := TranslationStamp(runs)
	require.NoError(t, PutTarget(ctx, sess, b, "fr", TargetOverlay{Runs: runs, Config: "c", Source: BlockSourceStamp(b), InPlaceOf: stamp}))
	stored := func() TargetOverlay {
		o, err := sess.GetOverlay(TargetOverlayKind("fr"), OverlayKey(ctx, b.ID, b.SourceText()))
		require.NoError(t, err)
		var s TargetOverlay
		require.NoError(t, json.Unmarshal(o.Payload, &s))
		return s
	}
	require.NoError(t, PutTarget(ctx, sess, b, "fr", TargetOverlay{Runs: runs, Source: BlockSourceStamp(b)}))
	assert.Equal(t, stamp, stored().InPlaceOf)
	require.NoError(t, PutTarget(ctx, sess, b, "fr", TargetOverlay{Runs: []model.Run{model.TextR("Notre flotte")}, Source: BlockSourceStamp(b)}))
	assert.Empty(t, stored().InPlaceOf)
}
