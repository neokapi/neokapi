package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// review changes the one block the project holds as a review in the web app, or
// a run that settles its text, does.
func (f *unchangedFixture) review(t *testing.T, change func(sb *venue.StoredBlock)) {
	t.Helper()
	_, err := f.deps.ContentStore.(store.BlockReviewStore).ReviewBlock(t.Context(), f.project, "main", f.held(t).ID, "en",
		func(sb *venue.StoredBlock, _ *venue.UnitDecision) (store.BlockReview, error) {
			change(sb)
			return store.BlockReview{}, nil
		})
	require.NoError(t, err)
}

func approveSource(sb *venue.StoredBlock) {
	sb.Block.SetEditionStatus(sb.Block.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))
	store.StampSettledRevision(sb.Block, sb.SourceRevision)
}

func sourceStatusOf(b *model.Block) model.SourceStatus {
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	return model.SourceStatus(src.Status)
}

// A person's approval of a text stays while the text does, whatever else of it
// a push changes. A push that changes the text ends it.
func TestPushKeepsTheApprovalOfAText(t *testing.T) {
	withCode := func(id string) *model.Block {
		b := paragraph("p1", "", "")
		b.SetSourceRuns([]model.Run{
			{Text: &model.TextRun{Text: "Sign in with "}},
			{Ph: &model.PlaceholderRun{ID: id, Type: "variable", Data: "{" + id + "}", Equiv: id}},
		})
		return b
	}
	for _, tt := range []struct {
		name      string
		was       *model.Block
		pushed    func(held *model.Block) *model.Block
		want      model.SourceStatus
		rewritten int
	}{
		{"as it was", paragraph("p1", "Sign in.", ""), func(*model.Block) *model.Block { return paragraph("p1", "Sign in.", "") },
			model.SourceStatusEstablished, 0},
		{"at another heading level", paragraph("p1", "Sign in.", ""), func(*model.Block) *model.Block {
			b := paragraph("p1", "Sign in.", "")
			b.Properties["level"] = "3"
			return b
		}, model.SourceStatusEstablished, 1},
		{"with a translation", paragraph("p1", "Sign in.", ""), func(*model.Block) *model.Block { return paragraph("p1", "Sign in.", "Logg inn.") },
			model.SourceStatusEstablished, 1},
		{"in a copy read before the approval", paragraph("p1", "Sign in.", ""), func(held *model.Block) *model.Block {
			held.SetEditionStatus(held.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusWritten))
			held.Properties["level"] = "3"
			return held
		}, model.SourceStatusEstablished, 1},
		{"in other words", paragraph("p1", "Sign in.", ""), func(*model.Block) *model.Block { return paragraph("p1", "Log on.", "") },
			model.SourceStatusNew, 1},
		{"with the same variable", withCode("user"), func(*model.Block) *model.Block {
			b := withCode("user")
			b.Properties["level"] = "3"
			return b
		}, model.SourceStatusEstablished, 1},
		{"with another variable", withCode("user"), func(*model.Block) *model.Block { return withCode("account") },
			model.SourceStatusNew, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newUnchangedFixture(t)
			f.push(t, tt.was)
			f.review(t, approveSource)

			before := f.footprint(t)
			f.push(t, tt.pushed(f.held(t)))
			assert.Equal(t, tt.want, sourceStatusOf(f.held(t)))
			assert.Equal(t, tt.rewritten, rewritten(before.blocks, f.footprint(t).blocks))
			assert.True(t, jobGovernance(t, f.deps, "push-job-unchanged-c").Empty(), "nobody is asked about an approval the server holds")
		})
	}
}

// A text the server settled without an approval isn't written again when it
// arrives as it was: a file never says that its text was settled.
func TestPushWritesNoSettledTextAgain(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, paragraph("p1", "Sign in.", ""))
	f.review(t, func(sb *venue.StoredBlock) { store.SettleSource(t.Context(), sb) })
	require.Equal(t, model.SourceStatusWritten, sourceStatusOf(f.held(t)))

	before := f.footprint(t)
	f.push(t, paragraph("p1", "Sign in.", ""))
	assert.Zero(t, rewritten(before.blocks, f.footprint(t).blocks))
	assert.Equal(t, model.SourceStatusWritten, sourceStatusOf(f.held(t)))
}

// An approval of a wording the text no longer has doesn't come to life with a
// push of the text as it is now.
func TestPushRevivesNoApprovalOfAnEarlierText(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, paragraph("p1", "Sign in.", ""))
	f.review(t, approveSource)
	f.markBlock(t, func(b *model.Block) { b.SetSourceText("Log on.") })
	require.Equal(t, model.SourceStatusEstablished, sourceStatusOf(f.held(t)), "the text has not been settled since")

	changed := paragraph("p1", "Log on.", "")
	changed.Properties["level"] = "3"
	f.push(t, changed)
	assert.Equal(t, model.SourceStatusNew, sourceStatusOf(f.held(t)))
}

// A stream that takes a text from main takes its approval with it, and a push
// of the file to the stream keeps it. Another wording there is not approved,
// and main keeps its own.
func TestPushToAStreamKeepsTheApprovalMainHas(t *testing.T) {
	for _, stream := range []*store.Stream{
		{Name: "feature", Parent: "main"},
		overlayOf("pr/7"),
	} {
		t.Run(stream.Name, func(t *testing.T) {
			f := newUnchangedFixture(t)
			f.push(t, paragraph("p1", "Sign in.", ""))
			f.review(t, approveSource)
			stream.ProjectID = f.project
			require.NoError(t, f.deps.ContentStore.(store.StreamBranchStore).CreateStream(t.Context(), stream))

			push := func(job string, blocks ...*model.Block) map[string]model.SourceStatus {
				t.Helper()
				extra := map[string]any{"stream": stream.Name, "scope": []string{"**"}, "block_property_keys": []string{"level"}}
				if stream.IsOverlay() {
					extra["preview"], extra["origin"] = true, originOf(stream.Name)
				}
				var sent []*pb.SyncBlock
				for _, b := range blocks {
					sent = append(sent, venue.BlockToProto(b, unchangedItem))
				}
				extra["tree"] = venue.TreeFromBlocks(map[string][]*model.Block{unchangedItem: blocks})
				require.NoError(t, ProcessSyncPushJobForTest(t.Context(), f.deps, uploadPush(t, f.deps, job, f.project, sent, extra).ID))
				rows, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.project, Stream: stream.Name, ItemName: unchangedItem})
				require.NoError(t, err)
				out := map[string]model.SourceStatus{}
				for _, row := range rows {
					out[row.Block.SourceText()] = sourceStatusOf(row.Block)
				}
				return out
			}
			moved := paragraph("p1", "Sign in.", "")
			moved.Properties["level"] = "3"
			got := push("job-stream-1", moved, paragraph("p2", "Help.", ""))
			assert.Equal(t, map[string]model.SourceStatus{"Sign in.": model.SourceStatusEstablished, "Help.": model.SourceStatusNew}, got)

			got = push("job-stream-2", paragraph("p1", "Log on.", ""), paragraph("p2", "Help.", ""))
			assert.Equal(t, map[string]model.SourceStatus{"Log on.": model.SourceStatusNew, "Help.": model.SourceStatusNew}, got)
			assert.Equal(t, model.SourceStatusEstablished, sourceStatusOf(f.held(t)), "main keeps its approval")
		})
	}
}
