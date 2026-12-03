package host

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/reconcile"
)

// A path the document index does not name is asked of the store alone: a
// run over many units with no translation file reads the index once.
func TestKeptDocKeys_ReadTheIndexOnce(t *testing.T) {
	root, newApp := lookCacheProject(t)
	app := newApp()
	keys := app.keptDocKeysFor(root)
	before := documentIndexReads.Load()
	for _, ref := range []string{"docs/a.json", "docs/b.json", "docs/c.json", "docs/a.json"} {
		assert.Equal(t, reconcile.DocumentKeyFor(ref), keys.key(t.Context(), ref))
	}
	assert.Equal(t, int64(1), documentIndexReads.Load()-before, "the index is read once")
}
