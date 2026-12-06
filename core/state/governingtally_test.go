package state_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/state"
)

// GoverningTallies groups what applies in the checkout by document, variant,
// review state and the basis UnitState.GoverningBasis reads: an approval's
// fingerprint, otherwise the producer's stamp.
func TestGoverningTallies(t *testing.T) {
	dir := t.TempDir()
	w, err := state.OpenWork(t.Context(), filepath.Join(dir, "work.db"), filepath.Join(dir, "committed.json"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = w.Close() })

	put := func(unit, review, governing, stamp string) {
		t.Helper()
		status := model.TargetStatusTranslated
		if review == "approved" {
			status = model.TargetStatusEstablished
		}
		require.NoError(t, w.Put(t.Context(), state.UnitState{
			Scope: "doc", Unit: unit, Variant: model.EditionKey{Locale: "nb"},
			Status: status, Decision: state.Decision{ReviewState: review},
			ContentHash: "s" + unit, TargetHash: "t" + unit,
			GoverningFingerprint: governing, Origin: model.Origin{ContextFingerprint: stamp},
		}))
	}
	put("u1", "approved", "F", "old")
	put("u2", "approved", "F", "")
	put("u3", "approved", "", "S")
	put("u4", "rejected", "", "S")
	// A later entry at the same pairing is the one in force.
	put("u1", "approved", "G", "old")

	got, err := w.GoverningTallies(t.Context())
	require.NoError(t, err)
	byKey := map[[2]string]int{}
	for _, g := range got {
		assert.Equal(t, "doc", g.Scope)
		assert.Equal(t, model.LocaleID("nb"), g.Variant.Locale)
		byKey[[2]string{g.ReviewState, g.Basis}] += g.Count
	}
	assert.Equal(t, map[[2]string]int{
		{"approved", "F"}: 1,
		{"approved", "G"}: 1,
		// An approval that recorded no fingerprint reads through to the stamp.
		{"approved", "S"}: 1,
		{"rejected", "S"}: 1,
	}, byKey)
}
