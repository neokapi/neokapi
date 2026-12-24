package jobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// streamReads is a content store whose reads of a stream meet before, once each
// in turn. The next reads go to the store.
type streamReads struct {
	*bstore.PostgresStore
	before []func(ctx context.Context) error
}

func (s *streamReads) GetStream(ctx context.Context, projectID, name string) (*store.Stream, error) {
	if len(s.before) > 0 {
		step := s.before[0]
		s.before = s.before[1:]
		if err := step(ctx); err != nil {
			return nil, err
		}
	}
	return s.PostgresStore.GetStream(ctx, projectID, name)
}

// noAnswer is a read the database does not answer.
func noAnswer(context.Context) error { return errors.New("database: connection refused") }

// streamPushes is a project with a branch stream "feature" and the overlay
// "pr/7", and a push to one of its streams. The push is a preview when it names
// the pull request it previews, and an ordinary one otherwise.
func streamPushes(t *testing.T) (deps *WorkerDeps, cs *streamReads, push func(stream, previews string) *TranslationJob) {
	t.Helper()
	deps = newTestWorkerDeps(t)
	cs = &streamReads{PostgresStore: deps.ContentStore.(*bstore.PostgresStore)}
	deps.ContentStore = cs
	require.NoError(t, cs.CreateProject(t.Context(), &store.Project{ID: "p", Name: "Streams"}))
	require.NoError(t, cs.CreateStream(t.Context(), &store.Stream{ProjectID: "p", Name: "feature", Parent: "main"}))
	require.NoError(t, cs.CreateStream(t.Context(), overlayOf("pr/7")))
	return deps, cs, func(stream, previews string) *TranslationJob {
		extra := map[string]any{"stream": stream}
		if previews != "" {
			extra["preview"], extra["origin"] = true, originOf(previews)
		}
		return uploadPush(t, deps, "job-1", "p", []*pb.SyncBlock{{Id: "b1", ItemName: "en.json", SourceText: "Hello", Translatable: true}}, extra)
	}
}

// originOf is the pull request "pr/<n>".
func originOf(pr string) venue.OverlayOrigin {
	return venue.OverlayOrigin{Kind: venue.OriginGitHubPullRequest, Ref: "acme/site#" + strings.TrimPrefix(pr, "pr/")}
}

func overlayOf(stream string) *store.Stream {
	st := &store.Stream{ProjectID: "p", Name: stream, Parent: "main", Kind: store.StreamKindOverlay}
	st.SetOrigin(originOf(stream))
	return st
}

// heldOn returns how many streams of the project carry the name, and how many
// blocks of its own the stream holds.
func heldOn(t *testing.T, cs *streamReads, stream string) (streams, blocks int) {
	t.Helper()
	require.NoError(t, cs.SQLDB().QueryRowContext(t.Context(), `SELECT count(*) FROM streams WHERE project_id = 'p' AND name = $1`, stream).Scan(&streams))
	require.NoError(t, cs.SQLDB().QueryRowContext(t.Context(), `SELECT count(*) FROM blocks WHERE project_id = 'p' AND stream = $1`, stream).Scan(&blocks))
	return streams, blocks
}

// A push to a stream that cannot be read writes nothing, creates nothing and
// goes back into the queue. The next run judges it: it applies the push, or
// refuses one whose stream is of the other kind.
func TestProcessSyncPush_WaitsForTheStreamToBeRead(t *testing.T) {
	for _, tc := range []struct {
		name, stream, previews string
		// before is how many streams of the name there are, and refused what the
		// next run says of a push it does not apply.
		before  int
		refused string
	}{
		{name: "an ordinary push to an overlay", stream: "pr/7", before: 1, refused: "takes only a preview push"},
		{name: "a preview to a branch", stream: "feature", previews: "pr/8", before: 1, refused: "lands only in an overlay"},
		{name: "an ordinary push to its branch", stream: "feature", before: 1},
		{name: "a preview to its overlay", stream: "pr/7", previews: "pr/7", before: 1},
		{name: "an ordinary push to a new stream", stream: "later"},
		{name: "a preview to a new overlay", stream: "pr/8", previews: "pr/8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, cs, push := streamPushes(t)
			job := push(tc.stream, tc.previews)

			cs.before = []func(context.Context) error{noAnswer}
			err := ProcessSyncPushJobForTest(t.Context(), deps, job.ID)
			_, again := errors.AsType[*transientError](err)
			assert.True(t, again, "the worker sends the job again: %v", err)
			row, err := deps.JobStore.GetJob(t.Context(), job.ID)
			require.NoError(t, err)
			assert.Equal(t, StatusQueued, row.Status)
			streams, blocks := heldOn(t, cs, tc.stream)
			assert.Equal(t, tc.before, streams)
			assert.Zero(t, blocks)

			err = ProcessSyncPushJobForTest(t.Context(), deps, job.ID)
			streams, blocks = heldOn(t, cs, tc.stream)
			assert.Equal(t, 1, streams)
			if tc.refused != "" {
				require.ErrorContains(t, err, tc.refused)
				assert.Zero(t, blocks)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, blocks)
			st, err := cs.GetStream(t.Context(), "p", tc.stream)
			require.NoError(t, err)
			assert.Equal(t, tc.previews != "", st.IsOverlay())
		})
	}
}

// A push that cannot be judged in any of its attempts fails, and the person who
// pushed is told in words and not with the database's error.
func TestProcessSyncPush_AStreamThatIsNeverReadFailsThePush(t *testing.T) {
	deps, cs, push := streamPushes(t)
	deps.MaxJobAttempts = 2
	job := push("feature", "")
	for range deps.MaxJobAttempts {
		cs.before = []func(context.Context) error{noAnswer}
		require.Error(t, ProcessSyncPushJobForTest(t.Context(), deps, job.ID))
	}
	row, err := deps.JobStore.GetJob(t.Context(), job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, row.Status)
	assert.Contains(t, row.Error, "push again")
	assert.NotContains(t, row.Error, "database")
}

// Two pushes make one stream at once, one of them a preview. The one that comes
// second finds the stream the other made and is judged by its kind.
func TestProcessSyncPush_AStreamMadeMeanwhileKeepsItsKind(t *testing.T) {
	deps, cs, push := streamPushes(t)
	job := push("pr/9", "")
	cs.before = []func(context.Context) error{func(ctx context.Context) error {
		require.NoError(t, cs.CreateStream(ctx, overlayOf("pr/9")))
		return sql.ErrNoRows
	}}
	require.ErrorContains(t, ProcessSyncPushJobForTest(t.Context(), deps, job.ID), "takes only a preview push")
	streams, blocks := heldOn(t, cs, "pr/9")
	assert.Equal(t, 1, streams)
	assert.Zero(t, blocks)
}

// The content model of a push is recorded with its content, on a new stream as
// on one that exists.
func TestProcessSyncPush_RecordsTheContentModel(t *testing.T) {
	deps, cs, _ := streamPushes(t)
	push := func(id, stream string, extra map[string]any) error {
		job := uploadPush(t, deps, id, "p", []*pb.SyncBlock{{Id: "b1", ItemName: "en.json", SourceText: "Hello " + id, Translatable: true}},
			with(map[string]any{"stream": stream}, extra))
		return ProcessSyncPushJobForTest(t.Context(), deps, job.ID)
	}
	held := func(stream string) int {
		st, err := cs.GetStream(t.Context(), "p", stream)
		require.NoError(t, err)
		return st.ContentModel()
	}

	require.NoError(t, push("job-1", "main", map[string]any{"content_model_epoch": 2}))
	assert.Equal(t, 2, held("main"))
	require.NoError(t, push("job-2", "main", nil), "an older kapi with --force")
	assert.Equal(t, 2, held("main"))

	require.NoError(t, push("job-3", "later", map[string]any{"content_model_epoch": 3}))
	assert.Equal(t, 3, held("later"), "the first push to a stream")
	assert.Equal(t, 2, held("main"))
	assert.Zero(t, held("feature"))
}
