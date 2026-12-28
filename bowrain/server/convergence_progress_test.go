package server

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
)

// The store counts after a job moved on, and a reader gets an event when a
// number differs.
func TestLocaleProgress(t *testing.T) {
	translated, counts, fails := 0, 0, false
	var events []convergence.Event
	p := &localeProgress{
		locale: "fr", pass: 2,
		emit: convergence.NewEmitter(func(ev convergence.Event) { events = append(events, ev) }),
		count: func(context.Context) (int, error) {
			counts++
			if fails {
				return 0, errors.New("the database does not respond")
			}
			return translated, nil
		},
	}
	job := jobs.TranslationJob{ID: "j1", Status: jobs.StatusQueued}
	// poll reads the job as it is now, as each poll of the store does.
	poll := func() (done, newCounts, newEvents int) {
		countsBefore, eventsBefore := counts, len(events)
		read := job
		split := p.update(t.Context(), []*jobs.TranslationJob{&read})
		return split.Done, counts - countsBefore, len(events) - eventsBefore
	}
	check := func(what string, done, newCounts, newEvents int) {
		t.Helper()
		gotDone, gotCounts, gotEvents := poll()
		assert.Equal(t, []int{done, newCounts, newEvents}, []int{gotDone, gotCounts, gotEvents}, "%s: translated, counts, events", what)
	}

	check("the first poll", 0, 1, 1)
	check("nothing happened", 0, 0, 0)

	job.Status, job.UpdatedAt = jobs.StatusProcessing, job.UpdatedAt.Add(1)
	check("the job started and translated nothing yet", 0, 1, 0)

	translated, job.DoneBlocks = 10, 10
	check("a part of the job is stored", 10, 1, 1)
	job.UpdatedAt = job.UpdatedAt.Add(1)
	check("the job renewed its lease", 10, 0, 0)

	translated, job.DoneBlocks, fails = 20, 20, true
	check("the count fails", 10, 1, 0)
	fails = false
	check("the next poll counts again", 20, 1, 1)

	translated, job.DoneBlocks, job.Status = 25, 25, jobs.StatusCompleted
	job.ViaMemory, job.ViaAI = 5, 18
	check("the job finished", 25, 1, 1)
	assert.Equal(t, convergence.Event{
		Type: convergence.EventUnitProgress, Stage: convergence.StageAITranslate, Pass: 2, Locale: "fr",
		Done: 25, ViaMemory: 5, ViaAI: 18, ViaDraft: 2,
	}, events[len(events)-1])
}

// translationCounter records how often the store counts translated blocks.
type translationCounter struct {
	platstore.ContentStore
	counts int
}

func (s *translationCounter) CountItemTranslations(ctx context.Context, projectID, stream, locale string) (map[string]int, error) {
	s.counts++
	return s.ContentStore.CountItemTranslations(ctx, projectID, stream, locale)
}

// polledJobs runs before with the number of the poll, then reads the jobs.
type polledJobs struct {
	jobs.JobStore
	polls  int
	before func(poll int, jobList []*jobs.TranslationJob)
}

func (s *polledJobs) ListJobsByPushID(ctx context.Context, pushID string) ([]*jobs.TranslationJob, error) {
	jobList, err := s.JobStore.ListJobsByPushID(ctx, pushID)
	if err != nil {
		return nil, err
	}
	s.polls++
	s.before(s.polls, jobList)
	return s.JobStore.ListJobsByPushID(ctx, pushID)
}

// A run that waits for its jobs counts once for each poll that finds a change,
// on the real stores. The test stands for the worker.
func TestProduce_CountsOnlyAfterAJobMovedOn(t *testing.T) {
	h := newOutageHarness(t)
	ctx := t.Context()
	p := h.project("count-on-change")
	queue := jobs.NewChannelQueue(16)
	t.Cleanup(func() { _ = queue.Close() })
	s := h.server(queue, h.s.EventBus)

	translate := func(j *jobs.TranslationJob, n int) {
		word := map[string]string{"a.json": "Alpha", "b.json": "Bravo"}[j.ItemName]
		blocks := make([]*model.Block, 3)
		for i := range blocks {
			blocks[i] = model.NewBlock(fmt.Sprintf("%s.%d", word, i), fmt.Sprintf("%s sentence number %d", word, i))
			if i < n {
				blocks[i].SetTargetText(model.LocaleFrench, fmt.Sprintf("%s phrase numéro %d", word, i))
			}
		}
		require.NoError(t, h.cs.StoreBlocksForItem(ctx, p, "main", j.ItemName, blocks))
	}
	epochs := map[string]int64{}
	store := &translationCounter{ContentStore: s.ContentStore}
	polled := &polledJobs{JobStore: s.JobStore}
	polled.before = func(poll int, jobList []*jobs.TranslationJob) {
		require.Len(t, jobList, 2)
		switch poll {
		case 3: // both jobs start, and one stores a part
			for _, j := range jobList {
				claimed, epoch, err := h.jobs.ClaimJob(ctx, j.ID)
				require.NoError(t, err)
				require.True(t, claimed)
				epochs[j.ID] = epoch
			}
			translate(jobList[0], 1)
			require.NoError(t, h.jobs.UpdateJobProgress(ctx, jobList[0].ID, epochs[jobList[0].ID], 1, 3))
		case 5: // both finish
			for _, j := range jobList {
				translate(j, 3)
				owner, err := h.jobs.CompleteJob(ctx, j.ID, epochs[j.ID])
				require.NoError(t, err)
				require.True(t, owner)
			}
		}
	}
	s.ContentStore, s.JobStore = store, polled
	_, err := s.convergence.settleSource(ctx, p, "main") // as a run does before it drafts
	require.NoError(t, err)

	var done []int
	emit := convergence.NewEmitter(func(ev convergence.Event) {
		if ev.Type == convergence.EventUnitProgress {
			done = append(done, ev.Done)
		}
	})
	got, err := s.convergence.produceFunc(p, "main", "")(ctx, "fr", 1, emit)
	require.NoError(t, err)

	assert.Equal(t, 6, got.Done)
	assert.Equal(t, 5, polled.polls)
	assert.Equal(t, []int{0, 1, 6}, done, "one event for each poll that found a new number")
	assert.Equal(t, 4, store.counts, "before the jobs, at the first poll, and after each of the two changes")
}
