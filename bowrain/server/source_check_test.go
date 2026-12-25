package server

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// sourceCheckHarness is a project of two documents, one of which names a word
// its voice prohibits, on a server that keeps check jobs.
type sourceCheckHarness struct {
	s            *Server
	wsID, projID string
	voice        *coreprofile.VoiceProfile
	checks       jobs.ProjectChecks
}

func newSourceCheckHarness(t *testing.T) *sourceCheckHarness {
	t.Helper()
	s, wsID, _ := newRecheckHarness(t)
	store, err := jobs.NewJobStore(pgtest.NewTestDB(t))
	require.NoError(t, err)
	s.JobStore, s.JobQueue = store, jobs.NewChannelQueue(16)
	s.subscribeSourceCheckOnPush()

	voice := &coreprofile.VoiceProfile{Scope: wsID, Name: "House", Style: coreprofile.StyleRules{
		ProhibitedPatterns: []coreprofile.Pattern{{Regex: `\bcheap\b`, Description: "Say affordable"}},
	}}
	require.NoError(t, s.VoiceStore.CreateProfile(t.Context(), voice))
	proj := &platstore.Project{
		Name: "Guide", WorkspaceID: wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		Properties: map[string]string{coreprofile.PropertyProfileID: voice.ID},
	}
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), proj))
	h := &sourceCheckHarness{s: s, wsID: wsID, projID: proj.ID, voice: voice, checks: store.(jobs.ProjectChecks)}
	h.write(t, "a.md", "A cheap plan.")
	h.write(t, "b.md", "A plan.")
	return h
}

func (h *sourceCheckHarness) write(t *testing.T, doc, text string) {
	t.Helper()
	require.NoError(t, h.s.ContentStore.StoreItem(t.Context(), h.projID, "main", &platstore.Item{Name: doc, Format: "markdown", ItemType: "file"}))
	require.NoError(t, h.s.ContentStore.StoreBlocksForItem(t.Context(), h.projID, "main", doc, []*model.Block{model.NewBlock(doc+"-1", text)}))
}

// push announces a push to a stream and waits until the server has looked at it.
func (h *sourceCheckHarness) push(t *testing.T, stream string) {
	t.Helper()
	ev := platev.Event{ID: id.New(), Type: platev.EventPushCompleted, ProjectID: h.projID, Data: map[string]string{"stream": stream, "workspace_slug": "rc"}}
	h.s.EventBus.Publish(ev)
	select {
	case err := <-h.s.EventBus.(*handledBus).done(sourceCheckOnPushGroup, ev.ID):
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("the push was never looked at")
	}
}

// started is the check queued or running, nil when there is none.
func (h *sourceCheckHarness) started(t *testing.T) *jobs.TranslationJob {
	t.Helper()
	jobID, err := h.checks.ActiveProjectCheck(t.Context(), h.projID, "main")
	require.NoError(t, err)
	if jobID == "" {
		return nil
	}
	job, err := h.s.JobStore.GetJob(t.Context(), jobID)
	require.NoError(t, err)
	return job
}

// finish runs the check that was started, as the worker does.
func (h *sourceCheckHarness) finish(t *testing.T) jobs.ProjectCheckResult {
	t.Helper()
	job := h.started(t)
	require.NotNil(t, job, "a check was started")
	_, epoch, err := h.s.JobStore.ClaimJob(t.Context(), job.ID)
	require.NoError(t, err)
	tallies, ok := platstore.ItemCheckTallies(h.s.ContentStore)
	require.True(t, ok)
	res, err := jobs.ProjectCheck{
		Binding: h.s.checkBinding("rc"), Tallies: tallies, ProjectID: h.projID, Stream: "main", Changed: job.CreatedBy == "",
	}.Run(t.Context())
	require.NoError(t, err)
	_, err = h.s.JobStore.CompleteJob(t.Context(), job.ID, epoch)
	require.NoError(t, err)
	return res
}

// TestSourceCheck_StartsAfterAPush: a push starts a check of the source texts
// it changed, the review plan says that it runs, and a push that changes
// nothing starts none.
func TestSourceCheck_StartsAfterAPush(t *testing.T) {
	h := newSourceCheckHarness(t)
	startTestPlanSnapshots(t, h.s)
	h.push(t, "main")
	job := h.started(t)
	require.NotNil(t, job)
	assert.Empty(t, job.CreatedBy, "nobody asked for it")

	plan := readPlan(t, h.s, h.wsID, h.projID)
	assert.True(t, plan.Exceptions.Checking)
	assert.Nil(t, plan.Exceptions.SourceFindings)

	assert.Equal(t, 2, h.finish(t).Items)
	plan = readPlan(t, h.s, h.wsID, h.projID)
	assert.False(t, plan.Exceptions.Checking)
	require.NotNil(t, plan.Exceptions.SourceFindings, "the plan reads what the check counted, whatever its snapshot holds")
	assert.Equal(t, 1, *plan.Exceptions.SourceFindings)

	h.push(t, "main")
	assert.Nil(t, h.started(t), "nothing changed since")

	h.write(t, "b.md", "A cheap plan as well.")
	h.push(t, "draft")
	assert.Nil(t, h.started(t), "a push to another stream")
	h.push(t, "main")
	assert.Equal(t, 1, h.finish(t).Items, "the document that changed")
	assert.Equal(t, 2, *readPlan(t, h.s, h.wsID, h.projID).Exceptions.SourceFindings)
}

// TestSourceCheck_StartsWithTheFirstPlan: whoever opens the plan of a project
// that was never checked reads that its check runs, though the plan's counts
// were stored before.
func TestSourceCheck_StartsWithTheFirstPlan(t *testing.T) {
	h := newSourceCheckHarness(t)
	store, queue := h.s.JobStore, h.s.JobQueue
	h.s.JobStore, h.s.JobQueue = nil, nil
	startTestPlanSnapshots(t, h.s)
	assert.False(t, readPlan(t, h.s, h.wsID, h.projID).Exceptions.Checking, "a server with no worker checks nothing")
	settled(t, h.s, h.projID)

	h.s.JobStore, h.s.JobQueue = store, queue
	assert.True(t, readPlan(t, h.s, h.wsID, h.projID).Exceptions.Checking)
	assert.Equal(t, 2, h.finish(t).Items)
	assert.False(t, readPlan(t, h.s, h.wsID, h.projID).Exceptions.Checking)
}

// TestSourceCheck_StartsAfterARuleChanged: a changed rule marks the review plan,
// and its next count starts a check of the documents under the rule.
func TestSourceCheck_StartsAfterARuleChanged(t *testing.T) {
	h := newSourceCheckHarness(t)
	h.push(t, "main")
	h.finish(t)
	startTestPlanSnapshots(t, h.s)
	readPlan(t, h.s, h.wsID, h.projID)
	require.Nil(t, h.started(t))

	h.voice.Style.ProhibitedPatterns = []coreprofile.Pattern{{Regex: `\bplan\b`, Description: "Say offer"}}
	require.NoError(t, updateVoiceProfileAt(t.Context(), t, h.s, h.voice))
	h.s.EventBus.Publish(platev.Event{ID: id.New(), Type: "voice.updated", WorkspaceID: h.wsID})
	require.Eventually(t, func() bool { return h.started(t) != nil }, 20*time.Second, 20*time.Millisecond)
	assert.Equal(t, 2, h.finish(t).Items)
	assert.Equal(t, 2, *readPlan(t, h.s, h.wsID, h.projID).Exceptions.SourceFindings)
}

// TestSourceCheck_WaitsAfterAFailure: a check that failed is not started again
// by the next change, and a person can still ask for one.
func TestSourceCheck_WaitsAfterAFailure(t *testing.T) {
	h := newSourceCheckHarness(t)
	h.push(t, "main")
	job := h.started(t)
	require.NotNil(t, job)
	_, epoch, err := h.s.JobStore.ClaimJob(t.Context(), job.ID)
	require.NoError(t, err)
	_, err = h.s.JobStore.FailJob(t.Context(), job.ID, epoch, "the store is away")
	require.NoError(t, err)

	h.push(t, "main")
	assert.Nil(t, h.started(t))
	asked, created, err := h.s.startProjectCheck(t.Context(), jobs.NewProjectCheckJob(h.wsID, "rc", h.projID, "main", "owner-rc"))
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, asked, h.started(t).ID)
}
