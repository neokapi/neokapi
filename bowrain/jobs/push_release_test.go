package jobs

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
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
