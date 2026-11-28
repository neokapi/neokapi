package source

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/ref/refcache"
	bowrainconn "github.com/neokapi/neokapi/core/venue/connector"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// A connector saves the checkout's ref file when it closes. The file belongs
// to every connector on the checkout, so a field this one did not change is
// saved as the file holds it, and a field it changed is saved by that field's
// rule. Each test loads a connector, lets another writer move the file on,
// closes the first, and reads the file.

// refFile reads the checkout's ref file.
func (p *unwrittenProject) refFile() *refcache.Cache {
	return refcache.Load(p.conn.project.Layout, p.conn.refs.ServerURL, p.conn.refs.ProjectID)
}

// writeRefFile changes the checkout's ref file the way another connector's
// save does.
func (p *unwrittenProject) writeRefFile(t *testing.T, change func(*refcache.Cache)) {
	t.Helper()
	file := p.refFile()
	change(file)
	require.NoError(t, file.Save(p.conn.project.Layout))
}

// loaded is a connector that read the checkout's state as it is now.
func (p *unwrittenProject) loaded() *BowrainSourceConnector {
	return p.second(bproject.LoadSyncCache(p.conn.project.Layout))
}

// Each governance identity names the state this checkout last saw the venue
// hold: a push asserts context and decisions and is refused when they moved,
// and the terms identity says whether the terms snapshot is still current. A
// closing connector that puts an older one back makes the next push fail, or
// the next terms pull repeat, until a pull records the current one again.
func TestClose_KeepsAGovernanceIdentityAnotherConnectorRecorded(t *testing.T) {
	for _, component := range ref.GovernanceComponents() {
		t.Run(string(component), func(t *testing.T) {
			p := newUnwrittenProject(t)
			p.writeRefFile(t, func(f *refcache.Cache) { f.SetIdentity("main", component, "older") })
			older := p.loaded()

			p.writeRefFile(t, func(f *refcache.Cache) { f.SetIdentity("main", component, "newer") })
			require.NoError(t, older.Close())

			assert.Equal(t, "newer", p.refFile().Ref("main").Identity(component),
				"the identity another connector recorded is still in the file")
		})
	}
}

// An identity this connector recorded itself is saved, beside the ones it did
// not touch as the file holds them. An identity has no order, so the value a
// connector took from its own contact with the venue stands. A wrong one costs
// a refused push or a repeated pull, and never an accepted write: the venue
// compares what a push asserts with what it holds.
func TestClose_SavesTheIdentityItRecordedItself(t *testing.T) {
	p := newUnwrittenProject(t)
	p.writeRefFile(t, func(f *refcache.Cache) {
		f.Record("main", ref.Ref{Context: "c-older", Terms: "t-older", Decisions: "d-older"})
	})
	older := p.loaded()

	p.writeRefFile(t, func(f *refcache.Cache) {
		f.Record("main", ref.Ref{Context: "c-newer", Terms: "t-other", Decisions: "d-newer"})
	})
	older.ObserveTermsRef("t-mine")
	require.NoError(t, older.Close())

	got := p.refFile().Ref("main")
	assert.Equal(t, "t-mine", got.Terms, "the terms identity this connector observed")
	assert.Equal(t, "c-newer", got.Context, "the context identity the file held")
	assert.Equal(t, "d-newer", got.Decisions, "the decisions identity the file held")
}

// The time of the last contact only reports. The later of the two is saved, so
// a connector that reached the venue earlier does not move the report back.
func TestClose_KeepsTheLaterTimeOfContact(t *testing.T) {
	p := newUnwrittenProject(t)
	earlier := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	later := earlier.Add(3 * time.Hour)
	p.writeRefFile(t, func(f *refcache.Cache) { f.Touch(earlier) })
	older := p.loaded()

	p.writeRefFile(t, func(f *refcache.Cache) { f.Touch(later) })
	require.NoError(t, older.Close())
	assert.True(t, p.refFile().ObservedAt.Equal(later), "the file's later time stands: %s", p.refFile().ObservedAt)

	touched := p.loaded()
	touched.refs.Touch(later.Add(time.Hour))
	require.NoError(t, touched.Close())
	assert.True(t, p.refFile().ObservedAt.Equal(later.Add(time.Hour)), "a connector's own later contact is saved")
}

// The store id says which project store the positions describe. A connector
// that bound none saves the one the file holds: putting an older id back
// would make the next pull take the store for a new one and replay the feed.
func TestClose_KeepsTheStoreAnotherConnectorBound(t *testing.T) {
	p := newUnwrittenProject(t)
	older := p.loaded()

	p.writeRefFile(t, func(f *refcache.Cache) {
		f.BindStore("store-1")
		f.Consume("main", 42)
	})
	require.NoError(t, older.Close())

	assert.Equal(t, "store-1", p.refFile().StoreID)
	assert.Equal(t, int64(42), p.refFile().Ref("main").Content)
}

// A connector works on one stream. The refs of the other streams are saved as
// the file holds them.
func TestClose_KeepsAnotherStreamsRef(t *testing.T) {
	p := newUnwrittenProject(t)
	p.writeRefFile(t, func(f *refcache.Cache) {
		f.Consume("release", 5)
		f.SetIdentity("release", ref.ComponentContext, "older")
	})
	older := p.loaded()

	p.writeRefFile(t, func(f *refcache.Cache) {
		f.Consume("release", 90)
		f.SetIdentity("release", ref.ComponentContext, "newer")
		f.Consume("hotfix", 3)
	})
	require.NoError(t, older.Close())

	assert.Equal(t, ref.Ref{Content: 90, Context: "newer"}, p.refFile().Ref("release"))
	assert.Equal(t, int64(3), p.refFile().Ref("hotfix").Content, "a stream first recorded since this connector loaded")
}

// A pull reads the file again once it holds the sync lock, and saves what it
// did on top of that. An identity another connector recorded while this one
// waited is still there after the pull, unless the pull's own answer from the
// venue replaced it.
func TestPull_KeepsTheTermsIdentityAnotherConnectorRecorded(t *testing.T) {
	p := newUnwrittenProject(t)
	p.serve(t, "faq/en.json", map[string]string{"why": "Pourquoi donc ?"})
	older := p.loaded()

	p.writeRefFile(t, func(f *refcache.Cache) { f.SetIdentity("main", ref.ComponentTerms, "newer") })
	_, err := older.Pull(context.Background(), bowrainconn.PullOptions{})
	require.NoError(t, err)

	assert.Equal(t, "newer", p.refFile().Ref("main").Terms)
}

// The terms snapshot in the sync cache belongs with the terms identity. A
// connector that pulled no terms saves the snapshot the cache file holds.
func TestClose_KeepsTheTermsSnapshotAnotherConnectorPulled(t *testing.T) {
	p := newUnwrittenProject(t)
	older := p.loaded()

	cache := bproject.LoadSyncCache(p.conn.project.Layout)
	cache.ConceptBaseline = &bproject.ConceptBaseline{}
	require.NoError(t, cache.Save(p.conn.project.Layout))
	p.writeRefFile(t, func(f *refcache.Cache) { f.SetIdentity("main", ref.ComponentTerms, "newer") })

	require.NoError(t, older.Close())
	assert.NotNil(t, bproject.LoadSyncCache(p.conn.project.Layout).ConceptBaseline,
		"the snapshot another connector pulled is still in the cache file")
	assert.Equal(t, "newer", p.refFile().Ref("main").Terms)

	mine := p.loaded()
	mine.SetConceptBaseline(nil)
	require.NoError(t, mine.Close())
	assert.Nil(t, bproject.LoadSyncCache(p.conn.project.Layout).ConceptBaseline,
		"a snapshot this connector set itself is saved, an empty one included")
}
