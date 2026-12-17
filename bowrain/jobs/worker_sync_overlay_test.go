package jobs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	bowsync "github.com/neokapi/neokapi/bowrain/sync"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An overlay holds only what its preview changes from main
// (#4487). Of a preview that declares main's three files with one edited, one
// dropped, and one new file added:
//   - the unchanged file is not written to the overlay,
//   - the edited file is copied from main before the edit lands, so its other
//     block keeps main's translation,
//   - the dropped file is recorded as the overlay's removal,
//   - the new file is written as it stands.
//
// A later preview that returns the edited file to main's text drops it from
// the overlay again.
func TestOverlayDifferences_StoresOnlyWhatDiffersFromMain(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)

	const projectID = "proj-overlay-diff"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Overlay diff", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"},
	}))
	require.NoError(t, cs.CreateStream(ctx, &store.Stream{ProjectID: projectID, Name: "main"}))
	hello := model.NewBlock("b1", "Hello")
	hello.SetTargetText("fr", "Bonjour")
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "a.json", []*model.Block{hello, model.NewBlock("b2", "World")}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "b.json", []*model.Block{model.NewBlock("b3", "Bye")}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "c.json", []*model.Block{model.NewBlock("b4", "Gone soon")}))

	const overlay = "pr/9"
	require.NoError(t, cs.CreateStream(ctx, &store.Stream{
		ProjectID: projectID, Name: overlay, Parent: "main", Kind: store.StreamKindOverlay,
	}))
	items, err := cs.ListItems(ctx, projectID, overlay)
	require.NoError(t, err)
	assert.Empty(t, items, "an overlay starts empty, not as a copy of main")

	// What the producer reads, built in a project of its own so its tree has
	// the hashes a real checkout would declare.
	declare := func(name string, files map[string][]*model.Block) venue.Tree {
		t.Helper()
		pid := projectID + "-" + name
		require.NoError(t, cs.CreateProject(ctx, &store.Project{ID: pid, Name: pid, DefaultSourceLanguage: "en"}))
		require.NoError(t, cs.CreateStream(ctx, &store.Stream{ProjectID: pid, Name: "main"}))
		for path, blocks := range files {
			require.NoError(t, cs.StoreBlocksForItem(ctx, pid, "main", path, blocks))
		}
		tree, err := bowsync.NewDiffEngine(cs, nil).LoadTree(ctx, pid, "main", nil)
		require.NoError(t, err)
		return tree
	}
	deps := &WorkerDeps{ContentStore: cs}
	preview := func(tree venue.Tree) (*overlayChange, venue.Tree) {
		t.Helper()
		m := &syncPushManifest{Preview: true, Scope: venue.Scope{"*.json"}, Tree: tree}
		change, err := overlayDifferences(ctx, deps, projectID, overlay, m)
		require.NoError(t, err)
		return change, m.Tree
	}

	change, written := preview(declare("first", map[string][]*model.Block{
		"a.json": {model.NewBlock("b1", "Hello"), model.NewBlock("b2", "World, again")},
		"b.json": {model.NewBlock("b3", "Bye")},
		"d.json": {model.NewBlock("b5", "New file")},
	}))
	assert.ElementsMatch(t, []string{"a.json", "d.json"}, keysOf(written), "only the files that differ from main are written")
	assert.Equal(t, []string{"c.json"}, change.Removed)
	staged := change.keep([]stagedGroup{{ItemName: "a.json"}, {ItemName: "b.json"}, {ItemName: "d.json"}})
	assert.Equal(t, []string{"a.json", "d.json"}, []string{staged[0].ItemName, staged[1].ItemName})

	held := overlayBlocks(ctx, t, cs, projectID, overlay)
	assert.Equal(t, map[string]string{"Hello": "Bonjour", "World": ""}, held["a.json"],
		"the edited file starts as main's copy, translations included")
	assert.NotContains(t, held, "b.json")

	// The removal and the time of the preview are kept on the overlay.
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	require.NoError(t, recordOverlay(ctx, deps, projectID, overlay, change.Removed, "", now))
	st, err := cs.GetStream(ctx, projectID, overlay)
	require.NoError(t, err)
	var removed []string
	require.NoError(t, json.Unmarshal([]byte(st.Properties[store.StreamPropertyRemoved]), &removed))
	assert.Equal(t, []string{"c.json"}, removed)
	assert.Equal(t, "2026-12-15T12:00:00Z", st.Properties[store.StreamPropertyPreviewedAt])

	// The edit is reverted: the overlay no longer holds a.json.
	change, written = preview(declare("second", map[string][]*model.Block{
		"a.json": {model.NewBlock("b1", "Hello"), model.NewBlock("b2", "World")},
		"b.json": {model.NewBlock("b3", "Bye")},
		"c.json": {model.NewBlock("b4", "Gone soon")},
		"d.json": {model.NewBlock("b5", "New file")},
	}))
	assert.Equal(t, []string{"d.json"}, keysOf(written))
	assert.Empty(t, change.Removed)
	assert.NotContains(t, overlayBlocks(ctx, t, cs, projectID, overlay), "a.json",
		"a file equal to main again leaves the overlay")
}

// An item reads as main's when its blocks carry main's text and context,
// whatever keys and order they carry: a block the overlay held under a key of
// its own is main's again once its text returns to main's.
// A preview clears its overlay's content head before its content lands and
// records the head it names once the content has landed. Drafting is bound to
// that head in a fork's overlay: it drafts while the overlay holds the
// approved head's content and nothing while new content lands or once a
// different head's content has landed. Neither write touches the drafting
// properties, and an ordinary stream update keeps every overlay property as
// stored.
func TestRecordOverlay_BindsDraftingToTheContentHead(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	const projectID = "proj-content-head"
	require.NoError(t, cs.CreateProject(ctx, &store.Project{ID: projectID, Name: "Content head", DefaultSourceLanguage: "en"}))
	require.NoError(t, cs.CreateStream(ctx, &store.Stream{ProjectID: projectID, Name: "main"}))
	const overlay = "pr/5"
	st := &store.Stream{ProjectID: projectID, Name: overlay, Parent: "main", Kind: store.StreamKindOverlay}
	st.SetOrigin(venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#5"})
	require.NoError(t, cs.CreateStream(ctx, st))
	deps := &WorkerDeps{ContentStore: cs}
	drafts := func() bool {
		t.Helper()
		off, err := DraftsNothing(ctx, cs, projectID, overlay)
		require.NoError(t, err)
		return !off
	}
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	require.NoError(t, recordOverlay(ctx, deps, projectID, overlay, nil, "aaaa111", now))
	set, unset := store.DraftingChange("github:maintainer", "aaaa111", now)
	require.NoError(t, cs.SetStreamProperties(ctx, projectID, overlay, set, unset))
	assert.True(t, drafts(), "the overlay holds the approved head's content")

	require.NoError(t, clearContentHead(ctx, deps, projectID, overlay))
	assert.False(t, drafts(), "nothing drafts while a preview's content lands")
	require.NoError(t, recordOverlay(ctx, deps, projectID, overlay, nil, "bbbb222", now))
	assert.False(t, drafts(), "another head's content drafts nothing")

	got, err := cs.GetStream(ctx, projectID, overlay)
	require.NoError(t, err)
	assert.Equal(t, "github:maintainer", got.DraftingBy(), "recording the preview leaves drafting as it was")
	assert.Equal(t, "bbbb222", got.ContentHead())

	// An ordinary update made from a stale read keeps the overlay properties
	// as stored.
	stale := *got
	stale.Properties = map[string]string{store.StreamPropertyContentHead: "aaaa111", "label": "x"}
	stale.Description = "edited"
	require.NoError(t, cs.UpdateStream(ctx, &stale))
	got, err = cs.GetStream(ctx, projectID, overlay)
	require.NoError(t, err)
	assert.Equal(t, "edited", got.Description)
	assert.Equal(t, "x", got.Properties["label"])
	assert.Equal(t, "bbbb222", got.ContentHead(), "an update cannot write an overlay property")
	assert.Equal(t, "github:maintainer", got.DraftingBy())
	assert.False(t, drafts())
}

func TestSameAsMain(t *testing.T) {
	main := venue.TreeItem{Keys: []string{"u-1", "u-2"}, Content: []string{"c1", "c2"}, Context: []string{"x1", "x2"}}
	for _, tc := range []struct {
		name     string
		declared venue.TreeItem
		want     bool
	}{
		{"the same blocks", venue.TreeItem{Keys: []string{"u-1", "u-2"}, Content: []string{"c1", "c2"}, Context: []string{"x1", "x2"}}, true},
		{"keys of the overlay's own", venue.TreeItem{Keys: []string{"u-1", "u-9"}, Content: []string{"c1", "c2"}, Context: []string{"x1", "x2"}}, true},
		{"another order", venue.TreeItem{Keys: []string{"u-2", "u-1"}, Content: []string{"c2", "c1"}, Context: []string{"x2", "x1"}}, true},
		{"no context declared", venue.TreeItem{Keys: []string{"u-1", "u-2"}, Content: []string{"c1", "c2"}}, true},
		{"edited text", venue.TreeItem{Keys: []string{"u-1", "u-2"}, Content: []string{"c1", "c3"}, Context: []string{"x1", "x2"}}, false},
		{"another context", venue.TreeItem{Keys: []string{"u-1", "u-2"}, Content: []string{"c1", "c2"}, Context: []string{"x1", "x9"}}, false},
		{"a block added", venue.TreeItem{Keys: []string{"u-1", "u-2", "u-3"}, Content: []string{"c1", "c2", "c2"}}, false},
		{"a block repeated in place of another", venue.TreeItem{Keys: []string{"u-1", "u-2"}, Content: []string{"c1", "c1"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sameAsMain(main, tc.declared))
		})
	}
}

func keysOf(tree venue.Tree) []string {
	out := make([]string, 0, len(tree))
	for k := range tree {
		out = append(out, k)
	}
	return out
}

// overlayBlocks is each file the stream holds, as source text to French text.
func overlayBlocks(ctx context.Context, t *testing.T, cs *bstore.PostgresStore, projectID, stream string) map[string]map[string]string {
	t.Helper()
	items, err := cs.ListItems(ctx, projectID, stream)
	require.NoError(t, err)
	out := map[string]map[string]string{}
	for _, it := range items {
		blocks, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: it.Name})
		require.NoError(t, err)
		if len(blocks) == 0 {
			continue
		}
		texts := map[string]string{}
		for _, sb := range blocks {
			texts[sb.Block.SourceText()] = sb.Block.TargetText("fr")
		}
		out[it.Name] = texts
	}
	return out
}
