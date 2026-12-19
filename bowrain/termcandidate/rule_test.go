package termcandidate

import (
	"sync"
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
	assert.Equal(t, RuleID("p1", "voice-1", "Utilize"), res.Filed, "the id follows from the project, profile and term")

	got, profileID, ok := ClaimedRule(cp, "en")
	require.True(t, ok)
	assert.Equal(t, "voice-1", profileID)
	assert.Equal(t, rule, got)

	op, err := projector.TermsWrite("k", time.Now(), projector.Origin{By: "server"}, projector.TermsChange{PutConcepts: []termtypes.Concept{cp}})
	require.NoError(t, err)
	assert.True(t, platstore.IsScanFilingIn(op, "p1"), "the filing is a system write of the project")

	statuses := func(cp termtypes.Concept) map[string]model.TermStatus {
		out := map[string]model.TermStatus{}
		for _, tm := range cp.Terms {
			out[tm.Text] = tm.Status
		}
		return out
	}
	plain := cp
	require.True(t, Promote(&plain, "en"))
	assert.Equal(t, map[string]model.TermStatus{"utilize": model.TermPreferred, "use": model.TermPreferred}, statuses(plain),
		"the properties alone forbid nothing")
	require.True(t, PromoteAvoiding(&cp, "en", "utilize"))
	assert.Equal(t, map[string]model.TermStatus{"utilize": model.TermForbidden, "use": model.TermPreferred}, statuses(cp))

	again, err := FileRule(t.Context(), tb, "p1", "en", "voice-1", rule, nil, nil, time.Now())
	require.NoError(t, err)
	assert.Empty(t, again.Filed, "a second filing changes nothing")
}

// Of two filings of one rule that race, the store keeps one candidate.
func TestFileRule_RacingFilingsFileOneCandidate(t *testing.T) {
	tb := termstest.Memory()
	rule := coreprofile.SuggestedRule{Term: "utilize", Replacement: "use", CorrectionCount: 2}
	var wg sync.WaitGroup
	filed := make([]RuleResult, 8)
	errs := make([]error, 8)
	for i := range filed {
		wg.Go(func() {
			filed[i], errs[i] = FileRule(t.Context(), tb, "p1", "en", "voice-1", rule, nil, nil, time.Now())
		})
	}
	wg.Wait()
	n := 0
	for i := range filed {
		require.NoError(t, errs[i])
		if filed[i].Filed != "" {
			n++
		}
	}
	assert.Equal(t, 1, n)
	concepts, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	assert.Len(t, concepts, 1)
}

// A concept's properties claim a rule only for a term to avoid that is one
// of its source-language terms, under the corrections loop's identity.
func TestClaimedRule_NeedsTheTermAndTheFiler(t *testing.T) {
	base := termtypes.Concept{
		Terms:      []termtypes.Term{{Text: "wharf", Locale: "en", Status: model.TermProposed}, {Text: "pier", Locale: "en", Status: model.TermProposed}},
		Properties: map[string]string{PropProposedBy: CorrectionsIdentity, PropAvoid: "wharf", PropRuleProfile: "voice-1"},
	}
	_, _, ok := ClaimedRule(base, "en")
	assert.True(t, ok)

	other := base
	other.Properties = map[string]string{PropProposedBy: CorrectionsIdentity, PropAvoid: "jetty", PropRuleProfile: "voice-1"}
	_, _, ok = ClaimedRule(other, "en")
	assert.False(t, ok, "the term to avoid is not one of the concept's terms")

	scan := base
	scan.Properties = map[string]string{PropProposedBy: ScanIdentity, PropAvoid: "wharf", PropRuleProfile: "voice-1"}
	_, _, ok = ClaimedRule(scan, "en")
	assert.False(t, ok, "another filer proposes no rule")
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
