package jobs

import (
	"context"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// forbids is the log's change that forbids text under concept id.
func forbids(id, text string) projector.TermsChange {
	return projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: id,
		Terms: []termtypes.Term{{Text: text, Locale: "en", Status: model.TermForbidden}}}}}
}

// A push whose log forbids a term proposes it with the plugin's own
// operations in one change-set, which also holds the release of the waiting
// operation, and names the term. The same push again leaves that change-set
// as it is.
func TestPushRelease_TheChangeSetHoldsWhatWaits(t *testing.T) {
	e := newPartsEnv(t)
	parts := termsSegment(t, "ada", forbids("c-ban", "banword"))
	edits := proposalOf(t, knowledge.OpConceptCreate, forbidding("c-ban", "banword", ""))
	push := func() map[string]any {
		out := map[string]any{"terms": edits, "terms_author": "user-1"}
		maps.Copy(out, parts)
		return out
	}

	first := e.proposeAs(t, "rel-1", "user-1", edits, push())
	require.NotEmpty(t, first.ChangesetID)
	assert.Equal(t, 1, first.ConceptsProposed, "the plugin's one operation")
	assert.Equal(t, []string{"banword"}, first.Waiting)
	ops, err := e.ks.ListOps(t.Context(), partsWorkspace, first.ChangesetID)
	require.NoError(t, err)
	values := make([]knowledge.ChangeSetOp, 0, len(ops))
	for _, op := range ops {
		values = append(values, *op)
	}
	releases, err := knowledge.LogReleases(values)
	require.NoError(t, err)
	require.Len(t, releases, 1)
	assert.Equal(t, partsProject, releases[0].ProjectID)
	assert.Len(t, releases[0].Ops, 1)
	assert.NotEmpty(t, releases[0].Digest)
	assert.Empty(t, e.concepts(t), "nothing is in force before the change-set merges")

	again := e.proposeAs(t, "rel-2", "user-1", edits, push())
	assert.Equal(t, first.ChangesetID, again.ChangesetID)
	assert.True(t, again.ChangesetUnchanged, "the same push proposes nothing new")
	assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, first.ChangesetID))
}

// A push that carries only its log proposes a change-set holding only the
// release.
func TestPushRelease_ALogOnlyPushProposesTheRelease(t *testing.T) {
	e := newPartsEnv(t)
	out := e.proposeAs(t, "log-1", "user-1", nil, termsSegment(t, "ada", forbids("c-log", "logword")))
	require.NotEmpty(t, out.ChangesetID)
	assert.Zero(t, out.ConceptsProposed)
	assert.Equal(t, []string{"logword"}, out.Waiting)
}

// A push whose log drops a colleague's waiting change, by a member who may
// not review, reports the rule it left to a reviewer, and the change still
// waits.
func TestPushRelease_ADropWithoutReviewIsReported(t *testing.T) {
	granted := platauth.PermViewContent | platauth.PermManageTerms
	e := newPartsEnvGranting(t, granted)
	ban := termsSegment(t, "ada", forbids("c-held", "heldword"))
	waits := e.proposeAs(t, "held-1", "user-1", nil, ban)
	require.Equal(t, []string{"heldword"}, waits.Waiting)

	segment := ban["context_objects"].([]apiclient.ContextObjectWire)[0]
	ops, err := workspace.DecodeSegment(segment.Data, "prj_parts")
	require.NoError(t, err)
	at := ops[0].At.Add(time.Second)
	drop, err := projector.DropSuggestion(ops[0], at)
	require.NoError(t, err)
	drop.ID = workspace.NewOpID(at, ops[0].ID)
	data, err := workspace.EncodeSegment([]workspace.Op{drop})
	require.NoError(t, err)
	require.NoError(t, e.push(t, "held-2", map[string]any{
		"actor_id": "user-2",
		"principal": principal.Principal{
			Kind: principal.Person, UserID: "user-2", WorkspaceID: partsWorkspace, ProjectID: e.project, Project: granted, Workspace: granted,
		},
		"context_objects":    []apiclient.ContextObjectWire{{Name: workspace.SegmentName("ben", drop.ID), Data: data}},
		"context_key":        "prj_parts",
		"context_operations": 1,
	}))
	raw, err := e.deps.JobStore.PushParts(t.Context(), "push-held-2")
	require.NoError(t, err)
	var report venue.PushParts
	require.NoError(t, json.Unmarshal([]byte(raw), &report))
	require.NotNil(t, report.Ledger)
	assert.Equal(t, []string{"heldword"}, report.Ledger.LeftToReview)
	assert.Equal(t, knowledge.ChangeSetInReview, e.statusOf(t, waits.ChangesetID))
	assert.Empty(t, e.concepts(t))
}

// The push of a workspace's owner decides a rule at once while nobody else
// could approve it. The report names the rule, and the edits the plugin sends
// beside the log propose nothing, because the terms hold them.
func TestPushRelease_AnOwnerAloneDecidesWithTheirPush(t *testing.T) {
	e := newPartsEnv(t)
	owned := true
	e.deps.Others = func(context.Context, platstore.ContextTx, string, string) ([]principal.Member, bool, error) {
		return nil, owned, nil
	}
	send := func(job string, change projector.TermsChange, edits *apiclient.TermsEdits) *venue.PushParts {
		t.Helper()
		op, err := projector.TermsWrite("prj_parts", time.Now(), projector.Origin{By: "import"}, change)
		require.NoError(t, err)
		op, err = projector.Attribute(op, optypes.Actor{Kind: optypes.ActorPerson, Name: "user-1"})
		require.NoError(t, err)
		op.ID = workspace.NewOpID(time.Now(), "")
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		require.NoError(t, e.push(t, job, map[string]any{
			"terms":              edits,
			"terms_author":       "user-1",
			"context_objects":    []apiclient.ContextObjectWire{{Name: workspace.SegmentName("ada", op.ID), Data: data}},
			"context_key":        "prj_parts",
			"context_operations": 1,
		}))
		raw, err := e.deps.JobStore.PushParts(t.Context(), "push-"+job)
		require.NoError(t, err)
		var report venue.PushParts
		require.NoError(t, json.Unmarshal([]byte(raw), &report))
		require.NotNil(t, report.Ledger)
		require.NotNil(t, report.Terms)
		return &report
	}

	create := func(id, word string) (projector.TermsChange, *apiclient.TermsEdits) {
		return forbids(id, word), proposalOf(t, knowledge.OpConceptCreate, forbidding(id, word, ""))
	}
	change, edits := create("c-own", "ownword")
	alone := send("alone-1", change, edits)
	assert.Equal(t, []string{"ownword"}, alone.Ledger.InEffect)
	assert.Empty(t, alone.Terms.ChangesetID)
	assert.Zero(t, alone.Terms.ConceptsProposed)
	require.Len(t, e.concepts(t), 1)

	removal, err := projector.TermsChange{DeleteConcepts: []string{"c-own"}}.Over(map[string]termtypes.Concept{"c-own": change.PutConcepts[0]})
	require.NoError(t, err)
	gone := send("alone-2", removal,
		proposalOf(t, knowledge.OpConceptDelete, knowledge.ConceptDeletePayload{ConceptID: "c-own"}))
	assert.Equal(t, []string{"ownword"}, gone.Ledger.InEffect)
	assert.Empty(t, gone.Terms.ChangesetID)
	require.Empty(t, e.concepts(t))

	change, edits = create("c-back", "backword")
	send("alone-3", change, edits)
	owned = false
	change, edits = create("c-next", "nextword")
	waits := send("alone-4", change, edits)
	assert.Empty(t, waits.Ledger.InEffect)
	assert.Equal(t, []string{"nextword"}, waits.Terms.Waiting)
	assert.Equal(t, 1, waits.Terms.ConceptsProposed)
	assert.Len(t, e.concepts(t), 1, "the one before is still in force and this one waits")
}
