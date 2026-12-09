package source

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// A connector saves the checkout's sync cache when it closes, and a command
// such as kapi auth claim changes one field of it. The file belongs to every
// writer on the checkout, so a field one writer did not change is saved as the
// file holds it. Each test loads two writers from the same file, lets them
// change it, closes them in turn, and reads the file.

// syncCacheFile reads the checkout's sync cache.
func (p *unwrittenProject) syncCacheFile() *bproject.SyncCache {
	return bproject.LoadSyncCache(p.conn.project.Layout)
}

// Two connectors that loaded the cache at once and changed different fields:
// both changes are in the file, whichever closes first.
func TestClose_KeepsTheSyncCacheFieldsAnotherConnectorChanged(t *testing.T) {
	p := newUnwrittenProject(t)
	first, second := p.loaded(), p.loaded()

	first.cache.DecisionsSynced = "decisions-first"
	first.cache.Files["site/en.json"] = &bproject.FileCache{Blocks: map[string]string{"title": "h-first"}}
	first.cache.WritesSent = map[string]map[string]string{"site/en.json": {"fr": "w-first"}}
	require.NoError(t, first.Close())

	second.cache.GovernanceAgreed = "governance-second"
	second.cache.Files["help/en.json"] = &bproject.FileCache{Blocks: map[string]string{"topic": "h-second"}}
	second.cache.WritesSent = map[string]map[string]string{"help/en.json": {"fr": "w-second"}}
	require.NoError(t, second.Close())

	got := p.syncCacheFile()
	assert.Equal(t, "decisions-first", got.DecisionsSynced, "the first connector's field survives the second's save")
	assert.Equal(t, "governance-second", got.GovernanceAgreed)
	assert.Equal(t, "h-first", got.Files["site/en.json"].Blocks["title"])
	assert.Equal(t, "h-second", got.Files["help/en.json"].Blocks["topic"])
	assert.Equal(t, "w-first", got.WritesSent["site/en.json"]["fr"])
	assert.Equal(t, "w-second", got.WritesSent["help/en.json"]["fr"])
}

// Two connectors that changed the same field: the one that saves later wins,
// in either order.
func TestClose_TheLaterSaveOfOneSyncCacheFieldWins(t *testing.T) {
	for _, order := range []struct{ name, first, later string }{
		{"a then b", "a", "b"},
		{"b then a", "b", "a"},
	} {
		t.Run(order.name, func(t *testing.T) {
			p := newUnwrittenProject(t)
			first, later := p.loaded(), p.loaded()
			first.cache.DecisionsSynced = order.first
			later.cache.DecisionsSynced = order.later
			require.NoError(t, first.Close())
			require.NoError(t, later.Close())
			assert.Equal(t, order.later, p.syncCacheFile().DecisionsSynced)
		})
	}
}

// The claim token, set and cleared by commands that run beside a connector.
// A connector that loaded the cache before either neither drops a token
// stored since nor puts back one the claim spent.
func TestClose_LeavesTheClaimTokenAsACommandSetIt(t *testing.T) {
	ctx := context.Background()
	t.Run("a token stored since the connector loaded is kept", func(t *testing.T) {
		p := newUnwrittenProject(t)
		conn := p.loaded()
		require.NoError(t, bproject.UpdateSyncCache(ctx, p.conn.project.Layout, func(c *bproject.SyncCache) {
			c.StoreClaimToken(conn.cache.ServerURL, conn.cache.ProjectID, "clm_new")
		}))
		conn.cache.DecisionsSynced = "d"
		require.NoError(t, conn.Close())
		assert.Equal(t, "clm_new", p.syncCacheFile().ClaimToken)
		assert.Equal(t, "d", p.syncCacheFile().DecisionsSynced)
	})
	t.Run("a token the claim spent is not put back", func(t *testing.T) {
		p := newUnwrittenProject(t)
		require.NoError(t, bproject.UpdateSyncCache(ctx, p.conn.project.Layout, func(c *bproject.SyncCache) {
			c.StoreClaimToken(p.conn.cache.ServerURL, p.conn.cache.ProjectID, "clm_spent")
		}))
		conn := p.loaded()
		require.Equal(t, "clm_spent", conn.cache.ClaimToken)
		require.NoError(t, bproject.UpdateSyncCache(ctx, p.conn.project.Layout, func(c *bproject.SyncCache) { c.ClaimToken = "" }))
		require.NoError(t, conn.Close())
		assert.Empty(t, p.syncCacheFile().ClaimToken)
	})
}
