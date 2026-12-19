package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// failCompletionOnce is the job store with the first completion write failing,
// the moment after the push's transaction committed: the job is redelivered
// and run whole again.
type failCompletionOnce struct {
	JobStore
	failed bool
}

func (s *failCompletionOnce) UpdateJobStatus(ctx context.Context, id string, status JobStatus, errMsg string) error {
	if status == StatusCompleted && !s.failed {
		s.failed = true
		return errors.New("the job row could not be written")
	}
	return s.JobStore.UpdateJobStatus(ctx, id, status, errMsg)
}

// A push job redelivered after its transaction committed applies nothing
// again: one set of concepts, relations and change-sets, and the redelivered
// run completes the job and records the same report.
func TestPushParts_ARedeliveredJobAppliesOnce(t *testing.T) {
	e := newPartsEnv(t)
	ctx := t.Context()
	real := e.deps.JobStore
	e.deps.JobStore = &failCompletionOnce{JobStore: real}

	// Two concepts the push relates, already in the workspace: recorded in
	// the bound project's log by a person who manages terms.
	_, err := e.cs.BindContextKey(ctx, partsProject, "prj_parts")
	require.NoError(t, err)
	manager := principal.Principal{Kind: principal.Person, UserID: "user-1", ProjectID: partsProject, Project: platauth.PermAll, Workspace: platauth.PermAll}
	tb := e.termsStore(t).WithRecorder(&termslog.Log{WorkspaceID: partsWorkspace, Content: e.cs})
	for _, id := range []string{"c-a", "c-b"} {
		require.NoError(t, tb.AddConcept(termslog.WithWriter(principal.WithContext(ctx, manager), manager.Pusher()), termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: id, Locale: "en", Status: model.TermApproved}}}))
	}
	edits := partsTerms(t, true)
	edits.RelationAdds = []apiclient.RelationEdit{{SourceID: "c-a", Relation: apiclient.AddRelationParams{TargetID: "c-b", RelationType: "RELATED"}}}
	parts := map[string]any{"terms": edits, "terms_author": "user-1"}

	err = e.push(t, "job-replay", parts)
	require.ErrorContains(t, err, "mark sync push job completed", "the first run committed and could not record completion")

	// The queue redelivers the job.
	require.NoError(t, real.UpdateJobStatus(ctx, "job-replay", StatusQueued, ""))
	require.NoError(t, ProcessSyncPushJobForTest(ctx, e.deps, "job-replay"))

	assert.Equal(t, 2, e.blocks(t))
	assert.Len(t, e.concepts(t), 3, "the create applied once beside the two held concepts")
	rels, err := tb.ListRelations(ctx, nil)
	require.NoError(t, err)
	assert.Len(t, rels, 1, "the relation applied once")
	open, err := e.ks.ListOpenChangeSetsByOrigin(ctx, partsWorkspace, knowledge.PushOrigin(partsProject, "user-1", ""))
	require.NoError(t, err)
	assert.Len(t, open, 1, "the change-set was proposed once")

	job, err := real.GetJob(ctx, "job-replay")
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, job.Status, "the redelivered run finishes the job")
	raw, err := real.PushParts(ctx, "push-job-replay")
	require.NoError(t, err)
	var got venue.PushParts
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	require.NotNil(t, got.Terms)
	assert.Equal(t, 1, got.Terms.ConceptsApplied)
	assert.Equal(t, 1, got.Terms.RelationsApplied)
}
