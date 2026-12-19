package jobs

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// retiringProject is a project two files of which a push stored, one of them
// translated since.
type retiringProject struct {
	deps *WorkerDeps
	bus  *recordingBus
	id   string
	keep []*pb.SyncBlock
	gone []*pb.SyncBlock
}

func newRetiringProject(t *testing.T) *retiringProject {
	t.Helper()
	p := &retiringProject{deps: newTestWorkerDeps(t), bus: &recordingBus{}, id: "retiring-project"}
	p.deps.EventBus = p.bus
	require.NoError(t, p.deps.ContentStore.CreateProject(t.Context(), &store.Project{ID: p.id, Name: "Retiring"}))
	p.keep = []*pb.SyncBlock{{Id: "k1", ItemName: "app/keep.json", SourceText: "Keep", Translatable: true}}
	p.gone = []*pb.SyncBlock{{Id: "g1", ItemName: "app/gone.json", SourceText: "Drop", Translatable: true}}
	p.push(t, "job-first", append(append([]*pb.SyncBlock{}, p.keep...), p.gone...), p.both(), nil)
	p.translate(t, "main", "Slipp")
	p.bus.events = nil
	return p
}

// both and kept are the trees of a checkout that has the two files, and of
// one that has the first alone.
func (p *retiringProject) both() venue.Tree {
	return treeOf(map[string][]*pb.SyncBlock{"app/keep.json": p.keep, "app/gone.json": p.gone})
}

func (p *retiringProject) kept() venue.Tree {
	return treeOf(map[string][]*pb.SyncBlock{"app/keep.json": p.keep})
}

// push applies one push of the recipe's pattern and returns what it reports.
func (p *retiringProject) push(t *testing.T, job string, blocks []*pb.SyncBlock, tree venue.Tree, extra map[string]any) venue.PushParts {
	t.Helper()
	manifest := declaring([]string{"app/*.json"}, tree)
	manifest["actor_id"] = "u-pusher"
	maps.Copy(manifest, extra)
	j := uploadPush(t, p.deps, job, p.id, blocks, manifest)
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), p.deps, j.ID))
	raw, err := p.deps.JobStore.PushParts(t.Context(), job)
	require.NoError(t, err)
	var parts venue.PushParts
	if raw != "" {
		require.NoError(t, json.Unmarshal([]byte(raw), &parts))
	}
	return parts
}

func (p *retiringProject) translate(t *testing.T, stream, text string) {
	t.Helper()
	b := p.block(t, stream)
	require.NotNil(t, b)
	b.Block.SetTargetText("nb", text)
	require.NoError(t, p.deps.ContentStore.StoreBlocksForItem(t.Context(), p.id, stream, "app/gone.json", []*model.Block{b.Block}))
}

// block is the one block a stream holds of the file that goes, or nil.
func (p *retiringProject) block(t *testing.T, stream string) *venue.StoredBlock {
	t.Helper()
	rows, err := p.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: p.id, Stream: stream, ItemName: "app/gone.json", Limit: 10})
	require.NoError(t, err)
	if len(rows) == 0 {
		return nil
	}
	require.Len(t, rows, 1)
	return rows[0]
}

// A push to main retires the item of a deleted file and says so: in the push's
// report, and in one event that names the files. The file's return brings the
// item back with its translation, under the key the file arrives with.
func TestAPushToMainRetiresADeletedFileAndAReturnBringsItBack(t *testing.T) {
	p := newRetiringProject(t)

	parts := p.push(t, "job-delete", nil, p.kept(), nil)
	assert.Equal(t, []string{"app/gone.json"}, parts.Retired)
	assert.Equal(t, []string{"app/keep.json"}, itemNames(t, p.deps, p.id))
	assert.Nil(t, p.block(t, "main"))
	events := publishedOf(p.bus, platev.EventItemsRetired)
	require.Len(t, events, 1)
	assert.Equal(t, "u-pusher", events[0].Actor)
	assert.Equal(t, "app/gone.json", events[0].Data["items"])
	assert.Equal(t, "1", events[0].Data["count"])
	assert.Equal(t, "main", events[0].Data["stream"])

	// Each push was announced once to the consumers that read the stream.
	var announced int
	for _, ev := range p.bus.published() {
		if platev.ChangesStreamContent(ev) {
			announced++
		}
	}
	assert.Equal(t, 1, announced)

	// The same push again finds nothing to retire.
	parts = p.push(t, "job-again", nil, p.kept(), nil)
	assert.Empty(t, parts.Retired)
	assert.Len(t, publishedOf(p.bus, platev.EventItemsRetired), 1)

	p.gone[0].Id = "g9"
	parts = p.push(t, "job-return", p.gone, p.both(), nil)
	assert.Equal(t, []string{"app/gone.json"}, parts.Returned)
	b := p.block(t, "main")
	require.NotNil(t, b)
	assert.Equal(t, "g9", b.SourceID)
	assert.Equal(t, "Slipp", b.Block.TargetText("nb"))
}

// A push to another stream leaves its items alone, whatever it declares, and
// main's too.
func TestAPushToAnotherStreamRetiresNothing(t *testing.T) {
	p := newRetiringProject(t)
	require.NoError(t, p.deps.ContentStore.(store.StreamBranchStore).CreateStream(t.Context(),
		&store.Stream{ProjectID: p.id, Name: "feature", Parent: "main"}))

	parts := p.push(t, "job-branch", nil, p.kept(), map[string]any{"stream": "feature"})
	assert.Empty(t, parts.Retired)
	for _, stream := range []string{"feature", "main"} {
		b := p.block(t, stream)
		require.NotNil(t, b, stream)
		assert.Equal(t, "Slipp", b.Block.TargetText("nb"), stream)
	}
	assert.Empty(t, publishedOf(p.bus, platev.EventItemsRetired))
}

// A retirement and a return are part of the push: one that fails leaves the
// file as it was.
func TestAPushThatFailsRetiresNothing(t *testing.T) {
	p := newRetiringProject(t)
	manifest := declaring([]string{"app/*.json"}, p.kept())
	manifest["expected_ref"] = map[string]any{"decisions": "not-the-ledger-held"}
	manifest["decisions"] = []venue.UnitDecision{{ItemName: "app/keep.json", Unit: "k1", Variant: "nb", ReviewState: "approved", Updated: "2026-12-01T10:00:00Z"}}
	j := uploadPush(t, p.deps, "job-conflict", p.id, nil, manifest)
	require.Error(t, ProcessSyncPushJobForTest(t.Context(), p.deps, j.ID))
	require.NotNil(t, p.block(t, "main"))
	assert.Empty(t, publishedOf(p.bus, platev.EventItemsRetired))
}

// A push of the whole recipe reports the items no pattern of it mentions, and
// leaves them. A push of named paths says nothing about the rest.
func TestAPushReportsWhatTheRecipeLeavesOut(t *testing.T) {
	p := newRetiringProject(t)
	require.NoError(t, p.deps.ContentStore.StoreItem(t.Context(), p.id, "main", &store.Item{Name: "uploaded.docx", Format: "docx"}))
	require.NoError(t, p.deps.ContentStore.StoreBlocksForItem(t.Context(), p.id, "main", "uploaded.docx", []*model.Block{model.NewBlock("u1", "Uploaded")}))

	parts := p.push(t, "job-paths", nil, p.both(), nil)
	assert.Nil(t, parts.Outside)
	parts = p.push(t, "job-whole", nil, p.both(), map[string]any{"whole_recipe": true})
	assert.Equal(t, &venue.PushOutside{Count: 1, Items: []string{"uploaded.docx"}}, parts.Outside)
	assert.Contains(t, itemNames(t, p.deps, p.id), "uploaded.docx")
}

// A push that names the reserved stream value is refused by the worker too.
func TestAPushToTheReservedStreamIsRefused(t *testing.T) {
	p := newRetiringProject(t)
	j := uploadPush(t, p.deps, "job-reserved", p.id, nil, map[string]any{"stream": store.StreamRetired})
	require.ErrorIs(t, ProcessSyncPushJobForTest(t.Context(), p.deps, j.ID), store.ErrReservedStream)
}
