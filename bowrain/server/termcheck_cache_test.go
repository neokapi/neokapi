package server

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// revisionedTestTerms is a terms store that names a revision, as the
// PostgreSQL store does, and counts the times its whole terms are read.
type revisionedTestTerms struct {
	*testTermStore
	revision     string
	reads        int
	failRead     bool
	failRevision bool
}

func (r *revisionedTestTerms) Revision(context.Context) (string, error) {
	if r.failRevision {
		return "", errors.New("the revision is unreadable")
	}
	return r.revision, nil
}

func (r *revisionedTestTerms) Concepts(ctx context.Context) ([]termtypes.Concept, error) {
	r.reads++
	if r.failRead {
		return nil, errors.New("the terms are unreadable")
	}
	return r.testTermStore.Concepts(ctx)
}

func termConcept(id, text string) termtypes.Concept {
	return termtypes.Concept{ID: id, Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{{Text: text, Locale: "en", Status: model.TermPreferred}}}
}

// TestTermSnapshotCache_ReadsTheTermsOncePerRevision pins that the term gate
// reads a workspace's whole terms once for each revision they are at. A call
// at the revision it read reuses the snapshot, and a call after a write reads
// the terms again and sees the write. A failed read is not kept, and a store
// that names no revision is read every time.
func TestTermSnapshotCache_ReadsTheTermsOncePerRevision(t *testing.T) {
	ctx := t.Context()
	tb := &revisionedTestTerms{testTermStore: &testTermStore{terms.NewInMemoryStore()}, revision: "r1"}
	require.NoError(t, tb.AddConcept(ctx, termConcept("c-kapi", "kapi")))
	var c termSnapshotCache

	snap1, fp1 := c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	require.NotNil(t, snap1)
	snap2, fp2 := c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	assert.Same(t, snap1, snap2, "the same revision reuses the snapshot")
	assert.Equal(t, fp1, fp2)
	assert.Equal(t, 1, tb.reads, "the terms are read once for the revision")

	require.NoError(t, tb.AddConcept(ctx, termConcept("c-shop", "shop")))
	tb.revision = "r2"
	snap3, fp3 := c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	assert.Equal(t, 2, tb.reads, "a new revision reads the terms again")
	assert.NotEqual(t, fp1, fp3, "and the digest names the write")
	all, err := snap3.Concepts(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 2)

	tb.revision = "r3"
	tb.failRead = true
	snap4, fp4 := c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	assert.Nil(t, snap4, "a failed read governs nothing")
	assert.Empty(t, fp4)
	tb.failRead = false
	snap5, _ := c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	assert.NotNil(t, snap5, "and is not kept: the next call reads again")
	assert.Equal(t, 4, tb.reads)

	tb.revision = ""
	c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	assert.Equal(t, 6, tb.reads, "a store with no revision recorded yet is read every time")

	other := &revisionedTestTerms{testTermStore: &testTermStore{terms.NewInMemoryStore()}, revision: "r3"}
	require.NoError(t, other.AddConcept(ctx, termConcept("c-other", "other")))
	snapOther, _ := c.snapshot(ctx, termSnapshotKey("ws-other", "p"), other)
	otherAll, err := snapOther.Concepts(ctx)
	require.NoError(t, err)
	require.Len(t, otherAll, 1, "a revision is kept per workspace")
	assert.Equal(t, "c-other", otherAll[0].ID)
}

// TestTermSnapshotCache_KeepsABoundedSetOfWorkspaces pins what the cache
// holds on to: a snapshot is dropped once its workspace's revision reads
// empty or cannot be read, and past termSnapshotWorkspaces workspaces the one
// used least recently makes room.
func TestTermSnapshotCache_KeepsABoundedSetOfWorkspaces(t *testing.T) {
	ctx := t.Context()
	store := func(t *testing.T, id string) *revisionedTestTerms {
		tb := &revisionedTestTerms{testTermStore: &testTermStore{terms.NewInMemoryStore()}, revision: "r1"}
		require.NoError(t, tb.AddConcept(ctx, termConcept("c-"+id, id)))
		return tb
	}
	kept := func(c *termSnapshotCache, ws string) bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, ok := c.byWS[termSnapshotKey(ws, "p")]
		return ok
	}

	t.Run("a revision that reads empty or fails drops the snapshot", func(t *testing.T) {
		var c termSnapshotCache
		tb := store(t, "ws")
		c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
		require.True(t, kept(&c, "ws"))
		tb.revision = ""
		c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
		assert.False(t, kept(&c, "ws"), "a workspace whose terms name no revision keeps nothing")

		tb.revision = "r2"
		c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
		require.True(t, kept(&c, "ws"))
		tb.failRevision = true
		snap, _ := c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
		assert.NotNil(t, snap, "the call still reads the terms")
		assert.False(t, kept(&c, "ws"), "a revision that cannot be read keeps nothing")
	})

	t.Run("the workspace used least recently makes room", func(t *testing.T) {
		var c termSnapshotCache
		stores := map[string]*revisionedTestTerms{}
		for i := range termSnapshotWorkspaces {
			ws := fmt.Sprintf("ws-%02d", i)
			stores[ws] = store(t, ws)
			c.snapshot(ctx, termSnapshotKey(ws, "p"), stores[ws])
		}
		c.snapshot(ctx, termSnapshotKey("ws-00", "p"), stores["ws-00"])
		stores["ws-new"] = store(t, "ws-new")
		c.snapshot(ctx, termSnapshotKey("ws-new", "p"), stores["ws-new"])

		c.mu.Lock()
		held := len(c.byWS)
		c.mu.Unlock()
		assert.Equal(t, termSnapshotWorkspaces, held, "the cache holds no more than its bound")
		assert.True(t, kept(&c, "ws-00"), "a workspace used again stays")
		assert.True(t, kept(&c, "ws-new"))
		assert.False(t, kept(&c, "ws-01"), "the workspace used least recently went")

		reads := stores["ws-01"].reads
		c.snapshot(ctx, termSnapshotKey("ws-01", "p"), stores["ws-01"])
		assert.Equal(t, reads+1, stores["ws-01"].reads, "and reads its terms again on its next call")
		reads = stores["ws-00"].reads
		c.snapshot(ctx, termSnapshotKey("ws-00", "p"), stores["ws-00"])
		assert.Equal(t, reads, stores["ws-00"].reads, "while a kept workspace reads only its revision")
	})
}
