package jobs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	coreproject "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/terms"
)

// errStoreDown is what a store answers that cannot be read, with an address
// nobody outside the server should see.
var errStoreDown = errors.New("dial tcp 10.0.0.7:5432: connection refused")

// readVoiceStore answers each read of a profile with read, which is told how
// many reads came before.
type readVoiceStore struct {
	coreprofile.Store
	reads int
	read  func(before int) (*coreprofile.VoiceProfile, error)
}

func (s *readVoiceStore) GetProfile(context.Context, string) (*coreprofile.VoiceProfile, error) {
	s.reads++
	return s.read(s.reads - 1)
}

// unreadContent is a content store that cannot read one part of what governs
// an item.
type unreadContent struct {
	store.ContentStore
	collection, stream bool
}

func (u unreadContent) GetCollection(ctx context.Context, projectID, id string) (*store.Collection, error) {
	if u.collection {
		return nil, errStoreDown
	}
	return u.ContentStore.GetCollection(ctx, projectID, id)
}

func (u unreadContent) GetStream(ctx context.Context, projectID, name string) (*store.Stream, error) {
	if u.stream {
		return nil, errStoreDown
	}
	return u.ContentStore.GetStream(ctx, projectID, name)
}

func (u unreadContent) Unwrap() store.ContentStore { return u.ContentStore }

// A job drafts under what governs its content or not at all. When a part of
// that cannot be read, no model is called, the job is delivered again as often
// as any other, and after the last time it says what could not be read, for
// which project, without the store's own words.
func TestJob_StopsWhenWhatGovernsItCannotBeRead(t *testing.T) {
	for name, tc := range map[string]struct {
		fail func(*WorkerDeps)
		says string
	}{
		"the voice": {
			fail: func(d *WorkerDeps) {
				d.VoiceStore = &readVoiceStore{read: func(int) (*coreprofile.VoiceProfile, error) { return nil, errStoreDown }}
			},
			says: `the voice profile "bp-prior" bound at the workspace`,
		},
		"the terms": {
			fail: func(d *WorkerDeps) {
				d.TermsResolver = TermsResolverFunc(func(string) (terms.Terminology, error) { return nil, errStoreDown })
			},
			says: "the terms",
		},
		"the collection": {
			fail: func(d *WorkerDeps) { d.ContentStore = unreadContent{ContentStore: d.ContentStore, collection: true} },
			says: `the collection of "ui.json"`,
		},
		"the stream": {
			fail: func(d *WorkerDeps) { d.ContentStore = unreadContent{ContentStore: d.ContentStore, stream: true} },
			says: "the voice",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPriorFixture(t)
			f.editSource(t)
			working := f.deps.ContentStore
			tc.fail(f.deps)
			f.deps.MaxJobAttempts = 2
			var logged []string
			f.deps.LogFunc = func(_, _, message string, _ map[string]string) { logged = append(logged, message) }
			exchanges := recordExchanges(t)
			job := f.job("job-unread")
			job.StepID = "step"
			require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))

			err := processJobWithDeps(t.Context(), f.deps, job.ID)
			again, ok := errors.AsType[*transientError](err)
			require.True(t, ok, "the queue delivers the job again: %v", err)
			require.NotNil(t, ContextUnread(again))
			got, err := f.deps.JobStore.GetJob(t.Context(), job.ID)
			require.NoError(t, err)
			assert.Equal(t, StatusQueued, got.Status)

			require.Error(t, processJobWithDeps(t.Context(), f.deps, job.ID))
			got, err = f.deps.JobStore.GetJob(t.Context(), job.ID)
			require.NoError(t, err)
			assert.Equal(t, StatusFailed, got.Status)
			want := tc.says + ` could not be read for the project "Prior", so the job stopped before it drafted anything; try again`
			assert.Equal(t, want, got.Error)
			assert.Contains(t, logged, "Translation failed after retries: "+want)
			assert.NotContains(t, strings.Join(logged, "\n"), "10.0.0.7")

			assert.Empty(t, exchanges(), "no model was called")
			stored, err := working.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
			require.NoError(t, err)
			require.Len(t, stored, 1)
			assert.Equal(t, priorOldTarget, stored[0].Block.TargetText("fr"))
		})
	}
}

// oneJobQueue delivers one job and stops the worker when it is sent again.
type oneJobQueue struct {
	delayedQueue
	deliver chan string
	stop    context.CancelFunc
}

func (q *oneJobQueue) Dequeue(ctx context.Context) (string, func(), func(), error) {
	select {
	case id := <-q.deliver:
		return id, func() {}, func() {}, nil
	case <-ctx.Done():
		return "", nil, nil, ctx.Err()
	}
}

func (q *oneJobQueue) Enqueue(ctx context.Context, id string) error {
	defer q.stop()
	return q.delayedQueue.Enqueue(ctx, id)
}

func (q *oneJobQueue) EnqueueAfter(ctx context.Context, id string, d time.Duration) error {
	defer q.stop()
	return q.delayedQueue.EnqueueAfter(ctx, id, d)
}

// A read that failed is tried again after a wait, so a database that does not
// answer for a moment does not use up a job's attempts.
func TestWorker_WaitsBeforeItReadsTheContextAgain(t *testing.T) {
	f := newPriorFixture(t)
	f.editSource(t)
	f.deps.VoiceStore = &readVoiceStore{read: func(int) (*coreprofile.VoiceProfile, error) { return nil, errStoreDown }}
	job := f.job("job-waits")
	require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	q := &oneJobQueue{deliver: make(chan string, 1), stop: cancel}
	q.deliver <- job.ID
	f.deps.Queue = q

	require.ErrorIs(t, RunWorkerWithDeps(ctx, f.deps), context.Canceled)
	assert.Equal(t, []string{job.ID}, q.enqueued)
	assert.Equal(t, []time.Duration{contextReadRetryDelay}, q.delays)
}

// What a job drafted before the context became unreadable stays, and the next
// attempt that reads it goes on from there.
func TestJob_KeepsWhatItDraftedBeforeTheContextWasUnreadable(t *testing.T) {
	f := newBillingWorkerFixture(t)
	ctx := t.Context()
	f.seedChunkedItem(t, "unread.json", 2*translationProgressChunk)
	require.NoError(t, f.billing.GrantCredits(ctx, "ws-unread", 5_000_000, billing.SourcePlan))
	unread := false
	f.deps.WorkspaceDefault = fakeWorkspaceDefault{id: "house"}
	f.deps.VoiceStore = &readVoiceStore{read: func(int) (*coreprofile.VoiceProfile, error) {
		if unread {
			return nil, errStoreDown
		}
		return &coreprofile.VoiceProfile{ID: "house", Name: "House"}, nil
	}}
	job := f.chunkedJob("job-unread", "ws-unread", "unread.json")
	require.NoError(t, f.deps.JobStore.CreateJob(ctx, job))
	drafted := func() (n int) {
		t.Helper()
		stored, err := f.deps.ContentStore.GetBlocks(ctx, store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: "unread.json"})
		require.NoError(t, err)
		for _, sb := range stored {
			if sb.Block.TargetText("fr") != "" {
				n++
			}
		}
		return n
	}

	// The worker stops after the first chunk.
	jobStore := f.deps.JobStore
	drained, cancel := context.WithCancel(ctx)
	defer cancel()
	f.deps.JobStore = &cancellingLeaseStore{JobStore: jobStore, cancel: cancel, at: 2}
	require.Error(t, processJobWithDeps(drained, f.deps, job.ID))
	f.deps.JobStore = jobStore
	require.Equal(t, translationProgressChunk, drafted())

	unread = true
	require.NotNil(t, ContextUnread(processJobWithDeps(ctx, f.deps, job.ID)))
	assert.Equal(t, translationProgressChunk, drafted())

	unread = false
	require.NoError(t, processJobWithDeps(ctx, f.deps, job.ID))
	assert.Equal(t, 2*translationProgressChunk, drafted())
}

// The voice in the prompt is the one the draft is stamped with, also when every
// read of the store answers another version of it.
func TestJob_ThePromptAndTheStampNameOneVoice(t *testing.T) {
	f := newPriorFixture(t)
	f.editSource(t)
	at := func(version int) *coreprofile.VoiceProfile {
		return &coreprofile.VoiceProfile{ID: priorVoiceID, Name: "Acme Voice", Version: version,
			Tone: coreprofile.ToneProfile{Guidelines: fmt.Sprintf("Say it the way number %d does", version)}}
	}
	f.deps.VoiceStore = &readVoiceStore{read: func(before int) (*coreprofile.VoiceProfile, error) { return at(before + 1), nil }}
	exchanges := recordExchanges(t)
	f.translate(t, "job-one-voice")

	asked := regexp.MustCompile(`the way number (\d+) does`).FindAllStringSubmatch(exchanges(), -1)
	require.NotEmpty(t, asked)
	version, err := strconv.Atoi(asked[0][1])
	require.NoError(t, err)
	for _, other := range asked {
		assert.Equal(t, asked[0][1], other[1], "one voice in every prompt")
	}
	stored, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	drafted, ok := stored[0].Block.TargetEdition("fr")
	require.True(t, ok)
	stamp := coreprofile.StampOf(coreprofile.Governance{Profile: at(version)}, "fr")
	assert.Equal(t, stamp.ContextFP, drafted.Origin.ContextFingerprint)
}

// A point of kapi.yaml that does not resolve leaves out its rules, and the
// context says which: for the file, and for the texts a block entry places.
func TestResolve_NamesThePointThatDoesNotResolve(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		coreproject.RecipeFileName: `version: v1
name: Placed
defaults:
  source_language: en
  target_languages: [fr]
profiles:
  app:
    channels: [desktop, mobile]
collections:
  - name: ui
    channel: app/desktop
    max_chars: 40
    content:
      - path: en.json
        target: "{lang}.json"
`,
		"en.json" + coreproject.ContextFileSuffix: "blocks:\n  - keys: [\"tabs.*\"]\n    channel: app/mobile\n    max_chars: 12\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	doc, err := coreproject.Load(filepath.Join(dir, coreproject.RecipeFileName))
	require.NoError(t, err)
	point := coreproject.GovernancePoint{Collection: "ui", Path: "en.json"}
	b := TranslateBinding{ProjectID: "p", ItemName: "en.json", TargetLocale: "fr"}

	var g GoverningContext
	leftOut, err := b.rulesAt(t.Context(), &g, doc, point)
	require.NoError(t, err)
	assert.Empty(t, strings.Join(leftOut, ""))
	assert.Len(t, g.Placements, 1)
	assert.False(t, g.Constraints.IsZero())

	doc.Collections[0].Channel = "app/gone"
	g = GoverningContext{}
	leftOut, err = b.rulesAt(t.Context(), &g, doc, point)
	require.NoError(t, err)
	require.Len(t, leftOut, 2)
	assert.Contains(t, leftOut[0], "the limits for this file cannot be resolved")
	assert.Contains(t, leftOut[1], `the rules for the texts named under "en.json.kapictx.yaml: blocks[0]" cannot be resolved`)
	assert.Contains(t, leftOut[1], `channel "app/gone" is not declared by profile "app"`)
	assert.Empty(t, g.Placements)
	assert.True(t, g.Constraints.IsZero())
}

// A binding whose voice the workspace no longer holds does not stop a job: it
// drafts without the voice, and its row names the binding and what to do.
func TestJob_DraftsWithoutAVoiceTheWorkspaceNoLongerHolds(t *testing.T) {
	f := newPriorFixture(t)
	f.editSource(t)
	f.deps.VoiceStore = &fakeVoiceStore{}
	job := f.job("job-gone")
	require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))
	require.NoError(t, processJobWithDeps(t.Context(), f.deps, job.ID))

	ran, err := f.deps.JobStore.GetJob(t.Context(), job.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{`the voice profile "bp-prior" bound at the workspace is not held in this workspace; bind a voice profile the workspace holds at the workspace`}, ran.LeftOut)
	stored, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: priorItem})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.NotEqual(t, priorOldTarget, model.RunsText(stored[0].Block.TargetRuns("fr")))
}

// The row holds what the attempt that owns the job left out: a later attempt
// that has the whole context empties it, and a worker that lost the job changes
// nothing.
func TestUpdateJobLeftOut(t *testing.T) {
	f := newPriorFixture(t)
	job := f.job("job-left-out")
	require.NoError(t, f.deps.JobStore.CreateJob(t.Context(), job))
	claimed, epoch, err := f.deps.JobStore.ClaimJob(t.Context(), job.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	for _, tc := range []struct {
		epoch     int64
		set, want []string
	}{
		{epoch, []string{"the voice", "the limits: yaml:\n  line 3\r\n\tis not a list"}, []string{"the voice", "the limits: yaml: line 3 is not a list"}},
		{epoch - 1, []string{"another"}, []string{"the voice", "the limits: yaml: line 3 is not a list"}},
		{epoch, nil, nil},
	} {
		require.NoError(t, f.deps.JobStore.UpdateJobLeftOut(t.Context(), job.ID, tc.epoch, tc.set))
		got, err := f.deps.JobStore.GetJob(t.Context(), job.ID)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got.LeftOut)
	}
}
