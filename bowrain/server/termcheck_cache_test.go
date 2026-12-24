package server

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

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

// snapshotOf reads one project's terms through the cache.
func snapshotOf(t *testing.T, c *termSnapshotCache, ws string, tb terms.Store) termSnapshot {
	t.Helper()
	snap, err := c.snapshot(t.Context(), termSnapshotKey(ws, "p"), tb)
	require.NoError(t, err)
	return snap
}

// revisionedTestStore is a store with one concept, which takes about size bytes.
func revisionedTestStore(t *testing.T, id string, size int) *revisionedTestTerms {
	t.Helper()
	tb := &revisionedTestTerms{testTermStore: &testTermStore{terms.NewInMemoryStore()}, revision: "r1"}
	c := termConcept("c-"+id, id)
	c.Definition = strings.Repeat("a", size)
	require.NoError(t, tb.AddConcept(t.Context(), c))
	return tb
}

// TestTermSnapshotCache_ReadsTheTermsOncePerRevision pins that the term gate
// reads a workspace's whole terms once for each revision they are at. A call
// at the revision it read reuses the snapshot, and a call after a write reads
// the terms again and sees the write. A failed read is not kept, and a store
// that names no revision is read every time.
func TestTermSnapshotCache_ReadsTheTermsOncePerRevision(t *testing.T) {
	ctx := t.Context()
	tb := revisionedTestStore(t, "kapi", 0)
	var c termSnapshotCache

	snap1 := snapshotOf(t, &c, "ws", tb)
	require.NotNil(t, snap1.terms)
	snap2 := snapshotOf(t, &c, "ws", tb)
	assert.Same(t, snap1.terms, snap2.terms, "the same revision reuses the snapshot")
	assert.Equal(t, snap1.fp, snap2.fp)
	assert.Equal(t, 1, tb.reads, "the terms are read once for the revision")

	require.NoError(t, tb.AddConcept(ctx, termConcept("c-shop", "shop")))
	tb.revision = "r2"
	snap3 := snapshotOf(t, &c, "ws", tb)
	assert.Equal(t, 2, tb.reads, "a new revision reads the terms again")
	assert.NotEqual(t, snap1.fp, snap3.fp, "and the digest names the write")
	assert.Len(t, snap3.terms.Shared(), 2)

	tb.revision = "r3"
	tb.failRead = true
	_, err := c.snapshot(ctx, termSnapshotKey("ws", "p"), tb)
	require.Error(t, err, "a failed read is no empty set of terms")
	tb.failRead = false
	snap5 := snapshotOf(t, &c, "ws", tb)
	assert.NotNil(t, snap5.terms, "and is not kept: the next call reads again")
	assert.Equal(t, 4, tb.reads)

	tb.revision = ""
	snapshotOf(t, &c, "ws", tb)
	snapshotOf(t, &c, "ws", tb)
	assert.Equal(t, 6, tb.reads, "a store with no revision recorded yet is read every time")

	other := revisionedTestStore(t, "other", 0)
	other.revision = "r3"
	held := snapshotOf(t, &c, "ws-other", other).terms.Shared()
	require.Len(t, held, 1, "a revision is kept per workspace")
	assert.Equal(t, "c-other", held[0].ID)
}

// keptTerms is the workspaces whose terms c keeps, in order.
func keptTerms(t *testing.T, c *termSnapshotCache) (names []string) {
	t.Helper()
	c.kept.mu.Lock()
	defer c.kept.mu.Unlock()
	size := 0
	for key, set := range c.kept.sets {
		names, size = append(names, key.workspace), size+set.size
	}
	assert.Equal(t, size, c.kept.size)
	assert.LessOrEqual(t, size, maxKeptTerms)
	slices.Sort(names)
	return names
}

// A snapshot is dropped once its workspace's revision reads empty or cannot be
// read.
func TestTermSnapshotCache_KeepsNothingWithoutARevision(t *testing.T) {
	var c termSnapshotCache
	tb := revisionedTestStore(t, "ws", 0)
	snapshotOf(t, &c, "ws", tb)
	require.Equal(t, []string{"ws"}, keptTerms(t, &c))
	tb.revision = ""
	snapshotOf(t, &c, "ws", tb)
	assert.Empty(t, keptTerms(t, &c), "a workspace whose terms name no revision keeps nothing")

	tb.revision = "r2"
	snapshotOf(t, &c, "ws", tb)
	require.Equal(t, []string{"ws"}, keptTerms(t, &c))
	tb.failRevision = true
	assert.NotNil(t, snapshotOf(t, &c, "ws", tb).terms, "the call still reads the terms")
	assert.Empty(t, keptTerms(t, &c), "a revision that cannot be read keeps nothing")
}

// The terms a server keeps stay under a number of bytes. The project longest
// without a check makes room for another, and terms nobody checks by go.
func TestTermSnapshotCache_StaysUnderItsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c termSnapshotCache
		sizes := map[string]int{"whole share": maxKeptTermsOf - 1<<10}
		stores := map[string]*revisionedTestTerms{}
		check := func(ws string) (reads int) {
			t.Helper()
			if stores[ws] == nil {
				stores[ws] = revisionedTestStore(t, ws, cmp.Or(sizes[ws], maxKeptTerms/4-1<<10))
			}
			before := stores[ws].reads
			assert.NotNil(t, snapshotOf(t, &c, ws, stores[ws]).terms)
			time.Sleep(time.Minute)
			return stores[ws].reads - before
		}
		for _, ws := range []string{"a", "b", "c", "d"} {
			assert.Equal(t, 1, check(ws))
		}
		assert.Equal(t, []string{"a", "b", "c", "d"}, keptTerms(t, &c))
		assert.Zero(t, check("a"))
		assert.Equal(t, 1, check("e"))
		assert.Equal(t, []string{"a", "c", "d", "e"}, keptTerms(t, &c), "b was longest without a check")
		assert.Equal(t, 1, check("b"), "and its terms are read again on its next one")
		assert.Zero(t, check("a"))
		assert.Equal(t, 1, check("whole share"))
		assert.Equal(t, []string{"a", "b", "whole share"}, keptTerms(t, &c), "it is kept, in the place of the two longest without a check")
		assert.Zero(t, check("whole share"))
		assert.Zero(t, check("a"))

		time.Sleep(keptTermsFor - 90*time.Second)
		synctest.Wait()
		assert.Equal(t, []string{"a"}, keptTerms(t, &c), "nobody checked by the others")
		time.Sleep(time.Minute)
		synctest.Wait()
		assert.Empty(t, keptTerms(t, &c))
	})
}

// A project with more terms than its share is checked by all of them, read for
// each check. It takes nobody's place, and the log says it once: again only when
// the terms have fitted in between.
func TestTermSnapshotCache_TermsOverTheShareOfAProject(t *testing.T) {
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	said := func() int {
		defer log.Reset()
		return strings.Count(log.String(), "too large to keep")
	}

	var c termSnapshotCache
	small, large := revisionedTestStore(t, "small", 0), revisionedTestStore(t, "large", maxKeptTermsOf)
	snapshotOf(t, &c, "small", small)
	for range 3 {
		held := snapshotOf(t, &c, "large", large).terms.Shared()
		require.Len(t, held, 1)
		assert.Equal(t, "c-large", held[0].ID)
	}
	assert.Equal(t, 3, large.reads)
	assert.Equal(t, []string{"small"}, keptTerms(t, &c))
	assert.Equal(t, 1, said())

	resize := func(revision string, size int) {
		concept := termConcept("c-large", "large")
		concept.Definition = strings.Repeat("a", size)
		large.testTermStore = &testTermStore{terms.NewInMemoryStore()}
		require.NoError(t, large.AddConcept(t.Context(), concept))
		large.revision = revision
		snapshotOf(t, &c, "large", large)
	}
	resize("r2", 0)
	assert.Equal(t, []string{"large", "small"}, keptTerms(t, &c))
	assert.Zero(t, said())
	resize("r3", maxKeptTermsOf)
	assert.Equal(t, []string{"small"}, keptTerms(t, &c), "nothing old is left of terms that no longer fit")
	assert.Equal(t, 1, said())
}

// Checks that ask for the same terms at the same time wait for one read, also
// where the terms are too large to keep.
func TestTermSnapshotCache_ChecksShareOneRead(t *testing.T) {
	for name, size := range map[string]int{"kept": 0, "too large to keep": maxKeptTermsOf} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tb := &slowTerms{revisionedTestStore(t, "ws", size)}
				var c termSnapshotCache
				var all sync.WaitGroup
				got := make([]termSnapshot, 5)
				for i := range got {
					all.Go(func() { got[i], _ = c.snapshot(t.Context(), termSnapshotKey("ws", "p"), tb) })
				}
				all.Wait()
				assert.Equal(t, 1, tb.reads)
				for _, snap := range got {
					require.NotNil(t, snap.terms)
					assert.Same(t, got[0].terms, snap.terms)
				}
			})
		})
	}
}

// slowTerms takes a second to read.
type slowTerms struct{ *revisionedTestTerms }

func (s *slowTerms) Concepts(ctx context.Context) ([]termtypes.Concept, error) {
	time.Sleep(time.Second)
	return s.revisionedTestTerms.Concepts(ctx)
}

// Gates read the terms that are kept, and make no copy of them.
func TestTermGate_ReadsTheKeptTermsInPlace(t *testing.T) {
	var c termSnapshotCache
	tb := revisionedTestStore(t, "kapi", 0)
	one, another := newTermGate("en", snapshotOf(t, &c, "ws", tb)), newTermGate("en", snapshotOf(t, &c, "ws", tb))
	require.Len(t, one.concepts, 1)
	assert.Same(t, &one.concepts[0], &another.concepts[0])
}
