package termcandidate

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/terms/termstest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
)

// A word rule is filed as one candidate whose terms are all proposed, named
// as the corrections loop's, limited to its project. Keeping it forbids the
// term to avoid and prefers its replacement.
func TestFileRule_ProposesAndKeepForbidsTheTerm(t *testing.T) {
	tb := termstest.Memory()
	rule := coreprofile.SuggestedRule{Term: "utilize", Replacement: "use", CorrectionCount: 3, Dimension: coreprofile.DimensionVocabulary}
	res, err := FileRule(t.Context(), tb, "p1", "en", "voice-1", rule, []string{"u-b", "u-a"}, nil, time.Now())
	require.NoError(t, err)
	require.NotEmpty(t, res.Filed)

	cp, ok, err := tb.GetConcept(t.Context(), res.Filed)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, platstore.AllProposed(cp), "nothing is in force before a person keeps it")
	assert.Equal(t, CorrectionsIdentity, cp.Properties[PropProposedBy])
	assert.Equal(t, []string{"p1"}, platstore.ConceptProjects(cp))
	assert.Equal(t, []string{"u-a", "u-b"}, RequestedBy(cp))
	assert.True(t, IsCandidate(cp, "en"))
	assert.Equal(t, "utilize", SourceText(cp, "en"), "a rejection records the term to avoid")

	got, profileID, ok := RuleOf(cp, "en")
	require.True(t, ok)
	assert.Equal(t, "voice-1", profileID)
	assert.Equal(t, rule, got)

	op, err := projector.TermsWrite("k", time.Now(), projector.Origin{By: "server"}, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}})
	require.NoError(t, err)
	assert.True(t, platstore.IsScanFilingIn(op, "p1"), "the filing is a system write of the project")

	require.True(t, Promote(&cp, "en"))
	status := map[string]model.TermStatus{}
	for _, tm := range cp.Terms {
		status[tm.Text] = tm.Status
	}
	assert.Equal(t, map[string]model.TermStatus{"utilize": model.TermForbidden, "use": model.TermPreferred}, status)
}

// A rule whose term a concept of the project already holds, or one a person
// rejected, is not filed.
func TestFileRule_SkipsExistingAndRejected(t *testing.T) {
	tb := termstest.Memory()
	require.NoError(t, tb.AddConcept(t.Context(), termtypes.Concept{
		ID: "c1", Terms: []termtypes.Term{{Text: "Utilize", Locale: "en", Status: model.TermForbidden}},
	}))
	rule := coreprofile.SuggestedRule{Term: "utilize", Replacement: "use"}
	res, err := FileRule(t.Context(), tb, "p1", "en", "voice-1", rule, nil, nil, time.Now())
	require.NoError(t, err)
	assert.True(t, res.Existing)
	assert.Empty(t, res.Filed)

	res, err = FileRule(t.Context(), tb, "p1", "en", "voice-1", coreprofile.SuggestedRule{Term: "Leverage", Replacement: "use"},
		nil, map[string]bool{"leverage": true}, time.Now())
	require.NoError(t, err)
	assert.True(t, res.Rejected)
	assert.Empty(t, res.Filed)
}
