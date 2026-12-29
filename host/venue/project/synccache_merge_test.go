package project

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreproj "github.com/neokapi/neokapi/core/project"
)

// syncCacheLayout is a checkout with no sync cache yet.
func syncCacheLayout(t *testing.T) coreproj.Layout {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kapi.yaml"), []byte("version: v1\n"), 0o644))
	layout, err := coreproj.ResolveLayout(dir)
	require.NoError(t, err)
	return layout
}

// destination is a cache for one server project.
func destination() *SyncCache {
	c := newEmptySyncCache()
	c.ServerURL = "https://bowrain.example"
	c.ProjectID = "p1"
	return c
}

// Each field of the sync cache, set by a writer that loaded the cache before
// another writer changed a different field. Both changes survive the merge.
func TestMergeSyncCache_KeepsWhatAnotherWriterChanged(t *testing.T) {
	meta := &CachedProjectMeta{TargetLanguages: []string{"nb"}, FetchedAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	for _, field := range []struct {
		name   string
		change func(*SyncCache)
		check  func(*testing.T, *SyncCache)
	}{
		{"files", func(c *SyncCache) { c.Files["b.json"] = &FileCache{Blocks: map[string]string{"k": "h2"}} },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, "h2", c.Files["b.json"].Blocks["k"]) }},
		{"decisions_synced", func(c *SyncCache) { c.DecisionsSynced = "d2" },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, "d2", c.DecisionsSynced) }},
		{"governance_agreed", func(c *SyncCache) { c.GovernanceAgreed, c.GovernanceHead = "g2", "h2" },
			func(t *testing.T, c *SyncCache) {
				assert.Equal(t, "g2", c.GovernanceAgreed)
				assert.Equal(t, "h2", c.GovernanceHead)
			}},
		{"writes_sent", func(c *SyncCache) { c.WritesSent = map[string]map[string]string{"b.json": {"nb": "w2"}} },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, "w2", c.WritesSent["b.json"]["nb"]) }},
		{"translations_read", func(c *SyncCache) { c.TranslationsRead = map[string]map[string]string{"main": {"nb.json": "d2"}} },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, "d2", c.TranslationsRead["main"]["nb.json"]) }},
		{"claim_token set", func(c *SyncCache) { c.ClaimToken = "clm_new" },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, "clm_new", c.ClaimToken) }},
		{"server_meta", func(c *SyncCache) { c.ServerMeta = meta },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, meta.TargetLanguages, c.ServerMeta.TargetLanguages) }},
		{"server_context", func(c *SyncCache) { c.ServerContext = map[string]ServerCollection{"docs": {Owner: "workspace"}} },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, "workspace", c.ServerContext["docs"].Owner) }},
		{"active_stream", func(c *SyncCache) { c.ActiveStream = "release" },
			func(t *testing.T, c *SyncCache) { assert.Equal(t, "release", c.ActiveStream) }},
		{"unwritten", func(c *SyncCache) {
			c.Unwritten = map[string][]HeldEdition{"main": {{File: "b.json", Key: "k", Language: "nb"}}}
		},
			func(t *testing.T, c *SyncCache) { assert.Len(t, c.Unwritten["main"], 1) }},
		{"concept_baseline", func(c *SyncCache) { c.ConceptBaseline = &ConceptBaseline{} },
			func(t *testing.T, c *SyncCache) { assert.NotNil(t, c.ConceptBaseline) }},
	} {
		t.Run(field.name, func(t *testing.T) {
			read := destination()
			read.Files["a.json"] = &FileCache{Blocks: map[string]string{"k": "h0"}}
			read.ClaimToken = "clm_old"

			// Another writer changed the field and saved.
			file := read.Clone()
			field.change(file)

			// This writer changed a file's hashes only.
			held := read.Clone()
			held.Files["a.json"] = &FileCache{Blocks: map[string]string{"k": "h1"}}

			got := MergeSyncCache(read, held, file)
			field.check(t, got)
			assert.Equal(t, "h1", got.Files["a.json"].Blocks["k"], "this writer's own change is saved too")
		})
	}
}

// The claim token's two cases: a token another writer stored after this one
// read the cache is kept, and a token another writer cleared once the project
// was claimed stays cleared.
func TestMergeSyncCache_ClaimToken(t *testing.T) {
	t.Run("a token stored since this writer read is kept", func(t *testing.T) {
		read := destination()
		file := read.Clone()
		file.ClaimToken = "clm_new"
		held := read.Clone()
		held.LastSync = time.Now().UTC()
		assert.Equal(t, "clm_new", MergeSyncCache(read, held, file).ClaimToken)
	})
	t.Run("a spent token is not put back", func(t *testing.T) {
		read := destination()
		read.ClaimToken = "clm_spent"
		file := read.Clone()
		file.ClaimToken = ""
		held := read.Clone()
		held.DecisionsSynced = "d1"
		got := MergeSyncCache(read, held, file)
		assert.Empty(t, got.ClaimToken)
		assert.Equal(t, "d1", got.DecisionsSynced)
	})
	t.Run("a token this writer cleared is cleared", func(t *testing.T) {
		read := destination()
		read.ClaimToken = "clm_spent"
		file := read.Clone()
		held := read.Clone()
		held.ClaimToken = ""
		assert.Empty(t, MergeSyncCache(read, held, file).ClaimToken)
	})
}

// Two writers that changed one field: the one that saves later wins, for a
// field and for a map entry alike.
func TestMergeSyncCache_TheLaterSaveOfOneFieldWins(t *testing.T) {
	read := destination()
	read.DecisionsSynced = "d0"
	read.Files["a.json"] = &FileCache{Blocks: map[string]string{"k": "h0"}}

	file := read.Clone()
	file.DecisionsSynced = "d-first"
	file.Files["a.json"] = &FileCache{Blocks: map[string]string{"k": "h-first"}}

	held := read.Clone()
	held.DecisionsSynced = "d-later"
	held.Files["a.json"] = &FileCache{Blocks: map[string]string{"k": "h-later"}}

	got := MergeSyncCache(read, held, file)
	assert.Equal(t, "d-later", got.DecisionsSynced)
	assert.Equal(t, "h-later", got.Files["a.json"].Blocks["k"])
}

// A map entry this writer removed is removed; one another writer removed
// stays removed.
func TestMergeSyncCache_RemovedEntries(t *testing.T) {
	read := destination()
	read.Files["a.json"] = &FileCache{}
	read.Files["b.json"] = &FileCache{}

	file := read.Clone()
	delete(file.Files, "b.json")
	held := read.Clone()
	delete(held.Files, "a.json")

	got := MergeSyncCache(read, held, file)
	assert.Empty(t, got.Files)
}

// The time of the last sync only reports: the later of the two is saved.
func TestMergeSyncCache_KeepsTheLaterSyncTime(t *testing.T) {
	earlier := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	read := destination()
	file := read.Clone()
	file.LastSync = earlier.Add(time.Hour)
	held := read.Clone()
	held.LastSync = earlier
	assert.True(t, MergeSyncCache(read, held, file).LastSync.Equal(earlier.Add(time.Hour)))

	held.LastSync = earlier.Add(2 * time.Hour)
	assert.True(t, MergeSyncCache(read, held, file).LastSync.Equal(earlier.Add(2*time.Hour)))
}

// A relink moves the cache to another server project. The writer that made
// it saves its cache whole; a writer that did not leaves the file as the
// relink wrote it.
func TestMergeSyncCache_Relink(t *testing.T) {
	read := destination()
	read.Files["a.json"] = &FileCache{}
	read.ClaimToken = "clm_old"

	relinked := newEmptySyncCache()
	relinked.ServerURL = "https://other.example"
	relinked.ProjectID = "p2"

	t.Run("by this writer", func(t *testing.T) {
		got := MergeSyncCache(read, relinked, read.Clone())
		assert.Equal(t, "p2", got.ProjectID)
		assert.Empty(t, got.Files, "nothing the old destination confirmed")
		assert.Empty(t, got.ClaimToken)
	})
	t.Run("by another writer", func(t *testing.T) {
		held := read.Clone()
		held.Files["b.json"] = &FileCache{}
		got := MergeSyncCache(read, held, relinked)
		assert.Equal(t, "p2", got.ProjectID)
		assert.Empty(t, got.Files, "what this writer holds describes the project the checkout left")
	})
}

// Writers that set one field each, at once, through UpdateSyncCache: every
// change is in the file, because each loads under the lock what the last save
// wrote.
func TestUpdateSyncCache_ConcurrentWritersKeepEveryChange(t *testing.T) {
	layout := syncCacheLayout(t)
	require.NoError(t, destination().Save(layout))

	const writers = 8
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			assert.NoError(t, UpdateSyncCache(context.Background(), layout, func(c *SyncCache) {
				if c.WritesSent == nil {
					c.WritesSent = map[string]map[string]string{}
				}
				c.WritesSent[fmt.Sprintf("item-%d", i)] = map[string]string{"nb": "w"}
			}))
		})
	}
	wg.Wait()
	assert.Len(t, LoadSyncCache(layout).WritesSent, writers)
}

// The file is written to a temporary file and renamed into place, owner-only.
func TestSyncCacheSave_IsStagedAndOwnerOnly(t *testing.T) {
	layout := syncCacheLayout(t)
	c := destination()
	c.ClaimToken = "clm_x"
	require.NoError(t, c.Save(layout))

	info, err := os.Stat(SyncCachePathFor(layout))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	entries, err := os.ReadDir(filepath.Dir(SyncCachePathFor(layout)))
	require.NoError(t, err)
	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp", "no temporary file is left behind")
	}
	assert.Equal(t, "clm_x", LoadSyncCache(layout).ClaimToken)
}

// A map that neither the read nor the held cache has, and a file that holds
// one, merges without a panic and keeps the file's.
func TestMergeSyncCache_NilMaps(t *testing.T) {
	read, held, file := destination(), destination(), destination()
	file.WritesSent = map[string]map[string]string{"a": {"nb": "w"}}
	assert.Equal(t, "w", MergeSyncCache(read, held, file).WritesSent["a"]["nb"])
	held.WritesSent = map[string]map[string]string{"b": {"nb": "w"}}
	assert.Len(t, MergeSyncCache(read, held, destination()).WritesSent, 1)
}
