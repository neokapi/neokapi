package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// sourceCheckHarness is a project of two documents, one of which names a word
// its voice prohibits, on a server that keeps check jobs.
type sourceCheckHarness struct {
	s            *Server
	wsID, projID string
	voice        *coreprofile.VoiceProfile
	checks       jobs.ProjectChecks
	jobsDB       *storage.PgDB
}

func newSourceCheckHarness(t *testing.T) *sourceCheckHarness {
	t.Helper()
	s, wsID, _ := newRecheckHarness(t)
	jobsDB := pgtest.NewTestDB(t)
	store, err := jobs.NewJobStore(jobsDB)
	require.NoError(t, err)
	s.JobStore, s.JobQueue = store, jobs.NewChannelQueue(16)
	s.subscribeSourceCheck()

	voice := &coreprofile.VoiceProfile{Scope: wsID, Name: "House", Style: coreprofile.StyleRules{
		ProhibitedPatterns: []coreprofile.Pattern{{Regex: `\bcheap\b`, Description: "Say affordable"}},
	}}
	require.NoError(t, s.VoiceStore.CreateProfile(t.Context(), voice))
	proj := &platstore.Project{
		Name: "Guide", WorkspaceID: wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"},
		Properties: map[string]string{coreprofile.PropertyProfileID: voice.ID},
	}
	require.NoError(t, s.ContentStore.CreateProject(t.Context(), proj))
	h := &sourceCheckHarness{s: s, wsID: wsID, projID: proj.ID, voice: voice, checks: store.(jobs.ProjectChecks), jobsDB: jobsDB}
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

// TestSourceCheck_StartsAfterARuleChangedThatNoPlanReads: a changed rule starts
// a check of every project that was checked before, also when nobody has opened
// its review plan, and of no project that never was.
func TestSourceCheck_StartsAfterARuleChangedThatNoPlanReads(t *testing.T) {
	h := newSourceCheckHarness(t)
	never := &platstore.Project{Name: "Other", WorkspaceID: h.wsID, DefaultSourceLanguage: "en"}
	require.NoError(t, h.s.ContentStore.CreateProject(t.Context(), never))
	other := *h
	other.projID = never.ID
	other.write(t, "c.md", "A cheap plan.")
	h.push(t, "main")
	h.finish(t)

	h.voice.Style.ProhibitedPatterns = []coreprofile.Pattern{{Regex: `\bplan\b`, Description: "Say offer"}}
	require.NoError(t, updateVoiceProfileAt(t.Context(), t, h.s, h.voice))
	h.changed(t, platev.Event{Type: platev.EventVoiceProfileUpdated, WorkspaceID: h.wsID})
	assert.Equal(t, 2, h.finish(t).Items, "the voice")

	h.changed(t, platev.Event{Type: platev.EventTermsChanged, WorkspaceID: h.wsID})
	assert.Nil(t, h.started(t), "a change that reaches no text of the project")
	tb, err := h.s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-cheap", Terms: []termtypes.Term{
		{Text: "cheap", Locale: "en", Status: model.TermForbidden},
	}}))
	h.changed(t, platev.Event{Type: platev.EventTermsChanged, WorkspaceID: h.wsID, Data: map[string]string{"workspace_slug": "rc"}})
	res := h.finish(t)
	assert.Equal(t, 2, res.Items, "the terms")
	assert.Equal(t, 3, res.Findings)

	proj, err := h.s.ContentStore.GetProject(t.Context(), h.projID)
	require.NoError(t, err)
	proj.Properties = nil
	require.NoError(t, h.s.ContentStore.UpdateProject(t.Context(), proj))
	h.changed(t, recipeChanged(h, coreprofile.PropertyProfileID, h.voice.ID, ""))
	res = h.finish(t)
	assert.Equal(t, 1, res.Findings, "the project's voice was taken away, and its terms hold")

	assert.Nil(t, other.started(t), "a project that was never checked waits for its push")
}

// TestSourceCheck_ARuleStartsOneCheckOfEachProject: one changed rule starts one
// check of each project it is due in, however many events tell of the rule. The
// statements it costs for a project do not depend on the project's documents,
// and a project that waits until somebody starts a run costs none.
func TestSourceCheck_ARuleStartsOneCheckOfEachProject(t *testing.T) {
	h := newSourceCheckHarness(t)
	db := h.s.ContentStore.(*bstore.PostgresStore).DB()
	h.s.wsStores.pgDB = db
	tb, err := h.s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	ruleChanged := func(word string) (statements int) {
		t.Helper()
		require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{ID: "c-" + word, Terms: []termtypes.Term{
			{Text: word, Locale: "en", Status: model.TermForbidden},
		}}))
		// A kept rule is told of as a decision, and as terms once they settled.
		kept := platev.ContextChange{ItemKind: platev.ContextItemDecision, Operation: platev.ContextOpKeep}
		var queued []string
		read := pgtest.Queries(t, db, func() {
			queued = pgtest.Queries(t, h.jobsDB, func() {
				h.changed(t, platev.Event{Type: platev.EventContextRecorded, WorkspaceID: h.wsID, Data: kept.Data()})
				h.changed(t, platev.Event{Type: platev.EventTermsChanged, WorkspaceID: h.wsID, Data: map[string]string{"workspace_slug": "rc"}})
			})
		})
		return len(read) + len(queued)
	}
	project := func(policy string, documents int) *sourceCheckHarness {
		t.Helper()
		proj := &platstore.Project{Name: "P" + id.New(), WorkspaceID: h.wsID, DefaultSourceLanguage: "en", ConvergePolicy: policy}
		require.NoError(t, h.s.ContentStore.CreateProject(t.Context(), proj))
		p := *h
		p.projID = proj.ID
		for i := range documents {
			p.write(t, fmt.Sprintf("d%d.md", i), "A plan.")
		}
		p.push(t, "main")
		p.finish(t)
		return &p
	}

	never := ruleChanged("one")
	small := project(platstore.ConvergePolicyOnPush, 2)
	withSmall := ruleChanged("two")
	assert.Equal(t, 2, small.finish(t).Items)
	large := project(platstore.ConvergePolicyOnPush, 30)
	withLarge := ruleChanged("three")
	assert.Equal(t, 2, small.finish(t).Items)
	assert.Equal(t, 30, large.finish(t).Items)
	manual := project(platstore.ConvergePolicyManual, 2)
	withManual := ruleChanged("four")
	t.Logf("statements: %d with no project checked before, %d more for one of 2 documents, %d more for one of 30",
		never, withSmall-never, withLarge-withSmall)

	assert.Equal(t, withSmall-never, withLarge-withSmall, "a project of 30 documents costs what one of 2 costs")
	assert.Equal(t, withLarge, withManual, "and one that waits costs nothing")
	assert.Equal(t, 1+3, small.checksStarted(t), "one after the push, and one after each rule")
	assert.Equal(t, 1+2, large.checksStarted(t))
	assert.Equal(t, 1, manual.checksStarted(t), "the push's own")
}

// TestSourceCheck_AProjectThatWaitsIsCheckedForItsTexts: in a project that waits
// until somebody starts a run, a new count of the review plan starts a check
// after a text changed and none after a rule did.
func TestSourceCheck_AProjectThatWaitsIsCheckedForItsTexts(t *testing.T) {
	h := newSourceCheckHarness(t)
	h.push(t, "main")
	h.finish(t)
	proj, err := h.s.ContentStore.GetProject(t.Context(), h.projID)
	require.NoError(t, err)
	proj.ConvergePolicy = platstore.ConvergePolicyManual
	require.NoError(t, h.s.ContentStore.UpdateProject(t.Context(), proj))
	plans := &planSnapshotRefresher{s: h.s}

	h.voice.Style.ProhibitedPatterns = []coreprofile.Pattern{{Regex: `\bplan\b`, Description: "Say offer"}}
	require.NoError(t, updateVoiceProfileAt(t.Context(), t, h.s, h.voice))
	h.changed(t, platev.Event{Type: platev.EventVoiceProfileUpdated, WorkspaceID: h.wsID})
	plans.lookAtSource(t.Context(), h.projID)
	assert.Nil(t, h.started(t), "a changed rule")

	h.write(t, "b.md", "Another plan.")
	plans.lookAtSource(t.Context(), h.projID)
	assert.NotNil(t, h.started(t), "a changed text")
	assert.Equal(t, 2, h.finish(t).Items, "it is checked with what the rule changed")
}

// checksStarted counts the checks of the project that were ever started.
func (h *sourceCheckHarness) checksStarted(t *testing.T) int {
	t.Helper()
	list, err := h.s.JobStore.ListJobs(t.Context(), h.wsID, []string{h.projID}, 100)
	require.NoError(t, err)
	n := 0
	for _, j := range list {
		if j.IsProjectCheck() {
			n++
		}
	}
	return n
}

// changed announces a change of the rules and waits until the server has looked
// at it.
func (h *sourceCheckHarness) changed(t *testing.T, ev platev.Event) {
	t.Helper()
	ev.ID = id.New()
	h.s.EventBus.Publish(ev)
	select {
	case err := <-h.s.EventBus.(*handledBus).done(sourceCheckOnPushGroup, ev.ID):
		require.NoError(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("the change was never looked at")
	}
}

// recipeChanged is the event of a member changing one setting of the project.
func recipeChanged(h *sourceCheckHarness, setting, before, after string) platev.Event {
	rc := platev.RecipeChange{Settings: []platev.SettingChange{{Name: setting, Before: before, After: after}}}
	return platev.Event{Type: platev.EventRecipeChanged, WorkspaceID: h.wsID, ProjectID: h.projID, Data: rc.Data()}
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
