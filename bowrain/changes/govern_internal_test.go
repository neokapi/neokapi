package changes

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// When the approved wording the job read cannot be read back, nothing of the
// block's draft lands: the block keeps what the job read.
func TestGovernDrafts_AnUnreadableApprovedTranslationKeepsTheBlock(t *testing.T) {
	b := model.NewBlock("b1", "Hello")
	b.SetTargetText("fr", "Bonjour")
	b.SetEditionStatus(model.Variant("fr"), model.Status(model.TargetStatusEstablished))
	before := Snapshot(b, "en")
	snap := before.editions[model.Variant("fr")]
	snap.runs = []byte("not json")
	before.editions[model.Variant("fr")] = snap

	after := model.NewBlock("b1", "Hello")
	after.SetTargetText("fr", "Salut")
	after.SetTargetText("de", "Hallo")
	out, kept := governDrafts([]Draft{{Doc: "a.json", Before: before, After: after}})
	assert.Empty(t, out, "no part of the draft lands")
	require.Len(t, kept, 1)
	assert.Equal(t, "fr", kept[0].Edition)
	assert.True(t, kept[0].Kept)
}
